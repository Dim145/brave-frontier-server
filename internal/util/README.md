# internal/util

Port of `gimuserver/utils` and of the pieces of libstdc++ (GCC 14, the oracle's) whose result shows on the wire. A package with no dependency on the rest of the server, apart from `internal/packets` and `internal/storage` (the files of `LoadJSON*` and of `DumpLog` are read and written on disk or in an S3 bucket, depending on `BF_STORAGE`).

| Go file | Origin |
|---|---|
| `random.go` | `utils/Random.hpp`: `RandomEngine`, `RandomMutex`, `RandomUInt`, `RandomID`, plus `SeedRandomEngine` (tests) and `WithRandomEngine` |
| `stdcxx_random.go` | `<random>`: `MT19937`, `MT19937_64`, `SeedSeq`, `UniformInt`, `Shuffle`, `GenerateCanonical`, `Bernoulli`, `UniformReal`, `DiscreteDistribution` |
| `stdcxx_hash.go` | `std::hash<std::string>` = `_Hash_bytes` (64-bit MurmurHash2, seed `0xc70f6907`): `HashString`, `HashBytes` |
| `stdcxx_sort.go` | `std::sort` (introsort, **not stable**): `Sort`; `std::stable_sort`: `StableSort` |
| `stdcxx_conv.go` | `std::stoi/stol/stoul/stod`, `std::from_chars`, `isspace`/`tolower` of the "C" locale |
| `containers.go` | `std::set` / `std::map`: `SortedSet`, `SortedMap` (iteration in key order) |
| `json_file.go` | `utils/JsonFile.hpp`: `LoadJSON`, `LoadJSONSlice` (`std::vector<T>`), `LoadJSONWrapped` (`auto_cache` wrapper), `JSONReader` for the hand-written `glz::meta` |
| `dump_log.go`, `log_redaction.go` | `utils/DumpLog.hpp`, `utils/LogRedaction.hpp` |
| `deepcopy.go`, `exception.go` | deep copy (copy of a C++ value); `Exception` and `Throw` (C++ exceptions as panics) |

## Seeded draws

The C++ server seeds `std::mt19937` instances with `std::seed_seq{(uint32_t)std::hash<std::string>{}(userId), …}` (Friends, Gifts) or with a fixed seed (`SelectorRotation`, then `std::shuffle`). The Go code gives the same numbers:

```go
seq := util.NewSeedSeq(uint32(util.HashString(userID)), uint32(util.HashString(day)))
rng := util.NewMT19937SeedSeq(seq)
i := util.UniformInt(rng, uint64(0), uint64(len(pool)-1)) // uniform_int_distribution<size_t>
util.Shuffle(order, util.NewMT19937(0x6BF5EC7))
```

- `UniformInt[T]` computes like libstdc++ in unsigned 64 bits (`__uctype`): Lemire's reduction for a 32- or 64-bit engine, upscaling beyond. The type `T` must be the C++ one (`size_t` → `uint64`, `int32_t` → `int32`…).
- `Shuffle` takes over libstdc++'s optimisation that draws two positions at once.
- Floats avoid Go's FMA fusion on arm64 (explicit conversions), like the oracle's Debug build.
- Unseeded draws (`random_device`) are not reproducible in C++ either: `bfdiff` normalises them.

## Tests

`scripts/go.sh test ./internal/util/...`

- `TestStdcxxVectors` replays `testdata/stdcxx_vectors.golden`: 169 cases written by libstdc++ (engines, `seed_seq`, hashing, distributions, `shuffle`, `std::sort` and its heap fallback, Friends-style draws).
- Regenerate: `internal/util/testdata/regen_vectors.sh` (image `bf-server-build`, g++ 14, `-std=gnu++23 -g`, aarch64, like the oracle).
- The rest: conversions, containers, deep copy, JSON reading, secret masking, `DumpLog`.

## Known deviations

- `std::unordered_map`: its iteration order is not reproduced (the C++ callers sort before using it).
- `JSONReader` delimits values with a simple scan; on invalid JSON, the error may differ from glaze. The content of the elements is read by `internal/packets`, identical to glaze.
