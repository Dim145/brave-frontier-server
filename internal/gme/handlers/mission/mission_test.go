package mission

// Tests of the batch L3 handlers: Mission.cpp helpers (loot, turns, levels, EXP),
// MissionContinue / MissionRestart, dungeon keys. Fresh, migrated SQLite database, cases
// checked by hand against the C++.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
	slog.SetDefault(quiet)
}

func newCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// newTestDB returns a fresh, migrated database, installed as theDb() for the test.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	theCache().FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	return d
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func login(userID string) string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + userID + `","iN7buP2h":"g-` + userID + `","iN7buP1i":"tok-` + userID + `"}]`
}

func insertPlayer(t *testing.T, d db.Database, userID string) {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", "g-"+userID, account.Sha256Hex("tok-"+userID))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, zel, gems)"+
		" VALUES ($1, $2, '', 'Test', 1, 1, 100000, 2);", userID, "g-"+userID)
}

func call(t *testing.T, fn handlers.Func, body string) handlers.HandleResult {
	t.Helper()
	var res handlers.HandleResult
	if err := handlers.Catch(func() error {
		var err error
		res, err = fn(ctx, handlers.NewSession("test"), body)
		return err
	}); err != nil {
		t.Fatalf("exception: %v", err)
	}
	return res
}

func TestDropParsers(t *testing.T) {
	for text, want := range map[string]uint32{"1": 1, "42": 42, "007": 7} {
		if got, err := dropNumber(text); err != nil || got != want {
			t.Errorf("dropNumber(%q) = %d, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "0", "-1", "+1", "1x", " 1", "4294967296"} {
		if _, err := dropNumber(text); err == nil || what(err) != "Invalid mission drop number: "+text {
			t.Errorf("dropNumber(%q): %v", text, err)
		}
	}

	// std::getline: an empty field followed by the separator succeeds, the end of stream fails.
	for _, c := range []struct {
		in   string
		want []string
		ok   bool
	}{
		{"a:b:c:d", []string{"a", "b", "c"}, true},
		{"a::c", []string{"a", "", "c"}, true},
		{"a:b:", nil, false},
		{"a:b", nil, false},
	} {
		got, ok := getlineFields(c.in, ':', 3)
		if ok != c.ok || (ok && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("getlineFields(%q) = %v, %v", c.in, got, ok)
		}
	}

	if _, err := parseUnitDrops("10011:1"); err == nil || what(err) != "Invalid mission drop unit entry: 10011:1" {
		t.Errorf("short entry: %v", err)
	}
	if _, err := parseUnitDrops("10011:1:7"); err == nil || what(err) != "Invalid mission drop unit type: 7" {
		t.Errorf("type 7: %v", err)
	}
	if units, err := parseUnitDrops(",,"); err != nil || len(units) != 0 {
		t.Errorf("empty entries: %v, %v", units, err)
	}

	c := newCache(t)
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 20000}, {ID: 10300}})
	items, err := parseItemDrops("20000:2,10300:1")
	if err != nil || !reflect.DeepEqual(items, []itemDrop{{20000, 2}, {10300, 1}}) {
		t.Errorf("parseItemDrops: %v, %v", items, err)
	}
	for in, msg := range map[string]string{
		"20000":            "Invalid mission item drop: 20000",
		"20000:1:2":        "Invalid mission item drop: 20000:1:2",
		"99999:1":          "Unknown or oversized mission item drop: 99999:1",
		"20000:1,":         "Trailing mission item delimiter",
		"20000:0":          "Invalid mission drop number: 0",
		"20000:3000000000": "Unknown or oversized mission item drop: 20000:3000000000",
	} {
		if _, err := parseItemDrops(in); err == nil || what(err) != msg {
			t.Errorf("parseItemDrops(%q): %v", in, err)
		}
	}
	if items, err := parseItemDrops(""); err != nil || len(items) != 0 {
		t.Errorf("empty: %v, %v", items, err)
	}
}

