package forge

// Extension X34: rotations in rules.json (rules_rotation.go), on the test map
// (helpers_test.go): dungeons 1100 and 1101 in area 110, 1200 in area 120; gate 3000.

import (
	"strings"
	"testing"
	"time"
)

func rotationSnapshot(t *testing.T, body string) *RulesSnapshot {
	t.Helper()
	p := ParseRules(`{"format": 1, ` + body + `}`)
	if p.Snapshot == nil {
		t.Fatalf("rejected: %s", p.Error)
	}
	if len(p.RuleErrors) > 0 {
		t.Fatalf("rule errors: %+v", p.RuleErrors)
	}
	return p.Snapshot
}

const weeklyPool = `"rotations": [{"id": "rot", "every": "1w", "anchor": "2026-12-14 00:00", "slots": 2,
	"pool": [{"label": "Forest", "dungeons": [1100]}, {"label": "Trial", "dungeons": [1101]},
	         {"label": "Cave", "dungeons": [1200]}, {"label": "Banner", "gates": [3000]}]}]`

func TestRotationPeriods(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(m time.Month, d, h int) int64 { return time.Date(2026, m, d, h, 0, 0, 0, zone).Unix() }
	s := rotationSnapshot(t, weeklyPool)
	if len(s.Rotations) != 1 || len(s.Schedules) != 4 || s.Schedules[2].ID != "rot#3" || s.Schedules[2].Rotation.Label != "Cave" {
		t.Fatalf("entries: %+v", s.Schedules)
	}

	// Period 0 (from Monday 14 December): Forest and Trial; period 1: Cave and the banner.
	wed := at(12, 16, 12)
	if r := s.QuestRefusal(11001, nil, wed); r != nil {
		t.Errorf("Forest in period 0: %+v", r)
	}
	r := s.QuestRefusal(12001, nil, wed)
	if r == nil || r.Rule != "rot#3" || r.Message != "This quest is closed right now. It opens again on "+OpeningText(at(12, 21, 0))+"." {
		t.Errorf("Cave in period 0: %+v", r)
	}
	h := s.HiddenFor(nil, wed)
	if !h.Dungeons.Contains(1200) || !h.Areas.Contains(120) || h.Dungeons.Contains(1100) {
		t.Errorf("hidden in period 0: %+v", h)
	}
	if g := s.HiddenGates(nil, wed); !g.Contains(3000) {
		t.Error("banner open in period 0")
	}
	if g := s.HiddenGates(nil, at(12, 23, 12)); g.Contains(3000) {
		t.Error("banner closed in period 1")
	}
	if r := s.QuestRefusal(11001, nil, at(12, 23, 12)); r == nil {
		t.Error("Forest open in period 1")
	}
	// Period 2 loops back; before the anchor, period -1 is Cave and the banner.
	if r := s.QuestRefusal(11001, nil, at(12, 30, 12)); r != nil {
		t.Errorf("Forest in period 2: %+v", r)
	}
	if r := s.QuestRefusal(12001, nil, at(12, 10, 12)); r != nil {
		t.Errorf("Cave in period -1: %+v", r)
	}
	// The countdown: the end of the period.
	if end, ok := s.DungeonClosesAt(1100, wed); !ok || end != at(12, 21, 0) {
		t.Errorf("DungeonClosesAt Forest: %v %v", time.Unix(end, 0).In(zone), ok)
	}
	if _, ok := s.DungeonClosesAt(1200, wed); ok {
		t.Error("DungeonClosesAt Cave while closed")
	}
}

func TestRotationAndWindow(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(m time.Month, d, h int) int64 { return time.Date(2026, m, d, h, 0, 0, 0, zone).Unix() }
	// The Forest is in the rotation AND opens at the weekend only (UTC slots).
	s := rotationSnapshot(t, `"schedules": [{"id": "weekend", "dungeons": [1100], "weekly": [{"from": "sat 00:00", "to": "mon 00:00"}]}], `+weeklyPool)
	if r := s.QuestRefusal(11001, nil, at(12, 16, 12)); r == nil || r.Rule != "weekend" {
		t.Errorf("Wednesday of period 0: %+v", r)
	}
	if r := s.QuestRefusal(11001, nil, at(12, 19, 12)); r != nil {
		t.Errorf("Saturday of period 0: %+v", r)
	}
	if r := s.QuestRefusal(11001, nil, at(12, 26, 12)); r == nil || r.Rule != "rot#1" {
		t.Errorf("Saturday of period 1: %+v", r)
	}
	// The next time both allow it: period 2 starts on Monday 28 December at 00:00 UTC+1,
	// still Sunday 23:00 UTC, inside the weekend slot.
	r := s.QuestRefusal(11001, nil, at(12, 23, 12))
	want := at(12, 28, 0)
	if r == nil || !strings.HasSuffix(r.Message, OpeningText(want)+".") {
		t.Errorf("next opening of both: %+v, want %s", r, OpeningText(want))
	}
}

