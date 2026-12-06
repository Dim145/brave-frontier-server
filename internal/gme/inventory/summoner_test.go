package inventory

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// writeJournal writes a summoner_journal.json and loads it; returns the directory.
func writeJournal(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "summoner_journal.json"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := gJournal
	t.Cleanup(func() { gJournal = prev })
	LoadSummonerJournalArchive(dir)
	return dir
}

const testJournal = `{"tasks":[
 {"task_id":"1","key":"squad_up","name":"Squad Up","instructions":"Form a squad","points":5,"target":5,"target_screen":1,"tracked":true,"present_type":3,"target_id":0,"target_cnt":1000,"reward_note":"1000x Zel","substituted":false},
 {"task_id":"3","key":"unit_fusion","name":"Fuse","instructions":"Fuse 10","points":200,"target":10,"target_screen":2,"tracked":true,"present_type":6,"target_id":60132,"target_cnt":1,"reward_note":"Metal Ghost","substituted":true},
 {"task_id":"5","key":"zel_harvest","name":"Zel","instructions":"Harvest","points":10,"target":1000,"target_screen":0,"tracked":false,"present_type":0,"target_id":0,"target_cnt":5000,"reward_note":"none","substituted":false}],
 "milestones":[
 {"milestone_id":"1","points":200,"present_type":8,"target_id":0,"target_cnt":1,"reward_note":"1 Gem"},
 {"milestone_id":"2","points":400,"present_type":5,"target_id":800907,"target_cnt":1,"reward_note":"Tome","substitution":"x"}]}`

func TestLoadSummonerJournalArchive(t *testing.T) {
	logs := captureLogs(t)
	writeJournal(t, testJournal)
	for _, want := range []string{
		"SummonerJournal: loaded 3 mission(s) worth 215 point(s) and 2 milestone(s)",
		"SummonerJournal: 1 of 3 mission(s) have no progress source yet — they display but cannot complete",
		"SummonerJournal: 1 mission reward(s) are STAND-INS",
		"SummonerJournal: 1 mission reward(s) are present_type 0",
		"SummonerJournal: the missions are worth 215 point(s) but the top milestone needs 400 — it can never be reached",
	} {
		if !hasLog(logs, want) {
			t.Errorf("log without %q: %q", want, logs.Messages())
		}
	}
	if len(gJournal.Tasks) != 3 {
		t.Fatalf("tasks: %d", len(gJournal.Tasks))
	}

	// glz::read_file_json: an unknown key is an error, the Journal stays as it is.
	writeJournal(t, `{"tasks":[],"milestones":[],"extra":1}`)
	if len(gJournal.Tasks) != 3 || !hasLog(logs, "SummonerJournal: failed to load summoner_journal.json: Cannot read JSON file") {
		t.Fatalf("unknown key: %d %q", len(gJournal.Tasks), logs.Messages())
	}
	LoadSummonerJournalArchive("")
	if !hasLog(logs, "SummonerJournal: archive_root is empty, journal not loaded") {
		t.Fatal("empty root")
	}
}

