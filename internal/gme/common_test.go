package gme

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

func TestParseUsagePatternTiers(t *testing.T) {
	for _, c := range []struct {
		pattern string
		want    []UsagePatternTier
	}{
		{"", nil},
		{"1:1:Metal Parade:101,102:x/3:1:Super Metal:103",
			[]UsagePatternTier{{1, 1, []int32{101, 102}}, {3, 1, []int32{103}}}},
		{"/1:2:n:5/", []UsagePatternTier{{1, 2, []int32{5}}}},
		{"x:1:n:5", nil},  // unreadable keys_required: tier skipped
		{"1:1:n", nil},    // fewer than four fields
		{" 1:1:n:5", nil}, // from_chars does not skip whitespace
		{"1:1:n::", []UsagePatternTier{{1, 1, nil}}},
		{"1:1:n:0,-5,7,abc,8,", []UsagePatternTier{{1, 1, []int32{7, 8}}}},
		// At most five fields: the last one keeps its ":".
		{"1:2:a:4,5:b:c", []UsagePatternTier{{1, 2, []int32{4, 5}}}},
		{"99999999999:1:n:5", nil}, // outside int32
	} {
		if got := ParseUsagePatternTiers(c.pattern); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseUsagePatternTiers(%q) = %+v, expected %+v", c.pattern, got, c.want)
		}
	}
}

func TestElementIDToString(t *testing.T) {
	want := []string{"fire", "fire", "water", "earth", "thunder", "light", "dark", "fire"}
	for id, w := range want {
		if got := ElementIDToString(int32(id)); got != w {
			t.Errorf("ElementIDToString(%d) = %s", id, got)
		}
	}
}

func TestStoullWhat(t *testing.T) {
	_, err := stoull("abc")
	var ex *util.Exception
	if !errors.As(err, &ex) || ex.What != "stoull" || ex.Type != util.InvalidArgument {
		t.Errorf("stoull(abc) = %v", err)
	}
	if v, err := stoull(" 12x"); err != nil || v != 12 {
		t.Errorf("stoull(' 12x') = %d, %v", v, err)
	}
}

func TestGetUserIdentity(t *testing.T) {
	useCache(t, nil) // no cache: require_session_token has its default (true)
	d := newTestDB(t)
	insertUser(t, d, "U1", "G1", 1)
	exec(t, d, "UPDATE gumi_live_users SET token_hash = $1 WHERE id = 'G1';", account.Sha256Hex("tok"))
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ('G2', $1);", account.Sha256Hex("tok2"))

	req := func(gumi, token, user string) packets.LoginInfoReq {
		return packets.LoginInfoReq{GumiLiveUserid: gumi, GumiLiveToken: token, UserID: user}
	}
	sessionErr := func(err error, what string) bool {
		var se *SessionError
		return errors.As(err, &se) && se.What == what && se.IsSessionError()
	}
	runtimeErr := func(err error, what string) bool {
		var ex *util.Exception
		return errors.As(err, &ex) && ex.Type == util.RuntimeError && ex.What == what
	}

	if _, err := GetUserIdentity(ctx, d, req("", "tok", "U1"), false, false); !sessionErr(err, "Missing gumi user id") {
		t.Errorf("without gumi: %v", err)
	}
	if _, err := GetUserIdentity(ctx, d, req("GX", "tok", "U1"), false, false); !sessionErr(err, "Unknown gumi user") {
		t.Errorf("unknown gumi: %v", err)
	}
	for _, token := range []string{"", "bad"} {
		if _, err := GetUserIdentity(ctx, d, req("G1", token, "U1"), false, false); !sessionErr(err, "Invalid session token") {
			t.Errorf("token %q: %v", token, err)
		}
	}
	res, err := GetUserIdentity(ctx, d, req("G1", "tok", "U1"), false, false)
	if err != nil || res.Data != (UserIdentity{"G1", "U1"}) || res.Affected != 1 {
		t.Errorf("identity = %+v, %v", res, err)
	}
	if _, err := GetUserIdentity(ctx, d, req("G1", "tok", ""), false, false); !runtimeErr(err, "Missing user_id; request did not include user_id") {
		t.Errorf("without user_id: %v", err)
	}
	if res, err := GetUserIdentity(ctx, d, req("G1", "tok", ""), true, false); err != nil || res.Data.UserID != "U1" {
		t.Errorf("omitted user_id accepted: %+v, %v", res, err)
	}
	if _, err := GetUserIdentity(ctx, d, req("G1", "tok", "U9"), false, false); !runtimeErr(err,
		"User ID mismatch for Gumi Live user G1: client sent U9, database has U1") {
		t.Errorf("different user_id: %v", err)
	}
	logs := captureLogs(t)
	if res, err := GetUserIdentity(ctx, d, req("G1", "tok", "U9"), false, true); err != nil || res.Data.UserID != "U1" {
		t.Errorf("ignoreClientUserId: %+v, %v", res, err)
	}
	if msgs := logs.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0], "database has 'U1'; answering with the database user") {
		t.Errorf("log = %q", msgs)
	}
	// A gumi user with no player (creation in progress): empty identity, nonEmpty() will reject it.
	res, err = GetUserIdentity(ctx, d, req("G2", "tok2", ""), true, true)
	if err != nil || res.Data != (UserIdentity{"G2", ""}) || res.Affected != 0 {
		t.Errorf("gumi without a player: %+v, %v", res, err)
	}
	if _, err := res.NonEmpty(); !errors.Is(err, db.ErrNoRows) {
		t.Errorf("NonEmpty = %v", err)
	}
}

