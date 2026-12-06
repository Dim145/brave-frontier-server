# internal/packets

Game packets (requests, responses, MST tables, archives) generated from joppe2001's KDL schemas, with JSON **identical to the C++ server's**: glaze 6.5.1, the `pkg::glaze` helpers and the `glz::meta` tables that the Rust packet-generator writes into `packets/all.hpp` and `archive/archive.hpp`.

- `*_gen.go`: one file per KDL file (`net/user.kdl` → `net_user_gen.go`), plus `registry_gen.go`.
- `runtime.go`: scalar types and JSON reading/writing, written by hand.
- `net_transfer_account.go`: written by hand, outside the schemas (Go extension, [docs/accounts.md](../../docs/accounts.md)). It is the `TransferCodeIssue` response that opens the Account page: the keys of `TransferCodeIssuedInfo`, but `iyJH5k6p` as a string (the page's address). `cmd/genpackets` only compares the `*_gen.go` files.
- Source: `upstream/bf-private-server/server/packet-generator/assets` (MPL-2.0), at commit `JOPPE_SERVER_COMMIT` of `scripts/sources.env`.
  - Entry points as in the server's CMake: `all.kdl` (642 structures) and `archive.kdl` (26).

## Regenerating

```sh
scripts/go.sh run ./cmd/genpackets          # rewrites internal/packets/*_gen.go
scripts/go.sh test ./cmd/genpackets         # is the committed code up to date? does it match the C++ headers?
scripts/go.sh run ./cmd/genpackets -inventory   # type shapes in use
```

`cmd/genpackets` contains its own KDL parser (a subset of KDL v2) and reproduces the Rust type parser. A type shape that the schemas do not use yet is rejected with a message; it must then be added in `runtime.go` and `gen.go`.

## Usage

```go
var req packets.HomeInfoReq
if err := packets.Unmarshal(body, &req); err != nil { // glz::read<{.error_on_unknown_keys = false}>
    log.Printf("HomeInfo : %v", err)                  // the C++ server logs and continues
}
resp := packets.HomeInfoResp{TeamInfo: team}
out := packets.Marshal(&resp)                         // glz::write_json
```

- `Unmarshal`:
  - unknown keys ignored, missing keys left as they are;
  - text after the value ignored;
  - on error, the fields already read stay filled, as in C++.
- `UnmarshalStrict` reproduces `glz::read_json`: an unknown key is an error (`GmeAction` envelope, a few reads).
- `UnmarshalWith(data, p, packets.Options{...})` covers the server's other option sets:
  - `ErrorOnMissingKeys`: every non-optional member must be present, optional `[T]::size(1)` included;
  - `ValidateTrailingWhitespace`: only whitespace after the value;
  - all three options true: `kStrictOpts` (`forge/ArchiveOverlay.hpp`) and `kOverlayOpts` (`archive/MissionOverlay.cpp`);
  - only the last one true: `kCaptureOpts`.
- Types are passed by pointer (`*T` implements `Packet`).
- `packets.New("HomeInfoResp")` and `packets.TypeNames()` give access to the types by their KDL name.
- `MarshalJSON`/`UnmarshalJSON` also exist, but `encoding/json` recompacts the output and escapes `<`, `>`, `&`. For a faithful port, use `Marshal`.

## Names

- **Type**: KDL name as is (`UserTeamInfo`).
  - Four C++ names differ (to_pascal_case): `AIMst` → `AiMst`, `PermitPlaceSP` → `PermitPlaceSp`, `PermitPlaceML` → `PermitPlaceMl`, `UserAchievementSPSubjectInfo` → `UserAchievementSpSubjectInfo`.
  - The type's comment states them.
- **Field**: KDL name split on `_`, each piece with an initial capital; `id`, `url` and `ip` become upper case.
  - Examples: `present_id` → `PresentID`, `mst_url` → `MstURL`, `loginInfo` → `LoginInfo`, `missionId` → `MissionId`.
- **Tags**: `json:"<key on the wire>" kdl:"<KDL name>"`.
  - The C++ member (to_snake_case of the KDL name) is noted in a comment when it differs (`loginInfo` → `login_info`).
- **Enumerations**:
  - int-enum: `int32` type and `<Enum><Variant>` constants (`GmeErrorCommandClose`);
  - str-enum: alias of `string`, like `Foo::Type` in C++; untyped constants.

## Encodings (checked against glaze)

| KDL | Go | Written | Read |
|---|---|---|---|
| `str` | `string` | `"..."` | JSON string |
| `i32::str`, `u32::str`, `i64::str` | `I32Str`, `U32Str`, `I64Str` | `"12"` | number in quotes |
| `f32::str` | `F32Str` | `"1.5"` | same |
| `u64::str` | `U64Str` | **`12`, without quotes** | bare number |
| `i32::int`, `u32::int`, `i64::int`, `u64::int` | `I32Int`… | `12` | bare number |
| `f32::int` | `F32Int` | `1.5` | bare number |
| `bool` (and `bool::bool`) | `bool` | `true` / `false` | `true` / `false` |
| `bool::int` | `BoolInt` | `1` / `0` | the character `1` or `0` only |
| `bool::str` | `BoolStr` | `"1"` / `"0"` | the strings `"1"` and `"0"` only |
| `datetime` | `Datetime` (Unix ms) | `"2024-02-29 12:34:56"` | `std::chrono::parse("%F %T")` |
| `datetime-unix`, `datetime-unix::str` | `DatetimeUnix` (Unix ms) | seconds, bare unsigned number | bare `uint64` |
| int-enum | the enumeration's type | bare integer | integer |
| str-enum | `string` | string | string |
| `T` (json) | `T` | object | object |
| `[T]` | `[]T` | `[...]` | array |
| `[T]::size(1)` | `T` | `[{...}]` | one-element array |
| `[i32::…]::sep(comma/colon/at)` | `I32CommaList`, `I32ColonList`, `I32AtList` | `"1,2,3"` | see below |
| `[u32::…]::sep(colon)` | `U32ColonList` | `"1:2"` | same |
| `[str]::sep(…)`, `[StrEnum]::sep(comma)` | `StrCommaList`, `StrColonList`, `StrAtList` | `"a,b"` | same |

`optional #true` fields: pointer (`*T`, `*[]T`, `*string`…), `nil` = empty `std::optional`.
- On write, a nil pointer is omitted (`skip_null_members` is true by default in glaze).
- Exception: an optional `[T]::size(1)` is written `[null]`, because the `single_array` helper is not "nullable".
- `packets.Ptr(v)` creates the pointer.

Writing:
- members in KDL order, compact JSON;
- only `"`, `\` and `\b \f \n \r \t` are escaped; non-ASCII passes through as is, without UTF-8 validation;
- floats (`float`) in glaze's dragonbox format: minimal digits, fixed notation if -6 < decimal point position <= 9, otherwise `1.0E10`; `NaN` and infinities give `null`, -0 gives `-0`.

## Reproduced quirks (faithful to the C++)

- `u64::str` and `datetime-unix::str` are written without quotes: the Rust generator does not attach `glz::quoted_num` to them.
- Control character other than `\b \f \n \r \t` in a written string:
  - glaze writes two null bytes as long as more than 7 bytes remain to process;
  - the raw character in the tail of the string.
- Integers read by `glz::atoi`:
  - accepted: exponent (`1e3`);
  - rejected: leading zero (`01`), decimal part, `+`;
  - overflows follow glaze's heuristic (`5000000000` read into a `uint32` gives `705032704`);
  - the partial value stays written on error.
- In an optional field, `" 12"` is accepted for `i32::str` (spaces skipped after the quote); elsewhere, it is rejected.
- Invalid string (escape, control character): the `std::string` keeps n+8 partially copied bytes, like glaze.
- `datetime` (libstdc++ 14):
  - `"0000-00-00 00:00:00"` gives the epoch;
  - a single digit is accepted except for the seconds at the end of the string;
  - minute 60 accepted; the year's sign is ignored;
  - milliseconds optional; trailing text ignored.
- `datetime-unix`: the partial value (often 0) is assigned even if the number is invalid.
- `sep` lists:
  - the string is taken raw, without processing escapes;
  - `""` leaves the list untouched;
  - the empty final segment is ignored;
  - an invalid integer is an error (the list keeps the elements already read).
- Unknown key skipped without validation (`skip_value`): `"x":,` or `"x":abc` pass.
- Keys compared byte by byte, without unescaping.

**Intended deviation.** For `[T]::size(1)`, glaze reads into an uninitialized `std::array<T, 1>`. In C++, an integer missing from the JSON has an indeterminate value there; in Go it is zero. The client thus omits several fields of `LoginInfoReq` (`IKqx1Cn9`), including `tutorial_status` and `tutorial_end_flag`.

## Tests

`scripts/go.sh test ./internal/packets/... ./cmd/genpackets/...`

| Test | What it checks |
|---|---|
| `TestGlazeVectors` | 1,054 cases read and written by glaze 6.5.1 itself (`testdata/glaze_vectors.golden`): same success or failure, same error code, same rewritten JSON to the byte. |
| `TestFlowsByteExact` | Raw responses from the oracle (`data/corpus/flows.mitm`), decrypted and read back into the handler's type, then rewritten. Byte-for-byte comparison, `GmeAction` envelope included. |
| `TestCorpusRoundTrip` | Same round trip on `data/corpus/session-*.jsonl`, compared by structure: key order, values. |
| `TestCorpusRequests` | Client requests read into the handler's type; the values read back are those sent. |
| `TestCppHeaders` (`cmd/genpackets`) | The 668 structures have the same members, C++ types and `glz::meta` entries as the generated headers. |
| `TestGeneratedUpToDate` (`cmd/genpackets`) | The committed code matches the generator and the schemas. |

- The corpus, flow and header tests are skipped if `data/` or `upstream/` are missing: these directories are ignored by git.
- A few handlers touch up the JSON after `glz::write_json`; the tests replay these touch-ups:
  - `gme::injectPermitPlace` for `UserInfo` and `MissionEnd`;
  - adding the `ColosseumHubResp` body for `ChallengeArenaResetInfo`.

Regenerating the glaze vectors:
- command: `internal/packets/testdata/regen_vectors.sh`;
- prerequisites: the `bf-server-build` image and the vcpkg headers of `upstream/.../server/out`;
- the script compiles `glaze_vectors.cpp` with g++ 14 in `-std=gnu++23`, like the oracle.
