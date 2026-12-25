package forge

// forgeStatus.php, starter.json, tuning.json, capture.json, S2ChOKo6 and the difficulty
// log (forgeClears.php).

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/packets"
)

// oracleStatus is the oracle's forgeStatus.php (balance_root "./balance", directory
// absent), recorded on 2026-11-07.
const oracleStatus = `{"archive":{},"balance_root":true,"booted_at":1793904534,"format":1,"mst":{},` +
	`"rules":{"counts":{"schedules":0,"squads":0,"unlocks":0},"error":null,"errors":[],"loaded_at":null,"present":false,"sha256":null},` +
	`"server_commit":"unknown","starter":{"applied":false,"engine":true,"error":null,"loaded_at":1793904534,` +
	`"pack":{"gems":5,"items":[{"count":3,"id":20000}],"karma":0,"units":[],"zel":10000},"present":false,"sha256":null}}`

// bootLikeOracle replays the forge steps of GimuServer::initAndStart.
func bootLikeOracle(t *testing.T, bootedAt int64) {
	t.Helper()
	FinishMstLoads()
	ReportUnusedMstOverlays()
	ReportUnusedArchiveOverlays()
	LoadRulesAtBoot()
	LoadStarterAtBoot()
	ClearsLoadAtBoot()
	SetBootInfo(BalanceRoot(), bootedAt)
}

func TestStatusDefaultsLikeOracle(t *testing.T) {
	t.Setenv("BF_SERVER_COMMIT", "")
	t.Setenv("BF_FORGE_CLEARS_FILE", filepath.Join(t.TempDir(), "forge-clears.jsonl"))
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	SetGme(GmeHooks{UnixNow: func() int64 { return 1793904534 }})
	bootLikeOracle(t, 1793904534)
	if got := StatusJSON(); got != oracleStatus {
		t.Errorf("forgeStatus.php :\n got %s\nwant %s", got, oracleStatus)
	}
	// The oracle's record, if it is there (data/, ignored by git): same bytes apart from
	// the timestamps.
	if b, err := os.ReadFile(filepath.Join(repoRoot(), "data", "oracle", "forge", "forgeStatus.json")); err == nil {
		norm := regexp.MustCompile(`"(booted_at|loaded_at)":\d+`)
		if a, o := norm.ReplaceAllString(StatusJSON(), `"$1":T`), norm.ReplaceAllString(string(b), `"$1":T`); a != o {
			t.Errorf("oracle reading:\n got %s\nwant %s", a, o)
		}
	}
	// Without a balance root: balance_root false, default pack.
	resetForge(t, "")
	SetGme(GmeHooks{UnixNow: func() int64 { return 5 }})
	bootLikeOracle(t, 7)
	got := StatusJSON()
	if !strings.Contains(got, `"balance_root":false,"booted_at":7`) || !strings.Contains(got, `"loaded_at":5,"pack":{"gems":5`) {
		t.Errorf("no root: %s", got)
	}
	if p := GetStarterPack(); p.Gems != 5 || p.Zel != 10000 || p.Karma != 0 || len(p.Items) != 1 ||
		p.Items[0] != (StarterItem{ID: 20000, Count: 3}) || len(p.Units) != 0 {
		t.Errorf("default pack: %+v", p)
	}
	t.Setenv("BF_SERVER_COMMIT", "abc123")
	if !strings.Contains(StatusJSON(), `"server_commit":"abc123"`) {
		t.Error("BF_SERVER_COMMIT")
	}
}

