package util

// Port of utils/Random.hpp: the server's single engine (std::mt19937 seeded once by
// std::random_device and the clock), its mutex, RandomUInt and RandomId. These draws are not
// reproducible in C++ (random_device): bfdiff normalises the fields that depend on them.
// SeedRandomEngine sets the seed for tests.

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"
)

// KRandomAlphanum is kRandomAlphanum (without the trailing NUL of the C array).
const KRandomAlphanum = "0123456789" +
	"ABCDEFGHIJKLMNOPQRSTUVWXYZ" +
	"abcdefghijklmnopqrstuvwxyz"

var (
	randomOnce   sync.Once
	randomEngine *MT19937
	randomMutex  sync.Mutex
)

// RandomEngine returns RandomEngine(): the process's mt19937, seeded on the first call by
// seed_seq{random_device(), random_device(), now, now >> 32}. To be used only under
// RandomMutex(), as in C++.
func RandomEngine() *MT19937 {
	randomOnce.Do(func() {
		var b [8]byte
		_, _ = rand.Read(b[:])
		now := uint64(time.Now().UnixNano())
		randomEngine = NewMT19937SeedSeq(NewSeedSeq(
			binary.LittleEndian.Uint32(b[0:4]),
			binary.LittleEndian.Uint32(b[4:8]),
			uint32(now),
			uint32(now>>32),
		))
	})
	return randomEngine
}

// RandomMutex returns RandomMutex().
func RandomMutex() *sync.Mutex { return &randomMutex }

// SeedRandomEngine reseeds the process engine with seed_seq{values...} (tests, reproducible
// scenarios). Does not exist in C++.
func SeedRandomEngine(values ...uint32) {
	e := RandomEngine()
	randomMutex.Lock()
	defer randomMutex.Unlock()
	e.SeedSeq(NewSeedSeq(values...))
}

// RandomUInt returns RandomUInt(min, max): uniform_int_distribution<uint32_t> over [min, max]
// with the process engine. min > max panics as the C++ server throws
// std::invalid_argument("Invalid RandomUInt range").
func RandomUInt(min, max uint32) uint32 {
	if min > max {
		Throw(InvalidArgument, "Invalid RandomUInt range")
	}
	e := RandomEngine()
	randomMutex.Lock()
	defer randomMutex.Unlock()
	return UniformInt(e, min, max)
}

// RandomID returns RandomId(): eight characters of KRandomAlphanum.
func RandomID() string {
	var r [8]byte
	for i := range r {
		r[i] = KRandomAlphanum[RandomUInt(0, uint32(len(KRandomAlphanum)-1))]
	}
	return string(r[:])
}

// WithRandomEngine runs fn under RandomMutex() with the process engine: the C++ pattern
// `std::lock_guard lock(RandomMutex()); dist(RandomEngine())` (ExtraSkills, UnitMix…).
func WithRandomEngine[T any](fn func(g *MT19937) T) T {
	e := RandomEngine()
	randomMutex.Lock()
	defer randomMutex.Unlock()
	return fn(e)
}
