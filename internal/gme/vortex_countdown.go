package gme

import "sync/atomic"

// Intended deviation E52 (docs/intended-deviations.md): a Vortex dungeon that will close
// carries its time left (qY49LBjw) in PermitPlace, so that its banner shows "Remaining:"
// as in the original game (internal/gme/mission, permit_countdown.go).
//
// BF_VORTEX_COUNTDOWN (cmd/bfserver/settings.go) disables it: PermitPlace is again the C++
// response, byte for byte, which a bfdiff comparison against the oracle requires.

// vortexCountdownOff keeps the countdown on by default (BF_VORTEX_COUNTDOWN unset).
var vortexCountdownOff atomic.Bool

// SetVortexCountdown sets BF_VORTEX_COUNTDOWN.
func SetVortexCountdown(on bool) { vortexCountdownOff.Store(!on) }

// VortexCountdown reports whether deviation E52 is on.
func VortexCountdown() bool { return !vortexCountdownOff.Load() }