func TestStarterPack(t *testing.T) {
	resetForge(t, "")
	unitKnown := func(id int32) bool { return id == 10011 }
	itemKnown := func(id int32) bool { return id == 20000 || id == 22400 }
	ok := ParseStarter(`{"format": 1, "gems": 50, "zel": 0, "karma": 300,
		"items": [{"id": 22400, "count": 2}], "units": [{"id": 10011}, {"id": 10011}]}`, unitKnown, itemKnown)
	if ok.Pack == nil || ok.Pack.Gems != 50 || ok.Pack.Karma != 300 || len(ok.Pack.Items) != 1 ||
		ok.Pack.Items[0] != (StarterItem{22400, 2}) || len(ok.Pack.Units) != 2 {
		t.Fatalf("pack: %+v %s", ok.Pack, ok.Error)
	}
	for _, c := range []struct{ text, want string }{
		{`{"format":1,"gems":1,"zel":0,"karma":0,"items":[]}`, `starter.json does not read: "units" is missing.`},
		{`{"format":1,"gems":1,"zel":0,"karma":0,"items":[{"id":20000}],"units":[]}`, `starter.json does not read: "count" is missing.`},
		{`{"format":1,"gems":1,"zel":0,"karma":0,"items":[],"units":[],"bogus":2}`, `starter.json does not read: "bogus" is not a field it takes.`},
		{`{"format":2,"gems":1,"zel":0,"karma":0,"items":[],"units":[]}`, `starter.json must say "format": 1.`},
		{`{"format":1,"gems":10000,"zel":0,"karma":0,"items":[],"units":[]}`, "The starter gems must be from 0 to 9,999."},
		{`{"format":1,"gems":0,"zel":-1,"karma":0,"items":[],"units":[]}`, "The starter zel must be from 0 to 99,999,999."},
		{`{"format":1,"gems":0,"zel":0,"karma":0,"items":[{"id":1,"count":1}],"units":[]}`, "Item 1 is not in the game."},
		{`{"format":1,"gems":0,"zel":0,"karma":0,"items":[{"id":20000,"count":1},{"id":20000,"count":1}],"units":[]}`,
			"Item 20000 is listed twice; give one line a bigger count."},
		{`{"format":1,"gems":0,"zel":0,"karma":0,"items":[{"id":20000,"count":1000}],"units":[]}`, "Item 20000 must count from 1 to 999."},
		{`{"format":1,"gems":0,"zel":0,"karma":0,"items":[],"units":[{"id":4294967296}]}`, "Unit 4294967296 is not one the game server can give."},
		{`{"format":1,"gems":0,"zel":0,"karma":0,"items":[],"units":[]}`, "The starter pack gives nothing; the tutorial's last dialog promises gifts."},
	} {
		if p := ParseStarter(c.text, unitKnown, itemKnown); p.Pack != nil || p.Error != c.want {
			t.Errorf("%s :\n got %q\nwant %q", c.text, p.Error, c.want)
		}
	}

	// The file at work: taken, then rejected (defaults), with the status report.
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	SetGme(GmeHooks{UnixNow: func() int64 { return 42 }})
	path := filepath.Join(dir, "balance", "server", "starter.json")
	text := `{"format":1,"gems":1,"zel":2,"karma":3,"items":[{"id":20000,"count":4}],"units":[{"id":10011}]}`
	writeFile(t, path, text)
	if p := GetStarterPack(); p.Gems != 1 || p.Zel != 2 || p.Karma != 3 || len(p.Units) != 1 {
		t.Errorf("pack of the file: %+v", p)
	}
	st := registry.starter
	if !st.Engine || !st.Present || !st.Applied || st.Sha256 != Sha256Hex([]byte(text)) || st.LoadedAt != 42 || st.Error != "" {
		t.Errorf("status: %+v", st)
	}
	writeFile(t, path, `{"format":1,"gems":1,"zel":2,"karma":3,"items":[],"units":[{"id":30011}]}`)
	if p := GetStarterPack(); p.Gems != 5 || p.Zel != 10000 {
		t.Errorf("rejection: %+v", p)
	}
	if st := registry.starter; st.Applied || st.Error != "Unit 30011 is not one the game server can give." || st.Gems != 5 {
		t.Errorf("rejected summary: %+v", st)
	}
}