func TestRotationMonthlyAndMessage(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	s := rotationSnapshot(t, `"rotations": [{"id": "monthly", "every": "1m", "anchor": "2026-12-05 10:00",
		"pool": [{"dungeons": [1100]}, {"dungeons": [1200]}, {"dungeons": [1101]}], "message": "Back on {next_opening}."}]`)
	at := func(y int, m time.Month, d, h int) int64 { return time.Date(y, m, d, h, 0, 0, 0, zone).Unix() }
	for _, c := range []struct {
		at   int64
		open int32 // the dungeon open
	}{{at(2026, 12, 5, 10), 1100}, {at(2027, 1, 5, 9), 1100}, {at(2027, 1, 5, 10), 1200}, {at(2027, 2, 28, 0), 1101}, {at(2027, 3, 5, 10), 1100}} {
		for _, d := range []int32{1100, 1200, 1101} {
			_, ok := s.DungeonClosesAt(d, c.at)
			if ok != (d == c.open) {
				t.Errorf("%s: dungeon %d open %v", time.Unix(c.at, 0).In(zone), d, ok)
			}
		}
	}
	r := s.QuestRefusal(12001, nil, at(2026, 12, 20, 0))
	if r == nil || r.Message != "Back on "+OpeningText(at(2027, 1, 5, 10))+"." {
		t.Errorf("message: %+v", r)
	}
	// A daily rotation of one slot over three items: NextOpening of each entry.
	s = rotationSnapshot(t, `"rotations": [{"id": "daily", "every": "1d", "anchor": "2026-12-14 00:00",
		"pool": [{"dungeons": [1100]}, {"dungeons": [1200]}, {"dungeons": [1101]}]}]`)
	now := at(2026, 12, 14, 15)
	for i, want := range []int64{now, at(2026, 12, 15, 0), at(2026, 12, 16, 0)} {
		if got, ok := NextOpening(&s.Schedules[i], now); !ok || got != want {
			t.Errorf("NextOpening daily#%d: %s %v", i+1, time.Unix(got, 0).In(zone), ok)
		}
	}
}

func TestRotationRejected(t *testing.T) {
	resetForge(t, "")
	pool := `"pool": [{"dungeons": [1100]}, {"dungeons": [1200]}]`
	cases := map[string]string{
		`{"id": "r", "every": "2x", "anchor": "2026-12-14 00:00", ` + pool + `}`:                                     "is not 1 to 99",
		`{"id": "r", "every": "0d", "anchor": "2026-12-14 00:00", ` + pool + `}`:                                     "is not 1 to 99",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14", ` + pool + `}`:                                           "is not a server time",
		`{"id": "r", "every": "1m", "anchor": "2026-12-29 00:00", ` + pool + `}`:                                     "day 1 to 28",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "slots": 2, ` + pool + `}`:                         "slots must be 1 to 1",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "pool": [{"areas": [120]}]}`:                       "2 to 100 items",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "pool": [{"areas": [120]}, {"dungeons": [9999]}]}`: "Pool item 2: Dungeon 9999 is not in the game.",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "pool": [{"areas": [120]}, {"areas": [120]}]}`:     "Pool item 2: area 120 is already in item 1.",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "pool": [{"areas": [120]}, {"label": "x"}]}`:       "Pool item 2: The rule names no quest",
		`{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "pool": [{"areas": [100]}, {"dungeons": [1200]}]}`: "is a category",
		`{"id": "a b", "every": "1w", "anchor": "2026-12-14 00:00", ` + pool + `}`:                                   "A rule id must be",
	}
	for rot, want := range cases {
		p := ParseRules(`{"format": 1, "rotations": [` + rot + `]}`)
		if p.Snapshot == nil {
			t.Errorf("%s: file rejected: %s", rot, p.Error)
			continue
		}
		if len(p.Snapshot.Rotations) != 0 || len(p.Snapshot.Schedules) != 0 {
			t.Errorf("%s: accepted", rot)
		}
		if len(p.RuleErrors) != 1 || !strings.Contains(p.RuleErrors[0].Message, want) {
			t.Errorf("%s: %+v, want %q", rot, p.RuleErrors, want)
		}
	}
	// The ids are shared with the other rules; an unknown key rejects the file.
	p := ParseRules(`{"format": 1, "schedules": [{"id": "r", "dungeons": [1100]}], "rotations": [{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", ` + pool + `}]}`)
	if p.Snapshot == nil || len(p.Snapshot.Rotations) != 0 || len(p.RuleErrors) != 1 || !strings.Contains(p.RuleErrors[0].Message, "Another rule already uses") {
		t.Errorf("shared id: %+v", p)
	}
	if p := ParseRules(`{"format": 1, "rotations": [{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00", "pool": [{"dungeon": [1100]}, {"dungeons": [1200]}]}]}`); p.Snapshot != nil {
		t.Error("unknown key in a pool item accepted")
	}
}

// TestInRotation: a rotation reaches a dungeon through itself or its area (the lift to the
// root of E52 leaves such areas in their category).
func TestInRotation(t *testing.T) {
	resetForge(t, "")
	s := rotationSnapshot(t, `"rotations": [{"id": "r", "every": "1w", "anchor": "2026-12-14 00:00",
		"pool": [{"areas": [120]}, {"dungeons": [1101]}]}]`)
	if !s.InRotation(1200) || !s.InRotation(1101) || s.InRotation(1100) {
		t.Errorf("InRotation: %v %v %v", s.InRotation(1200), s.InRotation(1101), s.InRotation(1100))
	}
}
