package challenge

import (
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// The calculation rules, checked by hand against Arena.cpp (C++ integer division truncated
// toward zero, std::clamp).
func TestArenaRules(t *testing.T) {
	handCache(t)
	for _, c := range []struct{ points, want int32 }{{0, 1}, {499, 1}, {500, 2}, {1199, 2}, {1200, 3}, {999999, 4}} {
		if got := Arena.RankForPoints(c.points); got != c.want {
			t.Errorf("RankForPoints(%d) = %d, want %d", c.points, got, c.want)
		}
	}
	for _, c := range []struct{ mine, enemy, want int32 }{
		{1150, 2100, 119}, // 100 + 950/50
		{0, 100000, 300},  // bounded to 300
		{5000, 0, 50},     // 100 - 100 = 0, bounded to 50
		{1000, 975, 100},  // -25/50 = 0 (truncation toward zero)
		{1000, 940, 99},   // -60/50 = -1
	} {
		if got := Arena.PointsForWin(c.mine, c.enemy); got != c.want {
			t.Errorf("PointsForWin(%d, %d) = %d, want %d", c.mine, c.enemy, got, c.want)
		}
	}
	if Arena.KarmaForWin(0) != 100 || Arena.KarmaForWin(3) != 300 {
		t.Error("KarmaForWin")
	}
	if Arena.OrbRecoverSeconds() != 3600 {
		t.Errorf("OrbRecoverSeconds without DefineMst = %d", Arena.OrbRecoverSeconds())
	}
	if !Arena.IsBotID("ARENABOT2") || Arena.IsBotID("ARENABO") || Arena.IsBotID("xARENABOT1") {
		t.Error("IsBotID")
	}
}

func TestArenaStandingAndOrbs(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	insertUser(t, d, "A", 10)

	// No row: the default values.
	s := must(Arena.LoadStanding(ctx, d, "A"))
	if s != NewArenaStanding() {
		t.Fatalf("default %+v", s)
	}
	// Full and never spent: nothing moves, the row is created.
	if err := Arena.SyncOrbs(ctx, d, "A"); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, d, "SELECT updated_at FROM user_arena WHERE user_id = 'A';"); n != now {
		t.Fatalf("updated_at %d", n)
	}

	// One orb regained over 3700 s: 1 -> 2, the clock moves one step (3600).
	exec(t, d, "UPDATE user_info SET fight_point = 1 WHERE id = 'A';")
	exec(t, d, "UPDATE user_arena SET orb_ts = $1 WHERE user_id = 'A';", int64(now-3700))
	if err := Arena.SyncOrbs(ctx, d, "A"); err != nil {
		t.Fatal(err)
	}
	if fp := queryInt(t, d, "SELECT fight_point FROM user_info WHERE id = 'A';"); fp != 2 {
		t.Fatalf("fight_point %d", fp)
	}
	if ts := queryInt(t, d, "SELECT orb_ts FROM user_arena WHERE user_id = 'A';"); ts != now-100 {
		t.Fatalf("orb_ts %d", ts)
	}
	if left := must(Arena.OrbRestSeconds(ctx, d, "A")); left != 3500 {
		t.Fatalf("OrbRestSeconds %d", left)
	}

	// Two more orbs expected over 7300 s: capped at 3, clock stopped.
	exec(t, d, "UPDATE user_info SET fight_point = 1 WHERE id = 'A';")
	exec(t, d, "UPDATE user_arena SET orb_ts = $1 WHERE user_id = 'A';", int64(now-7300))
	_ = Arena.SyncOrbs(ctx, d, "A")
	if fp := queryInt(t, d, "SELECT fight_point FROM user_info WHERE id = 'A';"); fp != 3 {
		t.Fatalf("fight_point %d", fp)
	}
	if ts := queryInt(t, d, "SELECT orb_ts FROM user_arena WHERE user_id = 'A';"); ts != 0 {
		t.Fatalf("orb_ts %d", ts)
	}

	// Full by another route with a clock left over: reset to 0.
	exec(t, d, "UPDATE user_arena SET orb_ts = 123 WHERE user_id = 'A';")
	_ = Arena.SyncOrbs(ctx, d, "A")
	if ts := queryInt(t, d, "SELECT orb_ts FROM user_arena WHERE user_id = 'A';"); ts != 0 {
		t.Fatalf("orb_ts %d", ts)
	}
	if left := must(Arena.OrbRestSeconds(ctx, d, "A")); left != 0 {
		t.Fatalf("OrbRestSeconds full %d", left)
	}
}

