# Phase 0: data, "oracle" server and traffic capture

Goal: have all the game data locally, run an existing server (C++, joppe2001 project) as a **reference**, and record a real, decrypted play session. This corpus will serve as the specification and tests for the future Go server.

Everything runs in Docker: nothing is installed on the machine. The data goes in `data/` and the third-party repositories in `upstream/`, both ignored by git.

## Overview

```
Phone ── APK "BF Dev (local)" (sg.gumi.bravefrontdev, patched to 192.0.2.23:9960)
   │ HTTP
   ▼
capture  (mitmproxy 12.3.1, port 9960)  ──►  data/corpus/session-*.jsonl (decrypted) + flows.mitm (raw)
   │
   ▼
oracle   (joppe2001 C++ server, image bf-server-build)
   ├─ data/game/assets/{content,mst}           dump of the Global CDN (archive.org)
   ├─ data/game/mst-json                       decoded MST tables (Seltraeh JSON + raid_boss_parts)
   └─ data/sources/bf-private-server-data/archive  missions, AI, gacha…
apk      (http://192.0.2.23:8099/)  ──►  data/out/*.apk, to install it from the phone
```

## Steps (from the repository root)

| # | Command | Result |
|---|---|---|
| 1 | `docker build -t bf-tools:phase0 docker/tools` | tools image (built automatically by `scripts/tools.sh` if missing) |
| 2 | `scripts/tools.sh bash scripts/fetch-data.sh` | pinned clones (`scripts/sources.env`), CDN dump (2.85 GB, md5 checked), extraction to `data/game/assets`, decoded tables merged into `data/game/mst-json` (Seltraeh set plus `raid_boss_parts`, decrypted by `scripts/mst_decode.py`) |
| 3 | `(cd upstream/bf-private-server && mkdir -p .vcpkg-downloads && docker/build.sh)` | `bf-server-build` image and `gimuserverw` binary (~30 min on an M1/M2 Mac with 8 GB allocated to Docker) |
| 4 | `scripts/tools.sh bash scripts/oracle-config.sh 192.0.2.23:9960` | `data/oracle/config.phase0.json`: the oracle announces the proxy address in `/dls` |
| 5 | `scripts/tools.sh bash scripts/patch-apk.sh "Brave+Frontier_2.19.6.0_APKPure.apk" 192.0.2.23:9960` | `data/out/bf-dev-192-0-2-23-9960.apk` |
| 6 | `docker compose -f docker/phase0/compose.yaml up -d` | oracle, capture and APK sharing started |

Replace `192.0.2.23` with the Mac's IP on the local network (`ipconfig getifaddr en0`). The `host:port` address is **19 characters at most**.

## Check before playing
`scripts/tools.sh python3 -I upstream/bf-private-server/tools/smoke_test.py --url http://host.docker.internal:9960 --assets /data/game/assets`

You get 3 PASS (files, MST, fallback by name) and 2 **expected** FAIL:
- the test logs in without the device parameters (`dn`, `vid`, `device_id`…) that this server requires, since it binds accounts to the device;
- its Initialize therefore fails in turn.

With the parameters of a real client, the guest login works.

## Disk space
- **The oracle build** produces ~12 GB of intermediate objects. The binary does not need them at run time: only the system libs are dynamic, the rest is statically linked.
- **So you can delete** `upstream/bf-private-server/server/out/build-linux-arm64/gimuserver/` (−10 GB). `docker/build.sh` rebuilds it if needed.

## On the phone
1. Be on the same Wi-Fi as the Mac.
2. Open `http://192.0.2.23:8099/` and download the APK. Allow installation from the browser.
3. The app is called **BF Dev (local)**. Its package is different (`sg.gumi.bravefrontdev`), so **the original game stays installed**. macOS may ask to allow incoming connections to Docker: accept.
4. Play: tutorial, a few quests, a summon, a fusion, then an evolution if possible. Each exchange is appended to `data/corpus/session-*.jsonl`.

### If the installation fails (Samsung)
- **Auto Blocker**: Settings > Security and privacy > Auto Blocker. If it is enabled, it forbids apps from outside the Play Store; disable it for the time of the installation.
- **Unknown sources**: Settings > Apps > browser used (Samsung Internet or Chrome) > Install unknown apps > Allow.
- **Play Protect**: if an "App blocked" or "unsafe" window appears, choose "More details" then "Install anyway".
- **"The package appears to be invalid"**: incomplete download, download the APK again.

### Installation and diagnostics over wireless ADB (container, nothing to install)
Google's official ADB (`docker/adb`, run under amd64 emulation) on the `host` network. Two failures led to this choice:
- from the Docker Desktop bridge network, the phone was unreachable;
- Debian's ADB 34 failed to connect.

1. Enable developer options: Settings > About phone > Software information, then tap "Build number" 7 times.
2. Developer options > **Wireless debugging** > enable.
3. First use, pairing and command in the same session, with "Pair device with pairing code" open:
   `BF_PAIR="<pairing ip:port> <code>" BF_PHONE=<ip:port> scripts/adb.sh install -r data/out/bf-dev-192-0-2-23-9960.apk`
