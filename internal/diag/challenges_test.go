package diag

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/packets"
)

// challengeFixture: Frontier Hunter event 97 in service, 96 in the table, two rewards of 97 the
// game does not know; guild raids on, with one map.
func challengeFixture(t *testing.T) *fixture {
	e := newFixture(t)
	clock := gme.SystemClock
	gme.SystemClock = func() time.Time { return now }
	t.Cleanup(func() { gme.SystemClock = clock })
	c := cache.New()
	c.Feature().Raid, c.Feature().FrontierHunter = true, true
	init := c.InitializeResp()
	init.Challenge = []packets.ChallengeMst{{ID: 96, DungeonID: 900}, {ID: 97, DungeonID: 901}}
	init.ChallengeMis = []packets.ChallengeMisMst{{ID: 96, MissionID: 5001}, {ID: 97, MissionID: 5002}, {ID: 97, MissionID: 5003}}
	f := reflect.ValueOf(c).Elem().FieldByName("activeChallengeID")
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().SetInt(97)
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	for name, text := range map[string]string{
		"mst/challenge_mst.json":     rowsOf("mQC4s5ka", init.Challenge),
		"mst/chlng_mission_mst.json": rowsOf("5M8jI4cP", init.ChallengeMis),
		"mst/mission_mst.json":       `{"oXeC1Ak9":[]}`,
		"mst/challenge_rank_reward_mst.json": `{"P8V71kbw":[` + strings.Join([]string{
			rankLine("1", "97", "1", "1", "100", "10", "0", "8"), rankLine("2", "97", "1", "1", "1", "4", "20000", "3"),
			rankLine("3", "97", "1", "501", "0", "10", "0", "1"), rankLine("4", "97", "1", "777", "777", "10", "0", "1"),
			rankLine("5", "97", "101", "1", "1", "7", "36700", "1"), rankLine("6", "97", "1", "0", "0", "10", "0", "0")}, ",") + `]}`,
	} {
		write(t, filepath.Join(e.dir, name), text)
	}
	snap := catalog.Build(catalog.Sources{Now: func() time.Time { return now }, Items: []packets.ItemMst{{ID: 20000, Name: "Cure"}},
		Dungeons: []packets.DungeonMst{{DungeonID: 901, Name: "FH_97"}},
		Missions: []packets.MissionMst{{ID: 5002, NameKey: "Uncharted Frontier - Entrance 96", DungeonID: 901}, {ID: 5003, NameKey: "Uncharted Frontier - The End 96", DungeonID: 901}}})
	e.cfg.Catalog = func() *catalog.Snapshot { return snap }
	e.s = New(e.cfg)
	content := &guildraid.Content{}
	content.Raid.Maps = []guildraid.Map{{ID: 801, Name: "Guild Raid Map"}}
	content.Raid.RoundRewards = []guildraid.RoundReward{{MaxRank: 1, Gems: 20}, {MaxRank: 3, Gems: 10}}
	guildraid.SetContent(content)
	guildraid.SetEnabled(true)
	t.Cleanup(func() { guildraid.SetContent(nil); guildraid.SetEnabled(false) })
	return e
}

func rowsOf[T any, P interface {
	*T
	packets.Packet
}](group string, rows []T) string {
	var out []string
	for i := range rows {
		out = append(out, string(packets.Marshal(P(&rows[i]))))
	}
	return `{"` + group + `":[` + strings.Join(out, ",") + `]}`
}

func rankLine(id, event, board, lo, hi, typ, target, n string) string {
	return `{"N1b6SUW4":"` + id + `","c5yZnpB4":"` + event + `","9w5e3ZJB":"` + board + `","u7Ijep5o":"` + lo + `","4BtYr6Eg":"` + hi +
		`","30Kw4WBa":"` + typ + `","TdDHf59J":"` + target + `","wJsB35iH":"` + n + `","37moriMq":"0","WDUyI85C":"line"}`
}