// The position is counted within the player's pool: a Sandbox account does not count.
func TestArenaLoadArenaInfo(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertUser(t, d, "A", 10)
	insertUser(t, d, "B", 10)
	c := insertUser(t, d, "C", 10)
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'C';")
	exec(t, d, "INSERT INTO user_arena (user_id, points, rank_id, max_rank_id, battle_cnt) VALUES ('A', 100, 1, 2, 7);")
	exec(t, d, "INSERT INTO user_arena (user_id, points) VALUES ('B', 200);")
	exec(t, d, "INSERT INTO user_arena (user_id, points) VALUES ('C', 500);")

	info := must(Arena.LoadArenaInfo(ctx, d, a))
	got := string(packets.Marshal(&packets.ArenaStandingResp{ArenaInfo: info}))
	want := `{"8jBJ7uKR":[{"h7eY3sAK":"A","JmFn3g9t":"1","U4pMNjy0":"100","69vnphig":"7","8CEu9Kcm":"0",` +
		`"20iEWRCV":"0","0rAkzg7L":"0","8uJ1XGwx":"2","2rqxaZ6K":"2","xL0p2MkY":""}]}`
	if got != want {
		t.Fatalf("ArenaInfo\n%s\nwant\n%s", got, want)
	}
	if info := must(Arena.LoadArenaInfo(ctx, d, c)); info[0].CurrentPosition != 1 {
		t.Fatalf("place Sandbox %d", info[0].CurrentPosition)
	}
}

func TestArenaPlayerSnapshot(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	insertUser(t, d, "P", 42)
	if snap := must(Arena.PlayerSnapshot(ctx, d, "P")); snap != nil {
		t.Fatal("without deck: nil expected")
	}
	u1 := insertUnit(t, d, "P", 10011, 5)
	u2 := insertUnit(t, d, "P", 20011, 7)
	// Arena deck (1) empty: the active deck (0) is used. The leader is the last unit of
	// member_type 0, otherwise the first.
	insertDeck(t, d, "P", 0, u2, 1, 0)
	insertDeck(t, d, "P", 0, u1, 0, 1)
	exec(t, d, "UPDATE user_info SET active_arena_deck = 1 WHERE id = 'P';")
	exec(t, d, "UPDATE user_units SET limit_over_hp = 5, ext_hp = 7, unit_img_type = 2 WHERE user_unit_id = $1;", u1)

	snap := must(Arena.PlayerSnapshot(ctx, d, "P"))
	if snap == nil {
		t.Fatal("nil snapshot")
	}
	if snap.Name != "name-P" || snap.Level != 42 || snap.LeaderUnitID != "10011" || snap.LeaderLv != 5 ||
		snap.LeaderImgType != 2 || snap.RankID != 1 || snap.Points != 0 || snap.IsBot {
		t.Fatalf("snapshot %+v", snap)
	}
	if snap.Team != `{"P_FRIEND_MESSAGE":"","P_GUILD_ID":"","P_LV":"42","P_USER_ID":"P"}` {
		t.Fatalf("squad %s", snap.Team)
	}
	wantParty := `[{"P_DISPORDER":"0","P_MEMBER_TYPE":"1","P_USER_UNIT_ID":"` + itoa(u2) + `"},` +
		`{"P_DISPORDER":"1","P_MEMBER_TYPE":"0","P_USER_UNIT_ID":"` + itoa(u1) + `"}]`
	if snap.Party != wantParty {
		t.Fatalf("party\n%s\nwant\n%s", snap.Party, wantParty)
	}
	wantUnit := `{"P_ADD_ATK":"0","P_ADD_DEF":"0","P_ADD_HEL":"0","P_ADD_HP":"0","P_ATK":"400","P_DEF":"300",` +
		`"P_EQP_ITEM_ID":"0","P_EQP_ITEM_ID2":"0","P_EXTRA_PASSIVE_SKILL_ID":"0","P_EXTRA_PASSIVE_SKILL_ID2":"0",` +
		`"P_EXTRA_SKILL_ID":"0","P_EXTRA_SKILL_LV":"0","P_EXT_ATK":"0","P_EXT_DEF":"0","P_EXT_HEL":"0","P_EXT_HP":"12",` +
		`"P_FE_INFO":"1@2","P_HEL":"200","P_HP":"1000","P_IMG_TYPE":"2","P_LV":"5","P_OMNI_LV":"0","P_SKILL_ID":"10011",` +
		`"P_SKILL_LV":"3","P_UNIT_ID":"10011","P_UNIT_TYPE_ID":"2","P_USER_UNIT_ID":"` + itoa(u1) + `"}`
	if !strings.HasSuffix(snap.Units, ","+wantUnit+"]") {
		t.Fatalf("units\n%s\nwant at the end\n%s", snap.Units, wantUnit)
	}

	// A unit no longer owned is skipped; the requested order is kept.
	rows := must(Arena.UnitRows(ctx, d, "P", []uint32{u2, 999999, u1}))
	if len(rows) != 2 || rows[0]["P_USER_UNIT_ID"] != itoa(u2) || rows[1]["P_USER_UNIT_ID"] != itoa(u1) {
		t.Fatalf("UnitRows %v", rows)
	}
}