// Intended deviation (E7): MissionEnd caps zel and karma like the other gains, and
// rejects a loot list of more than 256 entries before reading it.
func TestMissionEndBounds(t *testing.T) {
	for _, c := range []struct{ current, gain, want uint64 }{
		{100, 50, 150},
		{99_999_990, 4_294_967_295, 99_999_999},
		{120_000_000, 10, 120_000_000}, // already above: never lowered
		{0, 0, 0},
	} {
		if got := addCapped(c.current, c.gain); got != c.want {
			t.Errorf("addCapped(%d, %d) = %d, want %d", c.current, c.gain, got, c.want)
		}
	}

	c := newCache(t)
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 20000}})
	list := func(n int) string { return strings.TrimSuffix(strings.Repeat("20000:1,", n), ",") }
	if items, err := parseItemDrops(list(kMaxDropEntries)); err != nil || len(items) != kMaxDropEntries {
		t.Fatalf("%d items: %d, %v", kMaxDropEntries, len(items), err)
	}
	if _, err := parseItemDrops(list(kMaxDropEntries + 1)); err == nil || what(err) != "Too many mission item drops: 257" {
		t.Fatalf("257 items: %v", err)
	}
	huge := strings.Repeat("10011:1:1,", 100_000)
	if _, err := parseUnitDrops(huge); err == nil || what(err) != "Too many mission drop units: 100001" {
		t.Fatalf("100,000 units: %v", err)
	}
	if units, err := parseUnitDrops(strings.Repeat(",", kMaxDropEntries-1)); err != nil || len(units) != 0 {
		t.Fatalf("256 empty entries: %v, %v", units, err)
	}
}

func TestRewardEncoders(t *testing.T) {
	units := []packets.UserUnitInfo{{UnitID: 40202, UserUnitID: 7}, {UnitID: 40204, UserUnitID: 8}, {UnitID: 1, UserUnitID: 9}}
	if got := encodeUnitDrops(units, []bool{true, false}); got != "40202:7:1:1,40204:8:0:1,1:9:0:1" {
		t.Errorf("encodeUnitDrops: %s", got)
	}
	rewards := forge.ParseClearRewards("3:0:500:0:0,8:0:1:0:0,11:0:30:0:0,17:0:5:0:0")
	if got := encodeClearBonus(rewards); got != "3:0:500,11:0:30,17:0:5" {
		t.Errorf("encodeClearBonus: %s", got)
	}
	for in, want := range map[string]int64{"2,1,2,1,1": 7, "": 0, "1,10,2,4,1,": 18, "2,,1": 0, "3,0": 0, "2,x": 0, "-1": 0} {
		if got := clearTurnCount(in); got != want {
			t.Errorf("clearTurnCount(%q) = %d, want %d", in, got, want)
		}
	}
	for in, want := range map[string]int32{"97,0": 97, "15": 15, "": 0, "-3": 0, "x": 0, "12abc": 12} {
		if got := leadingNumber(in); got != want {
			t.Errorf("leadingNumber(%q) = %d", in, got)
		}
	}
	if !helperIDCharacters("NEW00860687") || helperIDCharacters("a\x00b") || helperIDCharacters("é") {
		t.Error("helperIDCharacters")
	}
	if got := revivalFingerprint(4, "B1"); got != strings.ToUpper(got) || len(got) != 64 {
		t.Errorf("revivalFingerprint: %s", got)
	}
}

