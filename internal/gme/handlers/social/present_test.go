package social

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/gme/handlers"
)

// addPresent puts a present in the box and returns its present_id.
func addPresent(t *testing.T, d db.Database, userID string, presentType int32, target string, cnt int32, at int64) int64 {
	t.Helper()
	return exec(t, d, "INSERT INTO user_presents (user_id, present_type, target_id, target_cnt, present_date, unit_extra_skill)"+
		" VALUES ($1, $2, $3, $4, $5, 0) RETURNING present_id;", userID, presentType, target, cnt, at).At(0).Int64("present_id")
}

// claim runs PresentReceipt on a present (mode 1) and returns the decoded response.
func claim(t *testing.T, p player, id int64) map[string]any {
	t.Helper()
	return decode(t, success(t, PresentReceipt, p.body(`"o6uWU0Z7":[{"i1WQkh4G":"1","S1B82FHK":"`+itoa(id)+`"}]`)))
}

// claimed returns a present's is_receipt.
func claimed(t *testing.T, d db.Database, id int64) bool {
	t.Helper()
	return exec(t, d, "SELECT is_receipt FROM user_presents WHERE present_id = $1;", id).At(0).Int32("is_receipt") == 1
}

// int64Of returns an integer column of a setup row.
func int64Of(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	r := exec(t, d, sql, args...)
	if r.Empty() {
		return -1
	}
	return r.At(0).Int64("v")
}

