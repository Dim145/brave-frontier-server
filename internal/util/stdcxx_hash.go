package util

import "encoding/binary"

// HashSeed is the seed of std::hash<std::string> (std::_Hash_impl,
// static_cast<size_t>(0xc70f6907UL)).
const HashSeed = 0xc70f6907

// HashBytes is libstdc++'s std::_Hash_bytes for a 64-bit size_t (libsupc++/hash_bytes.cc): a
// 64-bit MurmurHash2, words read little-endian (x86-64 and aarch64).
func HashBytes(b []byte, seed uint64) uint64 {
	const mul = uint64(0xc6a4a793)<<32 + 0x5bd1e995
	lenAligned := len(b) &^ 7
	hash := seed ^ (uint64(len(b)) * mul)
	for i := 0; i < lenAligned; i += 8 {
		data := shiftMix(binary.LittleEndian.Uint64(b[i:])*mul) * mul
		hash ^= data
		hash *= mul
	}
	if r := len(b) & 7; r != 0 {
		hash ^= loadBytes(b[lenAligned:], r)
		hash *= mul
	}
	hash = shiftMix(hash) * mul
	hash = shiftMix(hash)
	return hash
}

// loadBytes reads n bytes (1 <= n < 8) from last to first: load_bytes.
func loadBytes(p []byte, n int) uint64 {
	var r uint64
	for i := n - 1; i >= 0; i-- {
		r = r<<8 + uint64(p[i])
	}
	return r
}

func shiftMix(v uint64) uint64 { return v ^ (v >> 47) }

// HashString returns std::hash<std::string>{}(s). The C++ code often keeps its low 32 bits
// (static_cast<uint32_t>) to seed a seed_seq.
func HashString(s string) uint64 {
	return HashBytes([]byte(s), HashSeed)
}
