# internal/config

What configures the server apart from the environment variables themselves, which `cmd/bfserver/settings.go` reads (full list: at the top of that file and in [docs/s3.md](../../docs/s3.md#environment-variables)). No file configures the server.

| File | Content |
|---|---|
| `json_value.go` | `Json::Value` (jsoncpp): `Index`, `Get`, `IsMember`, `AsString`, `AsUInt`, `AsBool`, `Elems`… and `Parse` |
| `server_config.go` | `drogon/ServerConfig.hpp`: `ServerConfig`, `NewServerConfig` |
| `system.go` | the defaults of the C++ server's `features.json` and `notice_info.json` (`Features`, `DefaultNoticeInfo`), which `BF_FEATURES`, `BF_NOTICE_ID` and `BF_NOTICE_URL` replace |
| `drogon_config.go` | drogon's config.json (`File`, `LoadFile`): the server no longer uses it, the tests read the oracle's one through it (`internal/cache/cachetest`) |

## Usage

```go
data, _ := json.Marshal(section)            // cmd/bfserver: the "server" section, from the environment
server, _ := config.Parse(data)             // Value, like jsoncpp
cfg, err := config.NewServerConfig(server)  // fps_cap, require_session_token, balance_root…
features, err := config.Features(`{"guild":0}`) // featureCheck.php: C++ defaults + override
```

- `NewServerConfig` reads the same keys, with the same defaults and in the same order as `ServerCache::Setup`: `fps_cap` (60), `vortex_weekend_opens_all` (false), `vortex_always_open_dungeons` (100000, 100050, 100100, 100300), `require_session_token` (true), `transfer_code_ttl_days` (30), `transfer_pbkdf2_iterations` (600000, at least 100000), `transfer_claim_ttl_seconds` (86400), `balance_root` (""). Each has its variable (`BF_FPS_CAP`, `BF_VORTEX_*`, `BF_REQUIRE_SESSION_TOKEN`, `BF_TRANSFER_*`, `BF_BALANCE_ROOT`); when it is absent, the key is absent too and the C++ default applies.
- A conversion that jsoncpp rejects returns the error the C++ server would raise, and startup stops.
- `initial_level`, `initial_zel`, `initial_karma`, `initial_bcoins`: declared in `ServerConfig` but never read by the C++ server (faithful port: ignored).
- `Features` reads `DefaultFeaturesJSON` as the C++ server reads `features.json` (an unknown key is an error), then the override on top (only its keys change; extra text rejected).
- The config.json reader follows jsoncpp: `//` and `/* */` comments, trailing commas, repeated key (the last one wins), objects walked in key order; `File.Dir` and `File.Resolve` play the role of the C++ server's `chdir`.

`config.Load` (variables of the old phase 1) and `BF_CONFIG` were removed on 2026-11-08: no binary read them any more.

## Tests

`scripts/go.sh test ./internal/config/...`: jsoncpp-style reading, conversions and errors, defaults, the oracle's config (`data/oracle/config.phase0.json`, skipped if absent), `system/` defaults byte-identical to the C++ server's files (`upstream/`, skipped if missing), `BF_FEATURES` overrides.
