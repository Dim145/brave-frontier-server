# internal/gme/handlers

Port of `gme/handlers` from the C++ server: the table of game requests (`GmeControllerHandlers.cpp`), the result of a handler (`Handlers.hpp`), the dispatch of a request (`GmeController::Handle`) and the shared helpers. The handlers themselves live in one sub-package per domain.

## Porting a handler

One Go file per C++ file, in the domain's sub-package (listed in its `doc.go` and in `stubs.go`). Example:

```go
package social // internal/gme/handlers/social, file present.go (Present.cpp)

func init() { handlers.Register("PresentList", PresentList) }

// PresentList: HANDLEF(PresentList).
func PresentList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.PresentListReq
	_ = handlers.ReadRequest("PresentList", json, &req) // glz::read<{.error_on_unknown_keys = false}>
	…
	return handlers.SuccessPacket(&resp), nil
}
```

- `Register(nom, f)` replaces the stub of every request with that name (`GuildUnimplemented` serves 37); `Register(id, f)` a single request. Unknown name, double registration or name/id conflict: panic at startup.
- A new sub-package is added in `all/all.go` (one import line); `cmd/bfserver` imports `all`.
- Nothing to remove elsewhere: an unregistered name goes through the stub.

## Result and exceptions

| C++ | Go | Response to the client |
|---|---|---|
| `HandleResult::success(json)` | `Success(json)`, `SuccessPacket(&resp)` | body encrypted with the request's key |
| `HandleResult::error(msg, ex)` | `Error(msg, ex)` | Close, "Unable to handle request: "<id>", Error: "<msg>"" |
| `HandleResult::refuseToHome(msg, ex)` | `RefuseToHome(msg, ex)` | ReturnToGame, message as is |
| `HandleResult::refuseToRetry(msg, ex)` | `RefuseToRetry(msg, ex)` | Retry, message as is |
| `throw gme::SessionError` | `SessionFailure` error, or panic `util.Throw(handlers.SessionErrorType, what)` | Close, "Your session has expired…" |
| `DrogonDbException` | `*db.Error` returned or in a panic | ReturnToGame, "Something went wrong…" |
| `std::exception` | any other returned error, `*util.Exception` panic, panic from an `internal/db` getter, Go panic | same |

- The returned error (`return …, err`) stands in for the exception: errors from `internal/db` can be propagated as they are. `Catch(func() error)` does a local `try { … } catch (std::exception&)`.
- Identical to the C++: `Error("")` is not an error (`isError()` looks at the message); the success JSON is cut at the first null byte.

## Helpers

- `TheDb()`: `theDb()`. `Logger()`: the log. `RequestTag(ctx)`: `requestTag(session)`, the request's `client_id` (`aV6cLn3v`). Intended deviation (review 127, 3-9): it goes through the request context (`WithRequestTag`, set by `Handle`), not through the session that simultaneous requests with the same cookie share.
- `Redacted(json)`: the body logged by a handler, secrets masked; below the debug level, without `KeC10fuL` and cut at 1 KiB (review 127, 1-08 and 4-08).
- `theServer()->cache()`: `cache.Instance()` (batch C). The identity (`gme::getUserIdentity`, `UserIdentity`, `SessionError`) is in `internal/gme` (batch G0): twenty modules of `gme/common` take a `UserIdentity`.
- This package does not import `internal/gme`: `internal/gme` can therefore import it (`TheDb`) without a cycle.

## Dispatch (`Handle`)