func modeOf(t *testing.T, st ChallengesState, mode string) ModeState {
	t.Helper()
	i := slices.IndexFunc(st.Modes, func(m ModeState) bool { return m.Mode == mode })
	if i < 0 {
		t.Fatalf("mode %s missing: %+v", mode, st)
	}
	return st.Modes[i]
}

func season(t *testing.T, id int32, start int64) guildraid.Season {
	t.Helper()
	p := guildraid.DefaultSeasonPlan()
	p.ID, p.Start = id, start
	s, err := guildraid.GenerateSeason(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestChallengesCheck(t *testing.T) {
	e := challengeFixture(t)
	st := e.s.ChallengesCheck(ctx, now)
	if len(st.Modes) != 7 || len(st.Unchecked) != 0 {
		t.Fatalf("modes = %+v", st)
	}
	hunter := modeOf(t, st, ModeHunter)
	if hunter.State != ModeLive || hunter.Now.ID != "97" || hunter.Now.Name != "Uncharted Frontier 96" || hunter.Next != nil || hunter.Settable != "schedule" {
		t.Errorf("hunter = %+v", hunter)
	}
	if u := find(t, hunter.Points, "hunter.reward_unknown"); u.Facts.Count != 1 || u.Facts.Items[0].ID != "36700" {
		t.Errorf("unknown reward = %+v", u)
	}
	if g := modeOf(t, st, ModeGuildRaid); g.State != ModeNone || len(g.Points) != 0 {
		t.Errorf("guild raids = %+v", g)
	}
	if g := modeOf(t, st, ModeColosseum); g.State != ModeLive || g.Until == 0 || g.Next == nil {
		t.Errorf("colosseum = %+v", g)
	}

	// One season now, two more on top of each other.
	for i, at := range []int64{now.Unix() - 3600, now.Unix() + 30*86400, now.Unix() + 31*86400} {
		if err := guildraid.SaveSeason(ctx, e.d, season(t, int32(i+1), at)); err != nil {
			t.Fatal(err)
		}
	}
	g := modeOf(t, e.s.ChallengesCheck(ctx, now), ModeGuildRaid)
	if g.State != ModeLive || g.Now.ID != "1" || g.Phase != guildraid.PhasePrep || g.Next == nil || g.Next.ID != "2" {
		t.Errorf("season in progress = %+v", g)
	}
	if o := find(t, e.todo().Items, "guildraid.overlap"); o.Facts.ID != "3" || o.Facts.Name != "2" || o.Action.Path != "/guild-raids" {
		t.Errorf("overlap = %+v", o)
	}
	if modeOf(t, e.s.ChallengesCheck(ctx, time.Unix(int64(g.Until)-3600, 0)), ModeGuildRaid).State != ModeEnding {
		t.Error("a season in its last hour is not ending")
	}
	guildraid.SetEnabled(false)
	if off := find(t, e.todo().Items, "guildraid.mode_off"); off.Facts.Count != 3 {
		t.Errorf("mode off = %+v", off)
	}
}

func TestHunterRewards(t *testing.T) {
	e := challengeFixture(t)
	r, err := e.s.HunterRewards(97)
	if err != nil || len(r.Boards) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	total := r.Boards[0]
	if len(total.Tiers) != 3 || len(total.Extra) != 1 {
		t.Fatalf("tiers = %+v", total)
	}
	if first := total.At(1); len(first) != 2 || first[0].Count != 8 || first[1].Name != "Cure" || first[1].Count != 3 {
		t.Errorf("place 1 = %+v", first)
	}
	if got := total.At(300); len(got) != 0 {
		t.Errorf("place 300 = %+v", got)
	}
	if got := total.At(777); len(got) != 1 || got[0].Count != 2 {
		t.Errorf("place 777 = %+v", got)
	}
	if gap := find(t, r.Points, "hunter.places_gap"); gap.Facts.Count != 101 || gap.Facts.Total != 500 {
		t.Errorf("gap = %+v", gap)
	}
	if r, _ := e.s.HunterRewards(12); !slices.Contains(codes(r.Points), "hunter.no_rewards") {
		t.Errorf("no rewards: %+v", r)
	}
	for want, names := range map[string][]string{"": nil, "Alone": {"Alone"}, "First": {"First", "Second"}, "Trial 3": {"Trial A 3", "Trial B 3"}} {
		if got := commonName(names); got != want {
			t.Errorf("commonName(%q) = %q, want %q", names, got, want)
		}
	}
}

func TestHunterReview(t *testing.T) {
	e := challengeFixture(t)
	if _, err := e.s.HunterReview(ctx, HunterPlan{Event: 12}, now); err == nil {
		t.Error("unknown event accepted")
	}
	week := gme.GameWeekAt(now.Unix())
	e.exec("INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, service) VALUES ('P1', $1, 5002, 97, 500), ('P2', $2, 5002, 97, 500);", week, week-1)
	now97, err := e.s.HunterReview(ctx, HunterPlan{Event: 96}, now)
	if err != nil {
		t.Fatal(err)
	}
	if mid := find(t, now97.Points, "hunter.mid_week"); mid.Facts.Count != 1 || now97.Players != 1 {
		t.Errorf("mid-week = %+v", mid)
	}
	if u := find(t, now97.Points, "hunter.unclaimed_weeks"); u.Facts.Count != 1 {
		t.Errorf("unclaimed now = %+v", u)
	}
	// 96 has no fight in the archive: the server would refuse it.
	if !now97.Blocked || find(t, now97.Points, "hunter.event_refused").Facts.Message == "" {
		t.Errorf("refusal missing: %v", codes(now97.Points))
	}
	monday, err := e.s.HunterReview(ctx, HunterPlan{Event: 96, From: gme.GameWeekStart(week + 1)}, now)
	if err != nil || slices.Contains(codes(monday.Points), "hunter.mid_week") {
		t.Errorf("Monday: %v, %v", codes(monday.Points), err)
	}
	if u := find(t, monday.Points, "hunter.unclaimed_weeks"); u.Facts.Count != 2 {
		t.Errorf("unclaimed on Monday = %+v", u)
	}
}

func TestGuildSeasonReview(t *testing.T) {
	e := challengeFixture(t)
	if err := guildraid.SaveSeason(ctx, e.d, season(t, 1, now.Unix()-3600)); err != nil {
		t.Fatal(err)
	}
	start := gme.GameDayStart(gme.GameDayAt(now.Unix())+1) + 18*3600
	r, err := e.s.GuildSeasonReview(ctx, season(t, 2, start), now)
	if err != nil || r.Blocked || r.Map.Name != "Guild Raid Map" || len(r.Matches) != 1 || r.Matches[0].Night || int64(r.Battle) != start+86400+60 {
		t.Fatalf("%+v, %v", r, err)
	}
	if o := find(t, r.Points, "guildraid.overlap"); o.Facts.ID != "1" || o.Facts.Reason != "in_progress" {
		t.Errorf("overlap = %+v", o)
	}
	if len(r.Rewards) != 2 || r.Rewards[1].From != 2 || r.Rewards[1].To != 3 {
		t.Errorf("rewards = %+v", r.Rewards)
	}
	bad := season(t, 1, start+6*3600)
	bad.MapID = 802
	r, _ = e.s.GuildSeasonReview(ctx, bad, now)
	for _, code := range []string{"guildraid.map_unknown", "guildraid.number_taken", "guildraid.night_battles"} {
		find(t, r.Points, code)
	}
	if !r.Blocked {
		t.Error("not blocked")
	}
	r, _ = e.s.GuildSeasonReview(ctx, season(t, 3, now.Unix()-90*86400), now)
	find(t, r.Points, "guildraid.over")
	r, _ = e.s.GuildSeasonReview(ctx, season(t, 3, now.Unix()-60), now)
	find(t, r.Points, "guildraid.started")
}
