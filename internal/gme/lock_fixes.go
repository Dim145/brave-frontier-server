package gme

import "sync/atomic"

// Intended deviations E27 and E28 (docs/intended-deviations.md): two locks the player sees, fixed.
//   - E27: a gate of gate_mst that has a required mission (need_mission_id; Ishgria, 1577)
//     is permitted only once that mission is cleared (internal/gme/mission, PermitPlace).
//   - E28: the Colosseum (feature 16) has its row in the padlocks (2375D38i), with the text
//     of its locked window (internal/gme/boot, FeatureGates).
//
// BF_LOCK_FIXES (cmd/bfserver/settings.go) disables them: the responses are again those of
// the C++, byte for byte, which a bfdiff comparison against the oracle requires.

// lockFixesOff keeps the fixes active by default (BF_LOCK_FIXES unset).
var lockFixesOff atomic.Bool

// SetLockFixes sets BF_LOCK_FIXES.
func SetLockFixes(on bool) { lockFixesOff.Store(!on) }

// LockFixes reports whether the E27 and E28 fixes are active.
func LockFixes() bool { return !lockFixesOff.Load() }
