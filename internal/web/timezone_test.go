package web

import (
	"testing"
	"time"
	_ "time/tzdata" // Europe/Paris, whatever the machine

	"bfserver/internal/gme"
)

// useZone sets the server time zone of the tests (gme.LocalZone), restored at the end of the
// test.
func useZone(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return loc }
	t.Cleanup(func() { gme.LocalZone = prev })
}

// Page dates in the server time zone (intended deviation E44): the time and day of that zone,
// followed by its abbreviation at that instant; the datetime attribute stays in UTC and
// data-offset gives the script the lead of the zone over UTC.
func TestDateTimeServerZone(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	winter := time.Date(2026, 1, 15, 8, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 23, 30, 0, 0, time.UTC) // already the 16th in Paris
	check := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	useZone(t, paris)
	check("winter (fr)", string(DateTime("fr", winter.Unix())),
		`<time datetime="2026-01-15T08:00:00Z" data-local data-offset="3600">15/01/2026 09:00 CET</time>`)
	check("winter (en)", string(DateTime("en", winter.Unix())),
		`<time datetime="2026-01-15T08:00:00Z" data-local data-offset="3600">15 Jan 2026, 09:00 CET</time>`)
	check("summer (fr)", string(DateTime("fr", summer.Unix())),
		`<time datetime="2026-07-15T23:30:00Z" data-local data-offset="7200">16/07/2026 01:30 CEST</time>`)
	check("time.Time", string(DateTime("fr", summer)), string(DateTime("fr", summer.Unix())))
	check("summer day (fr)", DateOnly("fr", summer.Unix()), "16 juil. 2026")
	check("summer day (en)", DateOnly("en", summer.Unix()), "16 Jul 2026")
	check("ZoneText", ZoneText(winter.Unix(), "02/01 at 15:04"), "15/01 at 09:00 CET")
	check("InZone", InZone(summer.Unix()).Format("2006-01-02 15:04 MST"), "2026-07-16 01:30 CEST")

	// The C++ time zone (fixed UTC−8): abbreviation "-08".
	useZone(t, gme.CppZone)
	check("C++", string(DateTime("fr", winter.Unix())),
		`<time datetime="2026-01-15T08:00:00Z" data-local data-offset="-28800">15/01/2026 00:00 -08</time>`)

	// UTC (empty TZ): neither data-offset nor a change of date.
	useZone(t, time.UTC)
	check("UTC", string(DateTime("fr", summer.Unix())), `<time datetime="2026-07-15T23:30:00Z" data-local>15/07/2026 23:30 UTC</time>`)
	check("UTC day", DateOnly("fr", summer.Unix()), "15 juil. 2026")
}
