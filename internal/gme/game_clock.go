package gme

// Port of gme/common/GameClock.hpp: the clock of the energy timer, which the debug
// console can freeze.

import "sync/atomic"

// GameClock is the GameClock class (static methods).
var GameClock gameClock

type gameClock struct{}

var gameClockFrozenAt atomic.Int64

// NowSeconds is GameClock::nowSeconds(), the Unix seconds of the system clock, or
// the value frozen by Freeze.
//
// ISO C++: static_cast<uint64_t>(system_clock::to_time_t(now)); an instant before
// 1970 becomes a very large number, as here.
func (gameClock) NowSeconds() uint64 {
	if frozen := gameClockFrozenAt.Load(); frozen > 0 {
		return uint64(frozen)
	}
	return uint64(systemSeconds())
}

// Freeze is GameClock::freeze(unixSeconds): freezes the clock; 0 or less releases it.
func (gameClock) Freeze(unixSeconds int64) {
	if unixSeconds > 0 {
		gameClockFrozenAt.Store(unixSeconds)
	} else {
		gameClockFrozenAt.Store(0)
	}
}

// FrozenValue is GameClock::frozenValue().
func (gameClock) FrozenValue() int64 { return gameClockFrozenAt.Load() }
