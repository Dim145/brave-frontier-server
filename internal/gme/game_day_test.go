package gme

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
)

func utc(y int, m time.Month, d, hh, mm, ss int) int64 {
	return time.Date(y, m, d, hh, mm, ss, 0, time.UTC).Unix()
}

func TestFloorDivAndGameDay(t *testing.T) {
	useZone(t, cppZone) // the C++ server's bounds: 08:00 UTC
	for _, c := range []struct{ v, d, want int64 }{
		{7, 2, 3}, {-7, 2, -4}, {-8, 2, -4}, {0, 5, 0}, {-1, 86400, -1}, {86399, 86400, 0},
	} {
		if got := FloorDiv(c.v, c.d); got != c.want {
			t.Errorf("FloorDiv(%d, %d) = %d, want %d", c.v, c.d, got, c.want)
		}
	}
	// Day N runs from N*86400 + 08:00 UTC to 08:00 the next day.
	if GameDayAt(8*3600) != 0 || GameDayAt(8*3600-1) != -1 || GameDayAt(86400+8*3600) != 1 {
		t.Error("GameDayAt: wrong 08:00 UTC bounds")
	}
	before := utc(2026, 11, 7, 7, 59, 59)
	after := utc(2026, 11, 7, 8, 0, 0)
	if GameDayShiftAt(before) != 1 || GameDayShiftAt(after) != 0 {
		t.Errorf("GameDayShiftAt: %d before 08:00, %d after", GameDayShiftAt(before), GameDayShiftAt(after))
	}
	if UtcDayAt(before) != UtcDayAt(after) || GameDayAt(before)+1 != GameDayAt(after) {
		t.Error("UtcDayAt/GameDayAt inconsistent around 08:00")
	}
}

func TestDayKey(t *testing.T) {
	for _, c := range []struct {
		day  int64
		want string
	}{
		{0, "1970-01-01"},
		{-1, "1969-12-31"},
		{UtcDayAt(utc(2026, 11, 7, 12, 0, 0)), "2026-11-07"},
		{-719528, "0000-01-01"},
		// snprintf("%04d") of a negative year.
		{-719529, "-001-12-31"},
	} {
		if got := DayKey(c.day); got != c.want {
			t.Errorf("DayKey(%d) = %q, want %q", c.day, got, c.want)
		}
	}
	freezeClock(t, utc(2026, 11, 7, 23, 0, 0))
	if got := UtcDateToday(); got != "2026-11-07" {
		t.Errorf("UtcDateToday = %q", got)
	}
}

func TestDayClockKeys(t *testing.T) {
	want := map[DayClock]string{
		DayClockDailyTasks: "daily_task_day_shift",
		DayClockDailySpin:  "daily_spin_day_shift",
		DayClockGifts:      "gift_day_shift",
	}
	for clock, key := range want {
		if DayClockKey(clock) != key {
			t.Errorf("DayClockKey(%d) = %q", clock, DayClockKey(clock))
		}
	}
	if DayClockKey(DayClock(9)) != "" {
		t.Error("DayClockKey of an unknown clock")
	}
}

