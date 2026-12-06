package mission

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

var ctx = context.Background()

// newTestDB returns a fresh migrated SQLite database.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	gme.SetLogger(quiet)
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	cache.New().FillMigrationEnv(env) // empty MST tables
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return d
}

func TestMissionRuns(t *testing.T) {
	d := newTestDB(t)
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(1_800_000_000, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })

	alice := gme.UserIdentity{GumiUserID: "ga", UserID: "alice"}
	bob := gme.UserIdentity{GumiUserID: "gb", UserID: "bob"}

	// The migration seeds the sequence at 1,000,000,000: the first number is above it.
	first, err := IssueMissionSerial(ctx, d, alice, 2000)
	if err != nil || first != KMissionRunSerialFloor+1 {
		t.Fatalf("first number = %d, %v; want %d", first, err, KMissionRunSerialFloor+1)
	}
	second, err := IssueMissionSerial(ctx, d, bob, 100016023)
	if err != nil || second != first+1 {
		t.Fatalf("second number = %d, %v", second, err)
	}
	res, err := d.Exec(ctx, "SELECT started_at FROM user_mission_runs WHERE serial = $1;", int64(first))
	if err != nil || res.At(0).Int64("started_at") != 1_800_000_000 {
		t.Fatalf("started_at: %v", err)
	}

	cases := []struct {
		who    gme.UserIdentity
		serial uint32
		want   uint32
		ok     bool
	}{
		{alice, first, 2000, true},
		{bob, second, 100016023, true},
		{bob, first, 0, false},          // another player's number
		{alice, first + 10, 0, false},   // never issued
		{alice, 1009700, 1009700, true}, // old number: the mission id
		{alice, KMissionRunSerialFloor - 1, KMissionRunSerialFloor - 1, true},
	}
	for _, c := range cases {
		got, ok, err := MissionForSerial(ctx, d, c.who, c.serial)
		if err != nil || got != c.want || ok != c.ok {
			t.Errorf("MissionForSerial(%s, %d) = %d, %v, %v; want %d, %v", c.who.UserID, c.serial, got, ok, err, c.want, c.ok)
		}
	}
}
