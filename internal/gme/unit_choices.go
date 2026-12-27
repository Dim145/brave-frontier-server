package gme

import "sync/atomic"

// Intended deviation E62 (docs/intended-deviations.md): HomeInfo leaves the list of units out
// when the phone already holds it, so that a favorite or an alternate artwork chosen from the
// home screen, which the client has not sent yet, is not overwritten
// (internal/gme/handlers/boot, sent_units.go).
//
// BF_KEEP_UNIT_CHOICES (cmd/bfserver/settings.go) disables it: every HomeInfo carries the
// whole list again, as in the C++, which a bfdiff comparison against the oracle requires.

// keepUnitChoicesOff keeps the deviation on by default (BF_KEEP_UNIT_CHOICES unset).
var keepUnitChoicesOff atomic.Bool

// SetKeepUnitChoices sets BF_KEEP_UNIT_CHOICES.
func SetKeepUnitChoices(on bool) { keepUnitChoicesOff.Store(!on) }

// KeepUnitChoices reports whether deviation E62 is on.
func KeepUnitChoices() bool { return !keepUnitChoicesOff.Load() }
