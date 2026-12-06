package overlay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	forge.SetLogger(quiet)
}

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
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	return d
}

type fixture struct {
	t        *testing.T
	s        *Service
	db       *db.DB
	root     string
	actor    Actor
	restarts int
}

// newFixture builds a new overlay (root, empty image), a migrated database, the "admin"
// account.
func newFixture(t *testing.T, files map[string]string) *fixture {
	t.Helper()
	d := testDB(t)
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Log: quiet})
	if _, _, err := auth.EnsureDefaultAdmin(ctx, ""); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "balance")
	for p, text := range files {
		write(t, filepath.Join(root, p), text)
	}
	f := &fixture{t: t, db: d, root: root, actor: Actor{ID: 1, Login: "admin", IP: "127.0.0.1"}}
	f.s = New(Config{Root: root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }, Commit: "test",
		Restart: func() error { f.restarts++; return nil }, Sessions: func() int { return 2 }})
	return f
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) read(p string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(f.root, p))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (f *fixture) count(sql string, args ...any) int64 {
	f.t.Helper()
	res, err := f.db.Exec(ctx, sql, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return res.At(0).Int64("n")
}

// TestWriteVersionsAndConflict checks atomic write, version and audit, conflict, rejection
// by the validation without writing, deletion, rollback to a version, file modified outside
// the admin.
func TestWriteVersionsAndConflict(t *testing.T) {
	f := newFixture(t, nil)
	tuning := `{"fusion_sp_chance_pct": 30}`
	res, rep, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{{Path: "server/tuning.json", Content: []byte(tuning)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].SHA != sha([]byte(tuning)) || res[0].Apply != ApplyHot || rep.Blocked {
		t.Fatalf("write: %+v %+v", res, rep)
	}
	if got, _ := f.read("server/tuning.json"); got != tuning {
		t.Fatalf("file: %q", got)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = $1 AND origin = 'admin';", "server/tuning.json"); n != 1 {
		t.Fatalf("%d version(s)", n)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.write' AND target_id = $1;", "server/tuning.json"); n != 1 {
		t.Fatalf("%d audit row(s)", n)
	}
	vs, err := f.s.Versions(ctx, "server/tuning.json", 0)
	if err != nil || len(vs) != 1 || vs[0].By != "admin" || vs[0].AuditID == 0 {
		t.Fatalf("versions: %+v %v", vs, err)
	}
	if v, err := f.s.Version(ctx, vs[0].ID); err != nil || !v.Kept || string(v.Content) != tuning {
		t.Fatalf("version: %+v %v", v, err)
	}

	// Conflict: the form was opened on another content.
	_, _, err = f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/tuning.json", Content: []byte(`{}`), BaseSHA: "abc"}})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Paths[0] != "server/tuning.json" {
		t.Fatalf("conflict expected: %v", err)
	}
	// Rejection: nothing is written, the rejection is audited.
	base := sha([]byte(tuning))
	_, rep, err = f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/tuning.json", Content: []byte(`{"fusion_sp_chance_pct": 300}`), BaseSHA: base}})
	var refusal *RefusedError
	if !errors.As(err, &refusal) || !rep.Blocked || !strings.Contains(err.Error(), "fusion_sp_chance_pct must be from 0 to 100") {
		t.Fatalf("refusal expected: %v", err)
	}
	if got, _ := f.read("server/tuning.json"); got != tuning {
		t.Fatalf("file changed by a refusal: %q", got)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.reject';"); n != 1 {
		t.Fatalf("%d refusals audited", n)
	}

	// Modified by hand: the next write keeps this content as an external version.
	write(t, filepath.Join(f.root, "server/tuning.json"), `{"fusion_sp_chance_pct": 40}`)
	st, err := f.s.State(ctx, "server/tuning.json")
	if err != nil || !st.External || st.State != StateApplied {
		t.Fatalf("external state: %+v %v", st, err)
	}
	ext := sha([]byte(`{"fusion_sp_chance_pct": 40}`))
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/tuning.json", Content: []byte(`{"fusion_sp_chance_pct": 50}`), BaseSHA: ext}}); err != nil {
		t.Fatal(err)
	}
	vs, _ = f.s.Versions(ctx, "server/tuning.json", 0)
	if len(vs) != 3 || vs[1].Origin != OriginExternal || vs[1].SHA != ext || vs[0].Origin != OriginAdmin {
		t.Fatalf("versions after an external change: %+v", vs)
	}

	// Back to the first version.
	cur := sha([]byte(`{"fusion_sp_chance_pct": 50}`))
	if _, _, err := f.s.Rollback(ctx, f.actor, vs[2].ID, cur); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.read("server/tuning.json"); got != tuning {
		t.Fatalf("after the revert: %q", got)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE origin = 'rollback';"); n != 1 {
		t.Fatalf("%d revert version(s)", n)
	}
	// Rollback on a stale base: conflict.
	if _, _, err := f.s.Rollback(ctx, f.actor, vs[0].ID, cur); !errors.As(err, &conflict) {
		t.Fatalf("revert on a stale base: %v", err)
	}

	// Deletion: an empty version, the file is no longer there.
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/tuning.json", Delete: true, BaseSHA: base}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.read("server/tuning.json"); ok {
		t.Fatal("file still there")
	}
	vs, _ = f.s.Versions(ctx, "server/tuning.json", 0)
	if v, _ := f.s.Version(ctx, vs[0].ID); !vs[0].Deleted() || v.Kept {
		t.Fatalf("deletion version: %+v", vs[0])
	}
	// Identical content is not rewritten.
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/capture.json", Content: []byte(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	res, rep, err = f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/capture.json", Content: []byte(`{}`), BaseSHA: sha([]byte(`{}`))}})
	if err != nil || len(res) != 0 || !rep.Files[0].NoChange {
		t.Fatalf("identical: %+v %v", res, err)
	}
	// Paths outside the overlay, and files the server does not read.
	for _, p := range []string{"../x.json", "/etc/passwd", "server/.cache/x.json", "server/mst/../rules.json"} {
		if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: p, Content: []byte(`{}`)}}); !errors.Is(err, ErrPath) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/archive/foo.json", Content: []byte(`{}`)}}); !errors.As(err, &refusal) {
		t.Errorf("unread file accepted: %v", err)
	}
}