func TestAddUserItemAndPresent(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)

	for range 2 {
		if _, err := AddUserItem(ctx, d, id, 10100, 3); err != nil {
			t.Fatal(err)
		}
	}
	rows := exec(t, d, "SELECT item_num FROM user_items WHERE user_id = 'U1' AND item_id = 10100;")
	if rows.Len() != 1 || rows.At(0).Int32("item_num") != 6 {
		t.Errorf("the stack does not add up: %d rows", rows.Len())
	}
	logs := captureLogs(t)
	_, err := AddUserItem(ctx, d, id, 0, 1)
	var ex *util.Exception
	if !errors.As(err, &ex) || ex.Type != util.InvalidArgument || ex.What != "Invalid addUserItem call" {
		t.Errorf("invalid call: %v", err)
	}
	if msgs := logs.Messages(); len(msgs) != 1 || msgs[0] != "Invalid addUserItem call: db=1, user_id_empty=0, item_id=0" {
		t.Errorf("log = %q", msgs)
	}

	freezeClock(t, 1700000000)
	if err := AddUserPresent(ctx, d, id, 3, "", 500, 1, "desc", 0); err != nil {
		t.Fatal(err)
	}
	p := exec(t, d, "SELECT present_type, target_id, target_cnt, receipt_type, description, present_date, unit_extra_skill FROM user_presents;").At(0)
	if p.Int32("present_type") != 3 || p.Int32("target_cnt") != 500 || p.Int32("receipt_type") != 1 ||
		p.String("description") != "desc" || p.Int64("present_date") != 1700000000 {
		t.Error("unexpected user_presents row")
	}
}

