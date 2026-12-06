package admincore

// Batch W4: profile, writes, export and deletion of a player.

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

var admin = AdminActor(1, "admin", "127.0.0.1")

// withTables returns a level table (20 rows, EXP of level l = 100 l, energy 10 + l), a
// level cap of 15, a dungeon key (3, cap 50) and a V2 ticket (7).
func withTables(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	var prog []packets.UserLevelMst
	for l := 1; l <= 20; l++ {
		prog = append(prog, packets.UserLevelMst{Level: packets.I32Str(l), Exp: packets.I64Str(100 * l), Energy: packets.U32Str(10 + l)})
	}
	init := c.InitializeResp()
	init.Progression = prog
	init.Defines.MaxTeamLv = 15
	init.DungeonKeys = []packets.DungeonKeyMst{{ID: 3, Name: "Test key", PossessionLimit: 50}}
	ticket := packets.I32Str(7)
	c.UserInfoResp().SummonTicketV2 = []packets.SummonTicketV2Mst{{ID: &ticket}}
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

func one(t *testing.T, d db.Database, sql string, args ...any) db.Row {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0)
}

// lastAudit returns the last audit row of an action.
func lastAudit(t *testing.T, d *db.DB, action string) audit.Record {
	t.Helper()
	recs, err := audit.List(ctx, d, audit.Filter{Action: action, Limit: 1})
	if err != nil || len(recs) == 0 {
		t.Fatalf("audit %s: %v %d", action, err, len(recs))
	}
	return recs[0]
}

func i64(v int64) *int64 { return &v }

func TestLevelAndExp(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	if l := s.Limits(); l.MaxLevel != 15 || !l.LevelTable {
		t.Fatalf("bounds: %+v", l)
	}
	// Rejected: level out of bounds, EXP outside the tier; nothing is written, everything is
	// audited.
	for _, c := range []struct{ level, exp int64 }{{0, 0}, {16, 0}, {5, 600}, {5, -1}, {15, 1}} {
		if _, err := s.SetLevel(ctx, admin, "P1", c.level, c.exp, ""); AsError(err) == nil || AsError(err).Code != "out_of_bounds" {
			t.Errorf("SetLevel(%d, %d): %v", c.level, c.exp, err)
		}
		if r := lastAudit(t, d, "players.level.update"); r.Result != audit.ResultRefused {
			t.Errorf("refusal not audited: %+v", r)
		}
	}
	if r := one(t, d, "SELECT level, exp FROM user_info WHERE id = 'P1';"); r.Int64("level") != 12 || r.Int64("exp") != 0 {
		t.Fatalf("a refusal wrote: %d %d", r.Int64("level"), r.Int64("exp"))
	}
	res, err := s.SetLevel(ctx, admin, "P1", 5, 599, "test run")
	if err != nil || res.BeforeLevel != 12 || res.AfterLevel != 5 || res.AfterExp != 599 {
		t.Fatalf("SetLevel: %+v %v", res, err)
	}
	if r := lastAudit(t, d, "players.level.update"); r.Result != audit.ResultOK || !strings.Contains(r.AfterJSON, "test run") {
		t.Errorf("audit: %+v", r)
	}
	// Adding EXP through the game loop: 12 → 14 (1,300 + 1,400), 5 left; energy is refilled
	// beyond the maximum.
	exec(t, d, "UPDATE user_info SET energy = 3, energy_full_ts = 0, fight_point = 0, max_fight_point = 3 WHERE id = 'P2';")
	res, err = s.AddExp(ctx, admin, "P2", 2705, "")
	if err != nil || !res.Leveled || res.AfterLevel != 14 || res.AfterExp != 5 {
		t.Fatalf("AddExp: %+v %v", res, err)
	}
	if r := one(t, d, "SELECT level, exp, energy, fight_point FROM user_info WHERE id = 'P2';"); r.Int64("level") != 14 ||
		r.Int64("exp") != 5 || r.Int64("energy") < 24 || r.Int64("fight_point") != 3 {
		t.Errorf("after AddExp: level %d exp %d energy %d orbs %d", r.Int64("level"), r.Int64("exp"), r.Int64("energy"), r.Int64("fight_point"))
	}
	// At the cap (15), nothing is left.
	if res, err = s.AddExp(ctx, admin, "P2", 100000, ""); err != nil || res.AfterLevel != 15 || res.AfterExp != 0 {
		t.Errorf("AddExp at the cap: %+v %v", res, err)
	}
	if _, err := s.AddExp(ctx, admin, "P2", 0, ""); AsError(err) == nil {
		t.Error("AddExp(0) accepted")
	}
	if _, err := s.AddExp(ctx, admin, "nobody", 10, ""); err != ErrNoPlayer {
		t.Errorf("unknown player: %v", err)
	}
	// Energy: full for the level.
	exec(t, d, "UPDATE user_info SET energy = 0, energy_full_ts = 4000000000 WHERE id = 'P3';")
	if err := s.RefillEnergy(ctx, admin, "P3", ""); err != nil {
		t.Fatal(err)
	}
	if r := one(t, d, "SELECT energy, energy_full_ts FROM user_info WHERE id = 'P3';"); r.Int64("energy") != 22 {
		t.Errorf("energy: %d (%d)", r.Int64("energy"), r.Int64("energy_full_ts"))
	}
}

