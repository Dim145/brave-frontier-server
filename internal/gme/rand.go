package gme

// Random draws of the core, centralised here (porting convention):
//
//   - the process engine (utils/Random.hpp: RandomEngine() under RandomMutex(),
//     RandomUInt): unit type (addUserUnit), Elgif skill, town loot. Not
//     reproducible in C++ (random_device): bfdiff normalises these fields;
//     util.SeedRandomEngine fixes it in tests;
//   - std::random_device: the public friend id (ensurePublicFriendId);
//   - the std::mt19937 engines seeded by std::seed_seq from std::hash<std::string>:
//     friends, spheres, encounters, daily gift. Those are reproducible and must
//     give the exact numbers of libstdc++ (internal/util).

import (
	"crypto/rand"
	"encoding/binary"

	"bfserver/internal/util"
)

// RandomDevice is std::random_device{}(), an unsigned int drawn from the system
// generator. Replaceable by tests.
var RandomDevice = func() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand cannot fail
	return binary.LittleEndian.Uint32(b[:])
}

// randomUInt is RandomUInt(min, max) (utils/Random.hpp).
func randomUInt(min, max uint32) uint32 { return util.RandomUInt(min, max) }

// randomEngineInt32 is std::uniform_int_distribution<int32_t>(a, b)(RandomEngine())
// under std::lock_guard lock(RandomMutex()).
func randomEngineInt32(a, b int32) int32 {
	return util.WithRandomEngine(func(g *util.MT19937) int32 { return util.UniformInt(g, a, b) })
}

// randomEngineSize is std::uniform_int_distribution<size_t>(a, b)(RandomEngine())
// under RandomMutex().
func randomEngineSize(a, b uint64) uint64 {
	return util.WithRandomEngine(func(g *util.MT19937) uint64 { return util.UniformInt(g, a, b) })
}

// hash32 is static_cast<uint32_t>(std::hash<std::string>{}(s)), the seed the C++ puts
// in its std::seed_seq.
func hash32(s string) uint32 { return uint32(util.HashString(s)) }

// seededEngine is std::seed_seq seed{values…}; std::mt19937 rng(seed);
func seededEngine(values ...uint32) *util.MT19937 {
	return util.NewMT19937SeedSeq(util.NewSeedSeq(values...))
}

// pickIndex is std::uniform_int_distribution<size_t>(0, n - 1)(rng). The libstdc++
// distribution keeps no state between two draws: recreating it on each call changes
// nothing.
func pickIndex(rng *util.MT19937, n int) int {
	return int(util.UniformInt(rng, uint64(0), uint64(n)-1))
}