func TestAddUserUnitMstAndPacket(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)

	// The unit type is drawn before the Elgif skill, under the process engine.
	util.SeedRandomEngine(1234)
	g := util.NewMT19937SeedSeq(util.NewSeedSeq(1234))
	wantType := util.UniformInt(g, int32(1), int32(6))
	wantSkill := KElgifDropSkills[util.UniformInt(g, uint64(0), uint64(14))]

	unit := packets.UnitMst{ID: packets.I32Str(KElgifUnitID), MinHp: 10, MinAtk: 20, MinDef: 30, MinRec: 40,
		SkillID: 7, ExtraSkillID: 0, LeaderSkillID: 99, Element: 4}
	uuid, err := AddUserUnitMst(ctx, d, id, &unit)
	if err != nil || uuid == 0 {
		t.Fatalf("AddUserUnitMst = %d, %v", uuid, err)
	}
	r := exec(t, d, "SELECT * FROM user_units WHERE user_unit_id = $1;", uuid).At(0)
	if r.Int32("unit_type_id") != wantType || r.Int32("add_extra_passive_skill_id") != wantSkill ||
		r.String("element") != "thunder" || r.Int32("skill_lv") != 10 || r.Int32("extra_skill_lv") != 0 ||
		r.Int32("leader_skill_id") != 99 || r.Int32("eqip_item_frame_id2") != -1 || r.Int32("new") != 1 ||
		r.Int32("base_rec") != 40 || r.Int32("unit_lvl") != 1 {
		t.Errorf("unexpected user_units row (type %d, skill %d)", r.Int32("unit_type_id"), r.Int32("add_extra_passive_skill_id"))
	}
	if exec(t, d, "SELECT COUNT(*) AS n FROM user_unit_dictionary WHERE user_id = 'U1' AND unit_id = 50792;").At(0).Int32("n") != 1 {
		t.Error("dictionary not filled")
	}

	// The UserUnitInfo overload: is_new, sphere slot, Elgif, archive.
	res, err := AddUserUnit(ctx, d, id, packets.UserUnitInfo{UnitID: 10011, UnitTypeID: 2, UnitLvl: 1,
		BaseHp: 1, BaseAtk: 2, BaseDef: 3, BaseRec: 4}, true)
	if err != nil {
		t.Fatal(err)
	}
	u := res.Data
	if u.UserID != "U1" || !bool(u.IsNew) || u.EquipitemFrameId2 != -1 || u.UserUnitID == 0 ||
		u.ReceivedOrder != u.UserUnitID || res.Affected != 1 {
		t.Errorf("packet = %+v", u)
	}
	// Two copies: unit_sum_cnt counts every copy, the dictionary one species.
	if _, err := AddUserUnit(ctx, d, id, packets.UserUnitInfo{UnitID: 10011, ExtCount: 1, EquipitemFrameId2: 0}, false); err != nil {
		t.Fatal(err)
	}
	if n := exec(t, d, "SELECT unit_sum_cnt FROM user_team_archive WHERE user_id = 'U1';").At(0).Int32("unit_sum_cnt"); n != 2 {
		t.Errorf("unit_sum_cnt = %d", n)
	}
	units, err := ReadUserUnits(ctx, d, id, []uint32{uint32(u.UserUnitID), 999})
	if err != nil || len(units) != 1 || units[0].UnitID != 10011 || bool(units[0].IsNew) != true {
		t.Errorf("ReadUserUnits = %+v, %v", units, err)
	}
	if units, _ := ReadUserUnits(ctx, d, id, nil); units == nil || len(units) != 0 {
		t.Error("ReadUserUnits(empty) must return an empty list")
	}
	dict, err := LoadUnitDictionary(ctx, d, id)
	if err != nil || len(dict) != 2 {
		t.Fatalf("dictionary = %+v, %v", dict, err)
	}
	exec(t, d, "INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES ('U1', 10011);")
	dict, _ = LoadUnitDictionary(ctx, d, id)
	for _, row := range dict {
		if (row.UnitID == 10011) != (row.ImgTypeFlag == 1) {
			t.Errorf("img_type_flag of %d = %d", row.UnitID, row.ImgTypeFlag)
		}
	}
}

func TestDecks(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	if _, err := AddDefaultDecks(ctx, d, id, packets.UserUnitInfo{}); err == nil {
		t.Error("AddDefaultDecks without a unit must fail")
	}
	res, err := AddDefaultDecks(ctx, d, id, packets.UserUnitInfo{UserUnitID: 42})
	if err != nil || res.Affected != 10 {
		t.Fatalf("AddDefaultDecks = %+v, %v", res, err)
	}
	if res, _ := AddDefaultDecks(ctx, d, id, packets.UserUnitInfo{UserUnitID: 42}); res.Affected != 0 {
		t.Errorf("second time: %d rows", res.Affected)
	}
	upd, err := UpdateDecks(ctx, d, id, []packets.UserPartyDeckInfo{
		{UserUnitID: 7, DeckType: 1, DeckNum: 3, MemberType: 0, DispOrder: 0},
		{UserUnitID: 8, DeckType: 1, DeckNum: 3, MemberType: 1, DispOrder: 1},
	})
	if err != nil || upd.Affected != 2 {
		t.Fatalf("UpdateDecks = %+v, %v", upd, err)
	}
	rows := exec(t, d, "SELECT user_unit_id FROM user_decks WHERE user_id = 'U1' AND deck_num = 3 ORDER BY disp_order;")
	if rows.Len() != 2 || rows.At(0).Int64("user_unit_id") != 7 || rows.At(1).Int64("user_unit_id") != 8 {
		t.Error("squad 3 was not replaced")
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_decks WHERE user_id = 'U1';").At(0).Int32("n"); n != 11 {
		t.Errorf("%d squad rows, expected 9 + 2", n)
	}
}