func TestTuning(t *testing.T) {
	resetForge(t, "")
	if tu := GetTuning(); tu.FusionSpChancePct != 20 || tu.FusionSpChancePerStarPct != 1 || !tu.DupEvoEnabled ||
		tu.CaptureFloorPct != 40 || tu.BossDropMeritPct != nil {
		t.Errorf("defaults: %+v", tu)
	}
	if h := ArchiveHooks().Tuning(); h.CaptureFloorPct != 40 || h.BossDropMeritPct != nil {
		t.Errorf("archive hook: %+v", h)
	}
	var tu Tuning
	if why := parseTuning(`{"fusion_sp_chance_pct": 35.5, "dup_evo_enabled": 0, "capture_floor_pct": 25,
		"boss_drop_pct_r5": 12, "boss_drop_merit_pct": 80, "newer_key": [1, {"x": 2}]}`, &tu); why != "" {
		t.Fatal(why)
	}
	if tu.FusionSpChancePct != 35.5 || tu.DupEvoEnabled || tu.CaptureFloorPct != 25 || *tu.BossDropPct[5] != 12 ||
		tu.BossDropPct[4] != nil || *tu.BossDropMeritPct != 80 || tu.FusionSpChancePerStarPct != 1 {
		t.Errorf("values: %+v", tu)
	}
	for _, c := range []struct{ text, want string }{
		{`{"fusion_sp_chance_pct": 101}`, "fusion_sp_chance_pct must be from 0 to 100"},
		{`{"dup_evo_enabled": 2}`, "dup_evo_enabled must be 0 or 1"},
		{`{"capture_floor_pct": 2.5}`, "capture_floor_pct must be a whole number from 0 to 100"},
		{`{"boss_drop_pct_r8": -1}`, "boss_drop_pct_r8 must be a whole number from 0 to 100"},
	} {
		before := tu
		if why := parseTuning(c.text, &tu); why != c.want || tu.CaptureFloorPct != before.CaptureFloorPct {
			t.Errorf("%s: %q", c.text, why)
		}
	}
	if why := parseTuning(`{"capture_floor_pct": "40"}`, &tu); !strings.HasPrefix(why, "not valid JSON: ") {
		t.Errorf("type: %q", why)
	}

	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	path := filepath.Join(dir, "balance", "server", "tuning.json")
	writeFile(t, path, `{"capture_floor_pct": 60}`)
	if GetTuning().CaptureFloorPct != 60 {
		t.Error("tuning.json taken")
	}
	writeFile(t, path, `{"capture_floor_pct": 600}`)
	if GetTuning().CaptureFloorPct != 60 {
		t.Error("rejected value: the last good values remain")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if GetTuning().CaptureFloorPct != 40 {
		t.Error("file removed: defaults")
	}
}

func monster(unit, drop, chance uint32) packets.BattleMonster {
	return packets.BattleMonster{UnitID: packets.U32Int(unit), UnitDropID: packets.U32Int(drop),
		UnitDropChance: packets.U32Int(chance)}
}

func TestCaptureRules(t *testing.T) {
	resetForge(t, "")
	var rules CaptureRules
	text := `{"units": {"100": {"enabled": true}, "200": {"rate": 25}, "301": {"enabled": false}, "400": {"rate": 10},
		"500": {"enabled": true, "rate": 70}}, "missions": {"9": {"200": {"rate": 50}}}, "comment": "ignored"}`
	if why := parseCapture(text, &rules); why != "" {
		t.Fatal(why)
	}
	record := func(id uint32) packets.MissionRecord {
		return packets.MissionRecord{ID: packets.U32Int(id), Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{
			monster(100, 0, 0), monster(200, 200, 30), monster(300, 301, 10), monster(400, 0, 0), monster(500, 0, 0), monster(600, 0, 0),
		}}}}
	}
	capturable := func(unit uint32) bool { return unit != 500 }
	r := record(8)
	if n := ApplyCaptureRules(&r, &rules, capturable, false); n != 3 {
		t.Errorf("changed: %d", n)
	}
	got := r.Stages[0].BattleMonsters
	if got[0].UnitDropID != 100 || got[0].UnitDropChance != 40 || got[0].UnitDropLevel != 1 {
		t.Errorf("enabled: %+v", got[0])
	}
	if got[1].UnitDropChance != 25 || got[2].UnitDropChance != 0 || got[3].UnitDropID != 0 || got[4].UnitDropID != 0 {
		t.Errorf("rules: %+v", got)
	}
	r = record(9)
	ApplyCaptureRules(&r, &rules, capturable, false)
	if r.Stages[0].BattleMonsters[1].UnitDropChance != 50 {
		t.Error("quest rule")
	}
	r = record(1)
	if ApplyCaptureRules(&r, &rules, capturable, false) != 0 {
		t.Error("tutorial touched")
	}
	for _, c := range []struct{ text, want string }{
		{`{"units": {"abc": {"rate": 1}}}`, `units: "abc" is not a unit id`},
		{`{"units": {"0": {"rate": 1}}}`, `units: "0" is not a unit id`},
		{`{"units": {"7": {}}}`, `unit 7 needs "enabled" or "rate"`},
		{`{"units": {"7": {"rate": 100.5}}}`, "unit 7 rate must be a whole number from 0 to 100"},
		{`{"missions": {"x": {}}}`, `missions: "x" is not a mission id`},
		{`{"missions": {"9": {"y": {"rate": 1}}}}`, `mission 9: "y" is not a unit id`},
	} {
		var out CaptureRules
		if why := parseCapture(c.text, &out); why != c.want {
			t.Errorf("%s: %q", c.text, why)
		}
	}
	// Without a file: no rule.
	if rules := GetCaptureRules(); len(rules.Units) != 0 || len(rules.Missions) != 0 {
		t.Error("rules without file")
	}
}

