package events

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

var ctx = context.Background()

func init() {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
}

// setup creates a fresh migrated database, a player u1 (gumi g1) and a fresh cache (no
// session token required: RequireSessionToken is false).
func setup(t *testing.T) (*db.DB, *cache.ServerCache) {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })

	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"),
		db.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	c.FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	prevDb := handlers.TheDb()
	handlers.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevDb) })
	for _, sql := range []string{
		"INSERT INTO gumi_live_users (id) VALUES ('g1');",
		"INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel) VALUES ('u1', 'g1', '', 'u1', 1, 100000);",
	} {
		if _, err := d.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	return d, c
}

const login = `"IKqx1Cn9":[{"h7eY3sAK":"u1","iN7buP2h":"g1","iN7buP1i":"t"}]`

func call(t *testing.T, f handlers.Func, body string) (handlers.HandleResult, error) {
	t.Helper()
	return f(ctx, nil, "{"+login+body+"}")
}

func scalar(t *testing.T, d *db.DB, sql string) int64 {
	t.Helper()
	res, err := d.Exec(ctx, sql)
	if err != nil || res.Empty() {
		t.Fatalf("%s: %v", sql, err)
	}
	return res.At(0).Field(res.ColumnName(0)).Int64()
}

func TestAchievementDeliverDailyCap(t *testing.T) {
	d, c := setup(t)
	defines := &c.InitializeResp().Defines
	defines.ZelPerAchievePoint = 10000
	defines.MaxAchievePointZelPerDay = 3

	zel := func(amount string) (handlers.HandleResult, error) {
		return call(t, AchievementDeliver, `,"1Q2pGAXE":[{"KT71m8Ae":"3","3rhygS9K":"4","M7SXoc31":""}],`+
			`"dE79UwNE":[{"Rs7bCE3t":"`+amount+`","idfCDG70":"5","edy7fq3L":"","n6E8iMf3":""}]`)
	}
	// 50,000 Zel are worth 5 points; the daily cap leaves 3: 30,000 Zel taken.
	res, err := zel("50000")
	if err != nil || res.IsError() {
		t.Fatalf("delivery: %+v %v", res, err)
	}
	var resp packets.AchievementDeliverResp
	if err := packets.Unmarshal([]byte(res.SuccessJSON), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.AchievementInfo.ID != 3 || resp.TeamInfo == nil || resp.TeamInfo.Zel != 70000 || resp.SignalKey.Key != "5EdKHavF" {
		t.Fatalf("response: %+v", resp)
	}
	if got := scalar(t, d, "SELECT points FROM user_achievement_deliver WHERE user_id = 'u1' AND kind = 4;"); got != 3 {
		t.Fatalf("register: %d", got)
	}
	// Cap reached: rejected before taking anything, transaction rolled back.
	res, err = zel("50000")
	if err != nil || res.ErrorMsg != "Invalid deliver request" || res.ExceptionMsg != "daily Merit Point limit reached" {
		t.Fatalf("cap: %+v %v", res, err)
	}
	if z := scalar(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); z != 70000 {
		t.Fatalf("zel: %d", z)
	}
	// Unknown flow, unreadable body.
	res, _ = call(t, AchievementDeliver, `,"1Q2pGAXE":[{"3rhygS9K":"7"}],"dE79UwNE":[{}]`)
	if res.ExceptionMsg != "unknown deliver flow" {
		t.Fatalf("unknown stream: %+v", res)
	}
	res, _ = AchievementDeliver(ctx, nil, `{"1Q2pGAXE":[{"3rhygS9K":"x"}]}`)
	if res.ErrorMsg != "Deserialization error" {
		t.Fatalf("unreadable: %+v", res)
	}
}

func TestInTransaction(t *testing.T) {
	d, _ := setup(t)
	update := func(tx *db.Tx) {
		if _, err := tx.Exec(ctx, "UPDATE user_info SET zel = 1 WHERE id = 'u1';"); err != nil {
			t.Fatal(err)
		}
	}
	boom := errors.New("boom")
	if _, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) { update(tx); return nil, boom }); err != boom {
		t.Fatal(err)
	}
	refusal, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		update(tx)
		_ = tx.Rollback()
		return refuse(handlers.RefuseToHome("non"))
	})
	if err != nil || refusal == nil || !refusal.ReturnHome {
		t.Fatalf("rejection: %+v %v", refusal, err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic swallowed")
			}
		}()
		_, _ = inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) { update(tx); panic("x") })
	}()
	if z := scalar(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); z != 100000 {
		t.Fatalf("annulations: zel %d", z)
	}
	if _, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) { update(tx); return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if z := scalar(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); z != 1 {
		t.Fatalf("commit: zel %d", z)
	}
}

func TestGuildTradeOutsideGuild(t *testing.T) {
	_, c := setup(t)
	// A payable guild exchange offer (item 21000).
	setField(t, c, "itemMst", []packets.ItemMst{{ID: 21000}})
	setField(t, c, "guildPointExchangeMst", []packets.GuildPointExchangeMst{
		{ID: 1, Price: 10, LimitCount: 5, RewardInfo: packets.StrColonList{"4", "21000", "1"}}})
	body := `,"ah82D1iq":[{"Yxo3bEic":"1","H6k1LIxC":"1"}]`
	// u1 is in no guild (gme::loadGuild of internal/gme/social).
	res, err := call(t, GuildTrade, body)
	if err != nil || !res.ReturnHome || res.ErrorMsg != "You are no longer in a guild." ||
		res.ExceptionMsg != "GuildTrade: u1 is in no guild" {
		t.Fatalf("outside guild: %+v %v", res, err)
	}
}