func TestJSONObjects(t *testing.T) {
	got := WriteJSONObjects([]ArenaJsonObject{{"b": "x\"y", "a": "1"}, {}})
	if got != `[{"a":"1","b":"x\"y"},{}]` {
		t.Fatalf("writing %s", got)
	}
	if WriteJSONObjects(nil) != "[]" {
		t.Fatal("empty")
	}
	list, err := ReadJSONObjects(` [{"k":"vé","k":"w"}, {}] rest`)
	if err != nil || len(list) != 2 || list[0]["k"] != "w" || len(list[1]) != 0 {
		t.Fatalf("reading %v %v", list, err)
	}
	for _, bad := range []string{"", `[{"k":1}]`, `{"k":"v"}`, `[{"k":"v"}`} {
		if _, err := ReadJSONObjects(bad); err == nil {
			t.Errorf("%q: error expected", bad)
		}
	}
}

// The bot Kevin (npc_mst 2, no BB) brought to the attacker's level 30: stats of UnitMst 50083
// (max_lv 60) computed by hand, BB taken from the archive.
func TestArenaBotSnapshotOracle(t *testing.T) {
	useOracle(t)
	if Arena.BotSnapshot("ARENABOT9", 30, 0) != nil || Arena.BotSnapshot("P", 30, 0) != nil {
		t.Fatal("unknown id: nil expected")
	}
	snap := Arena.BotSnapshot("ARENABOT2", 30, 1300)
	if snap == nil {
		t.Fatal("bot nil")
	}
	if snap.Name != "Kevin" || snap.Level != 30 || snap.Points != 1300 || snap.RankID != Arena.RankForPoints(1300) ||
		!snap.IsBot || snap.LeaderUnitID != "50083" || snap.LeaderLv != 30 || snap.LeaderImgType != 0 {
		t.Fatalf("bot %+v", snap)
	}
	if snap.Team != `{"P_FRIEND_MESSAGE":"","P_GUILD_ID":"","P_LV":"30","P_USER_ID":"ARENABOT2"}` {
		t.Fatalf("squad %s", snap.Team)
	}
	// 2025 + (3245-2025)*29/59 = 2624; 808 + 394*29/59 = 1001; 832 + 383*29/59 = 1020;
	// 405 + 345*29/59 = 574.
	want := `{"P_ATK":"1001","P_DEF":"1020","P_EQP_ITEM_ID":"0","P_HEL":"574","P_HP":"2624","P_LV":"30",` +
		`"P_SKILL_ID":"50083","P_SKILL_LV":"1","P_UNIT_ID":"50083","P_UNIT_TYPE_ID":"5","P_USER_UNIT_ID":"71408"}`
	if !strings.Contains(snap.Units, want) {
		t.Fatalf("units\n%s\nwithout\n%s", snap.Units, want)
	}
	// The bot's level is bounded to 1..100, each unit's to its max_lv.
	if s := Arena.BotSnapshot("ARENABOT2", 500, 0); s.Level != 100 || !strings.Contains(s.Units, `"P_LV":"60"`) {
		t.Fatalf("levels %d %s", s.Level, s.Units)
	}
}
