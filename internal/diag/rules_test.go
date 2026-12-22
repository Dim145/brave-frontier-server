package diag

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/catalog"
	"bfserver/internal/overlay"
)

// Each state and each problem of a rule, on the real map: `now` is a Friday, 08:00 UTC.
func TestRulesCheck(t *testing.T) {
	prev := cache.Instance()
	cache.SetInstance(cachetest.Load(t).Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	e := newFixture(t)
	snap := catalog.Build(catalog.ServerSources())
	e.s.cfg.Catalog = func() *catalog.Snapshot { return snap }
	var ids []string // dungeons of different areas
	area := int32(0)
	for _, d := range snap.Dungeons() {
		if d.Area != area && d.Area != 0 && len(d.Missions) > 0 {
			ids, area = append(ids, itoa(d.ID)), d.Area
		}
	}
	if len(ids) < 10 {
		t.Skip("not enough dungeons")
	}
	day := catalog.VortexSources{}
	n, _ := parseID(ids[9])
	day.Day[0] = []int32{n} // Monday only
	e.s.cfg.Mission = func() catalog.MissionLive {
		return catalog.MissionLive{Vortex: func() catalog.VortexSources { return day }}
	}

	if r, err := e.s.RulesCheck(ctx, now); err != nil || len(r.Rules) != 0 || r.Problems != 0 {
		t.Fatalf("no rule: %+v %v", r, err)
	}
	rules := func(text string) { write(t, filepath.Join(e.root, "server/rules.json"), text) }
	rules(`{"format":1,"schedules":[
	 {"id":"live","dungeons":[` + ids[0] + `],"weekly":[{"from":"sat 18:00","to":"sat 22:00"}]},
	 {"id":"coming","dungeons":[` + ids[1] + `],"open":"2027-01-20 00:00:00","close":"2027-01-27 00:00:00"},
	 {"id":"ending","dungeons":[` + ids[2] + `],"close":"2027-01-16 00:00:00"},
	 {"id":"over","dungeons":[` + ids[3] + `],"close":"2027-01-10 00:00:00"},
	 {"id":"ghost","dungeons":[999999999]},
	 {"id":"backwards","dungeons":[` + ids[4] + `],"open":"2027-02-01 00:00:00","close":"2027-01-01 00:00:00"},
	 {"id":"hollow","dungeons":[` + ids[5] + `],"open":"2027-01-18 00:00:00","close":"2027-01-20 00:00:00","weekly":[{"from":"sat 18:00","to":"sat 22:00"}]},
	 {"id":"hours","dungeons":[` + ids[6] + `],"daily":[{"from":"18:00","to":"22:00"}]},
	 {"id":"all-along","dungeons":[` + ids[6] + `]},
	 {"id":"wrong-day","dungeons":[` + ids[9] + `],"weekly":[{"from":"sat 00:00","to":"sun 00:00"}]},
	 {"id":"then","dungeons":[` + ids[7] + `],"open":"2027-01-15 00:00:00","close":"2027-02-01 00:00:00"},
	 {"id":"after","dungeons":[` + ids[7] + `],"open":"2027-02-01 00:00:00"}]}`)
	r, err := e.s.RulesCheck(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{"live": {RuleLive, ""}, "coming": {RuleScheduled, ""}, "ending": {RuleEnding, ""}, "over": {RuleEnded, "rules.closed_for_good"},
		"ghost": {RuleFix, "rules.target_missing"}, "backwards": {RuleFix, "rules.dropped"}, "hollow": {RuleFix, "rules.never_opens"},
		"hours": {RuleFix, "rules.contradiction"}, "all-along": {RuleLive, ""}, "wrong-day": {RuleFix, "rules.never_opens"}, "then": {RuleLive, ""}, "after": {RuleScheduled, ""}}
	if len(r.Rules) != len(want) || r.Problems != 5 {
		t.Errorf("%d rules, %d problems", len(r.Rules), r.Problems)
	}
	for _, x := range r.Rules {
		if got := strings.Join(codes(x.Findings), " "); x.State != want[x.ID][0] || got != want[x.ID][1] {
			t.Errorf("%s: %s %q, wanted %v", x.ID, x.State, got, want[x.ID])
		}
		if len(x.On) != 1 || (x.On[0].Name == "") != (x.ID == "ghost") {
			t.Errorf("%s: on %+v", x.ID, x.On)
		}
	}
	reasons := map[string]string{}
	for _, x := range r.Rules {
		for _, f := range x.Findings {
			reasons[x.ID] = f.Facts.Reason
		}
	}
	if reasons["hollow"] != "own_hours" || reasons["wrong-day"] != LevelDay {
		t.Errorf("reasons: %v", reasons)
	}

	// The queue tells the five, not what is only good to know.
	var told []string
	for _, f := range e.s.Todo(ctx, now, TodoOptions{}).Items {
		if strings.HasPrefix(f.Code, "rules.") {
			told = append(told, f.Facts.ID)
		}
	}
	if len(told) != 5 || told[0] != "ghost" && told[0] != "backwards" {
		t.Errorf("todo: %v", told)
	}

	rules(`{"format":7}`)
	if r, err = e.s.RulesCheck(ctx, now); err != nil && !errors.Is(err, ErrInput) || err == nil && r.Rejected == "" && len(r.Rules) > 0 {
		t.Errorf("rejected file: %+v %v", r, err)
	}
	// A file that cannot be read: an error, not the verdict of the server on the file.
	p := filepath.Join(e.root, "server/rules.json")
	if err := errors.Join(os.Remove(p), os.Mkdir(p, 0o755)); err != nil {
		t.Fatal(err)
	}
	if r, err = e.s.RulesCheck(ctx, now); err == nil || r.Rejected != "" {
		t.Errorf("unreadable file: %+v %v", r, err)
	}
	if got := e.s.Todo(ctx, now, TodoOptions{}).Unchecked; !slices.ContainsFunc(got, func(u Unchecked) bool { return u.Check == "rules" }) {
		t.Errorf("unreadable file: %v", got)
	}
	e.s.cfg.Overlay = func() *overlay.Service { return nil }
	if _, err = e.s.RulesCheck(ctx, now); !errors.Is(err, ErrInput) {
		t.Errorf("without overlay: %v", err)
	}
}

func parseID(s string) (n int32, ok bool) {
	for _, c := range s {
		n = n*10 + int32(c-'0')
	}
	return n, s != ""
}

// The batch says what the single question says, and is quicker on a page of missions.
func TestOpeningsExplain(t *testing.T) {
	prev := cache.Instance()
	cache.SetInstance(cachetest.Load(t).Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	e := newFixture(t)
	snap := catalog.Build(catalog.ServerSources())
	e.s.cfg.Catalog = func() *catalog.Snapshot { return snap }
	e.s.cfg.Mission = catalog.ServerMissionLive
	var subs []Subject
	for i, m := range snap.Missions() {
		if i%40 == 0 && len(subs) < 60 {
			subs = append(subs, Subject{Kind: SubjectMission, ID: m.ID})
		}
	}
	start := time.Now()
	all, err := e.s.OpeningsExplain(ctx, subs, now)
	if err != nil || len(all) != len(subs) {
		t.Fatalf("%d %v", len(all), err)
	}
	batch := time.Since(start)
	start = time.Now()
	for i, sub := range subs {
		one, err := e.s.OpeningExplain(ctx, sub, now, nil)
		if err != nil || !reflect.DeepEqual(one, all[i]) {
			t.Fatalf("%+v: %v\n%+v\n%+v", sub, err, one, all[i])
		}
	}
	t.Logf("%d missions: %v at once, %v one by one", len(subs), batch, time.Since(start))
	if _, err := e.s.OpeningsExplain(ctx, []Subject{{Kind: SubjectMission, ID: 999999999}}, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown mission: %v", err)
	}
}

func TestMissionClears(t *testing.T) {
	e := newFixture(t)
	for i, p := range []string{"P1", "P2", "P3"} {
		e.exec("INSERT INTO user_campaign_missions (user_id, mission_id, state, clear_count, last_cleared_at) VALUES ($1, '1', $2, $3, $4);", p, min(i+1, 2), i+1, 1000+i)
	}
	c, err := e.s.MissionClears(ctx, 1, 1)
	if err != nil || c.Players != 2 || c.Clears != 5 || len(c.Last) != 1 || c.Last[0].ID != "P3" || c.Last[0].Username != "Name P3" || c.Last[0].LastAt != 1002 {
		t.Errorf("%+v %v", c, err)
	}
	if _, err := e.s.MissionClears(ctx, 77, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown mission: %v", err)
	}
}
