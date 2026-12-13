package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/db"
)

// TestSettingsFilesReload: BF_FILES_RELOAD (extension X23) and BF_PLACEHOLDER_REPAIR (X25).
func TestSettingsFilesReload(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.FilesReload != 10*time.Minute || !c.PlaceholderRepair {
		t.Fatalf("default: %v %v %v", c.FilesReload, c.PlaceholderRepair, err)
	}
	t.Setenv("BF_FILES_RELOAD", "0")
	t.Setenv("BF_PLACEHOLDER_REPAIR", "false")
	if c, err = loadSettings(); err != nil || c.FilesReload != 0 || c.PlaceholderRepair {
		t.Fatalf("off: %v %v %v", c.FilesReload, c.PlaceholderRepair, err)
	}
	if filesReloadView(0) != "0 (by hand only)" || filesReloadView(time.Hour) != "1h0m0s" {
		t.Fatalf("view: %q", filesReloadView(0))
	}
	t.Setenv("BF_FILES_RELOAD", "30s")
	if _, err := loadSettings(); err == nil {
		t.Fatal("BF_FILES_RELOAD=30s accepted")
	}
	t.Setenv("BF_FILES_RELOAD", "1h")
	if c, err = loadSettings(); err != nil || c.FilesReload != time.Hour {
		t.Fatalf("1h: %v %v", c.FilesReload, err)
	}
}

// TestReloadFilesAudited: the reload asked from the web admin is audited (files.reload), with
// its errors; before serve starts the reloader, the report says so.
func TestReloadFilesAudited(t *testing.T) {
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
	ctx := context.Background()
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	prev := filesReload.Swap(nil)
	t.Cleanup(func() { filesReload.Store(prev) })
	rep := reloadFilesAudited(ctx, d, quiet, admincore.AdminActor(7, "manager", "192.0.2.1"))
	if rep.By != "admin manager" || len(rep.Errors) != 1 {
		t.Fatalf("report: %+v", rep)
	}
	res, err := d.Exec(ctx, "SELECT actor_name, ip, result, error FROM admin_audit_log WHERE action = 'files.reload';")
	if err != nil || res.Len() != 1 {
		t.Fatalf("audit: %d rows, %v", res.Len(), err)
	}
	row := res.Front()
	if row.String("actor_name") != "manager" || row.String("ip") != "192.0.2.1" || row.String("result") != audit.ResultError ||
		!strings.Contains(row.String("error"), "not started") {
		t.Fatalf("audit row: %s %s %s %s", row.String("actor_name"), row.String("ip"), row.String("result"), row.String("error"))
	}
}
