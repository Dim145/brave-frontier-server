// Package util ports gimuserver/utils (C++) and what the reference server borrows from the GCC 14
// standard library (libstdc++) when the result is visible on the wire:
//
//   - Random.hpp: RandomEngine, RandomMutex, RandomUInt, RandomId (random.go);
//   - <random> engines and distributions identical to libstdc++
//     (stdcxx_random.go): mt19937, mt19937_64, seed_seq,
//     uniform_int_distribution, shuffle, generate_canonical, bernoulli,
//     uniform_real and discrete_distribution;
//   - std::hash<std::string> = _Hash_bytes, seed 0xc70f6907 (stdcxx_hash.go);
//   - std::sort (introsort, not stable) and std::stable_sort (stdcxx_sort.go);
//   - std::stoi, std::stod, std::from_chars… (stdcxx_conv.go);
//   - std::map and std::set: iteration in key order (containers.go);
//   - JsonFile.hpp: LoadJson and the reads of arrays and auto_cache
//     wrappers, through the glaze decoders of internal/packets (json_file.go);
//   - DumpLog.hpp and LogRedaction.hpp (dump_log.go, log_redaction.go).
//
// C++ exceptions become *Exception panics (exception.go), which the framework (batch F) recovers
// as the C++ server catches std::exception.
package util