// X39: a capture that a mission guarantees until the player's first clear.
func TestFirstClearCaptures(t *testing.T) {
	resetForge(t, "")
	var rules CaptureRules
	text := `{"units": {"300": {"rate": 5}}, "missions": {"9": {"100": {"rate": 0, "first_clear": true}, "200": {"first_clear": true},
		"300": {"first_clear": false, "rate": 7}, "500": {"first_clear": true}, "600": {"enabled": false, "first_clear": true}},
		"1": {"100": {"first_clear": true}}}}`
	if why := parseCapture(text, &rules); why != "" {
		t.Fatal(why)
	}
	capturable := func(unit uint32) bool { return unit != 500 }
	// serve plays MissionStart for a player who has cleared the mission or not.
	serve := func(mission uint32, cleared bool) ([]packets.BattleMonster, int) {
		r := packets.MissionRecord{ID: packets.U32Int(mission), Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{
			monster(100, 0, 0), monster(900, 200, 30), monster(300, 300, 30), monster(500, 0, 0), monster(600, 600, 50), monster(100, 100, 40),
		}}}}
		ApplyCaptureRules(&r, &rules, capturable, true)
		sure := 0
		if !cleared {
			sure = ApplyFirstClearCaptures(&r, &rules, capturable)
		}
		return r.Stages[0].BattleMonsters, sure
	}
	chances := func(list []packets.BattleMonster) (out [6][2]uint32) {
		for i, m := range list {
			out[i] = [2]uint32{uint32(m.UnitDropID), uint32(m.UnitDropChance)}
		}
		return out
	}
	list, sure := serve(9, false)
	if want := [6][2]uint32{{100, 100}, {200, 100}, {300, 7}, {0, 0}, {600, 100}, {100, 100}}; chances(list) != want || sure != 4 {
		t.Errorf("before the first clear: %v, %d guaranteed", chances(list), sure)
	}
	if list[0].UnitDropLevel != 1 {
		t.Errorf("level of an added capture: %d", list[0].UnitDropLevel)
	}
	// Afterwards the rest of the rule: rate 0, the battle's own chance, forbidden.
	list, _ = serve(9, true)
	if want := [6][2]uint32{{0, 0}, {200, 30}, {300, 7}, {0, 0}, {600, 0}, {100, 0}}; chances(list) != want {
		t.Errorf("after the first clear: %v", chances(list))
	}
	// Another mission, and the tutorial, which no rule touches.
	if _, sure = serve(8, false); sure != 0 {
		t.Errorf("another mission: %d guaranteed", sure)
	}
	if _, sure = serve(1, false); sure != 0 || rules.FirstClear(1, 100) {
		t.Errorf("tutorial: %d guaranteed", sure)
	}
	if !rules.FirstClear(9, 100) || rules.FirstClear(9, 300) || rules.FirstClear(8, 100) {
		t.Error("FirstClear")
	}
	for _, c := range []struct{ text, want string }{
		{`{"units": {"7": {"first_clear": true}}}`, `unit 7: "first_clear" only goes in a mission's rule`},
		{`{"missions": {"9": {"7": {"first_clear": false}}}}`, `mission 9 unit 7 needs "enabled" or "rate"`},
	} {
		var out CaptureRules
		if why := parseCapture(c.text, &out); why != c.want {
			t.Errorf("%s: %q", c.text, why)
		}
	}
}