func TestMissionContinueAndRestart(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	exec(t, d, "INSERT INTO user_mission_runs (user_id, mission_id, started_at) VALUES ('alice', 12, 0);")
	serial := exec(t, d, "SELECT serial FROM user_mission_runs WHERE user_id = 'alice';").At(0).Int64("serial")
	exec(t, d, "UPDATE user_info SET open_mission_id = 12, open_mission_serial = $1 WHERE id = 'alice';", serial)
	s := itoa(serial)

	body := func(numSerial, breakSerial, status, blob string) string {
		return "{" + login("alice") + `,"Kz7qfSs5":[{"k9cxD7Ba":"` + numSerial + `","j3g5P4cq":"` + status + `"}],` +
			`"5PR2VmH1":[{"k9cxD7Ba":"` + breakSerial + `","j0Uszek2":"` + status + `","K2gIYm0h":"` + blob + `"}]}`
	}
	gems := func() int64 { return exec(t, d, "SELECT gems FROM user_info WHERE id = 'alice';").At(0).Int64("gems") }

	// Accepted: one gem, the "continued" mark, the resume armed.
	if res := call(t, MissionContinue, body(s, s, "4", "B1")); res.IsError() || gems() != 1 {
		t.Fatalf("accepted: %+v, gems %d", res, gems())
	}
	brk := exec(t, d, "SELECT mission_break_serial, mission_break_info, mission_break_state FROM user_info WHERE id = 'alice';").At(0)
	if brk.String("mission_break_serial") != s || brk.String("mission_break_info") != "B1" || brk.Int32("mission_break_state") != 4 {
		t.Fatal("continue not recorded")
	}
	if exec(t, d, "SELECT 1 FROM user_mission_continues WHERE user_id = 'alice' AND mission_id = '12';").Empty() {
		t.Fatal("no \"continued\" mark")
	}
	// Repeated: ordinary response, no debit.
	if res := call(t, MissionContinue, body(s, s, "4", "B1")); res.IsError() || gems() != 1 {
		t.Fatalf("repeated: %+v, gems %d", res, gems())
	}
	// Two battles named: Retry rejection.
	if res := call(t, MissionContinue, body(s, "77", "4", "B9")); res.ErrorMsg != "This battle can no longer be continued." {
		t.Fatalf("two battles: %+v", res)
	}
	// Second revival: a new blob; only one gem left.
	if res := call(t, MissionContinue, body(s, s, "6", "B2")); res.IsError() || gems() != 0 {
		t.Fatalf("second: %+v, gems %d", res, gems())
	}
	// No more gems: rejection, rejected receipt stored.
	if res := call(t, MissionContinue, body(s, s, "4", "B3")); res.ErrorMsg != "You do not have enough Gems to continue." {
		t.Fatalf("without gems: %+v", res)
	}
	// A more recent accepted revival makes the rejected copy obsolete.
	exec(t, d, "UPDATE user_info SET gems = 5 WHERE id = 'alice';")
	if res := call(t, MissionContinue, body(s, s, "4", "B4")); res.IsError() {
		t.Fatalf("B4: %+v", res)
	}
	if res := call(t, MissionContinue, body(s, s, "4", "B3")); res.ErrorMsg != "This Continue is no longer valid." {
		t.Fatalf("obsolete: %+v", res)
	}
	receipts := exec(t, d, "SELECT fingerprint, seq, accepted, gems_charged, deliveries FROM user_mission_continue_receipts"+
		" WHERE user_id = 'alice' ORDER BY seq;")
	if receipts.Len() != 4 || receipts.At(0).Int32("deliveries") != 2 || receipts.At(2).Int32("accepted") != 0 ||
		receipts.At(3).Int64("gems_charged") != 1 {
		t.Fatalf("receipts: %d rows", receipts.Len())
	}
	// A battle that is not the open battle.
	if res := call(t, MissionContinue, body("1000099999", "1000099999", "4", "X")); res.ErrorMsg != "This battle can no longer be continued." {
		t.Fatalf("not the open battle: %+v", res)
	}

	// MissionRestart: the squad, without erasing the resume.
	res := call(t, MissionRestart, "{"+login("alice")+`,"6FrKacq7":[{"Kn51uR4Y":"K"}],"Kz7qfSs5":[{"k9cxD7Ba":"`+s+`"}]}`)
	if res.IsError() || !strings.Contains(res.SuccessJSON, `"6FrKacq7":[{"Kn51uR4Y":"K"}]`) || !strings.Contains(res.SuccessJSON, `"fEi17cnx"`) {
		t.Fatalf("MissionRestart: %+v", res)
	}
	if exec(t, d, "SELECT mission_break_state FROM user_info WHERE id = 'alice';").At(0).Int32("mission_break_state") == 0 {
		t.Fatal("MissionRestart erased the continue")
	}
}

