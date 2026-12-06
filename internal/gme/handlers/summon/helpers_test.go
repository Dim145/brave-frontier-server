package summon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
	if c := cache.Instance(); c != nil {
		c.FillMigrationEnv(env)
	}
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
	userID, gumiID, token string
}

// login returns the IKqx1Cn9 group of their requests.
func (p player) login() string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"}]`
}

// insertPlayer creates a player (gumi_live_users with the token digest, user_info) with
// the tutorial finished, with their gems.
func insertPlayer(t *testing.T, d db.Database, userID, gumiID string, gems int32) player {
	t.Helper()
	p := player{userID: userID, gumiID: gumiID, token: "tok-" + userID}
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", gumiID, account.Sha256Hex(p.token))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, gems)"+
		" VALUES ($1, $2, '', $3, 10, 1, $4);", userID, gumiID, "name-"+userID, gems)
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

// success calls a handler, requires a success and returns the decoded response.
func success(t *testing.T, fn handlers.Func, body string) map[string]any {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil || res.IsError() {
		t.Fatalf("failure: %v / %+v", err, res)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.SuccessJSON), &out); err != nil {
		t.Fatalf("unreadable response: %v\n%s", err, res.SuccessJSON)
	}
	return out
}

// refused calls a handler and requires a rejection with this message.
func refused(t *testing.T, fn handlers.Func, body, msg string, home bool) {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil {
		t.Fatalf("exception instead of rejection %q: %v", msg, err)
	}
	if res.ErrorMsg != msg || res.ReturnHome != home {
		t.Fatalf("rejection %+v, expected %q (home %v)", res, msg, home)
	}
}

// first returns the first element of an array group of the response.
func first(t *testing.T, resp map[string]any, key string) map[string]any {
	t.Helper()
	list, ok := resp[key].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("group %s missing or empty", key)
	}
	return list[0].(map[string]any)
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
		archive.MissionArchiverInstance().Setup(context.Background(), server, l.Cache, opts)
		archive.GachaArchiverInstance().Setup(server, l.Cache, opts)
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		dir := l.File.Resolve(root)
		gmesummon.LoadDailySpinArchive(dir)
		gmesummon.LoadMysteryChestArchive(dir)
		gmesummon.LoadBraveSlotArchive(dir)
		gmesummon.LoadSelectorRotation()
		gmesummon.LoadUnitPick(dir)
		gmesummon.LoadSummonRotation(dir)
	})
}

// oracleLog returns the REQUEST and RESPONSE lines of an oracle HTTP dump
// (deploy/log/<file>). Skips the test without the file.
func oracleLog(t *testing.T, file string) (request, response string) {
	t.Helper()
	path := filepath.Join(cachetest.Root(), "upstream/bf-private-server/server/deploy/log", file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skip("oracle log missing (" + file + ")")
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "REQUEST: "); ok {
			request = rest
		}
		if rest, ok := strings.CutPrefix(line, "RESPONSE: "); ok {
			response = rest
		}
	}
	if response == "" {
		t.Fatalf("%s: no RESPONSE line", file)
	}
	return request, response
}