func TestPresentReceiptPayouts(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	p := insertPlayer(t, d, "PA", 10, "5")
	exec(t, d, "UPDATE user_info SET zel = 100000000, gems = 9998, karma = 10, summon_tickets = 98 WHERE id = 'PA';")
	now := int64(1_800_000_000)

	// Zel above the cap: never lowered; gems capped at 9999.
	zel := addPresent(t, d, "PA", 3, "", 1000, now)
	gems := addPresent(t, d, "PA", 8, "", 5, now)
	resp := claim(t, p, zel)
	if _, ok := resp["qC2tJs4E"]; ok || len(list(resp, "6C0kzwM5")) == 0 || resp["fEi17cnx"] == nil {
		t.Errorf("zel blocks = %v", keys(resp))
	}
	claim(t, p, gems)
	if int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'PA';") != 100000000 ||
		int64Of(t, d, "SELECT gems AS v FROM user_info WHERE id = 'PA';") != 9999 || !claimed(t, d, zel) {
		t.Error("zel and gems")
	}
	// Karma: MAX(karma, MIN(karma + n, 99999999)).
	claim(t, p, addPresent(t, d, "PA", 11, "", 500, now))
	if int64Of(t, d, "SELECT karma AS v FROM user_info WHERE id = 'PA';") != 510 {
		t.Error("karma")
	}

	// Unit: max(target_cnt, 1) copies, unit_info and encyclopedia in the response.
	units := int64Of(t, d, "SELECT COUNT(*) AS v FROM user_units WHERE user_id = 'PA';")
	resp = claim(t, p, addPresent(t, d, "PA", 6, "10011", 2, now))
	if len(list(resp, "qC2tJs4E")) != 2 || len(list(resp, "GV81ctzR")) == 0 ||
		int64Of(t, d, "SELECT COUNT(*) AS v FROM user_units WHERE user_id = 'PA';") != units+2 {
		t.Errorf("units: %v", keys(resp))
	}
	for _, target := range []string{"abc", "999999999"} { // unreadable, missing from the archive
		id := addPresent(t, d, "PA", 6, target, 1, now)
		claim(t, p, id)
		if claimed(t, d, id) {
			t.Errorf("unit %q claimed", target)
		}
	}

	// Items: one stack; quantity 0 counts as 1.
	resp = claim(t, p, addPresent(t, d, "PA", 4, "20000", 3, now))
	claim(t, p, addPresent(t, d, "PA", 5, "10000", 0, now))
	if len(list(resp, "9wjrh74P")) == 0 || len(list(resp, "bd5Rj6pN")) == 0 || resp["VSRPkdId"] == nil ||
		int64Of(t, d, "SELECT item_num AS v FROM user_items WHERE user_id = 'PA' AND item_id = 20000;") != 3 ||
		int64Of(t, d, "SELECT item_num AS v FROM user_items WHERE user_id = 'PA' AND item_id = 10000;") != 1 {
		t.Errorf("items: %v", keys(resp))
	}

	// Medals: MIN(possession + n, 9999); target_id is the medal id.
	claim(t, p, addPresent(t, d, "PA", 12, "1", 15, now))
	claim(t, p, addPresent(t, d, "PA", 12, "1", 20000, now))
	if int64Of(t, d, "SELECT possession AS v FROM user_brave_medals WHERE user_id = 'PA' AND medal_id = 1;") != 9999 {
		t.Error("medals capped")
	}

	// SP: row created on demand, cap 99999; n5mdIUqj only then.
	resp = claim(t, p, addPresent(t, d, "PA", 17, "0", 0, now))
	if len(list(resp, "n5mdIUqj")) != 1 || int64Of(t, d, "SELECT sp AS v FROM user_summoner WHERE user_id = 'PA';") != 1 {
		t.Errorf("SP: %v", keys(resp))
	}
	claim(t, p, addPresent(t, d, "PA", 17, "0", 200000, now))
	if int64Of(t, d, "SELECT sp AS v FROM user_summoner WHERE user_id = 'PA';") != 99999 {
		t.Error("SP capped")
	}

	// Weapon: once; a second claim is paid without a second row.
	resp = claim(t, p, addPresent(t, d, "PA", 18, "20", 1, now))
	second := addPresent(t, d, "PA", 18, "20", 1, now)
	claim(t, p, second)
	unknownArm := addPresent(t, d, "PA", 18, "999", 1, now)
	claim(t, p, unknownArm)
	if len(list(resp, "dhMmbm5p")) == 0 || !claimed(t, d, second) || claimed(t, d, unknownArm) ||
		int64Of(t, d, "SELECT COUNT(*) AS v FROM user_summoner_arms WHERE user_id = 'PA' AND summoner_arm_id = 20;") != 1 {
		t.Errorf("weapon: %v", keys(resp))
	}

	// Plain tickets capped at 99; V2 by type; selector (+ unit pick tickets).
	claim(t, p, addPresent(t, d, "PA", 8000, "0", 5, now))
	resp = claim(t, p, addPresent(t, d, "PA", 8001, "8", 2, now))
	if int64Of(t, d, "SELECT summon_tickets AS v FROM user_info WHERE id = 'PA';") != 99 || len(list(resp, "a3d5d12i")) == 0 ||
		int64Of(t, d, "SELECT count AS v FROM user_summon_tickets_v2 WHERE user_id = 'PA' AND ticket_id = 8;") != 2 {
		t.Errorf("tickets: %v", keys(resp))
	}
	resp = claim(t, p, addPresent(t, d, "PA", 8005, "1", 0, now))
	if len(list(resp, "CGHaOZda")) < 2 || int64Of(t, d, "SELECT count AS v FROM user_selector_tickets WHERE user_id = 'PA' AND ticket_id = '1';") != 1 {
		t.Errorf("selector: %v / %v", keys(resp), resp["CGHaOZda"])
	}

	// Guild tokens: the member list (empty without a guild); event tokens.
	resp = claim(t, p, addPresent(t, d, "PA", 8002, "0", 40, now))
	if members, ok := resp["csIuech30"].([]any); !ok || len(members) != 0 ||
		int64Of(t, d, "SELECT guild_tokens AS v FROM user_info WHERE id = 'PA';") != 40 {
		t.Errorf("guild tokens: %v", keys(resp))
	}
	resp = claim(t, p, addPresent(t, d, "PA", 8004, "8", 30, now))
	if len(list(resp, "l234vdKs")) == 0 || int64Of(t, d, "SELECT count AS v FROM user_event_tokens WHERE user_id = 'PA' AND token_id = '8';") != 30 {
		t.Errorf("event tokens: %v", keys(resp))
	}

	// Unknown: left unclaimed.
	for _, c := range []struct {
		ty     int32
		target string
	}{{99, "1"}, {8001, "424242"}, {8004, "424242"}, {8005, "424242"}} {
		id := addPresent(t, d, "PA", c.ty, c.target, 1, now)
		claim(t, p, id)
		if claimed(t, d, id) {
			t.Errorf("type %d target %s claimed", c.ty, c.target)
		}
	}

	// Dungeon key: MAX(possession, MIN(…)), then the key inventory
	// (gme::dungeonKeyState, internal/gme/handlers/mission) in the response.
	resp = claim(t, p, addPresent(t, d, "PA", 9, "1", 100, now))
	if _, ok := resp["eFU7Qtb0"]; !ok || int64Of(t, d, "SELECT possession AS v FROM user_dungeon_keys WHERE user_id = 'PA' AND dungeon_key_id = 1;") != 50 {
		t.Errorf("key: %v", keys(resp))
	}
	exec(t, d, "UPDATE user_dungeon_keys SET possession = 86 WHERE user_id = 'PA';")
	claim(t, p, addPresent(t, d, "PA", 9, "1", 3, now))
	if int64Of(t, d, "SELECT possession AS v FROM user_dungeon_keys WHERE user_id = 'PA' AND dungeon_key_id = 1;") != 86 {
		t.Error("a key above the cap is never lowered")
	}

	// Replay, unreadable id, then receive all (mode 2 without an id).
	claim(t, p, zel)
	decode(t, success(t, PresentReceipt, p.body(`"o6uWU0Z7":[{"i1WQkh4G":"1","S1B82FHK":"abc"}]`)))
	left := int64Of(t, d, "SELECT COUNT(*) AS v FROM user_presents WHERE user_id = 'PA' AND is_receipt = 0;")
	all := addPresent(t, d, "PA", 3, "", 1, now)
	success(t, PresentReceipt, p.body(`"o6uWU0Z7":[{"i1WQkh4G":"2"}]`))
	if !claimed(t, d, all) || int64Of(t, d, "SELECT COUNT(*) AS v FROM user_presents WHERE user_id = 'PA' AND is_receipt = 0;") != left {
		t.Error("receive all: the unpayable ones stay")
	}
	// Unreadable body: error (session closed).
	res, err := call(t, PresentReceipt, p.body(`"o6uWU0Z7":[{"i1WQkh4G":1}]`))
	if err != nil || res.ErrorMsg != "Deserialization error" || res.Retry || res.ReturnHome {
		t.Errorf("read = %+v, %v", res, err)
	}
}

