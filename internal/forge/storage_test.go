package forge

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

// useS3Balance puts the balance overlay in a fake S3 bucket (live directory).
func useS3Balance(t *testing.T) (*storagetest.FakeS3, *storage.S3, string) {
	t.Helper()
	fake := storagetest.NewFakeS3(t, "bf-game")
	mount := filepath.Join(t.TempDir(), "data")
	balance := filepath.Join(mount, "balance")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-game",
		Mount: mount, Live: []string{balance}, Poll: -1, Flush: time.Hour, Log: quietLog})
	if err != nil {
		t.Fatal(err)
	}
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })
	resetForge(t, balance)
	return fake, e, balance
}

// TestBalanceFromS3 checks that rules.json and tuning.json are read from the bucket,
// reread when the object changes, even at equal size (ETag).
func TestBalanceFromS3(t *testing.T) {
	fake, e, _ := useS3Balance(t)
	SetGme(GmeHooks{UnixNow: func() int64 { return 1793904534 }})
	refresh := func() {
		e.RefreshLive(context.Background())
		rulesState.lastCheckMs.Store(-(1 << 62))
	}

	LoadRulesAtBoot()
	if !Rules().Empty() {
		t.Fatal("rules without file")
	}
	fake.Put("balance/server/rules.json", []byte(sampleRules))
	refresh()
	if s := Rules(); len(s.Squads) != 2 || registry.rules.Sha256 != Sha256Hex([]byte(sampleRules)) {
		t.Fatalf("rules.json from the bucket: %d squads, %+v", len(s.Squads), registry.rules)
	}

	fake.Put("balance/server/tuning.json", []byte(`{"capture_floor_pct": 60}`))
	refresh()
	if GetTuning().CaptureFloorPct != 60 {
		t.Fatal("tuning.json of the bucket")
	}
	fake.Put("balance/server/tuning.json", []byte(`{"capture_floor_pct": 70}`)) // same size
	refresh()
	if got := GetTuning().CaptureFloorPct; got != 70 {
		t.Fatalf("rewrite at equal size: %d", got)
	}
	fake.Delete("balance/server/tuning.json")
	refresh()
	if GetTuning().CaptureFloorPct != 40 {
		t.Fatal("file removed: defaults")
	}
}

// TestClearsInS3 checks forge-clears.jsonl in the bucket: sent in bundles, rotated by
// copy, reread at the next startup.
func TestClearsInS3(t *testing.T) {
	fake, e, _ := useS3Balance(t)
	// The mounted root: the overlay directory.
	path := filepath.Join(filepath.Dir(BalanceRoot()), "forge-clears.jsonl")
	t.Setenv("BF_FORGE_CLEARS_FILE", path)
	clearsNow = func() int64 { return 1793904534 }
	t.Cleanup(func() { clearsNow = func() int64 { return time.Now().Unix() } })

	ClearsStarted("u1", 10, 1, Strength{})
	ClearsEnded("u1", 10, 1, 2, 3)
	ClearsStarted("u1", 11, 2, Strength{})
	ClearsEnded("u1", 11, 2, 1, 4)
	if _, ok := fake.Get("forge-clears.jsonl"); ok {
		t.Fatal("sent before the period")
	}
	if err := e.Flush(); err != nil {
		t.Fatal(err)
	}
	b, ok := fake.Get("forge-clears.jsonl")
	if !ok || len(b) == 0 || b[len(b)-1] != '\n' {
		t.Fatalf("log sent: %q", b)
	}
	lines := 0
	for _, c := range b {
		if c == '\n' {
			lines++
		}
	}
	if lines != 2 {
		t.Fatalf("%d lines: %q", lines, b)
	}

	// Rotation: beyond the cap, the log becomes .1 (copy in the bucket).
	kClearsMaxBytes = int64(len(b)) + 10
	t.Cleanup(func() { kClearsMaxBytes = 8 << 20 })
	ClearsStarted("u1", 12, 3, Strength{})
	ClearsEnded("u1", 12, 3, 2, 5)
	if err := e.Flush(); err != nil {
		t.Fatal(err)
	}
	if old, ok := fake.Get("forge-clears.jsonl.1"); !ok || string(old) != string(b) {
		t.Fatalf("rotation: %q", old)
	}
	if cur, _ := fake.Get("forge-clears.jsonl"); len(cur) == 0 {
		t.Fatal("new log empty")
	}

	// Next startup: the aggregates come back from both objects.
	resetForge(t, BalanceRoot())
	t.Setenv("BF_FORGE_CLEARS_FILE", path)
	ClearsLoadAtBoot()
	if clearsState.records != 3 || clearsState.missions.Len() != 3 {
		t.Fatalf("reloaded: %d runs, %d quests", clearsState.records, clearsState.missions.Len())
	}
}