func TestRepeatRewards(t *testing.T) {
	resetForge(t, "")
	SetGme(GmeHooks{ExtraSkillFromParam: func(packed string) int32 {
		if strings.HasSuffix(packed, ":1030000") {
			return 1030000
		}
		return 0
	}})
	got := ParseClearRewards("3:0:500:0:0,6:50792:1:0:0:1030000,bad,0:1:1:0:0,5:22400:3:0:0,daily:2")
	want := []ClearReward{{3, "", 500, 0}, {6, "50792", 1, 1030000}, {5, "22400", 3, 0}}
	if len(got) != len(want) {
		t.Fatalf("rewards: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("reward %d: %+v", i, got[i])
		}
	}
	if r, ok := ParseRepeatRewards("daily:3,3:0:100:0:0"); !ok || r.DailyLimit != 3 || len(r.Rewards) != 1 {
		t.Errorf("daily: %+v", r)
	}
	for _, raw := range []string{"daily:0,3:0:1:0:0", "daily:2", "daily:x,3:0:1:0:0", "bad"} {
		if _, ok := ParseRepeatRewards(raw); ok {
			t.Errorf("%q accepted", raw)
		}
	}
	NoteRepeatRewards(11001, "daily:2,6:50792:1:0:0:1030000")
	NoteRepeatRewards(11002, "")
	NoteRepeatRewards(11003, "daily:0,3:0:1:0:0")
	if r := GetRepeatRewards(11001); r == nil || r.DailyLimit != 2 || r.Rewards[0].ExtraSkill != 1030000 {
		t.Errorf("registry: %+v", r)
	}
	if GetRepeatRewards(11002) != nil || GetRepeatRewards(11003) != nil {
		t.Error("empty or invalid list kept")
	}
	// The cache hook records the S2ChOKo6 at startup.
	CacheHooks().NoteRepeatRewards(12001, "3:0:7:0:0")
	if r := GetRepeatRewards(12001); r == nil || r.Rewards[0].Amount != 7 {
		t.Error("cache hook")
	}
	var _ cache.ForgeHooks = CacheHooks()
	var _ archive.ForgeHooks = ArchiveHooks()
	if KRepeatClearShop != "repeat-clear" {
		t.Error("KRepeatClearShop")
	}
}

const sampleClears = `{"format":1,"missions":{"11001":{"abandons":1,"clear_seconds_median":null,"clear_seconds_p90":null,` +
	`"clear_turns_median":null,"clears":0,"fails":1,"last":2000,"runs":2,"samples":2,"since":1000,"squad_atk_median":115,` +
	`"squad_hp_median":230,"top_rarity":{"2":1}},"12001":{"abandons":0,"clear_seconds_median":83,"clear_seconds_p90":83,` +
	`"clear_turns_median":12,"clears":1,"fails":0,"last":2000,"runs":1,"samples":1,"since":2000,"squad_atk_median":250,` +
	`"squad_hp_median":500,"top_rarity":{"3":1}}},"runs":3,"samples_per_quest":1000,"since":1000}`

func TestClearLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forge-clears.jsonl")
	t.Setenv("BF_FORGE_CLEARS_FILE", path)
	resetForge(t, "")
	if got := ClearsAggregatesJSON(); got != `{"format":1,"missions":{},"runs":0,"samples_per_quest":1000,"since":null}` {
		t.Errorf("empty: %s", got)
	}
	now := int64(1000)
	clearsNow = func() int64 { return now }
	start := time.Unix(1_000_000, 0)
	steady := start
	clearsSteady = func() time.Time { return steady }
	t.Cleanup(func() {
		clearsNow = func() int64 { return time.Now().Unix() }
		clearsSteady = time.Now
	})

	s1 := Strength{Hp: 230, Atk: 115, Def: 73, Rec: 52, TopRarity: 2, Units: 2}
	s2 := Strength{Hp: 500, Atk: 250, Def: 100, Rec: 80, TopRarity: 3, Units: 3}
	ClearsStarted("u1", 11001, 7, s1)
	ClearsStarted("u1", 11001, 7, s1) // same battle sent again
	ClearsStarted("u1", 12001, 8, s2) // the previous one is abandoned
	now = 2000
	steady = start.Add(83*time.Second + 900*time.Millisecond)
	ClearsEnded("u1", 12001, 8, 2, 12)
	ClearsEnded("u2", 11001, 1, 3, -4) // no open run
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantLines := `{"atk":115,"def":73,"hp":230,"m":11001,"n":2,"r":"abandon","rar":2,"rec":52,"t":1000}` + "\n" +
		`{"atk":250,"def":100,"hp":500,"m":12001,"n":3,"r":"clear","rar":3,"rec":80,"s":83,"t":2000,"turns":12}` + "\n" +
		`{"m":11001,"r":"fail","st":3,"t":2000}` + "\n"
	if string(b) != wantLines {
		t.Errorf("log:\n%s", b)
	}
	if got := ClearsAggregatesJSON(); got != sampleClears {
		t.Errorf("aggregates:\n got %s\nwant %s", got, sampleClears)
	}

	// At startup: the aggregates reread from both files; an unreadable line is skipped.
	writeFile(t, path+".1", "not json\n\n")
	resetForge(t, "")
	ClearsLoadAtBoot()
	if got := ClearsAggregatesJSON(); got != sampleClears || clearsState.skippedLines != 1 {
		t.Errorf("reloaded:\n%s (%d lines skipped)", got, clearsState.skippedLines)
	}

	// Rotation beyond the cap.
	kClearsMaxBytes = int64(len(wantLines)) + 10
	t.Cleanup(func() { kClearsMaxBytes = 8 << 20 })
	ClearsEnded("u3", 12002, 1, -1, 5)
	if rotated, _ := os.ReadFile(path + ".1"); string(rotated) != wantLines {
		t.Errorf("rotated file: %q", rotated)
	}
	if cur, _ := os.ReadFile(path); string(cur) != `{"m":12002,"r":"clear","t":2000,"turns":5}`+"\n" {
		t.Errorf("new file: %q", cur)
	}

	if got := compactJSON(median([]int64{1, 2})); got != "1.5" {
		t.Errorf("even median: %s", got)
	}
	if got := compactJSON(p90([]int64{5, 1, 9, 3, 7, 2, 8, 4, 6, 10, 11})); got != "10" {
		t.Errorf("p90: %s", got)
	}
}

