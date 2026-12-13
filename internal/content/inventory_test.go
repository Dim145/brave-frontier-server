package content

// Go extensions X23 (Reindex: a file added since startup is found by its name) and X24 (the
// record of the missing files kept in the database).

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bfserver/internal/db"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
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

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReindex(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "content/area/a.jpg", "jpg")
	s, err := New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, ct := get(s, "/content/_dlcbundle/X/portrait_1.png"); code != 200 || ct != "image/png" {
		t.Fatalf("before: %d %s", code, ct)
	}
	// Added elsewhere under content/: the exact path is served at once, the name only after a
	// Reindex.
	writeFile(t, root, "content/sam/portrait_1.png", "portrait")
	writeFile(t, root, "content/area/b.jpg", "b")
	if code, body, _ := get(s, "/content/area/b.jpg"); code != 200 || body != "b" {
		t.Fatalf("exact path: %d %q", code, body)
	}
	if s.HasName("portrait_1.png") || s.Resolves("/content/_dlcbundle/X/portrait_1.png") {
		t.Fatal("name known before the Reindex")
	}
	st, err := s.Reindex()
	if err != nil {
		t.Fatal(err)
	}
	if st.Added != 2 || st.Removed != 0 || st.Files != 3 || st.Names != 3 {
		t.Fatalf("stats %+v", st)
	}
	if code, body, _ := get(s, "/content/_dlcbundle/X/portrait_1.png"); code != 200 || body != "portrait" {
		t.Fatalf("by name after the Reindex: %d %q", code, body)
	}
	if !s.HasName("PORTRAIT_1.png") || !slices.Equal(s.Dir("sam"), []string{"portrait_1.png"}) ||
		!slices.Equal(s.Dir("area"), []string{"a.jpg", "b.jpg"}) {
		t.Fatalf("HasName or Dir: %v %v", s.Dir("sam"), s.Dir("area"))
	}
	if !s.Resolves("/content/_dlcbundle/X/portrait_1.png") || !s.Resolves("/content/area/b.jpg") || s.Resolves("/mst/x.dat") {
		t.Fatal("Resolves")
	}
	if err := os.Remove(filepath.Join(root, "content", "sam", "portrait_1.png")); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Reindex(); err != nil || st.Removed != 1 {
		t.Fatalf("removed: %+v %v", st, err)
	}
	if s.HasName("portrait_1.png") {
		t.Fatal("removed name still known")
	}
}

func TestInventory(t *testing.T) {
	ctx := context.Background()
	d := testDB(t)
	root := t.TempDir()
	writeFile(t, root, "content/area/a.jpg", "jpg")
	open := func() (*Store, context.CancelFunc) {
		s, err := New([]string{root}, quiet)
		if err != nil {
			t.Fatal(err)
		}
		c, cancel := context.WithCancel(ctx)
		if err := s.SetInventory(c, d); err != nil {
			t.Fatal(err)
		}
		return s, cancel
	}
	s, stop := open()
	for range 3 {
		get(s, "/content/unit/unit_ills_thum_1.png")
	}
	get(s, "/content/script/missing.txt")
	if err := s.FlushMisses(ctx); err != nil {
		t.Fatal(err)
	}
	rec, known, err := s.Record(ctx)
	if err != nil || !known || len(rec) != 2 {
		t.Fatalf("record: %v %v %+v", known, err, rec)
	}
	if rec[1].Path != "/content/unit/unit_ills_thum_1.png" || rec[1].Requests != 3 || !rec[1].Missing() || rec[1].FirstSeen.IsZero() {
		t.Fatalf("row %+v", rec[1])
	}
	stop()

	// After a restart: the memory starts again from the paths still missing, the counts go on.
	s, stop = open()
	defer stop()
	if m := s.Misses(); m["/content/unit/unit_ills_thum_1.png"] != 3 || m["/content/script/missing.txt"] != 1 {
		t.Fatalf("memory after a restart: %v", m)
	}
	get(s, "/content/unit/unit_ills_thum_1.png")
	rec, _, _ = s.Record(ctx)
	if rec[1].Requests != 4 {
		t.Fatalf("count after a restart: %+v", rec[1])
	}

	// The image arrives (by its name, elsewhere under content/): found at the next check.
	writeFile(t, root, "content/unit/thum/unit_ills_thum_1.png", "thumb")
	if found, err := s.CheckFound(ctx, time.Now()); err != nil || len(found) != 0 {
		t.Fatalf("before the Reindex: %v %v", found, err)
	}
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	found, err := s.CheckFound(ctx, now)
	if err != nil || !slices.Equal(found, []string{"/content/unit/unit_ills_thum_1.png"}) {
		t.Fatalf("found: %v %v", found, err)
	}
	if _, ok := s.Misses()["/content/unit/unit_ills_thum_1.png"]; ok {
		t.Fatal("found file still in memory")
	}
	rec, _, _ = s.Record(ctx)
	if rec[0].Path != "/content/script/missing.txt" || rec[1].Missing() || rec[1].Found.Unix() != now.Unix() {
		t.Fatalf("record after the check: %+v", rec)
	}

	// The repair waits for the cache lifetime of the replacement image; a non-image never comes.
	writeFile(t, root, "content/script/missing.txt", "txt")
	if _, err := s.CheckFound(ctx, now); err != nil {
		t.Fatal(err)
	}
	if due, err := s.RepairsDue(ctx, d, now.Add(PlaceholderMaxAge*time.Second-time.Second)); err != nil || len(due) != 0 {
		t.Fatalf("due too early: %v %v", due, err)
	}
	due, err := s.RepairsDue(ctx, d, now.Add(PlaceholderMaxAge*time.Second))
	if err != nil || !slices.Equal(due, []string{"/content/unit/unit_ills_thum_1.png"}) {
		t.Fatalf("due: %v %v", due, err)
	}
	if err := s.RepairsAnnounced(ctx, d, due, 470000); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.RepairsDue(ctx, d, now.Add(time.Hour)); len(due) != 0 {
		t.Fatalf("due after the announcement: %v", due)
	}
	rec, _, _ = s.Record(ctx)
	if rec[1].Announced != 470000 {
		t.Fatalf("announced: %+v", rec[1])
	}

	// Missing again later (deleted): missing in the record, the announcement forgotten.
	if err := os.Remove(filepath.Join(root, "content", "unit", "thum", "unit_ills_thum_1.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // a request after the second of the return
	get(s, "/content/unit/unit_ills_thum_1.png")
	rec, _, _ = s.Record(ctx)
	var row MissRecord
	for _, r := range rec {
		if r.Path == "/content/unit/unit_ills_thum_1.png" {
			row = r
		}
	}
	if !row.Missing() || row.Announced != 0 || row.Requests != 5 {
		t.Fatalf("missing again: %+v", row)
	}

	// Without a database: memory only, no record.
	plain, err := New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if _, known, err := plain.Record(ctx); known || err != nil {
		t.Fatalf("record without a database: %v %v", known, err)
	}
	if err := plain.FlushMisses(ctx); err != nil {
		t.Fatal(err)
	}
}
