package gme

import "sync/atomic"

// Intended deviation E54 (docs/intended-deviations.md): below the root of the Vortex the
// client lists the areas of a category in the order of the area table that UserInfo sends,
// which is by id; the server puts them in display order first (internal/gme/mission,
// vortex_order.go), so that the order set in the admin counts inside a category too.
//
// BF_VORTEX_ORDER (cmd/bfserver/settings.go) disables it: the area table is again the C++
// one, row for row, which a bfdiff comparison against the oracle requires.

// vortexOrderOff keeps the sort on by default (BF_VORTEX_ORDER unset).
var vortexOrderOff atomic.Bool

// SetVortexOrder sets BF_VORTEX_ORDER.
func SetVortexOrder(on bool) { vortexOrderOff.Store(!on) }

// VortexOrder reports whether deviation E54 is on.
func VortexOrder() bool { return !vortexOrderOff.Load() }
