package gme

// The server's time zone (TZ, intended deviation E44): game day and game week at midnight
// of that time zone, daylight saving time included.

import (
	"testing"
	"time"
	_ "time/tzdata"
)

// cppZone is the time zone that gives the C++ days (08:00 UTC), i.e. TZ=Etc/GMT+8.
var cppZone = CppZone

func loadZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// TestGameDayCppEquivalence checks that with TZ=Etc/GMT+8, days and weeks are those of
// the C++, at every instant.
func TestGameDayCppEquivalence(t *testing.T) {
	for _, zone := range []*time.Location{cppZone, loadZone(t, "Etc/GMT+8")} {
		useZone(t, zone)
		for u := utc(2025, 12, 20, 0, 0, 0); u < utc(2026, 1, 20, 0, 0, 0); u += 1799 {
			if got, want := GameDayAt(u), FloorDiv(u-8*3600, 86400); got != want {
				t.Fatalf("%s: GameDayAt(%d) = %d, %d for the C++ server", zone, u, got, want)
			}
			if got, want := GameWeekAt(u), FloorDiv(u-(4*86400+8*3600), 7*86400); got != want {
				t.Fatalf("%s: GameWeekAt(%d) = %d, %d for the C++ server", zone, u, got, want)
			}
		}
		day := GameDayAt(utc(2026, 11, 21, 12, 0, 0))
		if GameDayStart(day) != day*86400+8*3600 || NextGameDayStart(utc(2026, 11, 21, 12, 0, 0)) != (day+1)*86400+8*3600 {
			t.Errorf("%s: GameDayStart does not fall at 08:00 UTC", zone)
		}
		if GameWeekStart(2920) != 4*86400+8*3600+2920*7*86400 {
			t.Errorf("%s: GameWeekStart does not fall on Monday 08:00 UTC", zone)
		}
	}
}

// TestGameDayParis checks Europe/Paris: midnight CET (23:00 UTC) in winter, CEST
// (22:00 UTC) in summer; the day of the switch to summer time lasts 23 h, the day of the
// switch back 25 h.
func TestGameDayParis(t *testing.T) {
	useZone(t, loadZone(t, "Europe/Paris"))
	winter := utc(2026, 11, 21, 23, 30, 0) // Sunday 22, 00:30 in Paris
	if DayKey(GameDayAt(winter)) != "2026-11-22" || DayKey(GameDayAt(winter-3600)) != "2026-11-21" {
		t.Errorf("winter: %s, %s", DayKey(GameDayAt(winter)), DayKey(GameDayAt(winter-3600)))
	}
	if GameDayStart(GameDayAt(winter)) != utc(2026, 11, 21, 23, 0, 0) {
		t.Error("winter: the day does not start at 23:00 UTC")
	}
	if NextGameDayStart(utc(2026, 7, 14, 12, 0, 0)) != utc(2026, 7, 14, 22, 0, 0) {
		t.Error("summer: the next day does not start at 22:00 UTC")
	}
	spring := GameDayDate(2026, time.March, 29) // switch to summer time (02:00 → 03:00)
	if GameDayStart(spring) != utc(2026, 3, 28, 23, 0, 0) || GameDayStart(spring+1)-GameDayStart(spring) != 23*3600 {
		t.Error("2026-03-29: 23 hours expected")
	}
	autumn := GameDayDate(2026, time.October, 25) // switch back to winter time (03:00 → 02:00)
	if GameDayStart(autumn) != utc(2026, 10, 24, 22, 0, 0) || GameDayStart(autumn+1)-GameDayStart(autumn) != 25*3600 {
		t.Error("October 25, 2026: want 25 h")
	}
	// Game week: from Monday midnight to the next Monday; the week of the switch back
	// to winter time lasts one hour more.
	week := GameWeekAt(utc(2026, 10, 21, 12, 0, 0))
	if GameWeekStart(week) != utc(2026, 10, 18, 22, 0, 0) || GameWeekStart(week+1) != utc(2026, 10, 25, 23, 0, 0) {
		t.Errorf("week of 2026-10-19: %d, %d", GameWeekStart(week), GameWeekStart(week+1))
	}
	if w, ok := GameWeekOfDate("2026-10-19"); !ok || w != week {
		t.Errorf("GameWeekOfDate(2026-10-19) = %d, %v; %d expected", w, ok, week)
	}
	if GameDayShiftAt(utc(2026, 11, 21, 23, 30, 0)) != -1 || GameDayShiftAt(utc(2026, 11, 21, 12, 0, 0)) != 0 {
		t.Error("GameDayShiftAt in Paris: −1 between local midnight and UTC midnight, 0 otherwise")
	}
}

// TestGameDayStartZones checks the game day properties in various time zones, from 2025
// to 2027: each day starts at its local midnight (or at the clock change when midnight
// does not exist), and days follow each other without gaps.
func TestGameDayStartZones(t *testing.T) {
	for _, name := range []string{"UTC", "Europe/Paris", "America/Santiago", "America/Havana",
		"Asia/Kolkata", "Australia/Lord_Howe", "Pacific/Kiritimati", "Pacific/Pago_Pago", "Etc/GMT+8"} {
		loc := loadZone(t, name)
		useZone(t, loc)
		gaps := 0
		first, last := GameDayDate(2025, time.January, 1), GameDayDate(2027, time.December, 31)
		for d := first; d <= last; d++ {
			start := GameDayStart(d)
			if GameDayAt(start) != d || GameDayAt(start-1) != d-1 {
				t.Fatalf("%s, %s: start %d outside the day", name, DayKey(d), start)
			}
			local := time.Unix(start, 0).In(loc)
			if local.Format("2006-01-02") != DayKey(d) {
				t.Fatalf("%s, %s: start on %s", name, DayKey(d), local)
			}
			if local.Hour() != 0 || local.Minute() != 0 {
				gaps++ // midnight skipped: the day starts at the clock change
			}
			if n := GameDayStart(d+1) - start; n < 22*3600 || n > 26*3600 {
				t.Fatalf("%s, %s: a day of %d s", name, DayKey(d), n)
			}
		}
		if name == "America/Santiago" && gaps == 0 {
			t.Errorf("%s: no skipped midnight seen (switch to summer time at midnight expected)", name)
		}
	}
}

func TestZoneAbbrev(t *testing.T) {
	for _, c := range []struct {
		zone *time.Location
		at   int64
		abbr string
		off  int
	}{
		{time.UTC, utc(2026, 11, 21, 12, 0, 0), "UTC", 0},
		{loadZone(t, "Europe/Paris"), utc(2026, 11, 21, 12, 0, 0), "CET", 3600},
		{loadZone(t, "Europe/Paris"), utc(2026, 7, 14, 12, 0, 0), "CEST", 7200},
		{loadZone(t, "Etc/GMT+8"), utc(2026, 11, 21, 12, 0, 0), "-08", -28800},
		{loadZone(t, "America/Sao_Paulo"), utc(2026, 11, 21, 12, 0, 0), "-03", -10800},
		{time.FixedZone("India time", 19800), 0, "UTC+0530", 19800},
		{time.FixedZone("", -3600), 0, "UTC-01", -3600},
	} {
		useZone(t, c.zone)
		if abbr, off := ZoneAbbrev(c.at); abbr != c.abbr || off != c.off {
			t.Errorf("%s: %q %d, %q %d expected", c.zone, abbr, off, c.abbr, c.off)
		}
	}
}
