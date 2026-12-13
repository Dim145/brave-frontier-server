package forge

// rules.json: reading, rule-by-rule checks, snapshot queries and reloading, on the test
// map (helpers_test.go).

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

const sampleRules = `{"format": 1,
 "squads": [
  {"id": "fire-only", "missions": [11001], "elements": [1], "max_units": 2},
  {"id": "bad id!", "missions": [11001]},
  {"id": "trial-rule", "missions": [11011], "banned_units": [30011], "required_units": [10011], "helper": "own_units"},
  {"id": "fire-only", "missions": [12001]}
 ],
 "unlocks": [
  {"id": "cave-after-forest", "dungeons": [1200], "needs": [11001, 11002]},
  {"id": "banner-after-forest", "gates": [3000], "needs": [11001], "needs_mode": "any"},
  {"id": "self-lock", "missions": [11001], "needs": [11001]},
  {"id": "cat", "areas": [100], "needs": [11001]}
 ],
 "schedules": [
  {"id": "forest2-window", "missions": [11002], "open": "2026-11-01 08:00:00", "close": "2026-11-30 08:00:00",
   "weekly": [{"from": "sat 08:00", "to": "mon 08:00"}]},
  {"id": "bad-week", "missions": [12001], "weekly": [{"from": "sun 25:00", "to": "mon 01:00"}]}
 ]}`

func utc(y int, m time.Month, d, h int) int64 { return time.Date(y, m, d, h, 0, 0, 0, time.UTC).Unix() }

func set(ids ...int32) *util.SortedSet[int32] {
	s := util.NewSortedSet(ids...)
	return &s
}

func parsedSample(t *testing.T) *RulesSnapshot {
	t.Helper()
	p := ParseRules(sampleRules)
	if p.Snapshot == nil {
		t.Fatalf("rejected: %s", p.Error)
	}
	return p.Snapshot
}

func TestParseRules(t *testing.T) {
	resetForge(t, "")
	p := ParseRules(sampleRules)
	if p.Snapshot == nil {
		t.Fatalf("rejected: %s", p.Error)
	}
	s := p.Snapshot
	if len(s.Squads) != 2 || len(s.Unlocks) != 2 || len(s.Schedules) != 1 {
		t.Fatalf("rules: %d squads, %d unlocks, %d windows", len(s.Squads), len(s.Unlocks), len(s.Schedules))
	}
	want := []RuleError{
		{"squads #2", "A rule id must be 1-64 letters, digits, '_', '.' or '-'."},
		{"fire-only", `Another rule already uses the id "fire-only"; ids must be unique.`},
		{"self-lock", "The rule locks quest 11001, which it also needs, so it could never open."},
		{"cat", "Area 100 is a category that holds other areas; put the rule on the areas inside it."},
		{"bad-week", `Weekly span from "sun 25:00" to "mon 01:00" is not "<day> HH:MM" with day mon, tue, wed, thu, fri, sat or sun.`},
	}
	if len(p.RuleErrors) != len(want) {
		t.Fatalf("errors: %+v", p.RuleErrors)
	}
	for i := range want {
		if p.RuleErrors[i] != want[i] {
			t.Errorf("error %d: %+v, want %+v", i, p.RuleErrors[i], want[i])
		}
	}
	trial := s.Squads[1]
	if trial.Helper != HelperOwnUnits || !trial.Banned.Contains(30011) ||
		!slicesEqual(trial.RequiredLines[0].Values(), []int32{10011, 10012, 10013}) {
		t.Errorf("trial rule: %+v", trial)
	}
	cave := s.Unlocks[0]
	if !slicesEqual(cave.Missions.Values(), []int32{12001, 12002}) || !slicesEqual(cave.Dungeons.Values(), []int32{1200}) {
		t.Errorf("extension: %v %v", cave.Missions.Values(), cave.Dungeons.Values())
	}
	if sc := s.Schedules[0]; *sc.Open != utc(2026, 11, 1, 8) || *sc.Close != utc(2026, 11, 30, 8) ||
		sc.Weekly[0] != (WeeklySpan{From: 5*1440 + 480, To: 480}) {
		t.Errorf("window: %+v", sc)
	}

	for _, c := range []struct{ text, want string }{
		{`{"squads":[]}`, `rules.json must say "format": 1.`},
		{`{"format":1,"squads":[{"id":"a","bogus":1}]}`, `rules.json does not read: "bogus" is not a field it takes.`},
		{`{"format":1} x`, `rules.json does not read: syntax_error near "{"format":1} x".`},
		{`{"format":1,"squads":[{"id":"a","missions":["1"]}]}`, `rules.json does not read: parse_number_failure near "rmat":1,"squads":[{"id":"a","missions":["1"]}]}".`},
	} {
		if p := ParseRules(c.text); p.Snapshot != nil || p.Error != c.want {
			t.Errorf("%s :\n got %q\nwant %q", c.text, p.Error, c.want)
		}
	}
}