// TestRetention checks 50 versions per path.
func TestRetention(t *testing.T) {
	f := newFixture(t, nil)
	prev := ""
	for i := 0; i < KeepVersions+5; i++ {
		text := `{"fusion_sp_chance_pct": ` + string(rune('0'+i%10)) + `, "x": "` + strings.Repeat("a", i) + `"}`
		if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/tuning.json", Content: []byte(text), BaseSHA: prev}}); err != nil {
			t.Fatal(err)
		}
		prev = sha([]byte(text))
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = $1;", "server/tuning.json"); n != KeepVersions {
		t.Fatalf("%d versions kept", n)
	}
}

// TestStateBootAndPending checks a file read at startup, changed since: waiting for
// restart; the dashboard counts it.
func TestStateBootAndPending(t *testing.T) {
	f := newFixture(t, map[string]string{
		"server/archive/boss_drops.json": `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`,
		"server/archive/notes.json":      `{}`,
	})
	list, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]FileState{}
	for _, st := range list {
		byPath[st.Spec.Path] = st
	}
	if st := byPath["server/archive/boss_drops.json"]; st.Pending || st.State != StateApplied {
		t.Fatalf("at startup: %+v", st)
	}
	if st := byPath["server/archive/notes.json"]; st.State != StateUnread {
		t.Fatalf("unread file: %+v", st)
	}
	if st := byPath["server/rules.json"]; st.Present || st.State != StateAbsent {
		t.Fatalf("fixed file missing: %+v", st)
	}
	base := sha([]byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`))
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/archive/boss_drops.json",
		Content: []byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,9], "drop_merit_percent": 10}`), BaseSHA: base}}); err != nil {
		t.Fatal(err)
	}
	st, _ := f.s.State(ctx, "server/archive/boss_drops.json")
	if !st.Pending || st.State != StatePending || st.External {
		t.Fatalf("after writing: %+v", st)
	}
	sum, err := f.s.Summary(ctx)
	if err != nil || len(sum.Pending) != 1 || sum.Pending[0] != "server/archive/boss_drops.json" || !sum.RestartEnabled {
		t.Fatalf("summary: %+v %v", sum, err)
	}
	// A rejected file: its validation says so before any write.
	rep, err := f.s.Validate(ctx, []Change{{Path: "server/archive/boss_drops.json", Content: []byte(`{"chance_by_line_rarity": [0], "drop_merit_percent": 10}`), AnyBase: true}})
	if err != nil || !rep.Blocked || rep.Files[0].After.Error == "" {
		t.Fatalf("refusal: %+v %v", rep, err)
	}
	// Restart: audited, then requested.
	if err := f.s.Restart(ctx, f.actor, sum.Pending); err != nil || f.restarts != 1 {
		t.Fatalf("restart: %v, %d", err, f.restarts)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'server.restart';"); n != 1 {
		t.Fatalf("%d restart(s) audited", n)
	}
}