// TestClearLogAgainstOracle checks the oracle's log and its forgeClears.php page,
// recorded together in data/oracle/forge (skipped without them).
func TestClearLogAgainstOracle(t *testing.T) {
	dir := filepath.Join(repoRoot(), "data", "oracle", "forge")
	log, err := os.ReadFile(filepath.Join(dir, "forge-clears.jsonl"))
	if err != nil {
		t.Skip("data/oracle/forge missing")
	}
	want, err := os.ReadFile(filepath.Join(dir, "forgeClears.json"))
	if err != nil {
		t.Skip("data/oracle/forge/forgeClears.json missing")
	}
	path := filepath.Join(t.TempDir(), "forge-clears.jsonl")
	writeFile(t, path, string(log))
	t.Setenv("BF_FORGE_CLEARS_FILE", path)
	resetForge(t, "")
	ClearsLoadAtBoot()
	if got := ClearsAggregatesJSON(); got != string(want) {
		t.Errorf("forgeClears.php :\n got %s\nwant %s", got, want)
	}
}

// TestRepeatClearDailyCapOnSQLite checks the "daily:N" cap counted in
// user_exchange_purchases (shop KRepeatClearShop) of a fresh and migrated database,
// with the MissionEnd query (Mission.cpp).
func TestRepeatClearDailyCapOnSQLite(t *testing.T) {
	resetForge(t, "")
	NoteRepeatRewards(11001, "daily:2,3:0:500:0:0")
	repeat := GetRepeatRewards(11001)
	if repeat == nil || repeat.DailyLimit != 2 {
		t.Fatalf("list: %+v", repeat)
	}
	d := testDB(t)
	paid := func(day string) bool {
		t.Helper()
		rows, err := d.Exec(t.Context(),
			"INSERT INTO user_exchange_purchases(user_id,shop,offer_id,count)"+
				" VALUES($1,'"+KRepeatClearShop+"',$2,1)"+
				" ON CONFLICT(user_id,shop,offer_id) DO UPDATE SET count = count + 1 WHERE count < $3"+
				" RETURNING count;",
			"u1", "11001@d"+day, repeat.DailyLimit)
		if err != nil {
			t.Fatal(err)
		}
		return !rows.Empty()
	}
	// Two purchases allowed on the same day, not a third; the next day, again.
	first, second, third, nextDay := paid("20000"), paid("20000"), paid("20000"), paid("20001")
	if !first || !second || third || !nextDay {
		t.Errorf("daily cap: %v %v %v %v", first, second, third, nextDay)
	}
	rows, err := d.Exec(t.Context(), "SELECT count FROM user_exchange_purchases WHERE user_id = $1 AND shop = $2 AND offer_id = $3;",
		"u1", KRepeatClearShop, "11001@d20000")
	if err != nil || rows.Empty() || rows.At(0).Int32("count") != 2 {
		t.Errorf("count: %v", err)
	}
}