// setField fills an unexported field of a fresh cache (tables written by hand).
func setField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

func TestSmallHandlers(t *testing.T) {
	setup(t)
	if res, err := VideoAdSlotsClaimBonus(ctx, nil, `{"s9d3lksS":[{"zS45RFGb":"999"}]}`); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("VideoAdSlotsClaimBonus: %+v %v", res, err)
	}
	// GetAchievementInfo: mode 2, the shop only; mode 1, the list only.
	res, err := call(t, GetAchievementInfo, `,"1Q2pGAXE":[{"YQG2AE5h":"2","KT71m8Ae":"0","3rhygS9K":"0"}]`)
	if err != nil || strings.Contains(res.SuccessJSON, `"YTRJLG65"`) || !strings.Contains(res.SuccessJSON, `"9j3ALx8I":[]`) {
		t.Fatalf("mode 2: %s %v", res.SuccessJSON, err)
	}
	res, _ = call(t, GetAchievementInfo, `,"1Q2pGAXE":[{"YQG2AE5h":"1","KT71m8Ae":"1","3rhygS9K":"-1"}]`)
	if !strings.Contains(res.SuccessJSON, `"YTRJLG65":[]`) || strings.Contains(res.SuccessJSON, `"9j3ALx8I"`) {
		t.Fatalf("mode 1: %s", res.SuccessJSON)
	}
	if !strings.HasPrefix(res.SuccessJSON, `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}],"Bnc4LpM8":{"idfCDG70":"0","HjgTfx8A":"0","CjaJUSrs":"0"},"H9ATfJ38":[]`) {
		t.Fatalf("header: %s", res.SuccessJSON)
	}
	// AchievementAccept without a challenge: nothing stored, the list returned.
	res, err = call(t, AchievementAccept, `,"1Q2pGAXE":[{"KT71m8Ae":"1","3rhygS9K":"1","M7SXoc31":"1000","mnZ5K4Ii":"1"}]`)
	if err != nil || res.IsError() || !strings.Contains(res.SuccessJSON, `"YTRJLG65":[]`) {
		t.Fatalf("AchievementAccept: %+v %v", res, err)
	}
	// Unknown identity: the getUserIdentity exception.
	if _, err := EventTokenInfo(ctx, nil, `{"IKqx1Cn9":[{"h7eY3sAK":"u1","iN7buP2h":"gX"}]}`); err == nil {
		t.Fatal("unknown gumi accepted")
	}
}

// Intended deviation (E4): AchievementRewardReceive validates each achievement once per
// request and resolves the list outside the transaction. The C++ validated every piece,
// duplicates included (about twenty queries each), and swept the catalogue for each unknown
// id: 1 MiB of duplicates held the single connection for minutes.
func TestAchievementRewardReceiveDedup(t *testing.T) {
	d, c := setup(t)
	setField(t, c, "achievementSubjectMst", []packets.AchievementSubjectMst{{ID: 1000}, {ID: 1001}})

	// Each validation of an unfinished achievement releases its lock through an UPDATE of
	// user_achievement_subjects: a trigger counts them (SQLite only).
	_, notSQLite := d.Exec(ctx, "SELECT sqlite_version();")
	if notSQLite == nil {
		for _, sql := range []string{
			"CREATE TEMP TABLE e5_judged (n INTEGER);",
			"INSERT INTO e5_judged VALUES (0);",
			"CREATE TEMP TRIGGER e5_count AFTER UPDATE ON main.user_achievement_subjects" +
				" BEGIN UPDATE e5_judged SET n = n + 1; END;",
		} {
			if _, err := d.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}

	ids := strings.Repeat("1000,", 20000) + strings.Repeat("999999,", 50000) + "1001"
	start := time.Now()
	res, err := call(t, AchievementRewardReceive, `,"1Q2pGAXE":[{"KT71m8Ae":"1","3rhygS9K":"0","M7SXoc31":"`+ids+`"}]`)
	elapsed := time.Since(start)
	if err != nil || res.IsError() {
		t.Fatalf("claim: %+v %v", res, err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("70,001 chunks validated in %v", elapsed)
	}
	// Nothing was finished: no reward taken, the locks released.
	if got := scalar(t, d, "SELECT COUNT(*) FROM user_achievement_subjects WHERE user_id = 'u1' AND reward_received <> 0;"); got != 0 {
		t.Fatalf("%d reward(s) taken", got)
	}
	// Two known achievements, two validations, hence two UPDATEs (the C++ validated 20,001
	// times: 40,000 UPDATEs).
	if notSQLite == nil {
		if got := scalar(t, d, "SELECT n FROM e5_judged;"); got != 2 {
			t.Fatalf("%d lock UPDATEs for 2 distinct achievements (2 expected)", got)
		}
	}
}
