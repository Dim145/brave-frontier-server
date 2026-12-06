package gme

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
	"bfserver/internal/packets"
)

var ctx = context.Background()

func init() {
	// Test logs: silent unless requested.
	SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// captureLogs replaces gme's log for the duration of the test and returns the messages
// received.
func captureLogs(t *testing.T) *cachetest.Logs {
	t.Helper()
	var logs cachetest.Logs
	prev := Logger()
	SetLogger(logs.Logger())
	t.Cleanup(func() { SetLogger(prev) })
	return &logs
}

// useCache installs c as theServer()->cache() for the duration of the test (nil: no cache).
func useCache(t *testing.T, c *cache.ServerCache) {
	t.Helper()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
}

// freezeClock freezes gme's system clock (system_clock, time()) and GameClock.
func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev := SystemClock
	SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { SystemClock = prev })
}

// useZone sets the local time zone (localtime, mktime).
func useZone(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := LocalZone
	LocalZone = func() *time.Location { return loc }
	t.Cleanup(func() { LocalZone = prev })
}

// newTestDB returns a fresh SQLite database, migrated as at server startup.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"),
		db.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	FillMigrationEnv(env)
	theCache().FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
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

// insertUser creates a user_info row (and gumi_live_users).
func insertUser(t *testing.T, d db.Database, userID, gumiID string, level int32) UserIdentity {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id) VALUES ($1);", gumiID)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, $4);",
		userID, gumiID, "name-"+userID, level)
	return UserIdentity{GumiUserID: gumiID, UserID: userID}
}

// marshalSlice writes a []T as glaze writes a std::vector<T>.
func marshalSlice[T any, P interface {
	*T
	packets.Packet
}](s []T) string {
	parts := make([]string, len(s))
	for i := range s {
		parts[i] = string(packets.Marshal(P(&s[i])))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// ---------------------------------------------------------------------------
// Oracle data (skipped without data/ or upstream/).

var (
	oracleOnce sync.Once
	friendLogs []string
)

// useOracle installs the oracle's cache, prepares the unit archive and the friend list as
// GimuServer::initAndStart does. Skips the test without data.
func useOracle(t *testing.T) *cachetest.Loaded {
	t.Helper()
	l := cachetest.Load(t)
	useCache(t, l.Cache)
	oracleOnce.Do(func() {
		quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		var logs cachetest.Logs
		prev := Logger()
		SetLogger(logs.Logger())
		LoadFriendArchive(l.File.Resolve(root))
		SetLogger(prev)
		friendLogs = logs.Messages()
	})
	return l
}

// oracleRoot is the oracle's deployment (database and HTTP logs).
func oracleRoot() string {
	return filepath.Join(cachetest.Root(), "upstream/bf-private-server/server/deploy")
}

// oracleDB returns a copy of the oracle's database (the original is only read), with its WAL
// log. Skipped without a database.
func oracleDB(t *testing.T) *db.DB {
	t.Helper()
	src := filepath.Join(oracleRoot(), "gme.sqlite")
	if _, err := os.Stat(src); err != nil {
		t.Skip("oracle database missing (" + src + ")")
	}
	dir := t.TempDir()
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(src + suffix)
		if err != nil {
			if suffix != "" && os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "gme.sqlite"+suffix), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, err := db.Open(filepath.Join(dir, "gme.sqlite"), db.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// oracleResponse returns the JSON of the response logged in an HTTP dump of the oracle
// (deploy/log/http_log_<id>_<date>.log). Skips the test without the file.
func oracleResponse(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(oracleRoot(), "log", file))
	if err != nil {
		t.Skip("oracle log missing (" + file + ")")
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "RESPONSE: "); ok {
			return rest
		}
	}
	t.Fatalf("%s: no RESPONSE line", file)
	return ""
}

// oracleBlock returns a member of the logged response, byte for byte.
func oracleBlock(t *testing.T, file, key string) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(oracleResponse(t, file)), &m); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	raw, ok := m[key]
	if !ok {
		t.Fatalf("%s: no key %s", file, key)
	}
	return string(raw)
}

// oracleLogTime returns a dump's time, from its name (…_YYYYMMDD_hhmmss.log, UTC).
func oracleLogTime(t *testing.T, file string) int64 {
	t.Helper()
	parts := strings.Split(strings.TrimSuffix(file, ".log"), "_")
	at, err := time.Parse("20060102150405", parts[len(parts)-2]+parts[len(parts)-1])
	if err != nil {
		t.Fatal(err)
	}
	return at.Unix()
}

// W6SF7qad is the account created during phase 0 (data/oracle).
var phase0 = UserIdentity{GumiUserID: "AoB4IUwO", UserID: "W6SF7qad"}