// Migrations save gameDayShiftAt(<migration time>); LoadDayShifts reads them back,
// and the clocks' days depend on them.
func TestLoadDayShiftsAfterMigration(t *testing.T) {
	useZone(t, cppZone) // the C++ server's bounds: 08:00 UTC
	// Migration at 07:00 UTC: shift 1.
	freezeClock(t, utc(2026, 11, 7, 7, 0, 0))
	d := newTestDB(t)
	if err := LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, clock := range kClocks {
		if DayShift(clock) != 1 {
			t.Errorf("%s = %d, want 1", DayClockKey(clock), DayShift(clock))
		}
	}
	// The saved day does not go back at 08:00: it stays 2026-11-07 until 08:00 the next day.
	if got := DayKey(DayOf(DayClockGifts, utc(2026, 11, 7, 7, 0, 0))); got != "2026-11-07" {
		t.Errorf("day at 07:00 = %s", got)
	}
	if got := DayKey(DayOf(DayClockGifts, utc(2026, 11, 7, 20, 0, 0))); got != "2026-11-08" {
		t.Errorf("day at 20:00 = %s (with a shift of 1, the key is one day ahead)", got)
	}
	if got := GiftToday(); got != "2026-11-07" {
		t.Errorf("GiftToday = %s", got)
	}

	// A missing row refuses startup.
	exec(t, d, "DELETE FROM server_state WHERE name = 'daily_spin_day_shift';")
	logs := captureLogs(t)
	err := LoadDayShifts(ctx, d)
	if err == nil || err.Error() != "GameDay: cannot read daily_spin_day_shift: no row in server_state" {
		t.Errorf("error = %v", err)
	}
	if msgs := logs.Messages(); len(msgs) != 2 || !strings.Contains(msgs[1], "refusing to start") {
		t.Errorf("log = %q", msgs)
	}

	// Reset to 0 for the other tests (like a database migrated after 08:00).
	exec(t, d, "INSERT INTO server_state (name, value) VALUES ('daily_spin_day_shift', 0);")
	exec(t, d, "UPDATE server_state SET value = 0;")
	if err := LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
}

func TestGameClockFreeze(t *testing.T) {
	freezeClock(t, 1000)
	if GameClock.NowSeconds() != 1000 {
		t.Fatal("GameClock suit SystemClock")
	}
	GameClock.Freeze(77)
	defer GameClock.Freeze(0)
	if GameClock.NowSeconds() != 77 || GameClock.FrozenValue() != 77 {
		t.Error("Freeze has no effect")
	}
	GameClock.Freeze(-5)
	if GameClock.NowSeconds() != 1000 || GameClock.FrozenValue() != 0 {
		t.Error("Freeze(<= 0) does not release the clock")
	}
}

func TestGameWeek(t *testing.T) {
	useZone(t, cppZone) // the C++ server's bounds: Monday 08:00 UTC
	if GameWeekStart(0) != utc(1970, 1, 5, 8, 0, 0) {
		t.Fatal("GameWeekStart(0) is not Monday 1970-01-05 08:00 UTC")
	}
	if GameWeekAt(GameWeekStart(0)) != 0 || GameWeekAt(GameWeekStart(0)-1) != -1 {
		t.Error("GameWeekAt: wrong bound")
	}
	if GameWeekStart(GameWeekAt(utc(2026, 11, 7, 12, 0, 0))) != utc(2026, 11, 2, 8, 0, 0) {
		t.Error("GameWeekStart: the week of Saturday 2026-11-07 starts on Monday 2026-11-02 08:00")
	}
	monday := GameWeekAt(utc(2026, 11, 9, 8, 0, 0))
	for _, c := range []struct {
		date string
		ok   bool
		week int64
	}{
		{"2026-11-09", true, monday},
		{" 2026-11-09", true, monday},   // %d skips whitespace
		{"2026-11-09xyz", true, monday}, // trailing text ignored
		{"2026-+11-09", true, monday},   // %u accepts a sign
		{"2026-11-10", false, 0},        // Tuesday
		{"2026-02-30", false, 0},
		{"2026-11", false, 0},
		{"abc", false, 0},
		// month{} keeps an unsigned char: 257 becomes 1 (2026-01-05 is a Monday).
		{"2026-257-05", true, GameWeekAt(utc(2026, 1, 5, 8, 0, 0))},
		{"2026-13-07", false, 0},
	} {
		week, ok := GameWeekOfDate(c.date)
		if ok != c.ok || week != c.week {
			t.Errorf("GameWeekOfDate(%q) = %d, %v; want %d, %v", c.date, week, ok, c.week, c.ok)
		}
	}
}

func TestFillMigrationEnv(t *testing.T) {
	var env db.MigrationEnv
	FillMigrationEnv(&env)
	if env.UnixNow == nil || env.GameDayShiftAt == nil || env.RandomElgifSkillSQL == nil || env.ElgifUnitID != 50792 {
		t.Fatal("MigrationEnv incomplete")
	}
	if env.DayClockKeys != (db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"}) {
		t.Errorf("DayClockKeys = %+v", env.DayClockKeys)
	}
}
