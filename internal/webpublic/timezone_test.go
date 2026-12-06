package webpublic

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

// useCppZone sets the C++ server's time zone, gme.CppZone (TZ=Etc/GMT+8): game day at 08:00
// UTC, week on Monday 08:00 UTC (intended deviation E44). Times are shown as "00:00 -08".
func useCppZone(t *testing.T) {
	t.Helper()
	useZone(t, gme.CppZone)
}

// The site's formatters in a time zone with daylight saving time: the server day and time, its
// abbreviation at that instant; the datetime attribute stays in UTC.
func TestFormatServerZone(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	useZone(t, paris)
	at := func(y int, m time.Month, d, h, mi int) int64 { return time.Date(y, m, d, h, mi, 0, 0, time.UTC).Unix() }
	winter := at(2026, 1, 15, 8, 0)
	summer := at(2026, 7, 15, 23, 30) // already Thursday the 16th in Paris
	en := &pageCtx{lang: "en", now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	fr := &pageCtx{lang: "fr", now: en.now}
	// On December 31 at 23:30 UTC, Paris is already in 2027: the current year is the server's.
	newYear := &pageCtx{lang: "en", now: time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC)}
	for _, c := range []struct{ what, got, want string }{
		{"winter", en.whenText(winter), "Thu 15 Jan, 09:00 CET"},
		{"winter (fr)", fr.whenText(winter), "jeu. 15 janv., 09:00 CET"},
		{"summer", en.whenText(summer), "Thu 16 Jul, 01:30 CEST"},
		{"when winter", string(en.when(winter)), `<time datetime="2026-01-15T08:00:00Z" data-local data-offset="3600">Thu 15 Jan, 09:00 CET</time>`},
		{"when summer", string(en.when(summer)), `<time datetime="2026-07-15T23:30:00Z" data-local data-offset="7200">Thu 16 Jul, 01:30 CEST</time>`},
		{"day summer", string(en.day(summer)), `<time datetime="2026-07-15T23:30:00Z">Thu 16 Jul</time>`},
		// The week of the switch to daylight saving time: from Monday March 23 00:00 CET to
		// Monday March 30 00:00 CEST (March 22 and 29 in UTC).
		{"week", en.weekRange(at(2026, 3, 22, 23, 0), at(2026, 3, 29, 22, 0)), "23 – 30 March 2026"},
		{"week (fr)", fr.weekRange(at(2026, 3, 22, 23, 0), at(2026, 3, 29, 22, 0)), "23 au 30 mars 2026"},
		{"zoneLabel winter", zoneLabel(at(2026, 1, 15, 23, 0)), "CET"},
		{"zoneLabel summer", zoneLabel(at(2026, 7, 15, 22, 0)), "CEST"},
		{"past year", newYear.shortDay(at(2026, 12, 31, 22, 0)), "Thu 31 Dec 2026"},
		{"current year", newYear.shortDay(at(2027, 1, 4, 12, 0)), "Mon 4 Jan"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", c.what, c.got, c.want)
		}
	}
}
