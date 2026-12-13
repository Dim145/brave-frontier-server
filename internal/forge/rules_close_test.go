package forge

// DungeonClosesAt on the test map (helpers_test.go): dungeon 1200 in area 120.

import (
	"testing"
	"time"
)

func closesSnapshot(t *testing.T, schedules string) *RulesSnapshot {
	t.Helper()
	p := ParseRules(`{"format": 1, "schedules": [` + schedules + `]}`)
	if p.Snapshot == nil {
		t.Fatalf("rejected: %s", p.Error)
	}
	return p.Snapshot
}

func utcMin(y int, m time.Month, d, h, mi int) int64 {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC).Unix()
}

func TestDungeonClosesAt(t *testing.T) {
	resetForge(t, "")
	check := func(s *RulesSnapshot, now, want int64, wantOK bool) {
		t.Helper()
		got, ok := s.DungeonClosesAt(1200, now)
		if ok != wantOK || (ok && got != want) {
			t.Errorf("DungeonClosesAt at %s: %s %v, want %s %v", time.Unix(now, 0).UTC(),
				time.Unix(got, 0).UTC(), ok, time.Unix(want, 0).UTC(), wantOK)
		}
	}

	// A weekend slot inside dates: the end of the slot, or the closing date if it comes first.
	s := closesSnapshot(t, `{"id": "weekend", "dungeons": [1200], "open": "2026-11-01 08:00:00",
		"close": "2026-11-30 08:00:00", "weekly": [{"from": "sat 08:00", "to": "mon 08:00"}]}`)
	check(s, utc(2026, 11, 7, 9), utc(2026, 11, 9, 8), true)  // Saturday
	check(s, utc(2026, 11, 8, 23), utc(2026, 11, 9, 8), true) // Sunday
	check(s, utc(2026, 11, 4, 12), 0, false)                  // Wednesday: closed
	check(s, utc(2026, 11, 29, 9), utc(2026, 11, 30, 8), true)
	check(s, utc(2026, 12, 5, 9), 0, false) // ended

	// Dates alone; no closing date: never closes.
	s = closesSnapshot(t, `{"id": "dates", "dungeons": [1200], "close": "2026-12-25 00:00:00"}`)
	check(s, utc(2026, 12, 1, 0), utc(2026, 12, 25, 0), true)
	s = closesSnapshot(t, `{"id": "open", "dungeons": [1200], "open": "2026-12-01 00:00:00"}`)
	check(s, utc(2026, 12, 2, 0), 0, false)

	// Two windows of the area that follow one another: open until the second ends.
	s = closesSnapshot(t, `{"id": "a", "areas": [120], "weekly": [{"from": "mon 00:00", "to": "wed 00:00"}]},
		{"id": "b", "areas": [120], "weekly": [{"from": "wed 00:00", "to": "fri 00:00"}]}`)
	check(s, utc(2026, 11, 2, 12), utc(2026, 11, 6, 0), true)
	check(s, utc(2026, 11, 7, 12), 0, false)

	// Slots that cover the whole week: never closes.
	s = closesSnapshot(t, `{"id": "a", "dungeons": [1200], "weekly": [{"from": "mon 00:00", "to": "thu 00:00"}]},
		{"id": "b", "dungeons": [1200], "weekly": [{"from": "thu 00:00", "to": "mon 00:00"}]}`)
	check(s, utc(2026, 11, 2, 12), 0, false)

	// The dungeon's window and its area's: the first to close.
	s = closesSnapshot(t, `{"id": "d", "dungeons": [1200], "close": "2026-11-20 00:00:00"},
		{"id": "a", "areas": [120], "weekly": [{"from": "sun 18:00", "to": "tue 06:30"}]}`)
	check(s, utcMin(2026, 11, 16, 1, 0), utcMin(2026, 11, 17, 6, 30), true)
	check(s, utcMin(2026, 11, 2, 1, 0), utcMin(2026, 11, 3, 6, 30), true)
	check(s, utcMin(2026, 11, 18, 1, 0), 0, false) // the area is closed

	// A window on a quest alone does not close the dungeon's tile.
	s = closesSnapshot(t, `{"id": "q", "missions": [12001], "close": "2026-11-20 00:00:00"}`)
	check(s, utc(2026, 11, 2, 1), 0, false)

	// No rule at all.
	s = closesSnapshot(t, `{"id": "other", "dungeons": [1100], "close": "2026-11-20 00:00:00"}`)
	check(s, utc(2026, 11, 2, 1), 0, false)
}