func TestSummonerJournal(t *testing.T) {
	newCache(t)
	writeJournal(t, testJournal)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	logs := captureLogs(t)

	// Counters, capped at the target; an unknown key is ignored.
	for range 3 {
		if err := AddJournalProgress(ctx, d, id, KJournalTaskUnitFusion, 4); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddJournalProgress(ctx, d, id, "nope", 1); err != nil {
		t.Fatal(err)
	}
	if n := scalar(t, d, "SELECT progress FROM user_journal_tasks WHERE user_id = 'u1' AND task_key = 'unit_fusion';"); n != 10 {
		t.Fatalf("capped counter: %d", n)
	}
	if !hasLog(logs, "SummonerJournal: u1 +4 on 'unit_fusion' (target 10)") ||
		!hasLog(logs, "SummonerJournal: no mission keyed 'nope' — progress dropped") {
		t.Fatalf("log: %q", logs.Messages())
	}

	// squad_up is read from the state: five units in squad 0.
	for i := range 5 {
		exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
			" VALUES ('u1', $1, 1, 0, 1, $2);", int32(100+i), int32(i))
	}

	resp, err := BuildSummonerJournal(ctx, d, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Tasks) != 3 || resp.Tasks[1] != (packets.SummonerJournalTaskMst{TaskID: "3", Name: "Fuse",
		Instructions: "Fuse 10", Progress: 10, Value: 200, TargetScreen: 2}) {
		t.Fatalf("tasks: %+v", resp.Tasks)
	}
	if resp.Rewards[1] != (packets.SummonerJournalRewardsMst{TaskID: "3", PresentID: "60132", Message: "Metal Ghost",
		PresentType: 6, TargetCnt: 1}) || resp.Rewards[0].PresentID != "" {
		t.Fatalf("rewards: %+v", resp.Rewards)
	}
	wantTasks := []packets.SummonerJournalUserTaskInfo{
		{UserID: "u1", TaskID: "1", Progress: 5, ClaimStatus: 0, IsAvailable: 1},
		{UserID: "u1", TaskID: "3", Progress: 10, ClaimStatus: 0, IsAvailable: 1},
		{UserID: "u1", TaskID: "5", Progress: 0, ClaimStatus: 1, IsAvailable: 1},
	}
	if !slices.Equal(resp.UserTasks, wantTasks) || len(resp.UserMilestones) != 0 ||
		resp.UserInfo != (packets.SummonerJournalUserInfo{UserID: "u1", Points: 0, JournalFlag: 1}) {
		t.Fatalf("player: %+v %+v %+v", resp.UserTasks, resp.UserMilestones, resp.UserInfo)
	}
	if resp.Milestones[1] != (packets.SummonerJournalMilestoneMst{MilestoneID: "2", PresentID: "800907", TargetID: "800907",
		Message: "Tome", Points: 400, PresentType: 5, TargetCnt: 1}) {
		t.Fatalf("milestones: %+v", resp.Milestones)
	}

	// Claims: once each, never unfinished or unknown.
	for _, tc := range []struct {
		taskID string
		want   bool
	}{{"1", true}, {"3", true}, {"5", false}, {"99", false}} {
		if ok, err := ClaimJournalTask(ctx, d, id, tc.taskID); err != nil || ok != tc.want {
			t.Fatalf("claim %s: %v %v", tc.taskID, ok, err)
		}
	}
	if ok, _ := ClaimJournalTask(ctx, d, id, "1"); ok {
		t.Fatal("second claim paid")
	}
	presents := exec(t, d, "SELECT present_type, target_id, target_cnt, receipt_type, description FROM user_presents"+
		" WHERE user_id = 'u1' ORDER BY present_id;")
	if presents.Len() != 2 || presents.At(0).String("target_id") != "" || presents.At(0).Int32("target_cnt") != 1000 ||
		presents.At(1).String("target_id") != "60132" || presents.At(1).Int32("receipt_type") != 3 ||
		presents.At(1).String("description") != "Fuse" {
		t.Fatalf("gifts: %d", presents.Len())
	}

	// 205 points: the first milestone, only once.
	paid, err := ClaimJournalMilestones(ctx, d, id)
	if err != nil || !slices.Equal(paid, []string{"1"}) {
		t.Fatalf("milestones paid: %v %v", paid, err)
	}
	if paid, _ = ClaimJournalMilestones(ctx, d, id); len(paid) != 0 {
		t.Fatalf("milestone paid twice: %v", paid)
	}
	if desc := exec(t, d, "SELECT description FROM user_presents WHERE user_id = 'u1' ORDER BY present_id DESC LIMIT 1;").
		At(0).String("description"); desc != "Journal Milestone 200" {
		t.Fatalf("milestone gift: %q", desc)
	}

	resp, err = BuildSummonerJournal(ctx, d, id, []string{"1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.UserTasks) != 1 || resp.UserTasks[0].TaskID != "5" || resp.UserInfo.Points != 205 || resp.UserInfo.JournalFlag != 1 ||
		!slices.Equal(resp.UserMilestones, []packets.SummonerJournalUserMilestoneInfo{{UserID: "u1", MilestoneID: "1", ClaimStatus: 1}}) {
		t.Fatalf("after claims: %+v %+v %+v", resp.UserTasks, resp.UserInfo, resp.UserMilestones)
	}
}

func TestSummonerProgress(t *testing.T) {
	c := newCache(t)
	logs := captureLogs(t)
	params := unpackEp3Params("EXP:500,SP:1,BAD:x,NOCOLON,ELEM_EXP_RATE:3,ARM_EXP:7,")
	if len(params) != 4 || params["EXP"] != 500 || params["ARM_EXP"] != 7 || !hasLog(logs, "unreadable mission_ep3_mst entry 'BAD:x'") {
		t.Fatalf("parameters: %v", params)
	}

	setCacheField(t, c, "missionEp3Mst", []packets.MissionEp3Mst{
		{ID: 8001, Ep3Params: "EXP:500,SP:1,ELEM_EXP_RATE:3,ARM_EXP_RATE:10,FIRST_CLEAR_EXP:100,SUMMON_SLOT:2"},
		{ID: 8002, Ep3Params: "EXP:200,ELEM_EXP:9,ARM_EXP:-4"},
	})
	gain, ok := Ep3QuestGain(8001, true)
	if !ok || gain != (SummonerGain{Exp: 600, ExpClearBonus: 100, ElemExp: 15, ArmExp: 50, Sp: 1, SummonSlot: 2}) {
		t.Fatalf("first pass: %+v %v", gain, ok)
	}
	if gain, _ = Ep3QuestGain(8001, false); gain != (SummonerGain{Exp: 500, ElemExp: 15, ArmExp: 50, Sp: 1}) {
		t.Fatalf("next pass: %+v", gain)
	}
	if gain, _ = Ep3QuestGain(8002, false); gain != (SummonerGain{Exp: 200, ElemExp: 9}) {
		t.Fatalf("fixed values, negative brought back to 0: %+v", gain)
	}
	if _, ok := Ep3QuestGain(1, true); ok || IsChapter3Quest(1) || !IsChapter3Quest(8002) {
		t.Fatal("outside Chapter 3")
	}

	if g := RegularQuestGain(3199, 6400); g != (SummonerGain{Exp: 2}) {
		t.Fatalf("ordinary quest: %+v", g)
	}
	if g := RegularQuestGain(0, 320000); g != (SummonerGain{Exp: 100, ElemExp: 1, ArmExp: 3}) {
		t.Fatalf("ordinary quest (arts, weapon): %+v", g)
	}
	if !RegularQuestGain(5, 5).Empty() {
		t.Fatal("no gain")
	}

	rows := []levelRow{{3, 100}, {1, 0}, {2, 50}}
	for exp, want := range map[int64]int32{10: 1, 60: 2, 100: 3, 1000: 3} {
		if got := levelReached(rows, exp); got != want {
			t.Errorf("levelReached(%d) = %d", exp, got)
		}
	}

	setCacheField(t, c, "summonerLevelMst", []packets.SummonerLevelMst{
		{Lv: 1, Exp: 0}, {Lv: 2, Exp: 100, GetSp: 2}, {Lv: 3, Exp: 300, GetSp: 3}, {Lv: 4, Exp: 900, GetSp: -1},
	})
	setCacheField(t, c, "summonerElementLevelMst", []packets.SummonerElementLevelMst{
		{Element: 2, Lv: 1, Exp: 0}, {Element: 2, Lv: 2, Exp: 10}, {Element: 2, Lv: 3, Exp: 40}, {Element: 1, Lv: 2, Exp: 1},
	})
	if SummonerLevelUpSp(1, 4) != 5 || SummonerLevelFor(350) != 3 || ElementLevelFor(2, 39) != 2 {
		t.Fatal("levels and SP")
	}
	progression := []packets.UserLevelMst{{Level: 1, Exp: 0}, {Level: 2, Exp: 10}, {Level: 3, Exp: 20}}
	c.InitializeResp().Progression = progression
	if LifetimePlayerExp(3, 5) != 35 || LifetimePlayerExp(9, 5) != 35 {
		t.Fatal("LifetimePlayerExp")
	}

	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	exec(t, d, "INSERT INTO user_summoner (user_id, element, exp, sp, level2, exp2) VALUES ('u1', 2, 50, 99998, 1, 5);")
	exec(t, d, "INSERT INTO user_summoner_arms (user_id, summoner_arm_id, exp, level) VALUES ('u1', '10', 7, 1);")
	credit, err := CreditSummoner(ctx, d, id, SummonerGain{Exp: 2000, ElemExp: 40, ArmExp: 5, Sp: 1, SummonSlot: 2, StPoints: 3})
	if err != nil {
		t.Fatal(err)
	}
	// The total stops at the highest threshold (900); levels 2..4: 2 + 3 + 0 SP.
	if credit.BeforeLevel != 1 || credit.AfterLevel != 4 || credit.LevelUpSp != 5 || credit.Element != 2 ||
		credit.BeforeElemLevel != 1 || credit.AfterElemLevel != 3 || !credit.ArmCredited || credit.BeforeArmExp != 7 {
		t.Fatalf("credit: %+v", credit)
	}
	row := exec(t, d, "SELECT level, exp, sp, summon_limit, level2, exp2, friend_point, st_points_total FROM user_summoner WHERE user_id = 'u1';").At(0)
	if row.Int32("level") != 4 || row.Int64("exp") != 900 || row.Int64("sp") != 99999 || row.Int32("summon_limit") != 2 ||
		row.Int32("level2") != 3 || row.Int64("exp2") != 40 || row.Int32("friend_point") != 3 || row.Int32("st_points_total") != 3 {
		t.Fatal("summoner row")
	}
	if n := scalar(t, d, "SELECT exp FROM user_summoner_arms WHERE user_id = 'u1';"); n != 12 {
		t.Fatalf("weapon: %d", n)
	}
	if !hasLog(logs, "SummonerProgress: u1 +2000 EXP (Lv 1 -> 4), +40 element 2 EXP (Lv 1 -> 3), +6 SP, +5 arm EXP, +3 ST points") {
		t.Fatalf("log: %q", logs.Messages())
	}

	// A save without a row: created with init()'s defaults.
	id2 := insertUser(t, d, "u2")
	if credit, err = CreditSummoner(ctx, d, id2, SummonerGain{ElemExp: 15}); err != nil || credit.Element != 1 || credit.ArmCredited {
		t.Fatalf("without a row: %+v %v", credit, err)
	}

	if err := SeedSummonerDecks(ctx, d, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := SeedSummonerDecks(ctx, d, "u1"); err != nil {
		t.Fatal(err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM user_decks WHERE user_id = 'u1' AND deck_type = 4 AND user_unit_id = -1 AND disp_order = 2;"); n != 10 {
		t.Fatalf("Chapter 3 squads: %d", n)
	}
	if !hasLog(logs, "SummonerProgress: seeded 10 Chapter 3 squad(s) for u1") {
		t.Fatalf("log: %q", logs.Messages())
	}
}

func TestAutoSell(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "unitMst", []packets.UnitMst{
		{ID: 10011, Kind: 0, Rarity: 2, SellPrice: 300},
		{ID: 10012, Kind: 0, Rarity: 4, SellPrice: 1000},
		{ID: 60132, Kind: 1, Rarity: 3, SellPrice: 1000},
	})
	for unitID, want := range map[int32]bool{10011: true, 10012: false, 60132: false, 99: false} {
		if AutoSell.Sells(unitID) != want {
			t.Errorf("Sells(%d)", unitID)
		}
	}
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	if on, err := AutoSell.Toggle(ctx, d, "u1"); err != nil || !on {
		t.Fatalf("enabled: %v %v", on, err)
	}
	if on, _ := AutoSell.Toggle(ctx, d, "u1"); on {
		t.Fatal("disabled")
	}

	a := insertUnit(t, d, "u1", 10011, 1, "")
	b := insertUnit(t, d, "u1", 10012, 1, "")
	cID := insertUnit(t, d, "u1", 10011, 1, "")
	units := []packets.UserUnitInfo{
		{UserUnitID: packets.U32Str(a), UnitID: 10011}, {UserUnitID: packets.U32Str(b), UnitID: 10012},
		{UserUnitID: packets.U32Str(cID), UnitID: 10011},
	}
	flags := []bool{true, true}
	zel, err := AutoSell.SellDrops(ctx, d, id, &units, &flags)
	if err != nil || zel != 600 || len(units) != 1 || units[0].UnitID != 10012 || !slices.Equal(flags, []bool{true}) {
		t.Fatalf("sale: %d %v %+v %v", zel, err, units, flags)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM user_units WHERE user_id = 'u1';"); n != 1 {
		t.Fatalf("remaining units: %d", n)
	}
	if n := scalar(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); n != 600 {
		t.Fatalf("zel: %d", n)
	}
	if n := scalar(t, d, "SELECT zel_unit_sale FROM user_team_archive WHERE user_id = 'u1';"); n != 600 {
		t.Fatalf("trophy: %d", n)
	}
	exec(t, d, "UPDATE user_info SET zel = 99999800 WHERE id = 'u1';")
	units = []packets.UserUnitInfo{{UserUnitID: packets.U32Str(insertUnit(t, d, "u1", 10011, 1, "")), UnitID: 10011}}
	flags = nil
	if zel, _ := AutoSell.SellDrops(ctx, d, id, &units, &flags); zel != 300 || len(units) != 0 {
		t.Fatalf("second sale: %d %d", zel, len(units))
	}
	if n := scalar(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); n != 99999999 {
		t.Fatalf("capped zel: %d", n)
	}
}

func TestSyncUnitStatBasis(t *testing.T) {
	c := newCache(t)
	unit := func(id, maxHp int32, paramMax []int32) packets.UnitMst {
		return packets.UnitMst{ID: packets.I32Str(id), MaxLv: 12, Cost: 2, MinHp: 1000, MaxHp: packets.I32Str(maxHp),
			MinAtk: 100, MaxAtk: 200, MinDef: 100, MaxDef: 200, MinRec: 100, MaxRec: 200, ParamMax: paramMax}
	}
	setCacheField(t, c, "unitMst", []packets.UnitMst{unit(10011, 2000, []int32{400, 160, 80, 80}), unit(20011, 1500, []int32{500})})
	var before util.SortedMap[int32, packets.UnitMst]
	before.Set(10011, unit(10011, 1500, []int32{500, 160, 80, 80}))
	setCacheField(t, c, "unitMstBeforeBalance", before)

	d := newTestDB(t)
	insertUser(t, d, "u1")
	// Level 12 (max): 1500 + 100 of growth, imps at 450 above the new cap.
	top := insertUnit(t, d, "u1", 10011, 12, "base_hp=1600,ext_hp=450,ext_atk=100")
	// Level 6: 1000 + int(500 * 5 / 11) = 1227, plus 3 of growth.
	mid := insertUnit(t, d, "u1", 10011, 6, "base_hp=1230,ext_hp=300")
	other := insertUnit(t, d, "u1", 20011, 12, "base_hp=1500")
	logs := captureLogs(t)

	SyncUnitStatBasis(ctx, d)
	for _, want := range []string{
		"balance: unit 10011 curve changed; 2 owned row(s) re-curved, 1 imp clamp(s)",
		"balance: seeded unit_stat_basis with 2 unit(s)",
		"balance: unit stat sync -- 1 unit(s) changed, 2 owned row(s) migrated, 1 imp clamp(s), 0 new unit(s) recorded",
	} {
		if !hasLog(logs, want) {
			t.Errorf("log without %q: %q", want, logs.Messages())
		}
	}
	check := func(uid int64, hp, extHp int64) {
		t.Helper()
		row := exec(t, d, "SELECT base_hp, ext_hp FROM user_units WHERE user_unit_id = $1;", uid).At(0)
		if row.Int64("base_hp") != hp || row.Int64("ext_hp") != extHp {
			t.Errorf("unit %d: %d / %d, expected %d / %d", uid, row.Int64("base_hp"), row.Int64("ext_hp"), hp, extHp)
		}
	}
	check(top, 2100, 400)
	// 1000 + int(1000 * 5 / 11) = 1454, plus 3; 300 below the cap: kept.
	check(mid, 1457, 300)
	check(other, 1500, 0)
	if n := scalar(t, d, "SELECT COUNT(*) FROM unit_stat_basis;"); n != 2 {
		t.Fatalf("base: %d", n)
	}
	if caps := exec(t, d, "SELECT imp_caps FROM unit_stat_basis WHERE unit_id = 10011;").At(0).String("imp_caps"); caps != "400:160:80:80" {
		t.Fatalf("imp_caps: %q", caps)
	}

	// Nothing changed: nothing to do; a new unit is only recorded.
	setCacheField(t, c, "unitMst", []packets.UnitMst{unit(10011, 2000, []int32{400, 160, 80, 80}), unit(20011, 1500, []int32{500}),
		unit(30011, 1000, nil)})
	SyncUnitStatBasis(ctx, d)
	check(top, 2100, 400)
	if !hasLog(logs, "balance: unit stat sync -- 0 unit(s) changed, 0 owned row(s) migrated, 0 imp clamp(s), 1 new unit(s) recorded") {
		t.Fatalf("log: %q", logs.Messages())
	}

	setCacheField(t, c, "unitMst", []packets.UnitMst(nil))
	SyncUnitStatBasis(ctx, d)
	if !hasLog(logs, "balance: unit table is empty, stat basis left alone") {
		t.Fatal("empty table")
	}
}

func TestParseImpCapsAndStatAt(t *testing.T) {
	for text, want := range map[string][4]int32{
		"1500:600:600:600": {1500, 600, 600, 600},
		"400:x:80":         {400, 0, 80, 0},
		"":                 {},
		"1:2:3:4:5":        {1, 2, 3, 4},
		" 7:-3":            {7, -3, 0, 0},
	} {
		if got := parseImpCaps(text); got != want {
			t.Errorf("parseImpCaps(%q) = %v", text, got)
		}
	}
	for _, tc := range [][5]int32{
		{1000, 2000, 1, 12, 1000}, {1000, 2000, 12, 12, 2000}, {1000, 2000, 13, 12, 2000},
		{1000, 2000, 6, 12, 1454}, {1000, 2000, 5, 1, 1000}, {2000, 1000, 6, 12, 1546},
	} {
		if got := statAt(tc[0], tc[1], tc[2], tc[3]); got != tc[4] {
			t.Errorf("statAt%v = %d", tc[:4], got)
		}
	}
}