func TestMissionEndUnknownBattle(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	res := call(t, MissionEnd, "{"+login("alice")+`,"Kz7qfSs5":[{"k9cxD7Ba":"1000000555","j3g5P4cq":"2"}]}`)
	if res.ErrorMsg != "Unknown battle" {
		t.Fatalf("number never issued: %+v", res)
	}
	// Below the floor, the number is the mission: without an archive, "Archive error".
	res = call(t, MissionEnd, "{"+login("alice")+`,"Kz7qfSs5":[{"k9cxD7Ba":"12","j3g5P4cq":"2"}]}`)
	if res.ErrorMsg != "Archive error" {
		t.Fatalf("without an archive: %+v", res)
	}
	if res := call(t, MissionEnd, `{"IKqx1Cn9":7}`); res.ErrorMsg != "Deserialization error" {
		t.Fatalf("unreadable body: %+v", res)
	}
}

// Intended deviation (E20): the battle a MissionEnd can settle. The only change from the
// C++: an account with no known open battle (NULL columns) no longer settles a mission
// number below the floor.
func TestSettlesOpenBattle(t *testing.T) {
	const issued = uint32(1_000_000_123)
	for _, tc := range []struct {
		name                           string
		hasRow, serialEra, openUnknown bool
		openMission, openSerial        int64
		issuedSerial                   bool
		wireSerial, missionID          uint32
		want                           bool
	}{
		{"new account, mission 1200 without MissionStart (C++: settled)", true, false, true, -1, 0, false, 1200, 1200, false},
		{"battle-number era, issued number open", true, true, false, 1, int64(issued), true, issued, 1, true},
		{"battle-number era, other number", true, true, false, 1, int64(issued), true, issued + 1, 1, false},
		{"battle-number era, mission number", true, true, false, 12, 0, false, 12, 12, false},
		{"before the battle-number era, open mission", true, false, false, 12, 0, false, 12, 12, true},
		{"before the battle-number era, other mission", true, false, false, 12, 0, false, 13, 13, false},
		{"no row", false, false, true, -1, 0, false, 12, 12, false},
	} {
		got := settlesOpenBattle(tc.hasRow, tc.serialEra, tc.openUnknown, tc.openMission, tc.openSerial,
			tc.issuedSerial, tc.wireSerial, tc.missionID)
		if got != tc.want {
			t.Errorf("%s: %v, expected %v", tc.name, got, tc.want)
		}
	}
}