func slicesEqual(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRulesQueries(t *testing.T) {
	resetForge(t, "")
	s := parsedSample(t)
	wed := utc(2026, 11, 4, 12)
	check := func(got *Refusal, rule, msg string) {
		t.Helper()
		if rule == "" {
			if got != nil {
				t.Errorf("unexpected rejection: %+v", got)
			}
			return
		}
		if got == nil || got.Rule != rule || got.Message != msg {
			t.Errorf("rejection %+v, want %s: %q", got, rule, msg)
		}
	}
	check(s.QuestRefusal(11002, nil, wed), "forest2-window", "This quest is closed right now. It opens again on Sat 7 Nov at 08:00 UTC.")
	check(s.QuestRefusal(11002, nil, utc(2026, 11, 7, 9)), "", "")
	check(s.QuestRefusal(11002, nil, utc(2026, 12, 1, 0)), "forest2-window", "This quest has ended.")
	check(s.QuestRefusal(11002, nil, utc(2026, 10, 25, 12)), "forest2-window", "This quest is closed right now. It opens again on Sun 1 Nov at 08:00 UTC.")
	check(s.QuestRefusal(12001, nil, wed), "cave-after-forest", `This quest is locked. Clear "Forest I" and "Forest II" first.`)
	check(s.QuestRefusal(12002, set(11001), wed), "cave-after-forest", `This quest is locked. Clear "Forest II" first.`)
	check(s.QuestRefusal(12002, set(11001, 11002), wed), "", "")
	check(s.GateRefusal(3000, nil, wed), "banner-after-forest", `This banner opens when you clear "Forest I".`)
	check(s.GateRefusal(3000, set(11001), wed), "", "")

	if !s.HidesTiles() || !s.HidesGates() || !s.GateUnlocks() {
		t.Error("HidesTiles/HidesGates/GateUnlocks")
	}
	if got := s.SquadRulesFor(11001); len(got) != 1 || got[0].ID != "fire-only" {
		t.Errorf("SquadRulesFor: %v", got)
	}
	if len(s.SquadRulesFor(12001)) != 0 {
		t.Error("duplicate rule kept")
	}
	gates := s.HiddenGates(nil, wed)
	if !slicesEqual(gates.Values(), []int32{3000}) {
		t.Errorf("HiddenGates: %v", gates.Values())
	}
	if g := s.HiddenGates(set(11001), wed); !g.Empty() {
		t.Errorf("HiddenGates unlocked: %v", g.Values())
	}
	h := s.HiddenFor(nil, wed)
	if !slicesEqual(h.Missions.Values(), []int32{11002, 12001, 12002}) || !slicesEqual(h.Dungeons.Values(), []int32{1200}) ||
		!slicesEqual(h.Areas.Values(), []int32{120}) {
		t.Errorf("HiddenFor: %v %v %v", h.Missions.Values(), h.Dungeons.Values(), h.Areas.Values())
	}

	rows := `{"VjCY7rX4":"120","x":"1"},{"VjCY7rX4":"110","x":"2"},{"MHx05sXt":"1200"},{"j28VNcUW":"11001"},{"j28VNcUW":"11002"}`
	DropHiddenPermitRows(&rows, &h)
	if want := `{"VjCY7rX4":"110","x":"2"},{"j28VNcUW":"11001"}`; rows != want {
		t.Errorf("DropHiddenPermitRows: %s", rows)
	}
	rail := []packets.GachaCategory{{ID: 1, GachaIDList: "3000,11960"}, {ID: 2, GachaIDList: "3000"}, {ID: 3, GachaIDList: ""}}
	FilterRail(&rail, &gates)
	if len(rail) != 1 || rail[0].ID != 1 || rail[0].GachaIDList != "11960" {
		t.Errorf("FilterRail: %+v", rail)
	}
	list := "3000,abc,,11960"
	if !DropHiddenGates(&list, &gates) || list != "abc,,11960" {
		t.Errorf("DropHiddenGates: %q", list)
	}
	list = "11960"
	if DropHiddenGates(&list, &gates) || list != "11960" {
		t.Error("DropHiddenGates without a hidden gate")
	}

	if got := questList([]int32{11001, 11002, 12001, 12002, 11011}, "and"); got != `"Forest I", "Forest II", "Cave I" and 2 more quests` {
		t.Errorf("questList: %s", got)
	}
	if got := questList([]int32{11001, 11002, 12001, 99}, "or"); got != `"Forest I", "Forest II", "Cave I" or 1 more quest` {
		t.Errorf("questList: %s", got)
	}
	if MissionName(99) != "quest 99" || MissionDungeonType(11011) != 2 {
		t.Error("MissionName / MissionDungeonType")
	}
	if first, last, ok := TrialDeckRange(11011); !ok || first != 0 || last != 2 {
		t.Error("TrialDeckRange")
	}
	if _, _, ok := TrialDeckRange(11001); ok {
		t.Error("TrialDeckRange of a normal quest")
	}
	if _, ok := parseUtc("2026-02-29 00:00:00"); ok {
		t.Error("February 29, 2026")
	}
	if v, ok := parseWeekTime("SAT 08:00"); !ok || v != 5*1440+480 {
		t.Error("parseWeekTime")
	}
}

func TestRulesLive(t *testing.T) {
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	SetGme(GmeHooks{UnixNow: func() int64 { return 1793904534 }})
	path := filepath.Join(dir, "balance", "server", "rules.json")

	// No file at startup (the oracle): no rule, nothing loaded.
	LoadRulesAtBoot()
	if !Rules().Empty() || registry.rules.LoadedAt != 0 || !registry.rules.Engine {
		t.Fatalf("startup without file: %+v", registry.rules)
	}
	writeFile(t, path, sampleRules)
	rulesState.lastCheckMs.Store(-(1 << 62))
	if s := Rules(); len(s.Squads) != 2 {
		t.Fatalf("reload: %d squads", len(s.Squads))
	}
	st := registry.rules
	if st.Squads != 2 || st.Unlocks != 2 || st.Schedules != 1 || len(st.Errors) != 5 || st.LoadedAt != 1793904534 ||
		st.Sha256 != Sha256Hex([]byte(sampleRules)) || st.Error != "" {
		t.Errorf("status: %+v", st)
	}
	// A rejected file keeps the active rules.
	writeFile(t, path, `{"format": 2}`)
	rulesState.lastCheckMs.Store(-(1 << 62))
	if s := Rules(); len(s.Squads) != 2 || registry.rules.Error != `rules.json must say "format": 1.` || registry.rules.Squads != 2 {
		t.Errorf("rejection: %+v", registry.rules)
	}
	// Without a new look (2 s), the file is not reread.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if len(Rules().Squads) != 2 {
		t.Error("reloaded before 2 s")
	}
	rulesState.lastCheckMs.Store(-(1 << 62))
	if !Rules().Empty() || registry.rules.Error != "" || registry.rules.LoadedAt != 1793904534 {
		t.Errorf("file removed: %+v", registry.rules)
	}
}