func TestPresentList(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("time zone Europe/Paris missing")
	}
	useZone(t, paris)
	freezeClock(t, 1_800_000_000)
	p := insertPlayer(t, d, "LA", 10, "6")
	old := addPresent(t, d, "LA", 3, "", 1, 1_799_000_000)
	recent := addPresent(t, d, "LA", 8, "", 2, 1_799_999_000)
	gone := addPresent(t, d, "LA", 4, "20000", 3, 1_799_999_500)
	exec(t, d, "UPDATE user_presents SET is_receipt = 1, receipt_date = $1 WHERE present_id = $2;", int64(1_800_000_000-3*86400), recent)
	exec(t, d, "UPDATE user_presents SET is_receipt = 1, receipt_date = $1 WHERE present_id = $2;", int64(1_800_000_000-3*86400-1), gone)
	exec(t, d, "UPDATE user_presents SET target_param = 'tp', description = 'desc', receipt_type = 2 WHERE present_id = $1;", old)

	raw := success(t, PresentList, p.body(""))
	want := `{"sEA41vFK":[` +
		`{"h7eY3sAK":"LA","S1B82FHK":"` + itoa(recent) + `","30Kw4WBa":"8","TdDHf59J":"","wJsB35iH":"2","37moriMq":"","i1WQkh4G":"0",` +
		`"fAi8Th5s":"1799999000","ya7UHG9v":"2027-01-15 08:43:20","0wmDb9vi":"1799740800","vo1GT3Rs":"2027-01-12 09:00:00",` +
		`"ZC0msu2L":"","DbMVG16I":"3","g85qMNxf":"1"},` +
		`{"h7eY3sAK":"LA","S1B82FHK":"` + itoa(old) + `","30Kw4WBa":"3","TdDHf59J":"","wJsB35iH":"1","37moriMq":"tp","i1WQkh4G":"2",` +
		`"fAi8Th5s":"1799000000","ya7UHG9v":"2027-01-03 19:13:20","0wmDb9vi":"0","vo1GT3Rs":"","ZC0msu2L":"desc","DbMVG16I":"1","g85qMNxf":"0"}]}`
	if raw != want {
		t.Errorf("PresentList =\n%s\nwant\n%s", raw, want)
	}
}

