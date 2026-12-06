package guildraid

import "testing"

// TestSeasonPhases checks the phase and the remaining time at each moment of a two-round season.
func TestSeasonPhases(t *testing.T) {
	s := Season{ID: 3, MapID: 801, ResultEnd: 1000, End: 1100, Rounds: []RoundTimes{
		{Round: 1, Match: 1, PrepStart: 100, PrepEnd: 200, BattleStart: 210, BattleEnd: 400, ConsolidationEnd: 450},
		{Round: 1, Match: 2, PrepStart: 500, PrepEnd: 600, BattleStart: 610, BattleEnd: 800, ConsolidationEnd: 850},
	}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		now          int64
		ok           bool
		round        int32
		phase        string
		remain       int64
		relocateLeft int64
	}{
		{50, false, 0, "", 0, 0},
		{150, true, 1, PhasePrep, 50, 0},
		{205, true, 1, PhasePrepClosed, 5, 0},
		{300, true, 1, PhaseBattle, 100, 3510},
		{420, true, 1, PhaseBattleEnd, 30, 0},
		{470, true, 1, PhaseConsolidation, 30, 0},
		{550, true, 2, PhasePrep, 50, 0},
		{900, true, 2, PhaseSeasonResult, 100, 0},
		{1050, true, 2, PhaseSeasonEnd, 50, 0}, // "round": the match here
		{1100, false, 0, "", 0, 0},
	} {
		r, ok := s.RoundAt(c.now)
		if ok != c.ok || ok && (r.MatchID != c.round || r.RoundID != 1 || r.Phase != c.phase || r.PhaseRemaining != c.remain ||
			r.OutpostRelocateRemain != c.relocateLeft || r.SeasonID != 3) {
			t.Errorf("at %d: %+v %v, want round %d %s remaining %d", c.now, r, ok, c.round, c.phase, c.remain)
		}
	}
	bad := s
	bad.Rounds = []RoundTimes{s.Rounds[1], s.Rounds[0]}
	if bad.Validate() == nil {
		t.Error("out-of-order rounds accepted")
	}
}

// TestRegenAP checks one AP every 7 minutes, 70 at most.
func TestRegenAP(t *testing.T) {
	for _, c := range []struct {
		ap      int32
		at, now int64
		wantAP  int32
		wantAt  int64
	}{
		{70, 100, 5000, 70, 5000},
		{10, 1000, 1000 + 420*3 + 10, 13, 1000 + 420*3},
		{68, 1000, 1000 + 420*5, 70, 1000 + 420*5},
		{10, 1000, 1200, 10, 1000},
	} {
		ap, at := RegenAP(c.ap, c.at, c.now)
		if ap != c.wantAP || at != c.wantAt {
			t.Errorf("RegenAP(%d, %d, %d) = %d, %d", c.ap, c.at, c.now, ap, at)
		}
	}
}

// TestDefaultPartSkills checks that without a player choice, each slot takes the first group
// of its power, at level 1, in the four-field format the client reads in battle.
func TestDefaultPartSkills(t *testing.T) {
	c := &Content{}
	c.Guardians.SkillGroups = []SkillGroup{{ID: 9100001, Power: "LOW"}, {ID: 9100002, Power: "LOW"},
		{ID: 9300001, Power: "HIGH"}}
	if got := c.DefaultPartSkills("1:L,2:M,3:H"); got != "1:L:1:9100001,3:H:1:9300001" {
		t.Errorf("default skills = %q", got)
	}
	if got := c.DefaultPartSkills(""); got != "" {
		t.Errorf("without a slot = %q", got)
	}
}

// TestGenerateSeason checks two rounds of two matches, one after the other, then the results.
func TestGenerateSeason(t *testing.T) {
	p := DefaultSeasonPlan()
	p.ID, p.Start, p.Rounds, p.Matches = 3, 1_000_000, 2, 2
	s, err := GenerateSeason(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Rounds) != 4 || s.Rounds[3].Round != 2 || s.Rounds[3].Match != 2 {
		t.Fatalf("matches = %+v", s.Rounds)
	}
	first, second := s.Rounds[0], s.Rounds[1]
	if first.PrepEnd != 1_000_000+86400 || first.BattleStart != first.PrepEnd+60 || first.BattleEnd != first.BattleStart+5*3600 ||
		second.PrepStart != first.ConsolidationEnd {
		t.Errorf("times = %+v then %+v", first, second)
	}
	if s.ResultEnd != s.Rounds[3].ConsolidationEnd+2*86400 || s.End != s.ResultEnd+3600 {
		t.Errorf("fin = %d, %d", s.ResultEnd, s.End)
	}
	for _, bad := range []func(*SeasonPlan){
		func(p *SeasonPlan) { p.ID = 0 },
		func(p *SeasonPlan) { p.Rounds = 0 },
		func(p *SeasonPlan) { p.Battle = 0 },
	} {
		q := p
		bad(&q)
		if _, err := GenerateSeason(q); err == nil {
			t.Errorf("plan accepted: %+v", q)
		}
	}
}

// TestAnnouncements checks messages 2301 and 2401 to the channels of both guilds.
func TestAnnouncements(t *testing.T) {
	rows := []map[string]string{{"me7eDiXs": "9", "1ZF3zLrC": "OUTPOST"}, {"me7eDiXs": "4", "1ZF3zLrC": "OUTPOST"}, {"me7eDiXs": "5", "1ZF3zLrC": "NORMAL"}}
	if l := OutpostLetter(rows, 9); l != 2 {
		t.Errorf("letter = %d", l)
	}
	a := CaptureAnnouncements(1, 2, false, 2)
	if len(a) != 2 || a[0].GuildID != 2 || a[0].Data != `{"action_data":{"announcement":"3:1:0:2"},"action_type":2301}` {
		t.Errorf("capture = %+v", a)
	}
	if b := BossAnnouncements(1); len(b) != 1 || b[0].GuildID != 1 || b[0].Data != `{"action_data":{"announcement":"6:1:0"},"action_type":2301}` {
		t.Errorf("boss = %+v", b)
	}
	s := ScoreAnnouncements(1, 2, 10, 20, 500, 200)
	if len(s) != 2 || s[1].Data != `{"action_data":[{"room_id":10,"room_score":500},{"room_id":20,"room_score":200}],"action_type":2401}` {
		t.Errorf("scores = %+v", s)
	}
	if Publish(a) != 0 {
		t.Error("disabled mode: nothing is published")
	}
}

// TestScoreBattle checks the BCP multiplied by the difficulty.
func TestScoreBattle(t *testing.T) {
	if r := ScoreBattle("BOSS", true, 1000, 1); r.BCP != 501 {
		t.Errorf("×1 = %+v", r)
	}
	if r := ScoreBattle("BOSS", true, 1000, 1.5); r.Base != 600 || r.VictoryBonus != 150 || r.DamageBonus != 2 || r.BCP != 752 {
		t.Errorf("×1,5 = %+v", r)
	}
	if r := ScoreBattle("OUTPOST", true, 0, 2); r.BCP != 400 {
		t.Errorf("outpost ×2 = %+v", r)
	}
}
