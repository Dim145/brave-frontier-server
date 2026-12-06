package admincore

import (
	"testing"
	"time"

	"bfserver/internal/gme"
)

// useCppZone sets the server time zone of the tests taken from the C++, gme.CppZone
// (TZ=Etc/GMT+8): game day at 08:00 UTC, week on Monday 08:00 UTC (intended deviation E44).
func useCppZone(t *testing.T) {
	t.Helper()
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return gme.CppZone }
	t.Cleanup(func() { gme.LocalZone = prev })
}
