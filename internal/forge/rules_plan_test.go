package forge

// Batch V5: the plan of rules.json over a period (rules_plan.go), on the test map
// (helpers_test.go): dungeons 1100 and 1101 in area 110 (under category 100), 1200 in area
// 120; gates 3000 and 11960.

import (
	"slices"
	"testing"
	"time"
)

func TestPlan(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	s := rotationSnapshot(t, `"schedules": [
	  {"id": "winter", "areas": [110], "yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]},
	  {"id": "all-star", "gates": [11960], "monthly": [{"from": 1, "to": 7}]}],
	 "rotations": [{"id": "rot", "every": "1w", "anchor": "2026-11-30 00:00", "slots": 1,
	  "pool": [{"label": "Cave", "dungeons": [1200]}, {"label": "Banner", "gates": [3000]}]}]`)
	day := func(m time.Month, d int) int64 {
		y := 2026
		if m == time.January {
			y = 2027
		}
		return time.Date(y, m, d, 0, 0, 0, 0, zone).Unix()
	}
	from, to := day(time.November, 30), day(time.January, 11)
	rows := s.Plan(from, to)
	want := []struct {
		gate  bool
		id    int32
		kinds []string
		open  []Stretch
	}{
		{false, 1100, []string{"yearly"}, []Stretch{{day(time.December, 1), day(time.January, 7)}}},
		{false, 1101, []string{"yearly"}, []Stretch{{day(time.December, 1), day(time.January, 7)}}},
		{false, 1200, []string{"rotation"}, []Stretch{{from, day(time.December, 7)},
			{day(time.December, 14), day(time.December, 21)}, {day(time.December, 28), day(time.January, 4)}}},
		{true, 3000, []string{"rotation"}, []Stretch{{day(time.December, 7), day(time.December, 14)},
			{day(time.December, 21), day(time.December, 28)}, {day(time.January, 4), to}}},
		{true, 11960, []string{"monthly"}, []Stretch{{day(time.December, 1), day(time.December, 8)},
			{day(time.January, 1), day(time.January, 8)}}},
	}
	if len(rows) != len(want) {
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	for i, w := range want {
		r := rows[i]
		if r.Gate != w.gate || r.ID != w.id || !slices.Equal(r.Kinds, w.kinds) || !slices.Equal(r.Open, w.open) {
			t.Errorf("row %d: %+v; want %+v", i, r, w)
		}
	}
	if rows[0].Area != 110 || rows[0].Parent != 100 || !slices.Equal(rows[0].Rules, []string{"winter"}) {
		t.Errorf("dungeon 1100: area %d, parent %d, rules %v", rows[0].Area, rows[0].Parent, rows[0].Rules)
	}
	if !slices.Equal(rows[2].Rules, []string{"rot"}) {
		t.Errorf("rotation rules: %v", rows[2].Rules)
	}

	// The same instants as the game: open in the plan exactly when HiddenFor shows it.
	for at := from; at < to; at += 6 * 3600 {
		hidden := s.HiddenFor(nil, at)
		for _, d := range []int32{1100, 1200} {
			if s.DungeonOpenAt(d, at) == hidden.Dungeons.Contains(d) {
				t.Fatalf("dungeon %d at %s: plan and HiddenFor disagree", d, time.Unix(at, 0).In(zone))
			}
		}
	}

	// The rotation's next periods.
	periods := s.RotationPeriods("rot", day(time.December, 9), 3)
	if len(periods) != 3 || periods[0].From != day(time.December, 7) || periods[0].To != day(time.December, 14) ||
		!slices.Equal(periods[0].Items, []int{1}) || !slices.Equal(periods[1].Items, []int{0}) {
		t.Errorf("periods: %+v", periods)
	}
	if s.RotationPeriods("unknown", from, 3) != nil {
		t.Error("unknown rotation")
	}
}

// TestPlanFeatured: a dungeon featured during its week (X35) is open that week, out of season.
func TestPlanFeatured(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	s := rotationSnapshot(t, `"schedules": [{"id": "winter", "areas": [110], "yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]}]`)
	weekStart := time.Date(2026, time.June, 1, 0, 0, 0, 0, zone).Unix()
	weekEnd := weekStart + 7*86400
	SetFeaturedDungeons(func(now int64) ([]int32, int64) {
		if now >= weekStart && now < weekEnd {
			return []int32{1100}, weekEnd
		}
		if now < weekStart {
			return nil, weekStart
		}
		return nil, now + 7*86400
	})
	t.Cleanup(func() { SetFeaturedDungeons(nil) })
	from, to := weekStart-7*86400, weekEnd+7*86400
	for _, r := range s.Plan(from, to) {
		switch r.ID {
		case 1100:
			if !r.Featured || !slices.Equal(r.Open, []Stretch{{weekStart, weekEnd}}) {
				t.Errorf("featured: %+v", r)
			}
		case 1101:
			if r.Featured || len(r.Open) != 0 {
				t.Errorf("not featured: %+v", r)
			}
		}
	}
}