- By hash of the id (`h*131 + c`, like the C++ `switch`): `"\u0000nJ3A7qFp"` serves `BadgeInfo`, as on the oracle.
- Request missing from the table, or handler still a stub: ReturnToGame, "This feature isn't available on this server yet. Returning to Home.". Undecryptable body (Base64 read like drogon, PKCS#7 like Crypto++): Close, "Unable to decode request: <id>".
- HTTP dumps (`extra_log`) and `timing:` log like the C++. A request missing from the table is `inconnu` in the metrics, and its id is bounded in the log (review 127, 1-05).
- Intended deviation (review 127, 1-02): a decrypted request with more than 16,384 objects (`{` outside strings) gets "Unable to decode request: <id>" without being decoded (`withinObjectLimit`). The real client sends fewer than 200; `[{},{},…]` made the decoder allocate hundreds of MB for 1 MiB received.
- **Extension requests** (`extensions.go`, Go extension): requests that the C++ does not register, served by an extension (today X15: `BundlePurchase`, `BundleCategoryRefresh`, registered by `internal/gme/handlers/shop` with `BF_SHOP`, served only when a native offer is on sale). They stay outside the C++ table; `getHandler` only sees them when registered by `RegisterExtension`, when their condition says so (reread on every request), and at the exact id. Otherwise: the path of a missing request, byte for byte (`TestExtensions`, `TestCadreBundlePurchase`).

## Key table

221 `REGISTER` (188 handlers): all the id/key pairs are those of `internal/protocol` (`analysis/global_requests.tsv`), including the two 7-character ids (`dsRW32K`, `fd54Sey`). 51 ids of the TSV are not registered in C++ (purchases, Vortex Arena, mini-games…): "feature unavailable" response. `TestRegistryMatchesCpp`, `TestHandlerInfosMatchCpp` and `TestRegistryKeysMatchProtocol` check it.

## Domains

The sub-package that registers each handler (`Domain` in `stubs.go`, checked by `TestHandlerDomainsMatchRegister`). The port is complete: 188 handlers registered, no stub (`handlers/all`, `TestNoStubs`).

| Sub-package | Handlers | C++ files |
|---|---|---|
| `boot` | 24 | Initialize, UserInfo, GetPlayerInfo, HomeInfo, UpdateInfoLight, Tutorial, BadgeInfo, Notice, Transfer, UserEnteredFeature, UserGemShardInfo, AreaInfo, Scenario |
| `mission` | 18 | Mission, MissionBreak, DungeonEventUpdate, DungeonKey, FrontierGateInfo, FrontierGateStart, FrontierGateRun |
| `campaign` | 11 | Campaign* (8 files) |
| `unit` | 17 | DeckEdit, UnitFavorite, UnitEvo, FeSkillGet, UnitOmniEvo, UnitMix, UnitSell, DbbBond, UnitBondBoost, SummonerAvatar, TrialDeck, SummonerJournal |
| `inventory` | 8 | Item*, ShopUse, TownUpdate, TownFacilityUpdate |
| `summon` | 7 | Gacha, UnitSelectorGachaTicket, RewardsMenu |
| `events` | 13 | EventTokenInfo, Exchange, Achievement*, DailyTask*, ControlCenterEnter, VideoAdSlotsClaimBonus |
| `challenge` | 20 | ChallengeArenaResetInfo, ChallengeBase, ChallengeRanking, ChallengeRankReward, ChallengeUserInfo, Arena, Colosseum |
| `social` | 29 | Friend*, FixGiftInfo, GetGiftInfo, Present, Guild, GuildSocialHandlers |
| `raid` | 41 | Raid* (6 files + RaidHandlerSupport.hpp) |

The handler sub-packages do not import one another, with one exception: `gme::dungeonKeyState`, defined in `DungeonKey.cpp`, lives in `mission` and is called by `boot` (UserInfo, BadgeInfo) and `social` (PresentReceipt). `mission` therefore imports no other handler package.

Go extension in `boot` (player accounts, [docs/accounts.md](../../../docs/accounts.md)): `TransferCodeIssue` with an empty password opens the Account page, `TransferCodeCheck` and `Transfer` accept a username (`internal/playeraccount`). The host of the HTTP request arrives through the context (`RequestHost`). Step 3: `Initialize` and `UserInfo` put "1" in `iyJH5k6p` for a player without a username, the signal for the "Secure your account?" window of the patched client (`account_reminder.go`, `BF_ACCOUNT_REMINDER`).

## Tests

`scripts/go.sh test ./internal/gme/...`: table against the C++ and `internal/protocol`, registration, all the branches of `Handle`, drogon's Base64, dumps.