func TestEnsurePublicFriendIDAndLoginInfo(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	insertUser(t, d, "U2", "G2", 1)
	exec(t, d, "UPDATE user_info SET friend_id = '123456789' WHERE id = 'U2';")

	draws := []uint32{23456789, 23456789, 11}
	prev := RandomDevice
	RandomDevice = func() uint32 { v := draws[0]; draws = draws[1:]; return v }
	defer func() { RandomDevice = prev }()

	// The first draw (123456789) hits the UNIQUE index: new draw, the loop rereads the
	// row, the third goes through.
	got, err := EnsurePublicFriendID(ctx, d, "U1")
	if err != nil || got != "100000011" || len(draws) != 0 {
		t.Fatalf("EnsurePublicFriendID = %q, %v (expected the third draw)", got, err)
	}
	if got, _ := EnsurePublicFriendID(ctx, d, "absent"); got != "" {
		t.Error("missing player: non-empty id")
	}

	exec(t, d, "UPDATE user_info SET scenario_info = 'S', special_scenario_info = 'SP', tutorial_status = 12 WHERE id = 'U1';")
	info, err := GetLoginInfo(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	p := info.Data
	if p.UserID != "U1" || p.FeatureGate != 1 || p.FriendID != "100000011" || p.TutorialStatus != 12 ||
		p.UserScenarioInfo == nil || *p.UserScenarioInfo != "S" || *p.UserSpecialScenarioInfo != "SP" {
		t.Errorf("LoginInfo = %+v", p)
	}
	OmitClientScenarioMarkers(&p)
	if p.UserScenarioInfo != nil || p.UserSpecialScenarioInfo != nil {
		t.Error("markers not removed")
	}
	if err := StoreClientScenarioMarkers(ctx, d, id, "", "S2"); err != nil {
		t.Fatal(err)
	}
	r := exec(t, d, "SELECT scenario_info, special_scenario_info FROM user_info WHERE id = 'U1';").At(0)
	if r.String("scenario_info") != "S2" || r.String("special_scenario_info") != "SP" {
		t.Error("StoreClientScenarioMarkers: an empty value must erase nothing")
	}
	if _, err := GetLoginInfo(ctx, d, UserIdentity{"G1", "nobody"}); !errors.Is(err, db.ErrNoRows) {
		t.Errorf("missing player: %v", err)
	}
}

func TestArchiveCounters(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)

	battle := packets.MissionBattleResultInfo{BattleCrystalNum: 5, HeartCrystalNum: -3, SparkCnt: 7,
		SkillUseCnt: 2, MimicCnt: 1, MaxTurnDamage: 900, MaxTurnSparkCnt: 4, OneAttackDamage: 300}
	if err := AccumulateBattleArchive(ctx, d, id, battle); err != nil {
		t.Fatal(err)
	}
	battle.BattleCrystalNum, battle.MaxTurnDamage, battle.SparkCnt = 2, 100, 9
	if err := AccumulateBattleArchive(ctx, d, id, battle); err != nil {
		t.Fatal(err)
	}
	if err := BumpArchiveCounters(ctx, d, id, []CounterDelta{{"zel_get", 100}, {"unit_mix_cnt", -4}, {"karma_use", 0}, {"unit_mix_cnt", 3}}, false); err != nil {
		t.Fatal(err)
	}
	archive, err := LoadTeamArchive(ctx, d, id)
	if err != nil || len(archive) != 1 {
		t.Fatal(err)
	}
	a := archive[0]
	if a.BCrystal != 7 || a.HCrystal != 0 || a.BattleSparkCnt != 16 || a.BattleTurnMaxDamage != 900 ||
		a.BCrystalMax != 5 || a.ZelGet != 100 || a.UnitMixCnt != 3 || a.QuestMimicCnt != 2 {
		t.Errorf("archive = %+v", a)
	}
	// An unknown column: logged, returned only with propagateFailure.
	logs := captureLogs(t)
	if err := BumpArchiveCounters(ctx, d, id, []CounterDelta{{"nope", 1}}, false); err != nil {
		t.Errorf("without propagation: %v", err)
	}
	if err := BumpArchiveCounters(ctx, d, id, []CounterDelta{{"nope", 1}}, true); err == nil {
		t.Error("with propagation: no error")
	}
	if msgs := logs.Messages(); len(msgs) != 2 || !strings.HasPrefix(msgs[0], "bumpArchiveCounters: ") {
		t.Errorf("log = %q", msgs)
	}
	// No row: a zeroed archive, never an empty list.
	if empty, _ := LoadTeamArchive(ctx, d, UserIdentity{UserID: "nobody"}); len(empty) != 1 || empty[0].UserID != "nobody" {
		t.Errorf("empty archive = %+v", empty)
	}
	if z := ZeroedArenaInfo(id); len(z) != 1 || z[0].UserID != "U1" {
		t.Error("ZeroedArenaInfo")
	}
	if z := ZeroedArenaArchive(id); len(z) != 1 || z[0].UserID != "U1" {
		t.Error("ZeroedArenaArchive")
	}
}