4. Afterwards, without `BF_PAIR` (the key is kept in `data/keys/adb`). `BF_PHONE` is the address shown at the top of the Wireless debugging screen; **the ports change at each re-enable**.
   - `BF_PHONE=<ip:port> scripts/adb.sh install -r data/out/…apk` installs and gives the exact error (`INSTALL_FAILED_…`);
   - `BF_PHONE=<ip:port> scripts/adb.sh logcat -d` retrieves the game logs.

## Contents of the test APK (`scripts/patch-apk.sh` and `scripts/bfpatch.py`)
Nothing is rebuilt: `classes.dex` and the resources stay identical to the original, apart from a few strings.
- **Package rename** `sg.gumi.bravefrontier` → `sg.gumi.bravefrontdev`, **at equal length**, directly in the binary string pools. Renamed: the package, the 4 "authorities" and the C2D permission (manifest), as well as the account type (`res/xml/authenticator.xml`). The Java class names do not change.
- **Display name**: "Brave Frontier" becomes "BF Dev (local)", again at equal length, in `resources.arsc`.
- **Declared permission**: the manifest (re)declares `android.permission.START_BACKGROUND_SERVICE`. It is not a system permission: the first app that declares it becomes its owner. As another installed version of the game already is, the installation failed with `INSTALL_FAILED_DUPLICATE_PERMISSION`. So it is renamed too, to `sg.gumi.bravefrontdev.perm.START_BG_SERVICE`, at equal length. No code refers to it.
- **Why not apktool?** A first version went through apktool. That was not the cause of the rejection (it was the permission above), but apktool needlessly recompiles `classes.dex` and all the resources. In-place modification is safer.
- **Minimal patch of `libgame.so`**, at 9 locations, each checked against the original bytes before writing:
  - discovery host and MST re-download host → the Mac's address;
  - 7 `https://` sites → `http://`.
- **The rest**: removal of `armeabi-v7a`, `zipalign`, then signing with a dev key created in `data/keys/` (outside git).

The ~40 comfort patches of the joppe2001 project are **not** applied, so that the client stays as close as possible to the original and the corpus is representative.

## Corpus format (`data/corpus/session-*.jsonl`)
One JSON line per exchange, with a `kind` field:
- `dls`: request parameters and decrypted SREE response;
- `game`: `req_id`, `req_class`, `request` and `response`, whose bodies (`a3vSYuq2`) are decrypted;
- `asset`: path, status and size only;
- `other`: the rest (web pages, `accounts/…`).

Player account passwords (docs/accounts.md) are not written in plain text: `4WSu1irc` in game bodies, and the `password`, `old_password` and `confirm` fields of the Account page, become `<masqué>` (an empty value stays empty). To mask a corpus written before this masking, first stop the capture, which writes to the file, then:

```bash
docker run --rm -i --entrypoint python3 -v "$PWD/data/corpus-go:/corpus" mitmproxy/mitmproxy:12.3.1 - --redact /corpus/session-….jsonl < scripts/capture_addon.py
```

The raw flows (`flows.mitm`, phase 0) are not masked: they keep the encrypted bodies, which the keys in `analysis/global_requests.tsv` decrypt.

## Stopping and cleaning up
- `docker compose -f docker/phase0/compose.yaml stop`: stops everything and keeps the containers and the network. The data and the corpus stay in `data/`.
- `docker compose -f docker/phase0/compose.yaml down` additionally removes the containers and the `bf-phase0_default` network: bfdiff no longer finds the oracle (next section).
- The oracle server's save is in `upstream/bf-private-server/server/deploy/gme.sqlite`.

## The bfdiff oracle
The bfdiff regressions (`data/diff/*/regression.sh`, their `prepare-*.sh`, `scripts/web-e2e-all.sh`) find the oracle by its name:
- the `bf-phase0-oracle-1` container, where `docker exec … python3` copies its database;
- the `bf-phase0_default` network, where it answers on `http://oracle:9960`.

Only the `oracle` service is used there. `capture` and `apk` stay stopped, because the bf-dev capture already occupies port 9960.

The container keeps nothing unique: the binary (`out/`), the database and the data are on the host, and the `bf-server-build` image in Docker. If it has disappeared, recreate it, without recompiling anything:

```bash
docker compose -f docker/phase0/compose.yaml up -d oracle
```

Step 3 (`docker/build.sh`) only needs to be redone if the image is missing too (`docker image inspect bf-server-build`).

Do not delete the oracle or the `bf-phase0` stack from the Docker Desktop interface. That is what happened on 2026-11-14 around 23:49, according to Docker Desktop's `com.docker.backend.log` log: the delete button removed the oracle, then the rest of the stack and its network. The image and the database remained.

The bfdiff runs take turns holding the lock `data/diff/.verrou-oracle`, a directory. A run interrupted abruptly (`kill -9`, machine shut down) leaves it in place, and the following ones wait for it forever. In that case, check that no run is in progress, then `rmdir data/diff/.verrou-oracle`.