// keys returns the keys of a response (for failure messages).
func keys(m map[string]any) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return strings.Join(out, ",")
}

// Intended deviation (E5): PresentReceipt validates only the player's pending presents,
// each once. The C++ added every pending present for EACH node without an id (n × k
// validations in the transaction) and validated each id sent; what is paid does not
// change.
func TestPresentReceiptBoundedList(t *testing.T) {
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	pa := insertPlayer(t, d, "PA", 10, "5")
	insertPlayer(t, d, "PB", 10, "6")
	now := int64(1_800_000_000)
	var mine []int64
	for i := 0; i < 50; i++ {
		mine = append(mine, addPresent(t, d, "PA", 3, "", 10, now))
	}
	theirs := addPresent(t, d, "PB", 3, "", 10, now)
	done := addPresent(t, d, "PA", 3, "", 10, now)
	exec(t, d, "UPDATE user_presents SET is_receipt = 1 WHERE present_id = $1;", done)

	var logs cachetest.Logs
	handlers.SetLogger(logs.Logger())
	t.Cleanup(func() { handlers.SetLogger(quiet) })

	nodes := strings.Repeat(`{"i1WQkh4G":"2"},`, 3000) +
		`{"i1WQkh4G":"1","S1B82FHK":"` + itoa(theirs) + `"},{"i1WQkh4G":"1","S1B82FHK":"` + itoa(done) + `"},` +
		`{"i1WQkh4G":"1","S1B82FHK":"` + itoa(mine[7]) + `"}`
	success(t, PresentReceipt, pa.body(`"o6uWU0Z7":[`+nodes+`]`))

	for _, id := range mine {
		if !claimed(t, d, id) {
			t.Fatalf("gift %d not claimed", id)
		}
	}
	if claimed(t, d, theirs) {
		t.Fatal("PB's gift was claimed by PA")
	}
	if zel := int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'PA';"); zel != 100000+50*10 {
		t.Fatalf("PA's zel: %d (want %d)", zel, 100000+50*10)
	}
	// One log line for the two rejected ids (the C++ wrote one per useless validation:
	// 3,000 × 50 duplicates, plus the two).
	refused := 0
	for _, m := range logs.Messages() {
		if strings.Contains(m, "already claimed or not owned") {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d rows \"already claimed or not owned\", 1 expected", refused)
	}
}

// Review DB-1: a present claimed by another session between the SELECT and the UPDATE
// (two processes on one PostgreSQL database) is not paid a second time. A trigger
// simulates the other session: it marks the present claimed as soon as the zel is paid.
func TestPresentReceiptConcurrentClaimRolledBack(t *testing.T) {
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	p := insertPlayer(t, d, "PA", 10, "5")
	id := addPresent(t, d, "PA", 3, "", 1000, 1_800_000_000)
	// The trigger is SQLite's: with -tags bfpgtest the database is PostgreSQL, whose translation
	// has no trigger; the test then has nothing to simulate the other session with.
	if _, err := d.Exec(ctx, "CREATE TRIGGER other_session AFTER UPDATE OF zel ON user_info"+
		" BEGIN UPDATE user_presents SET is_receipt = 1 WHERE present_id = "+itoa(id)+"; END;"); err != nil {
		if strings.Contains(err.Error(), "cannot translate") {
			t.Skip("needs a SQLite trigger: skipped on PostgreSQL")
		}
		t.Fatalf("CREATE TRIGGER: %v", err)
	}
	before := int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'PA';")

	res, err := call(t, PresentReceipt, p.body(`"o6uWU0Z7":[{"i1WQkh4G":"1","S1B82FHK":"`+itoa(id)+`"}]`))
	if err == nil && !res.IsError() {
		t.Error("claim of a present taken concurrently reported as a success")
	}
	if zel := int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'PA';"); zel != before {
		t.Fatalf("zel %d after the lost race, want %d (paid twice)", zel, before)
	}
}