func TestTouchLoginStreak(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	// LOCAL midnight: at UTC+10, 2026-11-07 15:00 UTC is already 8 November.
	useZone(t, time.FixedZone("UTC+10", 10*3600))
	streak := func() (int32, int32, int64) {
		r := exec(t, d, "SELECT login_cnt, serial_login_day, last_login_day FROM user_team_archive WHERE user_id = 'U1';").At(0)
		return r.Int32("login_cnt"), r.Int32("serial_login_day"), r.Int64("last_login_day")
	}
	localDay := func(y int, m time.Month, dd int) int64 {
		return time.Date(y, m, dd, 0, 0, 0, 0, time.FixedZone("UTC+10", 10*3600)).Unix() / 86400
	}
	for _, step := range []struct {
		at            int64
		count, streak int32
		day           int64
	}{
		{utc(2026, 11, 7, 15, 0, 0), 1, 1, localDay(2026, 11, 8)},
		{utc(2026, 11, 7, 20, 0, 0), 1, 1, localDay(2026, 11, 8)},  // same local day
		{utc(2026, 11, 8, 15, 0, 0), 2, 2, localDay(2026, 11, 9)},  // next day: the streak continues
		{utc(2026, 11, 11, 1, 0, 0), 3, 1, localDay(2026, 11, 11)}, // a gap: the streak restarts
	} {
		freezeClock(t, step.at)
		if err := TouchLoginStreak(ctx, d, id); err != nil {
			t.Fatal(err)
		}
		if c, s, day := streak(); c != step.count || s != step.streak || day != step.day {
			t.Errorf("at %d: %d logins, streak %d, day %d; expected %d, %d, %d", step.at, c, s, day, step.count, step.streak, step.day)
		}
	}
}

func TestClearedMissionsAndReleases(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state, clear_count, last_cleared_at) VALUES"+
		" ('U1', '10864', 2, 3, $1), ('U1', 'abc', 2, 1, 0), ('U1', '20', 1, 1, 0), ('U1', '30', 2, 1, 0);",
		utc(2026, 11, 5, 19, 49, 33))
	useZone(t, time.FixedZone("UTC+2", 2*3600))
	cleared, err := GetClearedMissions(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(cleared, func(a, b packets.UserClearMissionInfo) int { return int(a.MissionID - b.MissionID) })
	if len(cleared) != 2 || cleared[1].MissionID != 10864 || cleared[1].ClearCnt != 3 ||
		cleared[1].ClearDate != "2026-11-05 21:49:33" || cleared[0].ClearDate != "" {
		t.Errorf("missions = %+v", cleared)
	}
	// No cache: no feature.
	useCache(t, nil)
	if got := EvaluateFunctionReleases(cleared); len(got) != 0 {
		t.Errorf("without a table: %+v", got)
	}
}

