package forge

// Extension X35: the dungeons of the featured event open through the windows and rotations
// of their dungeon and area until the end of the week; a window on a quest still applies.

import (
	"testing"
	"time"
)

func TestFeaturedDungeonsOpen(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(m time.Month, d, h int) int64 { return time.Date(2026, m, d, h, 0, 0, 0, zone).Unix() }
	weekEnd := at(12, 21, 9)
	SetFeaturedDungeons(func(now int64) ([]int32, int64) {
		if now < weekEnd {
			return []int32{1200}, weekEnd
		}
		return nil, 0
	})
	t.Cleanup(func() { SetFeaturedDungeons(nil) })

	// Area 120 (dungeon 1200) and area 110 open in winter only; quest 12002 has its own window.
	s := rotationSnapshot(t, `"schedules": [
		{"id": "winter", "areas": [110, 120], "yearly": [{"from": "12-25 00:00", "to": "01-07 00:00"}]},
		{"id": "quest", "missions": [12002], "close": "2026-12-01 00:00:00"}]`)
	now := at(12, 16, 12)
	if r := s.QuestRefusal(12001, nil, now); r != nil {
		t.Errorf("featured quest refused: %+v", r)
	}
	if r := s.QuestRefusal(12002, nil, now); r == nil || r.Rule != "quest" {
		t.Errorf("the quest's own window: %+v", r)
	}
	if r := s.QuestRefusal(11001, nil, now); r == nil || r.Rule != "winter" {
		t.Errorf("not featured: %+v", r)
	}
	h := s.HiddenFor(nil, now)
	if h.Areas.Contains(120) || h.Dungeons.Contains(1200) || !h.Missions.Contains(12002) || !h.Areas.Contains(110) {
		t.Errorf("hidden: %+v", h)
	}
	// The countdown: the end of the featured week; out of the week, the window again.
	if end, ok := s.DungeonClosesAt(1200, now); !ok || end != weekEnd {
		t.Errorf("DungeonClosesAt featured: %v %v", time.Unix(end, 0).In(zone), ok)
	}
	if r := s.QuestRefusal(12001, nil, weekEnd); r == nil {
		t.Error("open after the featured week")
	}
	// In season, the window closes later than the week: its end counts.
	if end, ok := s.DungeonClosesAt(1200, at(12, 26, 12)); !ok || end != time.Date(2027, 1, 7, 0, 0, 0, 0, zone).Unix() {
		t.Errorf("DungeonClosesAt in season: %v %v", time.Unix(end, 0).In(zone), ok)
	}
}

// TestGateClosesAt (extension X36): the end of a gate's window or rotation period.
func TestGateClosesAt(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(d, h int) int64 { return time.Date(2026, 12, d, h, 0, 0, 0, zone).Unix() }
	s := rotationSnapshot(t, `"schedules": [{"id": "all-star", "gates": [11960], "monthly": [{"from": 1, "to": 7}]}],
		"rotations": [{"id": "divine", "every": "1d", "anchor": "2026-12-14 00:00", "pool": [
			{"gates": [3000]}, {"dungeons": [1200]}]}]`)
	if end, ok := s.GateClosesAt(11960, at(3, 12)); !ok || end != at(8, 0) {
		t.Errorf("monthly: %v %v", time.Unix(end, 0).In(zone), ok)
	}
	if _, ok := s.GateClosesAt(11960, at(9, 12)); ok {
		t.Error("closed gate has an end")
	}
	if end, ok := s.GateClosesAt(3000, at(16, 9)); !ok || end != at(17, 0) {
		t.Errorf("rotation: %v %v", time.Unix(end, 0).In(zone), ok)
	}
	if _, ok := s.GateClosesAt(2000, at(15, 9)); ok {
		t.Error("gate without rules has an end")
	}
}