func TestCountersAndRename(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	if _, _, err := s.ChangeCounters(ctx, admin, "P1", CounterChange{Honor: &Change{Set: i64(1000000)}}); AsError(err) == nil {
		t.Error("honor 1,000,000 accepted")
	}
	if _, _, err := s.ChangeCounters(ctx, admin, "P1", CounterChange{UnitSlots: &Change{Set: i64(3601)}}); AsError(err) == nil {
		t.Error("3,601 bought unit slots accepted")
	}
	for i := 0; i < 3; i++ {
		exec(t, d, "INSERT INTO user_warehouse_rows (user_id, item_id, item_num) VALUES ('P1', $1, 1);", 100+i)
	}
	if _, _, err := s.ChangeCounters(ctx, admin, "P1", CounterChange{WarehouseSlots: &Change{Set: i64(2)}}); AsError(err) == nil {
		t.Error("fewer slots than stacks accepted")
	}
	if _, _, err := s.ChangeCounters(ctx, admin, "P1", CounterChange{Reason: "nothing"}); AsError(err) == nil {
		t.Error("empty request accepted")
	}
	before, after, err := s.ChangeCounters(ctx, admin, "P1", CounterChange{Honor: &Change{Set: i64(999999)},
		SummonTickets: &Change{Delta: i64(150)}, WarehouseSlots: &Change{Set: i64(250)}, Reason: "compensation"})
	if AsError(err) == nil || err == nil {
		// A delta beyond the cap is rejected, as for currencies.
		t.Errorf("delta of 150 tickets accepted: %v %v %v", before, after, err)
	}
	_, after, err = s.ChangeCounters(ctx, admin, "P1", CounterChange{Honor: &Change{Set: i64(999999)},
		SummonTickets: &Change{Delta: i64(60)}, WarehouseSlots: &Change{Set: i64(250)}, Reason: "compensation"})
	if err != nil || after["friend_points"] != 999999 || after["summon_tickets"] != 60 || after["max_warehouse_count"] != 250 {
		t.Fatalf("counters: %v %v", after, err)
	}
	if _, after, _ = s.ChangeCounters(ctx, admin, "P1", CounterChange{SummonTickets: &Change{Delta: i64(60)}}); after["summon_tickets"] != 99 {
		t.Errorf("capped tickets: %v", after)
	}
	if r := lastAudit(t, d, "players.counters.update"); r.Result != audit.ResultOK || !strings.Contains(i18n.Decode("en", r.Summary), "summon tickets 60 → 99") {
		t.Errorf("audit: %+v", r)
	}
	// Name: the game rule, nothing is silently adjusted.
	for _, bad := range []string{"", "   ", "<b>", "Nine chars", "a\x01"} {
		if _, err := s.RenamePlayer(ctx, admin, "P1", bad, ""); AsError(err) == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	if old, err := s.RenamePlayer(ctx, admin, "P1", "Élise", ""); err != nil || old != "Alice" {
		t.Fatalf("RenamePlayer: %q %v", old, err)
	}
	if r := one(t, d, "SELECT username FROM user_info WHERE id = 'P1';"); r.String("username") != "Élise" {
		t.Errorf("name: %q", r.String("username"))
	}
	// End of session: token_hash to NULL; without a session, nothing is written.
	exec(t, d, "UPDATE gumi_live_users SET token_hash = 'abc' WHERE id = 'GUMI-A1';")
	if ended, err := s.EndSession(ctx, admin, "P1", ""); err != nil || !ended {
		t.Fatalf("EndSession: %v %v", ended, err)
	}
	if r := one(t, d, "SELECT COUNT(*) AS n FROM gumi_live_users WHERE id = 'GUMI-A1' AND token_hash IS NULL;"); r.Int64("n") != 1 {
		t.Error("session not closed")
	}
	if ended, err := s.EndSession(ctx, admin, "P1", ""); err != nil || ended {
		t.Errorf("second EndSession: %v %v", ended, err)
	}
}

func TestItemsAndHoldings(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	if _, _, err := s.ChangeItem(ctx, admin, "P1", 0, Change{Delta: i64(1)}, ""); AsError(err) == nil {
		t.Error("item 0 accepted")
	}
	if b, a, err := s.ChangeItem(ctx, admin, "P1", 20000, Change{Delta: i64(5)}, "test run"); err != nil || b != 0 || a != 5 {
		t.Fatalf("addition: %d %d %v", b, a, err)
	}
	if r := one(t, d, "SELECT COALESCE(SUM(item_num), 0) AS n FROM user_warehouse_rows WHERE user_id = 'P1' AND item_id = 20000;"); r.Int64("n") != 5 {
		t.Errorf("storage not reconciled: %d", r.Int64("n"))
	}
	if _, a, err := s.ChangeItem(ctx, admin, "P1", 20000, Change{Delta: i64(-2)}, ""); err != nil || a != 3 {
		t.Fatalf("withdrawal: %d %v", a, err)
	}
	if _, _, err := s.ChangeItem(ctx, admin, "P1", 20000, Change{Set: i64(10000)}, ""); AsError(err) == nil {
		t.Error("10,000 items accepted")
	}
	if r := one(t, d, "SELECT item_num FROM user_items WHERE user_id = 'P1' AND item_id = 20000;"); r.Int64("item_num") != 3 {
		t.Errorf("a refusal wrote: %d", r.Int64("item_num"))
	}
	if _, a, err := s.ChangeItem(ctx, admin, "P1", 20000, Change{Set: i64(0)}, ""); err != nil || a != 0 {
		t.Fatalf("setting to 0: %d %v", a, err)
	}
	if r := one(t, d, "SELECT COUNT(*) AS n FROM user_items WHERE user_id = 'P1' AND item_id = 20000;"); r.Int64("n") != 0 {
		t.Error("stack at 0 kept in user_items")
	}
	if r := one(t, d, "SELECT COALESCE(SUM(item_num), 0) AS n FROM user_warehouse_rows WHERE user_id = 'P1' AND item_id = 20000;"); r.Int64("n") != 0 {
		t.Errorf("storage: %d", r.Int64("n"))
	}
	if r := lastAudit(t, d, "players.items.update"); r.Result != audit.ResultOK || !strings.Contains(i18n.Decode("en", r.Summary), "3 → 0") {
		t.Errorf("audit: %+v", r)
	}
	// Secondary inventories.
	if _, _, err := s.ChangeHolding(ctx, admin, "P1", "key", "4", Change{Set: i64(1)}, ""); AsError(err) == nil {
		t.Error("unknown key accepted")
	}
	if _, _, err := s.ChangeHolding(ctx, admin, "P1", "key", "3", Change{Set: i64(51)}, ""); AsError(err) == nil {
		t.Error("key above its cap accepted")
	}
	if _, a, err := s.ChangeHolding(ctx, admin, "P1", "key", "3", Change{Delta: i64(70)}, ""); AsError(err) == nil {
		t.Errorf("delta above the cap: %d %v", a, err)
	}
	if _, a, err := s.ChangeHolding(ctx, admin, "P1", "key", "3", Change{Set: i64(50)}, ""); err != nil || a != 50 {
		t.Fatalf("key: %d %v", a, err)
	}
	if _, _, err := s.ChangeHolding(ctx, admin, "P1", "ticket_v2", "8", Change{Set: i64(1)}, ""); AsError(err) == nil {
		t.Error("unknown V2 ticket accepted")
	}
	for _, v := range []int64{5, 0} {
		if _, a, err := s.ChangeHolding(ctx, admin, "P1", "ticket_v2", "7", Change{Set: i64(v)}, ""); err != nil || a != v {
			t.Fatalf("V2 ticket %d: %d %v", v, a, err)
		}
	}
	if r := one(t, d, "SELECT COUNT(*) AS n FROM user_summon_tickets_v2 WHERE user_id = 'P1' AND ticket_id = 7 AND count = 0;"); r.Int64("n") != 1 {
		t.Error("V2 ticket at 0: the row must stay")
	}
	if _, a, err := s.ChangeHolding(ctx, admin, "P1", "medal", "slot_medal", Change{Delta: i64(40)}, ""); err != nil || a != 40 {
		t.Fatalf("medal: %d %v", a, err)
	}
	if _, _, err := s.ChangeHolding(ctx, admin, "P1", "medal", "x y", Change{Delta: i64(1)}, ""); AsError(err) == nil {
		t.Error("invalid medal id accepted")
	}
	if _, a, err := s.ChangeHolding(ctx, admin, "P1", "sp", "", Change{Set: i64(99999)}, ""); err != nil || a != 99999 {
		t.Fatalf("SP: %d %v", a, err)
	}
	if _, _, err := s.ChangeHolding(ctx, admin, "P1", "sp", "", Change{Set: i64(100000)}, ""); AsError(err) == nil {
		t.Error("SP above 99,999 accepted")
	}
	// A former French name, posted by a page served before 2026-12-06: accepted for one release.
	if _, a, err := s.ChangeHolding(ctx, admin, "P1", "medaille", "slot_medal", Change{Delta: i64(1)}, ""); err != nil || a != 41 {
		t.Fatalf("former inventory name medaille: %d %v", a, err)
	}
	if _, _, err := s.ChangeHolding(ctx, admin, "P1", "unknown", "1", Change{Set: i64(1)}, ""); AsError(err) == nil {
		t.Error("unknown inventory accepted")
	}
	inv, err := s.PlayerInventory(ctx, "P1")
	if err != nil || len(inv.Keys) != 1 || inv.Keys[0].Count != 50 || inv.Keys[0].Extra != 50 || len(inv.TicketsV2) != 1 ||
		len(inv.Medals) != 1 || inv.SummonerSP != 99999 {
		t.Errorf("inventory: %+v %v", inv, err)
	}
	// The total owned counts the bars (outside user_items).
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('P1', 30000, 4);")
	exec(t, d, "INSERT INTO user_equip_items (user_id, disp_order, item_id, item_num) VALUES ('P1', 0, 30000, 2), ('P1', 1, 30001, 1);")
	inv, _ = s.PlayerInventory(ctx, "P1")
	totals := map[string][2]int64{}
	for _, st := range inv.Items {
		totals[st.ID] = [2]int64{st.Count, st.Total}
	}
	if totals["30000"] != [2]int64{4, 6} || totals["30001"] != [2]int64{0, 1} {
		t.Errorf("totals: %v", totals)
	}
}

func TestFilterPlayers(t *testing.T) {
	s, d := newService(t)
	gme.ResetActivity()
	exec(t, d, "UPDATE user_info SET level = 30 WHERE id = 'P2';")
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'P3';")
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = 1799990000 WHERE id = 'GUMI-B2';")
	ids := func(f PlayerFilter) string {
		t.Helper()
		_, rows, err := s.FilterPlayers(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		f    PlayerFilter
		want string
	}{
		{PlayerFilter{}, "P2,P1,P3"}, // most recently active first, then by id
		{PlayerFilter{MinLevel: 20}, "P2"},
		{PlayerFilter{MaxLevel: 20}, "P1,P3"},
		{PlayerFilter{WithAccount: true}, "P1"},
		{PlayerFilter{Sandbox: "exclude"}, "P2,P1"},
		{PlayerFilter{Sandbox: "only"}, "P3"},
		{PlayerFilter{ActiveSince: 1799980000}, "P2"},
		{PlayerFilter{Query: "ali"}, "P1,P3"},
		{PlayerFilter{Query: "271 828 182"}, "P1"},
		{PlayerFilter{Limit: 1, Offset: 1}, "P1"},
	} {
		if got := ids(c.f); got != c.want {
			t.Errorf("%+v: %s, want %s", c.f, got, c.want)
		}
	}
}

// seedPlayers inserts rows for P1 and P2, including two-sided rows and references.
func seedPlayers(t *testing.T, d *db.DB) {
	t.Helper()
	for _, sql := range []string{
		"INSERT INTO user_items (user_id, item_id, item_num) VALUES ('P1', 20000, 3), ('P2', 20000, 7);",
		"INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec) VALUES ('P1', 10011, 1, 1, 1, 1, 1), ('P2', 10011, 1, 2, 2, 2, 2);",
		"INSERT INTO user_presents (user_id, present_type, target_id, target_cnt) VALUES ('P1', 3, '', 10), ('P2', 3, '', 20);",
		"INSERT INTO user_relations (user_id, other_id, state, created_at) VALUES ('P1', 'P2', 1, 0), ('P2', 'P1', 1, 0), ('P2', 'P3', 1, 0);",
		"INSERT INTO user_gifts (user_id, from_user_id, gift_id, day) VALUES ('P2', 'P1', 1, 'd'), ('P2', 'P3', 1, 'd');",
		"INSERT INTO user_helper_lends (user_id, borrower_id, day, honor) VALUES ('P2', 'P1', 'd', 5), ('P1', 'P2', 'd', 5);",
		"INSERT INTO raid_blacklist (user_id, target_user_id, created_at) VALUES ('P2', 'P1', 0);",
		"INSERT INTO raid_user (user_id) VALUES ('P1'), ('P2');",
		"INSERT INTO arena_battle (attacker_id, defender_id, enemy_team, enemy_party, enemy_units) VALUES ('P1', 'P2', '', '', ''), ('P2', 'P1', '', '', '');",
		"INSERT INTO level_race (user_id, reached_at) VALUES ('P1', 10);",
		"INSERT INTO account_transfers (from_user_id, to_gumi_user_id, to_user_id, via, created_at) VALUES ('', 'GUMI-A1', 'P1', 'code', 1);",
		"INSERT INTO account_page_tokens (id, token_hash, user_id, created_at, expires_at) VALUES (1, 'h', 'P1', 0, 0);",
		"UPDATE user_info SET reinforce_user_id = 'P1' WHERE id = 'P2';",
		"UPDATE gumi_live_users SET token_hash = 'secret-token-hash', device_key = 'device-secret' WHERE id = 'GUMI-A1';",
		"INSERT INTO push_endpoints (user_id, endpoint, p256dh, auth, token_hash, created_at, updated_at) VALUES ('P1', 'http://ntfy/upsecret-topic-p1?up=1', 'key1', 'push-auth-secret', 'h1', 0, 0), ('P2', 'http://ntfy/upTopicP2?up=1', 'key2', 'a2', 'h2', 0, 0);",
	} {
		exec(t, d, sql)
	}
}

func TestExportPlayer(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	seedPlayers(t, d)
	data, name, err := s.ExportPlayer(ctx, admin, "P1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "bf-player-P1-") || !strings.HasSuffix(name, ".json") {
		t.Errorf("name: %s", name)
	}
	var exp PlayerExport
	if err := json.Unmarshal(data, &exp); err != nil {
		t.Fatal(err)
	}
	if exp.Format != "bf-player/1" || exp.Player["username"] != "Alice" || exp.Schema["migrations"] == 0 || exp.ServerCommit == "" {
		t.Errorf("envelope: %+v %+v %v", exp.Player, exp.Schema, exp.ServerCommit)
	}
	if len(exp.Tables) != len(playerTables) || len(exp.Tables["user_info"]) != 1 || len(exp.Tables["user_relations"]) != 2 ||
		len(exp.Tables["arena_battle"]) != 2 || len(exp.Tables["user_helper_lends"]) != 2 {
		t.Errorf("tables: %d user_info=%d relations=%d arena=%d", len(exp.Tables), len(exp.Tables["user_info"]),
			len(exp.Tables["user_relations"]), len(exp.Tables["arena_battle"]))
	}
	// No secret in clear text.
	for _, secret := range []string{"secret-token-hash", "device-secret", "pbkdf2", "secret-topic", "push-auth-secret"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("secret %q exported", secret)
		}
	}
	if pe := exp.Tables["push_endpoints"]; len(pe) != 1 || *pe[0]["endpoint"] != "***" {
		t.Errorf("push registration: %v", pe)
	}
	if acc := exp.Tables["player_accounts"]; len(acc) != 1 || acc[0]["password_hash"] == nil || *acc[0]["password_hash"] != "***" {
		t.Errorf("account: %v", acc)
	}
	r := lastAudit(t, d, "players.export")
	if r.Result != audit.ResultOK || r.TargetID != "P1" || !strings.Contains(r.AfterJSON, name) {
		t.Errorf("audit: %+v", r)
	}
	if last, err := s.LastExport(ctx, "P1"); err != nil || last != r.CreatedAt {
		t.Errorf("LastExport: %d %v", last, err)
	}
	if _, _, err := s.ExportPlayer(ctx, admin, "nobody"); err != ErrNoPlayer {
		t.Errorf("unknown player: %v", err)
	}
}

func TestDeletePlayer(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	seedPlayers(t, d)
	// The log at the service's time: "export less than an hour old".
	audit.SetClock(s.Now)
	t.Cleanup(func() { audit.SetClock(nil) })
	// Without a recent export: rejected, nothing moves.
	if _, err := s.DeletePlayer(ctx, admin, "P1", DeleteOptions{}); AsError(err) == nil || AsError(err).Code != "export_required" {
		t.Fatalf("without an export: %v", err)
	}
	if r := lastAudit(t, d, "players.delete"); r.Result != audit.ResultRefused {
		t.Errorf("refusal not audited: %+v", r)
	}
	p2Before, _, err := readPlayer(ctx, d, "P2")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ExportPlayer(ctx, admin, "P1"); err != nil {
		t.Fatal(err)
	}
	rep, err := s.DeletePlayer(ctx, admin, "P1", DeleteOptions{Reason: "requested by the player"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rows["user_info"] != 1 || rep.Rows["user_relations"] != 2 || rep.Total == 0 {
		t.Errorf("tally: %+v", rep)
	}
	// No row of the player remains, except the traces kept.
	after, _, err := readPlayer(ctx, d, "P1")
	if err != nil {
		t.Fatal(err)
	}
	for _, tb := range playerTables {
		n := len(after[tb.Name])
		switch tb.Name {
		case "level_race", "account_transfers":
			if n != 1 {
				t.Errorf("%s: %d row(s), the trace should have stayed", tb.Name, n)
			}
		case "arena_battle": // the battle where they defended remains
			if n != 1 || *after[tb.Name][0]["attacker_id"] != "P2" {
				t.Errorf("arena_battle: %v", after[tb.Name])
			}
		case "gumi_live_users", "transfer_device_claims":
			// the device subquery goes through user_info, deleted
		default:
			if n != 0 {
				t.Errorf("%s: %d row(s) left", tb.Name, n)
			}
		}
	}
	if r := one(t, d, "SELECT COUNT(*) AS n FROM gumi_live_users WHERE id = 'GUMI-A1' AND token_hash IS NULL;"); r.Int64("n") != 1 {
		t.Error("device: the row must stay, session closed")
	}
	// The other players are intact, except their links with P1.
	p2After, _, err := readPlayer(ctx, d, "P2")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"user_items", "user_units", "user_presents", "raid_user", "push_endpoints"} {
		if a, b := jsonOf(p2Before[name]), jsonOf(p2After[name]); a != b {
			t.Errorf("P2 %s changed:\n%s\n%s", name, a, b)
		}
	}
	if len(p2After["user_relations"]) != 1 || len(p2After["user_gifts"]) != 1 || len(p2After["user_helper_lends"]) != 0 ||
		len(p2After["raid_blacklist"]) != 0 {
		t.Errorf("P2 links: relations %d gifts %d loans %d blocks %d", len(p2After["user_relations"]), len(p2After["user_gifts"]),
			len(p2After["user_helper_lends"]), len(p2After["raid_blacklist"]))
	}
	if r := one(t, d, "SELECT reinforce_user_id FROM user_info WHERE id = 'P2';"); r.String("reinforce_user_id") != "" {
		t.Error("helper chosen by P2 not reset")
	}
	if r := one(t, d, "SELECT COUNT(*) AS n FROM user_info;"); r.Int64("n") != 2 {
		t.Errorf("players left: %d", r.Int64("n"))
	}
	r := lastAudit(t, d, "players.delete")
	if r.Result != audit.ResultOK || !strings.Contains(r.AfterJSON, "requested by the player") || !strings.Contains(r.BeforeJSON, "Alice") {
		t.Errorf("audit: %+v", r)
	}
	// The device deleted on request.
	if _, _, err := s.ExportPlayer(ctx, admin, "P3"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeletePlayer(ctx, admin, "P3", DeleteOptions{DropDevice: true}); err != nil {
		t.Fatal(err)
	}
	if r := one(t, d, "SELECT COUNT(*) AS n FROM gumi_live_users WHERE id = 'GUMI-C3';"); r.Int64("n") != 0 {
		t.Error("device not deleted")
	}
	if _, err := s.DeletePlayer(ctx, admin, "P3", DeleteOptions{}); err != ErrNoPlayer {
		t.Errorf("second deletion: %v", err)
	}
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestSheetViews(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	seedPlayers(t, d)
	sheet, err := s.GetPlayerSheet(ctx, "P1")
	if err != nil {
		t.Fatal(err)
	}
	if sheet.FriendID != "271828182" || sheet.AccountName != "Hero" || !sheet.SessionOpen || sheet.UnitCapacity() != 400 ||
		sheet.LevelInfo.Next != 1300 || sheet.LevelInfo.EnergyMax != 22 {
		t.Errorf("sheet: %+v", sheet)
	}
	if _, err := s.GetPlayerSheet(ctx, "nobody"); err != ErrNoPlayer {
		t.Errorf("unknown: %v", err)
	}
	total, units, err := s.PlayerUnits(ctx, "P1", 0)
	if err != nil || total != 1 || len(units) != 1 || units[0].UnitID != 10011 {
		t.Errorf("units: %d %+v %v", total, units, err)
	}
	pr, err := s.PlayerProgress(ctx, "P1")
	if err != nil || pr.Relations != 1 || pr.LevelRaceAt != 10 || pr.RaidRank != 1 {
		t.Errorf("progress: %+v %v", pr, err)
	}
	dev, transfers, err := s.PlayerDevices(ctx, "P1")
	if err != nil || dev == nil || !dev.SessionOpen || len(transfers) != 1 || !transfers[0].Incoming {
		t.Errorf("device: %+v %+v %v", dev, transfers, err)
	}
	counts, err := s.PlayerRowCounts(ctx, "P1")
	if err != nil || len(counts) == 0 {
		t.Fatalf("accounts: %v %v", counts, err)
	}
	for _, c := range counts {
		if c.Name == "arena_battle" && (!c.Mixed || c.Rows != 2) {
			t.Errorf("arena_battle: %+v", c)
		}
	}
}
