package cache

import (
	"testing"

	"bfserver/internal/packets"
)

// TestHunterEventOfWeek: week first_week runs the first event, each period the next, then the
// list again; the weeks before first_week run it backwards.
func TestHunterEventOfWeek(t *testing.T) {
	events := []int32{60, 61, 62}
	for week, want := range map[int64]int32{10: 60, 11: 60, 12: 61, 13: 61, 14: 62, 15: 62, 16: 60, 9: 62, 8: 62, 7: 61, 4: 60, -100: 62} {
		if got := HunterEventOfWeek(events, 2, 10, week); got != want {
			t.Errorf("week %d: event %d, want %d", week, got, want)
		}
	}
	if HunterEventOfWeek(nil, 1, 0, 5) != 0 || HunterEventOfWeek([]int32{7, 8}, 0, 0, 1) != 8 {
		t.Error("no events, or a period below 1")
	}
}

// TestHunterRotationCache: the event of a week, its permits, and the row it opens in a copy of
// the Initialize tables.
func TestHunterRotationCache(t *testing.T) {
	row := func(id int32, start packets.Datetime) packets.ChallengeMst {
		return packets.ChallengeMst{ID: packets.I32Str(id), StartData: start, EndData: start + 1, CntStartData: start, CntEndData: start + 1,
			RankStartData: start, RankEndData: start + 1}
	}
	rows := []packets.ChallengeMst{row(60, 1000), row(61, 2000), row(62, 3000)}
	c := &ServerCache{activeChallengeID: 61}
	if c.ChallengeForWeek(5) != 61 || c.ChallengePermitsFor(61) != &c.challengePermits {
		t.Fatal("a single event")
	}
	c.OpenChallenge(rows, 60)
	if rows[0].StartData != 1000 {
		t.Fatal("rows changed without a rotation")
	}
	own := &TopologyPermits{}
	own.Dungeons.Insert(900)
	c.hunter = hunterRotation{events: []int32{61, 60}, weeks: 1, firstWeek: 100,
		permits: map[int32]*TopologyPermits{60: own, 61: {}},
		dates:   map[int32]challengeDates{60: datesOf(&rows[0]), 61: datesOf(&rows[1])}}
	openDates.apply(&rows[1]) // startup opened the first event
	if c.ChallengeForWeek(100) != 61 || c.ChallengeForWeek(101) != 60 || c.ChallengePermitsFor(60) != own {
		t.Fatal("week and permits of the rotation")
	}
	if events, weeks, first := c.HunterRotation(); len(events) != 2 || weeks != 1 || first != 100 {
		t.Fatal("rotation read back")
	}
	copyRows := append([]packets.ChallengeMst(nil), rows...)
	c.OpenChallenge(copyRows, 60)
	own61 := row(61, 2000)
	if datesOf(&copyRows[0]) != openDates || datesOf(&copyRows[1]) != datesOf(&own61) || copyRows[2].StartData != 3000 {
		t.Errorf("event 60 opened in the copy: %+v", copyRows)
	}
	if rows[0].StartData != 1000 {
		t.Error("the cached rows changed")
	}
	copyRows = append([]packets.ChallengeMst(nil), rows...)
	c.OpenChallenge(copyRows, 61)
	if datesOf(&copyRows[1]) != openDates || copyRows[0].StartData != 1000 {
		t.Error("the event startup opened: nothing to change")
	}
}