// TestImportExport checks that the export envelope reimports as is; an import with a
// rejected file writes nothing; a single file finds its path.
func TestImportExport(t *testing.T) {
	f := newFixture(t, map[string]string{
		"server/tuning.json":  `{"fusion_sp_chance_pct": 30}`,
		"server/capture.json": `{"units": {"10011": {"rate": 5}}}`,
		"news/posts.json":     `{"page":{"title":"N","css":"","empty":"x"},"posts":[]}`,
	})
	out, name, err := f.s.Export(ctx, f.actor, Selection{Domain: DomainBonus})
	if err != nil || !strings.HasPrefix(name, "overlay-bonus-") || !strings.HasSuffix(name, ".json") {
		t.Fatalf("export: %q %v", name, err)
	}
	var env Envelope
	if err := json.Unmarshal(out, &env); err != nil || env.Format != ExportFormat || env.Domain != DomainBonus ||
		len(env.Files) != 2 || env.ServerCommit != "test" {
		t.Fatalf("envelope: %+v %v", env, err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.export';"); n != 1 {
		t.Fatalf("%d export(s) audited", n)
	}
	// Reimported unchanged: nothing to write (same JSON, formatting aside).
	imp, err := f.s.ParseImport(out, "")
	if err != nil || !imp.Envelope || len(imp.Files) != 2 {
		t.Fatalf("import: %+v %v", imp, err)
	}
	changes, err := f.s.Changes(imp)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := f.s.Validate(ctx, changes)
	if err != nil || len(rep.Changed()) != 0 {
		t.Fatalf("reimport: %+v %v", rep, err)
	}

	// An import with a rejected file: no file written.
	env.Files["server/tuning.json"] = json.RawMessage(`{"fusion_sp_chance_pct": 35}`)
	env.Files["server/capture.json"] = json.RawMessage(`{"units": {"0": {"rate": 5}}}`)
	bad, _ := json.Marshal(env)
	imp, err = f.s.ParseImport(bad, "")
	if err != nil {
		t.Fatal(err)
	}
	changes, _ = f.s.Changes(imp)
	_, _, err = f.s.ApplyImport(ctx, f.actor, imp, changes)
	var refusal *RefusedError
	if !errors.As(err, &refusal) {
		t.Fatalf("import refusal expected: %v", err)
	}
	if got, _ := f.read("server/tuning.json"); got != `{"fusion_sp_chance_pct": 30}` {
		t.Fatalf("written despite the refusal: %q", got)
	}
	// Fixed: everything is written, one "import" version per file.
	env.Files["server/capture.json"] = json.RawMessage(`{"units": {"10011": {"rate": 6}}}`)
	good, _ := json.Marshal(env)
	imp, _ = f.s.ParseImport(good, "")
	changes, _ = f.s.Changes(imp)
	res, _, err := f.s.ApplyImport(ctx, f.actor, imp, changes)
	if err != nil || len(res) != 2 {
		t.Fatalf("import: %+v %v", res, err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE origin = 'import';"); n != 2 {
		t.Fatalf("%d import version(s)", n)
	}
	if got, _ := f.read("server/tuning.json"); !strings.Contains(got, "35") {
		t.Fatalf("after import: %q", got)
	}

	// Single files: path inferred, or chosen.
	for text, want := range map[string]string{
		`{"format":1,"table":"gacha_mst.json","rows":[]}`:               "server/mst/gacha_mst.json",
		`{"format":1,"file":"gacha.json","records":[]}`:                 "server/archive/gacha.json",
		`{"format":1,"squads":[]}`:                                      "server/rules.json",
		`{"format":1,"gems":1,"zel":0,"karma":0,"items":[],"units":[]}`: "server/starter.json",
		`{"page":{},"posts":[]}`:                                        "news/posts.json",
		`[{"day":1,"rewards":[]}]`:                                      "server/archive/login_campaign.json",
		`{"chance_by_line_rarity":[],"drop_merit_percent":1}`:           "server/archive/boss_drops.json",
		`{"capture_floor_pct": 30}`:                                     "server/tuning.json",
		`{"about":"","first_week":"","slot_tiles":[],"pool":[]}`:        "server/archive/summon_rotation.json",
		`{"about":"","first_week":"","grace_seconds":0,"pool":[]}`:      "server/archive/event_rotation.json",
		`{"units":{}}`: "server/capture.json",
		`{"format":1,"days":{"30001":["mon","sat"]}}`:                         "server/vortex.json",
		`{"format":1,"weekend_opens_all":false,"always_open":[30001]}`:        "server/vortex.json",
		`{"id": 123, "energy_cost": 3, "stages": [], "name": "x", "x": null}`: "server/missions/123.json",
	} {
		imp, err := f.s.ParseImport([]byte(text), "")
		if err != nil || imp.Files[0].Path != want || !imp.Files[0].Deduced {
			t.Errorf("%s: %+v %v", text, imp, err)
		}
	}
	if _, err := f.s.ParseImport([]byte(`{"a":1}`), ""); err == nil {
		t.Error("undeducible path accepted")
	}
	// "{"format": 1}" alone: rules.json or vortex.json, nothing tells.
	if imp, err := f.s.ParseImport([]byte(`{"format":1}`), ""); err == nil {
		t.Errorf("ambiguous path deduced: %+v", imp.Files[0])
	}
	if imp, err := f.s.ParseImport([]byte(`{"a":1}`), "server/tuning.json"); err != nil || imp.Files[0].Path != "server/tuning.json" {
		t.Errorf("chosen path: %+v %v", imp, err)
	}
	for _, text := range []string{`{"a":1} x`, `{`, `{"format":"bf-web-export","version":2,"files":{}}`,
		`{"format":"bf-web-export","version":1,"files":{"../x.json":{}}}`,
		`{"format":"bf-web-export","version":1,"files":{},"oops":1}`,
		`{"format":"bf-web-export","version":1,"files":{"server/tuning.json":{}},"records":{"web_content":[]}}`} {
		if _, err := f.s.ParseImport([]byte(text), ""); err == nil {
			t.Errorf("invalid import accepted: %s", text)
		}
	}
	if _, err := f.s.ParseImport([]byte(`{"a":1}`), "server/archive/foo.json"); err == nil {
		t.Error("unread file importable")
	}
	// Full export and export of one file.
	out, name, err = f.s.Export(ctx, f.actor, Selection{All: true})
	if err != nil || !strings.HasPrefix(name, "overlay-complete-") || !strings.Contains(string(out), "news/posts.json") {
		t.Fatalf("full export: %q %v", name, err)
	}
	if _, name, err = f.s.Export(ctx, f.actor, Selection{Path: "news/posts.json"}); err != nil || !strings.HasPrefix(name, "news-posts-") {
		t.Fatalf("export of one file: %q %v", name, err)
	}
}

// TestRecordSections checks that a saved "records" section goes into the full export and
// comes back through the import.
func TestRecordSections(t *testing.T) {
	f := newFixture(t, map[string]string{"server/tuning.json": `{}`})
	var applied string
	f.s.RegisterRecords("textes", RecordSection{Label: Raw("Texts"),
		Export: func(context.Context, db.Database) (json.RawMessage, error) {
			return json.RawMessage(`[{"k":"a"}]`), nil
		},
		Check: func(_ context.Context, _ db.Database, raw json.RawMessage) (i18n.Msg, error) {
			return Raw("1 texte"), nil
		},
		Apply: func(_ context.Context, _ *db.Tx, raw json.RawMessage) error { applied = string(raw); return nil }})
	out, _, err := f.s.Export(ctx, f.actor, Selection{All: true})
	if err != nil || !strings.Contains(string(out), `"textes"`) {
		t.Fatalf("export: %s %v", out, err)
	}
	imp, err := f.s.ParseImport(out, "")
	if err != nil {
		t.Fatal(err)
	}
	changes, _ := f.s.Changes(imp)
	if _, _, err := f.s.ApplyImport(ctx, f.actor, imp, changes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(applied, `"k"`) {
		t.Fatalf("section applied: %q", applied)
	}
}

// TestDisabled checks that without BF_BALANCE_ROOT, nothing is read or written.
func TestDisabled(t *testing.T) {
	s := New(Config{Log: quiet})
	if s.Enabled() {
		t.Fatal("enabled")
	}
	if list, err := s.List(ctx); err != nil || list != nil {
		t.Fatalf("list: %v %v", list, err)
	}
	if _, _, err := s.Write(ctx, Actor{}, OriginAdmin, "", []Change{{Path: "server/rules.json"}}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("write: %v", err)
	}
	if err := s.Restart(ctx, Actor{}, nil); !errors.Is(err, ErrRestartDisabled) {
		t.Fatalf("restart: %v", err)
	}
}
