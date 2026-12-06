package main

// Batch 129: the dashboard does not wait for the overlay beyond its deadline, and the
// catalog is built in the background at startup.

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/overlay"
	"bfserver/internal/storage"
)

// slowEngine is the disk, each read of a file present under root delayed (a slow S3: a
// missing one shows in the index, without a request).
type slowEngine struct {
	storage.Local
	root  string
	delay time.Duration
}

func (e slowEngine) ReadFile(name string) ([]byte, error) {
	if strings.HasPrefix(name, e.root+string(filepath.Separator)) {
		if _, err := os.Stat(name); err == nil {
			time.Sleep(e.delay)
		}
	}
	return e.Local.ReadFile(name)
}

func migratedDB(t *testing.T) *db.DB {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestOverlayDashboardDeadline checks that on a slow storage (1.5 s per read, three files),
// the Overlay box renders "unavailable" at the dashboard deadline (3 s), without waiting for
// the end; the computation goes on and the next display comes from the cache, at once.
func TestOverlayDashboardDeadline(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	root := filepath.Join(dir, "balance")
	for p, text := range map[string]string{
		"server/archive/notes.json": `{}`,
		"server/tuning.json":        `{}`,
		"server/capture.json":       `{}`,
	} {
		path := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := overlay.New(overlay.Config{Root: root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: migratedDB(t), Log: quiet})
	prevSvc := overlayService.Swap(s)
	t.Cleanup(func() { overlayService.Store(prevSvc) })
	prev := storage.Use(slowEngine{root: root, delay: 1500 * time.Millisecond})
	t.Cleanup(func() { storage.Use(prev) })

	// The deadline that dashboard() sets (internal/webadmin/pages.go).
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	start := time.Now()
	d, late := overlayDashboard(ctx)
	took := time.Since(start)
	cancel()
	if d != nil || !late {
		t.Fatalf("slow storage: %+v, late %v", d, late)
	}
	if took < 2900*time.Millisecond || took > 3500*time.Millisecond {
		t.Fatalf("rendered in %v, want the 3 s deadline", took)
	}

	// The started computation finishes (4.5 s in all) and fills the cache.
	time.Sleep(2 * time.Second)
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start = time.Now()
	d, late = overlayDashboard(ctx)
	if d == nil || late || d.Files != 3 {
		t.Fatalf("after the computation: %+v, late %v", d, late)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("after the computation: %v, want the cache", took)
	}
}

// TestCatalogPreparedInBackground checks that prepareCatalog returns at once and puts the
// snapshot in service without a page calling catalog.Current.
func TestCatalogPreparedInBackground(t *testing.T) {
	catalog.SetSources(func() catalog.Sources {
		time.Sleep(200 * time.Millisecond) // a construction that takes time
		return catalog.Sources{}
	})
	catalog.Set(nil)
	t.Cleanup(func() {
		catalog.SetSources(nil)
		catalog.Set(nil)
	})
	start := time.Now()
	done := prepareCatalog(nil)
	if took := time.Since(start); took > 100*time.Millisecond {
		t.Fatalf("prepareCatalog waited for the build: %v", took)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("catalog never built")
	}
	if !catalog.Ready() {
		t.Fatal("catalog missing after the background build")
	}
}