func TestEmitGrantedRewards(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	res, err := AddUserUnit(ctx, d, id, packets.UserUnitInfo{UnitID: 10011, UnitTypeID: 1}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddUserItem(ctx, d, id, 10100, 2); err != nil {
		t.Fatal(err)
	}

	var resp packets.MysteryBoxClaimResp
	if err := EmitGrantedRewards(ctx, d, id, GrantedRewards{}, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.UnitInfo != nil || resp.WarehouseInfo != nil {
		t.Error("nothing changed: no block")
	}
	granted := GrantedRewards{UserUnitIDs: []uint32{uint32(res.Data.UserUnitID)}, Items: true}
	if err := EmitGrantedRewards(ctx, d, id, granted, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.UnitInfo == nil || len(*resp.UnitInfo) != 1 || resp.UnitDictionary == nil || len(*resp.UnitDictionary) != 1 ||
		resp.WarehouseInfo == nil || len(*resp.WarehouseInfo) != 1 || (*resp.WarehouseInfo)[0].ItemNum != 2 ||
		resp.ItemDictionaryInfo == nil || resp.ItemFavorite == nil || len(*resp.ItemFavorite) != 0 {
		t.Errorf("response = %s", packets.Marshal(&resp))
	}
	// A response without item_favorite: the optional member is ignored.
	var partial struct {
		UnitInfo           []packets.UserUnitInfo           `kdl:"unit_info"`
		UnitDictionary     []packets.UserUnitDictionary     `kdl:"unit_dictionary"`
		WarehouseInfo      []packets.UserWarehouseInfo      `kdl:"warehouse_info"`
		ItemDictionaryInfo []packets.UserItemDictionaryInfo `kdl:"item_dictionary_info"`
	}
	if err := EmitGrantedRewards(ctx, d, id, granted, &partial); err != nil || len(partial.UnitInfo) != 1 || len(partial.ItemDictionaryInfo) != 1 {
		t.Errorf("required members: %+v, %v", partial, err)
	}
}

func TestSummonerAndTickets(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	arms, err := LoadSummonerArms(ctx, d, id)
	if err != nil || len(arms) != 1 || arms[0].SummonerArmID != "10" || arms[0].Level != 1 {
		t.Errorf("armes = %+v, %v", arms, err)
	}
	s, err := LoadSummonerInfo(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	// No user_summoner row: the init() values, hairstyle "1", stats 1/1/1/1.
	if s.Sex != 1 || s.Element != 1 || s.SummonerArmID != "10" || s.SummonerHairID != "1" || s.Level != 1 ||
		s.Hp != 1 || s.Atk != 1 || s.SummonLimit != 1 || s.Level6 != 1 || s.UserID != "U1" {
		t.Errorf("summoner = %+v", s)
	}
	exec(t, d, "INSERT INTO user_summoner (user_id, sp, hair_id, arm_id, level, exp3) VALUES ('U1', 5, '2', '11', 3, 9);")
	s, _ = LoadSummonerInfo(ctx, d, id)
	if s.Sp != 5 || s.SummonerHairID != "2" || s.SummonerArmID != "11" || s.Level != 3 || s.Exp3 != 9 {
		t.Errorf("summoner = %+v", s)
	}
	arms, _ = LoadSummonerArms(ctx, d, id)
	if len(arms) != 2 || arms[0].SummonerArmID != "10" || arms[1].SummonerArmID != "11" {
		t.Errorf("the equipped weapon must be owned: %+v", arms)
	}
	if tickets, err := LoadSelectorTickets(ctx, d, id); err != nil || len(tickets) != 0 {
		t.Errorf("tickets without a catalog = %+v, %v", tickets, err)
	}
}