func TestCheckSquadAndStrength(t *testing.T) {
	resetForge(t, "")
	s := parsedSample(t)
	d := testDB(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	unit := func(id int64, unitID int32, hp, atk, def, rec int64) {
		exec("INSERT INTO user_units(user_unit_id, user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec,"+
			" ext_hp, ext_atk, ext_def, ext_rec) VALUES($1,'u1',$2,1,$3,$4,$5,$6,10,5,3,2);", id, unitID, hp, atk, def, rec)
	}
	unit(1, 10011, 100, 50, 30, 20)  // Burny
	unit(2, 20011, 120, 60, 40, 30)  // Wavy
	unit(3, 30011, 130, 200, 50, 40) // Rocky
	unit(4, 10012, 150, 70, 45, 35)  // Burnoff
	unit(5, 10013, 180, 90, 60, 45)  // Burnout
	deck := func(num, order int32, userUnit int64) {
		exec("INSERT INTO user_decks(user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES('u1',$1,1,$2,1,$3);",
			userUnit, num, order)
	}
	deck(1, 0, 1)
	deck(1, 1, 2)
	deck(2, 0, 1)
	deck(2, 1, 4)
	deck(3, 0, 1)
	deck(3, 1, 4)
	deck(3, 2, 5)
	trial := func(num, order, member int32, userUnit int64) {
		exec("INSERT INTO user_trial_decks(user_id, deck_num, disp_order, member_type, user_unit_id) VALUES('u1',$1,$2,$3,$4);",
			num, order, member, userUnit)
	}
	trial(0, 0, 1, 1)
	trial(0, 1, 1, 2)
	trial(1, 0, 1, 3)
	trial(99, 0, 2, 5)

	id := Identity{GumiUserID: "g1", UserID: "u1"}
	cases := []struct {
		mission, deck int32
		helper        string
		rule, msg     string
	}{
		{11001, 1, "", "fire-only", "Only Fire units can fight in this quest. Change your squad."},
		{11001, 2, "", "", ""},
		{11001, 3, "", "fire-only", "This quest allows at most 2 units in your squad, not counting the helper."},
		{12001, 1, "", "", ""},
		{11011, 1, "12345678", "trial-rule", "In this quest the helper must be one of your own units."},
		{11011, 1, "MYUNIT3", "trial-rule", "Rocky can't be used in this quest. Change your squad."},
		{11011, 1, "", "trial-rule", "Rocky can't be used in this quest. Change your squad. Every trial squad must follow this."},
	}
	for _, c := range cases {
		got, err := CheckSquad(ctx, d, s, id, c.mission, c.deck, c.helper)
		if err != nil {
			t.Fatalf("CheckSquad: %v", err)
		}
		if c.rule == "" {
			if got != nil {
				t.Errorf("%+v: rejection %+v", c, got)
			}
			continue
		}
		if got == nil || got.Rule != c.rule || got.Message != c.msg {
			t.Errorf("%+v: %+v", c, got)
		}
	}

	// ClearsReadStrength: the squad summed up (helper included).
	strength := ClearsReadStrength(ctx, d, id, 11001, 1, "", "", false)
	if want := (Strength{Hp: 240, Atk: 120, Def: 76, Rec: 54, TopRarity: 2, Units: 2}); strength != want {
		t.Errorf("squad 1: %+v", strength)
	}
	strength = ClearsReadStrength(ctx, d, id, 11001, 1, "MYUNIT4", "MYUNIT4", false)
	if want := (Strength{Hp: 400, Atk: 195, Def: 124, Rec: 91, TopRarity: 3, Units: 3}); strength != want {
		t.Errorf("player's helper: %+v", strength)
	}
	// Trial: the strongest of the trial squads; the reserves (member_type 2) wait.
	strength = ClearsReadStrength(ctx, d, id, 11011, 1, "", "", false)
	if want := (Strength{Hp: 140, Atk: 205, Def: 53, Rec: 42, TopRarity: 3, Units: 1}); strength != want {
		t.Errorf("trial: %+v", strength)
	}
	if got := ClearsReadStrength(ctx, d, id, 11001, 1, "", "", true); got != (Strength{}) {
		t.Errorf("imposed squad: %+v", got)
	}
	SetGme(GmeHooks{
		BorrowedHelper: func(id string) bool { return id != "" && id != "0" },
		IsRealPlayer:   func(_ context.Context, _ db.Database, userID string) (bool, error) { return userID == "real", nil },
		LoadPlayerCard: func(_ context.Context, _ db.Database, userID string) (PlayerCard, bool, error) {
			return PlayerCard{UnitID: 20011, BaseHp: 1000, ExtHp: 1, BaseAtk: 500, BaseDef: 400, BaseRec: 300}, true, nil
		},
		HelperLeader: func(_ context.Context, _ db.Database, _ Identity, helperID string) (int32, error) { return 50011, nil },
	})
	strength = ClearsReadStrength(ctx, d, id, 11001, 2, "", "real", false)
	if want := (Strength{Hp: 1001 + 110 + 160, Atk: 500 + 55 + 75, Def: 400 + 33 + 48, Rec: 300 + 22 + 37, TopRarity: 3, Units: 3}); strength != want {
		t.Errorf("helper of a real player: %+v", strength)
	}
	strength = ClearsReadStrength(ctx, d, id, 11001, 2, "", "npc-7", false)
	if want := (Strength{Hp: 6000 + 110 + 160, Atk: 3000 + 55 + 75, Def: 2000 + 33 + 48, Rec: 1500 + 22 + 37, TopRarity: 5, Units: 3}); strength != want {
		t.Errorf("computer helper: %+v", strength)
	}
	if !strings.Contains(kStats, "u.base_hp + u.ext_hp AS hp") {
		t.Error("kStats")
	}
}

// TestHiddenForCategory: a category whose every area is closed leaves the map with them, in
// PermitPlace and in the area table of UserInfo, even with a dungeon of its own (1000): the
// client lists the areas of a category or its dungeons, never both.
func TestHiddenForCategory(t *testing.T) {
	c := resetForge(t, "")
	c.dungeons = append(c.dungeons, packets.DungeonMst{DungeonID: 1000, AreaID: 100, DungeonType: 1})
	p := ParseRules(`{"format": 1, "schedules": [
	 {"id": "forest", "areas": [110], "close": "2026-11-20 00:00:00"}]}`)
	if p.Snapshot == nil {
		t.Fatalf("rejected: %s", p.Error)
	}
	h := p.Snapshot.HiddenFor(nil, utc(2026, 11, 2, 0))
	if !h.Areas.Empty() {
		t.Errorf("open: %v", h.Areas.Values())
	}
	h = p.Snapshot.HiddenFor(nil, utc(2026, 11, 21, 0))
	if !slicesEqual(h.Areas.Values(), []int32{100, 110}) || !slicesEqual(h.Dungeons.Values(), []int32{1100, 1101}) {
		t.Errorf("closed: %v %v", h.Areas.Values(), h.Dungeons.Values())
	}
	rows := `{"VjCY7rX4":"100"},{"VjCY7rX4":"110"},{"VjCY7rX4":"120"},{"MHx05sXt":"1100"}`
	DropHiddenPermitRows(&rows, &h)
	if rows != `{"VjCY7rX4":"120"}` {
		t.Errorf("rows: %s", rows)
	}
	table := []packets.AreaMst{{AreaID: 100}, {AreaID: 110}, {AreaID: 120}, {AreaID: 130}}
	kept := DropHiddenAreas(table, &h)
	if len(kept) != 2 || kept[0].AreaID != 120 || kept[1].AreaID != 130 || len(table) != 4 {
		t.Errorf("area table: %v (source %v)", kept, table)
	}
	var none Hidden
	if same := DropHiddenAreas(table, &none); len(same) != 4 {
		t.Errorf("nothing hidden: %v", same)
	}
}
