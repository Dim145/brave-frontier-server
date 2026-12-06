# bfdiff: differential comparison of the C++ oracle and the Go server

`bfdiff` plays the same sequence of game requests (a **scenario**) against two servers, A (the C++ oracle) and B (the Go port). Each side uses its own **fresh guest account**, created for the run.

The responses are decrypted, **normalised** (dates, generated ids, random draws), then compared field by field. It is the validation tool for every ported handler (see `docs/faithful-port.md`).

## Running
Both stacks must exist: `docker/phase0` (oracle on `http://oracle:9960`) and `docker/dev` (Go on `http://bfserver:8080`). `scripts/bfdiff.sh` runs bfdiff in a Go container attached to both their networks (`docker/diff/compose.yaml`). Paths are relative to the repository root.

**Go server compared with the oracle: `BF_ACCOUNT_REMINDER=false`.** The account reminder (extension X2, [docs/accounts.md](../../docs/accounts.md#25-reminder-on-the-home-screen-step-3-iyjh5k6p-is-1)) is on by default: `IKqx1Cn9.iyJH5k6p` is then "1" instead of "0" in `Initialize` and `UserInfo` for every player without a username, that is, for all bfdiff accounts. No rule masks this field: the reminder is disabled when the stack is started, for example `BF_ACCOUNT_REMINDER=false BF_TAG=diff docker compose -p bf-diffgo -f docker/dev/compose.yaml up -d --build bfserver` and `BFDIFF_NET_B=bf-diffgo_default`.

**Likewise, `BF_LOCK_FIXES=false`** (batch 112, intended deviations E27 and E28, [docs/intended-deviations.md](../../docs/intended-deviations.md#e27-ishgria-permitted-only-after-its-required-mission)). On by default, these fixes change responses sent at every login: the PermitPlace slice (`yXNM8kL3`) of `UserInfo`, `MissionEnd`, `UpdatePermitPlaceInfo` and `DungeonKeyUse` has gate 2 (Ishgria) only for a player who has cleared mission 1577, and the padlocks of `UserInfo` (`2375D38i`) have one more row (function 16, the Colosseum). No rule masks them: they are disabled when the stack is started, together with the other switches (`BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false BF_LOCK_FIXES=false BF_GACHA_PRELOAD=false`).

**Likewise, `BF_GACHA_PRELOAD=false`** (batch 134b, intended deviation E43, [docs/intended-deviations.md](../../docs/intended-deviations.md#e43-next-weeks-featured-tiles-announced-in-advance-batch-134b-2026-11-17)). On by default, it adds to every `GachaList` of a player past the tutorial the featured tiles of the following week (ids 9201 and up, closed until Monday): the rail (`IBs49NiH`) has up to three more tiles than the C++ server's.

**Likewise, `BF_SCENARIO_REPLAY=false`** (2026-11-27, intended deviation E47, [docs/intended-deviations.md](../../docs/intended-deviations.md#e47-the-gate-of-memoirs-lists-the-scenarios-of-won-missions-empty-screens-in-prod-2026-11-27)). On by default, it adds to `GetScenarioPlayingInfo` the scenarios of the missions won, for Randall's Gate of Memories: the response of `l1-account` (advanced account) would have more of them.

**And `TZ=Etc/GMT+8`** (server time, 2026-11-21, intended deviation E44, [docs/intended-deviations.md](../../docs/intended-deviations.md#e44-the-day-and-the-times-in-the-servers-time-zone-tz-server-time-2026-11-21)). The Go server counts its days at midnight in its time zone (`TZ`, UTC by default; `BF_TZ` in the compose files); the C++ server counts them at 08:00 UTC, that is, midnight at UTC−8. The oracle then also runs with `TZ=Etc/GMT+8` (`docker compose -f docker/phase0/compose.yaml -f scripts/bench/oracle-tz.yaml up -d --no-deps oracle`): its `localtime` calls (login streak, dates of gifts and dungeon keys, Vortex day) follow the same time zone. The [regression bench](#regression-bench) holds the oracle lock for the whole run, restarts the oracle in this time zone and puts it back as it was at the end. The `_value` rule of `getServerTime` stays: the response has not changed. `getServerTimeZone.php` does not exist in the C++ server and is in no scenario.

```bash
# 1. Scenario drawn from the phase 0 corpus (game data: it stays in data/diff/)
scripts/bfdiff.sh extract -o data/diff/corpus.json data/corpus/session-*.jsonl

# 2. Calibration: oracle against oracle, two fresh accounts; expected: 0 differences
BFDIFF_NET_B=bf-phase0_default scripts/bfdiff.sh run -a http://oracle:9960 -b http://oracle:9960 \
    -add cmd/bfdiff/scenarios/corpus.rules.json data/diff/corpus.json

# 3. Oracle / Go comparison
scripts/bfdiff.sh run -a http://oracle:9960 -b http://bfserver:8080 \
    -add cmd/bfdiff/scenarios/corpus.rules.json -json data/diff/report.json data/diff/corpus.json

# Hand-written scenario (in the repository: no game data)
scripts/bfdiff.sh run -a http://oracle:9960 -b http://bfserver:8080 cmd/bfdiff/scenarios/new-account.json
```

**Options of `run`**

| Option | Effect |
|---|---|
| `-json f` | full report (all differences) |
| `-out directory` | decrypted request and response of each step, side A and side B |
| `-v` | every difference, without grouping |
| `-q` | only the differing steps and the summary |
| `-max N`, `-preview N` | number of lines per step, length of the displayed values |
| `-until N` | stop after step N |
| `-seq`, `-stagger 1.1s` | A then B (default: in parallel); offset between A and B, to bring out the dates |
| `-rules f`, `-add f`, `-no-rules` | replaces the default rules, adds some (repeatable option), applies none |

**Exit code**: 0 if everything is identical, 1 if there are differences, 2 on error (network, scenario…).

**Options of `extract`**

| Option | Effect |
|---|---|
| `-game-only` | only logins and game requests |
| `-skip DailyLogin,…` | leaves out requests (class or id) |
| `-ids key=prefix,…` | generated ids to capture (default: `edy7fq3L=unit,S1B82FHK=present,k9cxD7Ba=mission_run,h7eY3sAK=user`) |

`bfdiff rules` prints the default rules.

## Report
One line per step: `OK`, `DIFF` or `ERROR` (request that did not complete). Then the differences, grouped by field (generic path, `[*]` for indices), with an example:

| Kind | Meaning |
|---|---|
| `value` | same JSON type, different values |
| `type` | different types, for example string `"12"` against number `12` |
| `order` | same keys, in another order (common keys, from the first divergence) |
| `absent A`, `absent B` | key present on one side only |
| `length` | arrays of different lengths (and first extra element) |
| `duplicate` | key repeated in an object on one side only |

The compared document takes the shape of the corpus. `_http` (status, `Content-Type`) comes first, then the envelope, with `a3vSYuq2` decrypted in place (or the error group `b5PH6mZa`). A game error is summarised under the step: `A: error (command 4) "…"`.

The summary lists the differing fields, sorted by number of steps affected.

## Scenario format
```json
{
  "name": "…", "description": "…",
  "login": {"dn": "SM-F946B"},
  "vars": {"unit_1001": "1001"},
  "normalize": [ scenario-specific rules ],
  "steps": [
    {"kind": "login"},
    {"name": "DeckEdit", "request": "m2Ve9PkJ", "seq": "2165147",
     "body": {"IKqx1Cn9": [{"h7eY3sAK": "{{user_id}}", "iN7buP2h": "{{gumi_user_id}}", "iN7buP1i": "{{token}}"}],
              "dX7S2Lc1": [{"edy7fq3L": "{{unit_1001}}"}]},
     "capture": {"present_1": "sEA41vFK[0].S1B82FHK"},
     "normalize": [ step-specific rules ],
     "note": "…"},
    {"kind": "http", "method": "GET", "path": "/dls?…", "decode": "dls"}
  ]
}
```

**Kinds of steps**
- `game` (default): game request.
  - `request`: id (`m2Ve9PkJ`) or class (`DeckEdit`, `DeckEditRequest`, resolved with `analysis/global_requests.tsv`).
  - `body`: the groups in plain text; bfdiff encrypts them with the request's key.
  - `seq`: client counter `aV6cLn3v` (taken from the corpus, otherwise generated).
- `login`: guest login (`/accounts/guest/login/`). The device ids (`altvid`, `android_id`) are drawn at random for the run: the first login creates the account, the following ones give a new token. A login is added at the start if a game request comes before it.
- `http`: plain call. `path` and `body` accept templates; `decode` is `json`, `text`, `dls` (decrypted SREE) or `base64json`.

**Templates**: `{{nom}}` in a string is replaced by the text of the variable. A string that is exactly `{{json:nom}}` is replaced by the JSON value itself (number…).
- Variables provided: `gumi_user_id`, `token` (last login), `altvid`, `android_id`.
- The others come from the **captures** (`capture`), read in each side's response before normalisation.
- A variable never captured takes its value from `vars`, with a warning (`~`).

**Capture paths**: relative to the decrypted groups of a game response (to the whole document for `login` and `http`).
- `IKqx1Cn9[0].h7eY3sAK`; `[-1]` designates the last element; `[S1B82FHK=6]` the first element whose field is 6.
- A key applied to an array of a single element means `[0]`.

**What `extract` does**: it takes, in corpus order, the logins, the game requests (body and counter as they are) and the plain calls (`/dls`, `featureCheck`, `maintenanceClient`, `getServerTime`, `Daily_login`, `game_user/update`), without the files. It then replaces:
- the identity of the captured account with `{{gumi_user_id}}`, `{{token}}`, `{{altvid}}`, `{{android_id}}` and `{{user_id}}` (captured in the first response that contains it);
- each generated id that the client sends back (`-ids`) with a variable, captured at its first appearance in a response: `{{unit_1001}}`, `{{present_6}}`, `{{mission_run_1000000002}}`, `{{user_NEW00860687}}`. The corpus value serves as the default in `vars`.

## Normalisation
A rule designates fields by a pattern and says what to do with them.

```json
{"path": "sEA41vFK.fAi8Th5s", "mode": "time", "requests": ["PresentList"], "after": ["GachaAction"], "why": "…"}
```

**Patterns**
- Keys separated by dots; `*` matches one key, `**` zero, one or more steps; `[*]` or `[3]` designate an index.
- An index of the path can be omitted: `IKqx1Cn9.h7eY3sAK` covers `IKqx1Cn9[0].h7eY3sAK`.
- A pattern is searched at **any depth**, unless it starts with `$` (document root: `$.a3vSYuq2`, `$.SREE.game`).

**Modes**

| Mode | Effect |
|---|---|
| `alias` | generated id: each side renames it `<namespace#n>` (`as`) in order of first appearance, over the whole run. With `global`, the value (6 characters or more) is also replaced everywhere, even inside a longer string. |
| `time` | date or countdown: Unix seconds or milliseconds, `YYYY-MM-DD HH:MM:SS`, RFC 3339. Equal within `tolerance` seconds (300 by default). |
| `ignore` | random draw: the value is not compared. JSON type, keys, order and lengths still are. No alias below it. |
| `opaque` | only presence and type count (randomly drawn list whose length varies) |
| `drop` | field removed on both sides |
| `unordered` | array compared regardless of order |
| `replace` | `pattern` (regular expression) replaced by `with` in a string |

**Scope**
- `requests` limits the rule to certain steps: id, class, `login`, http path (`/dls`).
- `after` limits it to the steps played after a step of these requests.

**Default rules** (`rules.json`, embedded): they come from the oracle-against-oracle calibration, two fresh accounts in parallel then offset by 1.1 s (`-stagger`). What differed there:
- **Ids** (alias):
  - random: token, GumiLive id (`game_user_id`, `iN7buP2h`), `user_id` (`h7eY3sAK`), friend number (`98WfKiyA`);
  - global SQLite AUTOINCREMENTs: `user_unit_id` (`edy7fq3L`, `Bvkx8s6M`), `present_id` (`S1B82FHK`), battle number (`k9cxD7Ba`), item instance (`9wjrh74P.n6E8iMf3`), `user_unit_id` in the `MissionEnd` loot (`replace`).
- **Dates** (time):
  - gift dates (`fAi8Th5s`, `ya7UHG9v`, `0wmDb9vi`, `vo1GT3Rs`);
  - town period (`s8TCo2MS.qA7M9EjP`), Arena (`t6bRQfln`);
  - countdowns (`f0IY4nj8`, `l234vdKs.fE2d6ivS`, `Y73tHKS8.qY49LBjw`);
  - a friend's last login (`0CAQ6wUe`), `getServerTime`.
- **Draws** (ignore, opaque, drop):
  - unit type (`nBTx56W9`, drawn at each creation), town harvests (`eip3MS5L`, `mDaE3t6A`), wished gifts (`30uygM9m`);
  - friends (`xZH6EIQ7`, `tojMy68W`, seeded by `std::hash(user_id)`);
  - `MissionStart` loot (`LE6JkUp7`);
  - `DailyLogin` wheel (the slot and the groups that depend on the prize);
  - summoned unit (`GachaAction`);
  - result of `UnitMix`.
- **Configuration**: the address announced by `/dls` (`SREE.game`, `resource`, `gumilive`) depends on the server, not on the code.

**`scenarios/corpus.rules.json`** (`-add`) is used for scenarios drawn from the corpus.
- After the wheel or a summon, the two accounts no longer own the same units or the same items. The lists that depend on them are removed or ignored from that point on.
- The corpus fusion, whose materials come from the wheel, is not compared.
- Another way: `extract -skip DailyLogin,GachaAction` gives a scenario without draws, comparable with the default rules alone (0 differences oracle against oracle).

**Calibration of 2026-11-07** (corpus scenario, 128 steps):
- without rules: 57 differing steps, 1,756 differences over 87 fields;
- with the default rules and `corpus.rules.json`: 0 differences over three runs in parallel and one offset by 1.1 s.

A calibration must be redone when a scenario touches requests never played before (raids, Arena, guilds…): it can bring out new random fields.

**Limits**
- Draws seeded by the account id (friends, wished gifts) cannot be compared: the two accounts do not have the same `user_id`. They belong in unit tests.
- A variable that was not captured takes the corpus value. It can designate an object of the account captured on the oracle: the `~` warning flags it.

## Regression bench
`scripts/bench/` plays the whole regression against the oracle: 21 scenarios, 999 steps (the corpus, `new-account`, the frame scenario, `l1-home`, `l1-transfer`, then batches L1 to L8 and the crossings, each with its preparation on the oracle), in three storage modes of the Go server: `sqlite`, `pg` and `s3`.

```bash
scripts/bench/run.sh sqlite                            # the checkout that holds the scripts
BENCH_TREE=/path/to/tree scripts/bench/run.sh sqlite   # another server tree (worktree, archive)
BENCH_SEL="corpus l3" scripts/bench/run.sh sqlite      # only these steps of regression.sh
scripts/bench/run.sh                                   # the three modes, one after the other
```

The tree under test builds the Go image and starts `docker/dev/compose.yaml`, which mounts the game data of `data/` and `upstream/` next to it. A worktree has neither: link them to the main checkout first (`ln -s <main checkout>/data data`, the same for `upstream`; git ignores both links). Without them, `run.sh` stops before taking the lock.

For each mode, `run.sh`:
- takes the machine-wide oracle lock `data/diff/.verrou-oracle` (it waits while another run holds it) and restarts the oracle with `TZ=Etc/GMT+8` (`oracle-tz.yaml`);
- starts a new Go stack, project `bf-bench-<mode>`, image built from the tree under test, with the switches of a regression (`BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false BF_LOCK_FIXES=false BF_GACHA_PRELOAD=false BF_SCENARIO_REPLAY=false BF_PUSH=false`, `BF_TZ=Etc/GMT+8`) and an empty overlay;
- runs `regression.sh` (the steps and the `prepare-<batch>.sh` scripts) and `py/summary.py`;
- removes the stack with its volumes and its image, puts the oracle back without `TZ` (stopped if it was stopped) and releases the lock, even on failure or interruption.

One run of a mode takes about five minutes; never stop it in the middle of a step (a stopped run can leave the lock held).

**Outside git**: the scripts read and write under `data/` of the main checkout (found by walking up from `scripts/bench/`, or `BENCH_ROOT`), never in the tree under test:
- inputs: `data/diff/corpus.json` (`scripts/bench/make-corpus.sh` rebuilds it from the phase 0 capture), `data/diff/frame-f.json`, `data/diff/l8-events.json`, `data/diff/bench/data/l5-presents.json`, and the tables of `data/game/mst-json` (batch L2);
- `data/diff/bench/state/`: the accounts of earlier runs, which batches L6 and L7 neutralise on the oracle;
- `data/diff/bench/runs/`: one log per call (`run-<date>.log`) and one new folder per mode (`<mode>-<date>/`, with `summary.txt` and the bfdiff outputs). Nothing is ever removed there.

**Expected totals**: the last line of the log for each mode, for example `sqlite: TOTAL: 21 scenarios, 999 steps, 991 identical, 8 different, 0 in error`.
- **991 of 999** identical between 08:00 and 24:00 UTC. The 8 differences are intended deviations: E25 seven times (`EventTokenExchangeInfo` and `EventTokenExchangePurchase` of `corpus`, `l8-events` and `l8-corpus`: the Elgif reward carries its skill) and E26 once (`GuildRaidInfo`, step 63 of `l5-guilds`).
- **968 of 999** between 00:00 and 08:00 UTC: what the C++ server counts in UTC rolls over 8 hours later in the Go server (E44, [docs/intended-deviations.md](../../docs/intended-deviations.md#e44-the-day-and-the-times-in-the-servers-time-zone-tz-server-time-2026-11-21)).
- Rarely **990**: `FriendApply`, step 23 of `l5-friends`, lists two friends in swapped order (`tojMy68W`, L5 Alpha and L5 Gamma), when one side crosses a second boundary between them and the other does not. Not a defect: run it again.

## Files
- Code and hand-written scenarios, without game data: `cmd/bfdiff/`, `cmd/bfdiff/scenarios/`.
- Scenarios extracted from the corpus, reports and outputs: `data/diff/` (outside git).
- Regression bench: `scripts/bench/` (scripts), `data/diff/bench/` (its data and runs, outside git).
- `go vet` and tests: `scripts/go.sh vet ./cmd/bfdiff/...`, `scripts/go.sh test ./cmd/bfdiff/...`.