// Go extension X39: a lost battle does not give the capture that the mission guarantees until
// the first clear; a normal capture is kept, as in the C++.
func TestLostBattleKeepsNoGuaranteedCapture(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "capture.json"),
		[]byte(`{"missions": {"970001": {"750014": {"rate": 0, "first_clear": true}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := forge.BalanceRoot()
	forge.SetBalanceRoot(dir)
	t.Cleanup(func() { forge.SetBalanceRoot(prev) })
	alice := gme.UserIdentity{UserID: "alice", GumiUserID: "g-alice"}
	left := func(mission uint32) (ids []uint32) {
		units, err := withoutFirstClearCaptures(ctx, d, alice, mission, []packets.UserUnitInfo{{UnitID: 750014}, {UnitID: 10011}})
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range units {
			ids = append(ids, uint32(u.UnitID))
		}
		return ids
	}
	if got := left(970001); !slices.Equal(got, []uint32{10011}) {
		t.Errorf("never cleared: %v", got)
	}
	if got := left(970000); !slices.Equal(got, []uint32{750014, 10011}) {
		t.Errorf("another mission: %v", got)
	}
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state, clear_count) VALUES ('alice', '970001', 2, 1);")
	if got := left(970001); !slices.Equal(got, []uint32{750014, 10011}) {
		t.Errorf("already cleared: %v", got)
	}
}

// Intended deviation (E3): the 5 gems of mission 2 are only earned on the first clear.
// The C++ gave them again on every victory as soon as TutorialUpdate put
// tutorial_status back in 1..9.
func TestTutorialCheckpointGems(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "u1") // 2 gems
	identity := gme.UserIdentity{GumiUserID: "g-u1", UserID: "u1"}
	state := func() (int32, int64) {
		row := exec(t, d, "SELECT tutorial_status, gems FROM user_info WHERE id = 'u1';").At(0)
		return row.Int32("tutorial_status"), row.Int64("gems")
	}

	// Mission 1: resume point 2, never backwards.
	exec(t, d, "UPDATE user_info SET tutorial_status = 1 WHERE id = 'u1';")
	if err := tutorialCheckpoint(ctx, d, identity, kFirstTutorialMission); err != nil {
		t.Fatal(err)
	}
	if status, gems := state(); status != 2 || gems != 2 {
		t.Fatalf("mission 1: status %d, %d gems", status, gems)
	}

	// First clear of mission 2: resume point 50 and 5 gems.
	if err := tutorialCheckpoint(ctx, d, identity, kSecondTutorialMission); err != nil {
		t.Fatal(err)
	}
	if status, gems := state(); status != 50 || gems != 7 {
		t.Fatalf("first pass: status %d, %d gems", status, gems)
	}
	// MissionEnd then records the clear (state 2).
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state, attain_percent, clear_count, last_cleared_at)"+
		" VALUES ('u1', '2', 2, 100, 1, 0);")

	// The loop: TutorialUpdate puts the status back to 5, then mission 2 is won again.
	for i := 0; i < 3; i++ {
		exec(t, d, "UPDATE user_info SET tutorial_status = 5 WHERE id = 'u1';")
		if err := tutorialCheckpoint(ctx, d, identity, kSecondTutorialMission); err != nil {
			t.Fatal(err)
		}
		if status, gems := state(); status != 50 || gems != 7 {
			t.Fatalf("pass %d: status %d, %d gems (want 50, 7)", i+2, status, gems)
		}
	}

	// Outside the 1..9 band, nothing moves (as in C++).
	exec(t, d, "UPDATE user_info SET tutorial_status = 12 WHERE id = 'u1';")
	if err := tutorialCheckpoint(ctx, d, identity, kSecondTutorialMission); err != nil {
		t.Fatal(err)
	}
	if status, gems := state(); status != 12 || gems != 7 {
		t.Fatalf("after the tutorial: status %d, %d gems", status, gems)
	}
}

// Intended deviation (E14): the gem of a completed quest dungeon no longer lowers a balance
// above 9,999 (the C++ wrote "gems = MIN(gems + 1, 9999)").
func TestDungeonClearGemKeepsGemsAboveCap(t *testing.T) {
	c := newCache(t)
	c.MissionQuestDungeon().Set(101, 10)
	c.MissionsByDungeon().Set(10, []int32{101})
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	identity := gme.UserIdentity{GumiUserID: "g-u1", UserID: "u1"}
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state, attain_percent, clear_count, last_cleared_at)"+
		" VALUES ('u1', '101', 2, 100, 1, 0);")
	for _, tc := range []struct{ before, after int64 }{{12000, 12000}, {9999, 9999}, {5, 6}} {
		exec(t, d, "UPDATE user_info SET gems = $1 WHERE id = 'u1';", tc.before)
		if dungeon, err := grantDungeonClearGem(ctx, d, identity, 101); err != nil || dungeon != 10 {
			t.Fatalf("grantDungeonClearGem = %d, %v", dungeon, err)
		}
		if gems := exec(t, d, "SELECT gems FROM user_info WHERE id = 'u1';").At(0).Int64("gems"); gems != tc.after {
			t.Fatalf("gems %d -> %d, want %d", tc.before, gems, tc.after)
		}
	}
}

func TestDungeonKeys(t *testing.T) {
	c := newCache(t)
	var init packets.InitializeResp
	three := packets.I32Str(3)
	init.DungeonKeys = []packets.DungeonKeyMst{
		{ID: 1, Name: "Metal Key", DungeonID: 100600, LimitSec: 1800, PossessionLimit: 5, DistributeFlag: 1,
			DistributeDays: packets.I32CommaList{1, 2, 3, 4, 5, 6, 7}, DistributeCount: &three,
			UsagePattern: "1:1:Metal Parade!:100600,100602:6/3:1:Super Metal Parade:100601:6"},
		{ID: 3, Name: "Imp Key", DungeonID: 102720, LimitSec: 1800, PossessionLimit: 50, DistributeFlag: 0,
			UsagePattern: "1:0:Garden of Imps:102920:"},
	}
	setCacheField(t, c, "initrsp", init)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")

	prevClock, prevZone := gme.SystemClock, gme.LocalZone
	now := time.Date(2026, 11, 8, 15, 0, 0, 0, time.UTC) // a Sunday
	gme.SystemClock = func() time.Time { return now }
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.SystemClock, gme.LocalZone = prevClock, prevZone })

	var info packets.DungeonKeyInfoResp
	res := call(t, GetDistributeDungeonKeyInfo, "{"+login("alice")+"}")
	if err := packets.Unmarshal([]byte(res.SuccessJSON), &info); err != nil || len(info.Keys) != 2 {
		t.Fatalf("GetDistributeDungeonKeyInfo: %s, %v", res.SuccessJSON, err)
	}
	if info.Keys[0].ReceiptPossibleFlg != 1 || info.Keys[0].NextReceiptPossibleDate != "2026-11-08 00:00:00" ||
		info.Keys[1].ReceiptPossibleFlg != 0 || info.Keys[1].NextReceiptPossibleDate != "" || info.Badge.DungeonKeyNum != 1 ||
		info.Keys[0].Cnt == nil || *info.Keys[0].Cnt != 0 {
		t.Fatalf("state: %s", res.SuccessJSON)
	}

	// Receipt: 3 keys, no longer claimable before tomorrow.
	res = call(t, DungeonKeyReceipt, "{"+login("alice")+`,"9S5M2yI3":[{"i1WQkh4G":"1","16KMNJLb":"1"}]}`)
	info = packets.DungeonKeyInfoResp{}
	_ = packets.Unmarshal([]byte(res.SuccessJSON), &info)
	if info.Keys[0].Possession != 3 || info.Keys[0].ReceiptPossibleFlg != 0 ||
		info.Keys[0].NextReceiptPossibleDate != "2026-11-09 00:00:00" || info.Badge.DungeonKeyNum != 0 {
		t.Fatalf("receipt: %s", res.SuccessJSON)
	}
	stored := exec(t, d, "SELECT possession, last_receipt_day FROM user_dungeon_keys WHERE user_id = 'alice' AND dungeon_key_id = 1;").At(0)
	if stored.Int32("possession") != 3 || stored.Int64("last_receipt_day") != now.Unix()/86400 {
		t.Fatal("receipt not recorded")
	}

	// Spending: a real tier only.
	res = call(t, DungeonKeyUse, "{"+login("alice")+`,"xki65BPq":[{"phe9Ta54":"2","16KMNJLb":"1"}]}`)
	if !strings.Contains(res.SuccessJSON, `"wgV86x1q":"3"`) || strings.Contains(res.SuccessJSON, "yXNM8kL3") {
		t.Fatalf("not a tier: %s", res.SuccessJSON)
	}
	res = call(t, DungeonKeyUse, "{"+login("alice")+`,"xki65BPq":[{"phe9Ta54":"1","16KMNJLb":"1"}]}`)
	var use packets.DungeonKeyUseResp
	if !strings.Contains(res.SuccessJSON, `"yXNM8kL3":[`) {
		t.Fatalf("spend: %s", res.SuccessJSON)
	}
	// The grafted JSON is not that of the generated type: we read only the keys.
	keys := res.SuccessJSON[:strings.Index(res.SuccessJSON, `,"yXNM8kL3"`)] + "}"
	if err := packets.Unmarshal([]byte(keys), &use); err != nil || use.Keys[0].Possession != 2 || use.Keys[0].ActiveType != 1 ||
		use.Keys[0].Cnt == nil || *use.Keys[0].Cnt != 1800 {
		t.Fatalf("spend: %s, %v", res.SuccessJSON, err)
	}
	if !strings.Contains(res.SuccessJSON, `{"MHx05sXt":"100600","C1vG0iKh":"1","qY49LBjw":"1800"}`) ||
		!strings.Contains(res.SuccessJSON, `{"j28VNcUW":"100602"}`) {
		t.Fatalf("parade missing from the permit: %s", res.SuccessJSON)
	}
	window := exec(t, d, "SELECT active_until, active_tier, active_type FROM user_dungeon_keys WHERE user_id = 'alice' AND dungeon_key_id = 1;").At(0)
	if window.Int64("active_until") != now.Unix()+1800 || window.Int32("active_tier") != 1 || window.Int32("active_type") != 1 {
		t.Fatal("window not recorded")
	}

	// The expired window closes on read.
	now = now.Add(31 * time.Minute)
	state, err := DungeonKeyState(ctx, d, gme.UserIdentity{GumiUserID: "g-alice", UserID: "alice"})
	if err != nil || state[0].ActiveType != 0 || *state[0].Cnt != 0 {
		t.Fatalf("expired: %+v, %v", state, err)
	}
	if exec(t, d, "SELECT active_tier FROM user_dungeon_keys WHERE user_id = 'alice' AND dungeon_key_id = 1;").At(0).Int32("active_tier") != 0 {
		t.Fatal("expired window not cleared")
	}

	// Unknown key: inventory unchanged.
	res = call(t, DungeonKeyReceipt, "{"+login("alice")+`,"9S5M2yI3":[{"i1WQkh4G":"1","16KMNJLb":"9"}]}`)
	if res.IsError() || !strings.Contains(res.SuccessJSON, `"eFU7Qtb0"`) {
		t.Fatalf("unknown key: %+v", res)
	}
}

// Intended deviation (E15): simultaneous DungeonKeyReceipt and DungeonKeyUse no longer lose
// the spending. The C++ read the inventory outside a transaction then rewrote the whole row:
// the key spent by DungeonKeyUse came back.
func TestDungeonKeyReceiptRace(t *testing.T) {
	c := newCache(t)
	var init packets.InitializeResp
	three := packets.I32Str(3)
	init.DungeonKeys = []packets.DungeonKeyMst{
		{ID: 1, Name: "Metal Key", DungeonID: 100600, LimitSec: 1800, PossessionLimit: 5, DistributeFlag: 1,
			DistributeDays: packets.I32CommaList{1, 2, 3, 4, 5, 6, 7}, DistributeCount: &three,
			UsagePattern: "1:1:Metal Parade!:100600,100602:6/3:1:Super Metal Parade:100601:6"},
	}
	setCacheField(t, c, "initrsp", init)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	prevClock, prevZone := gme.SystemClock, gme.LocalZone
	now := time.Date(2026, 11, 8, 15, 0, 0, 0, time.UTC)
	gme.SystemClock = func() time.Time { return now }
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.SystemClock, gme.LocalZone = prevClock, prevZone })

	receipt := "{" + login("alice") + `,"9S5M2yI3":[{"i1WQkh4G":"1","16KMNJLb":"1"}]}`
	use := "{" + login("alice") + `,"xki65BPq":[{"phe9Ta54":"1","16KMNJLb":"1"}]}`
	// Requests interleaved SQL request by SQL request: the bad order (Receipt's read,
	// then all of Use, then Receipt's write) does not happen on every trial.
	for trial := 0; trial < 30; trial++ {
		exec(t, d, "DELETE FROM user_dungeon_keys WHERE user_id = 'alice';")
		call(t, GetDistributeDungeonKeyInfo, "{"+login("alice")+"}") // the day's row, claimable
		exec(t, d, "UPDATE user_dungeon_keys SET possession = 1 WHERE user_id = 'alice' AND dungeon_key_id = 1;")

		hold, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan handlers.HandleResult, 2)
		for _, body := range []string{receipt, use} {
			go func() {
				var res handlers.HandleResult
				_ = handlers.Catch(func() error {
					var err error
					res, err = map[bool]handlers.Func{true: DungeonKeyReceipt, false: DungeonKeyUse}[body == receipt](ctx, handlers.NewSession("t"), body)
					return err
				})
				done <- res
			}()
		}
		time.Sleep(50 * time.Millisecond)
		_ = hold.Rollback()
		<-done
		<-done
		// 1 key, +3 received, -1 spent: 3, in both orders.
		if got := exec(t, d, "SELECT possession FROM user_dungeon_keys WHERE user_id = 'alice' AND dungeon_key_id = 1;").At(0).Int32("possession"); got != 3 {
			t.Fatalf("trial %d: %d keys, 3 expected (spend lost?)", trial, got)
		}
	}
}

func TestNextReceiptDate(t *testing.T) {
	day := calendarDay{isoWeekday: 6, epochDay: 100, midnightEpoch: 100 * 86400} // Saturday
	weekdays := &packets.DungeonKeyMst{DistributeFlag: 1, DistributeDays: packets.I32CommaList{1, 2, 4, 5}}
	if !distributedOn(weekdays, 1) || distributedOn(weekdays, 6) {
		t.Fatal("distributedOn")
	}
	// Saturday -> Monday (2 days).
	if got := nextReceiptDate(weekdays, day, false); got != day.midnightEpoch+2*86400 {
		t.Fatalf("Monday: %d", got)
	}
	if got := nextReceiptDate(weekdays, day, true); got != day.midnightEpoch {
		t.Fatalf("today: %d", got)
	}
	if got := nextReceiptDate(&packets.DungeonKeyMst{DistributeFlag: 0}, day, false); got != 0 {
		t.Fatalf("never: %d", got)
	}
	if formatWireDate(0) != "" {
		t.Fatal("formatWireDate(0)")
	}
}

// what returns the what() of a C++ exception (*util.Exception).
func what(err error) string {
	if e, ok := err.(*util.Exception); ok {
		return e.What
	}
	return err.Error()
}

// itemsOf parses the JSON of an item list (CampaignItemEntry) back.
func itemsOf(t *testing.T, text string) []map[string]string {
	t.Helper()
	var out []map[string]string
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return out
}

func TestJSONArray(t *testing.T) {
	deck := []packets.FrontierGatePartyDeckInfo{{DeckNum: 1, UserUnitID: "7"}}
	text := jsonArray(deck)
	if len(itemsOf(t, text)) != 1 || jsonArray([]packets.FrontierGatePartyDeckInfo(nil)) != "[]" {
		t.Fatalf("jsonArray: %s", text)
	}
	back, err := util.DecodeJSONSlice[packets.FrontierGatePartyDeckInfo]([]byte(text))
	if err != nil || !reflect.DeepEqual(back, deck) {
		t.Fatalf("read back: %+v, %v", back, err)
	}
}
