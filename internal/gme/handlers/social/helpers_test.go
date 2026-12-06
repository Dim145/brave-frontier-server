package social

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/server/account"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
}

// freezeClock freezes the gme system clock (system_clock, time()).
func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
}

// useZone sets the local time zone (localtime_r).
func useZone(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return loc }
	t.Cleanup(func() { gme.LocalZone = prev })
}

// newTestDB returns a fresh, migrated SQLite database, installed as theDb() for the test.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	theCache().FillMigrationEnv(env) // the empty cache when no cache is installed
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatalf("LoadDayShifts: %v", err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	return d
}

// exec runs a setup query and fails the test on error.
func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

// player is a test player, with their session token.
type player struct {
	userID, gumiID, token, fid string
}

func (p player) identity() gme.UserIdentity {
	return gme.UserIdentity{GumiUserID: p.gumiID, UserID: p.userID}
}

// login returns the IKqx1Cn9 group of their requests.
func (p player) login() string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"}]`
}

// body returns a request body, identity included.
func (p player) body(groups string) string {
	if groups == "" {
		return "{" + p.login() + "}"
	}
	return "{" + p.login() + "," + groups + "}"
}

// insertPlayer creates a real player (gumi_live_users with the token digest,
// user_info), their NPC list already seeded (empty), with a leader unit. Their public
// friend id is 9 followed by fid.
func insertPlayer(t *testing.T, d db.Database, userID string, level int32, fid string) player {
	t.Helper()
	p := player{userID: userID, gumiID: "G" + userID, token: "tok-" + userID, fid: "9" + fid}
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash, last_login_at) VALUES ($1, $2, 1000);", p.gumiID, account.Sha256Hex(p.token))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, friends_seeded, friend_id, zel)"+
		" VALUES ($1, $2, '', $3, $4, 1, 1, $5, 100000);", userID, p.gumiID, "name-"+userID, level, p.fid)
	exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" element, bb_id, bb_lvl, sbb_id, eqip_item_id) VALUES ($1, 10011, 1, $2, 11, 12, 13, 14, 'fire', '1011', 3, '', 0);",
		userID, level)
	return p
}

// call calls a handler like the dispatcher (a panic becomes an error).
func call(t *testing.T, fn handlers.Func, body string) (handlers.HandleResult, error) {
	t.Helper()
	var res handlers.HandleResult
	err := handlers.Catch(func() error {
		var err error
		res, err = fn(ctx, handlers.NewSession("test"), body)
		return err
	})
	return res, err
}

// success calls a handler, requires a success and returns the raw response.
func success(t *testing.T, fn handlers.Func, body string) string {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil || res.IsError() {
		t.Fatalf("failure: %v / %+v", err, res)
	}
	return res.SuccessJSON
}

// decode reads a JSON response.
func decode(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("unreadable response: %v\n%s", err, raw)
	}
	return out
}

// list returns an array group of the response (empty if missing).
func list(resp map[string]any, key string) []map[string]any {
	raw, _ := resp[key].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, e := range raw {
		out = append(out, e.(map[string]any))
	}
	return out
}

// refused calls a handler and requires a rejection with this message.
func refused(t *testing.T, fn handlers.Func, body, msg string, retry, home bool) {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil {
		t.Fatalf("exception instead of rejection %q: %v", msg, err)
	}
	if res.ErrorMsg != msg || res.Retry != retry || res.ReturnHome != home {
		t.Fatalf("rejection %+v, want %q (retry %v, home %v)", res, msg, retry, home)
	}
}

// ---------------------------------------------------------------------------
// Oracle data (tests skipped without data/ or upstream/).

var oracleOnce sync.Once

// useOracle installs the oracle cache and prepares archives and loaders like
// GimuServer::initAndStart. Skips the test without data.
func useOracle(t *testing.T) {
	t.Helper()
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	oracleOnce.Do(func() {
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		dir := l.File.Resolve(root)
		gme.LoadFriendArchive(dir)
		gmesummon.LoadBraveSlotArchive(dir)
		gmesummon.LoadUnitPick(dir)
	})
}

// noCache: no cache installed for the duration of the test (empty tables).
func noCacheInstalled(t *testing.T) {
	t.Helper()
	prev := cache.Instance()
	cache.SetInstance(nil)
	t.Cleanup(func() { cache.SetInstance(prev) })
}
