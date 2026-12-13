package backup

// Tests on SQLite; with -tags bfpgtest and BF_TEST_POSTGRES_URL, db.Open opens a fresh
// PostgreSQL schema and the same tests run there (internal/db/postgres_testhook.go).

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/metrics"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

// migrated returns a fresh migrated database.
func migrated(t *testing.T) *db.DB {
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

func exec(t *testing.T, d *db.DB, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

// clock is a settable time.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*Store, *clock, *db.DB) {
	t.Helper()
	d := migrated(t)
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	return NewStore(d, c.now), c, d
}

// s3Update is a complete S3 destination.
func s3Update() Update {
	u := UpdateFrom(Defaults())
	u.DestKind, u.DestURL, u.DestBucket, u.DestPath = DestS3, "https://s3.example.org", "bf-backups", "prod/main"
	u.DestUser, u.DestSecret = "AKIAEXAMPLE", "secret-key-value"
	return u
}

// fieldOf returns the rejected fields of an error.
func fieldsOf(err error) []string {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	var out []string
	for _, f := range ve.Fields {
		out = append(out, f.Field)
	}
	return out
}

// TestDefaultsMatchMigration: the row of the migration holds the defaults of the contract.
func TestDefaultsMatchMigration(t *testing.T) {
	s, _, _ := newStore(t)
	got, err := s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != Defaults() {
		t.Errorf("settings of a fresh database:\n%+v\nwant\n%+v", got, Defaults())
	}
	if got.Configured() || got.Enabled || got.KeepLast != 8 || got.RestoreIntervalS != 604800 {
		t.Errorf("defaults: %+v", got)
	}
}

// TestSaveRejects: each rejected field, nothing written.
func TestSaveRejects(t *testing.T) {
	s, _, _ := newStore(t)
	cases := []struct {
		name  string
		edit  func(*Update)
		field string
	}{
		{"unknown kind", func(u *Update) { u.DestKind = "ftp" }, "dest_kind"},
		{"enabled without destination", func(u *Update) { *u = UpdateFrom(Defaults()); u.Enabled = true }, "dest_kind"},
		{"no scheme", func(u *Update) { u.DestURL = "s3.example.org" }, "dest_url"},
		{"ftp scheme", func(u *Update) { u.DestURL = "ftp://s3.example.org" }, "dest_url"},
		{"credentials in the URL", func(u *Update) { u.DestURL = "https://user:pw@s3.example.org" }, "dest_url"},
		{"query", func(u *Update) { u.DestURL = "https://s3.example.org?x=1" }, "dest_url"},
		{"S3 endpoint with a path", func(u *Update) { u.DestURL = "https://s3.example.org/bucket" }, "dest_url"},
		{"control character", func(u *Update) { u.DestURL = "https://s3.exam\x01ple.org" }, "dest_url"},
		{"bucket upper case", func(u *Update) { u.DestBucket = "BF" }, "dest_bucket"},
		{"bucket too short", func(u *Update) { u.DestBucket = "bf" }, "dest_bucket"},
		{"path with ..", func(u *Update) { u.DestPath = "a/../b" }, "dest_path"},
		{"path with a space", func(u *Update) { u.DestPath = "a b" }, "dest_path"},
		{"region", func(u *Update) { u.DestRegion = "eu west" }, "dest_region"},
		{"bucket lookup", func(u *Update) { u.DestBucketLookup = "virtual" }, "dest_bucket_lookup"},
		{"user with a space", func(u *Update) { u.DestUser = "a b" }, "dest_user"},
		{"secret with a tab", func(u *Update) { u.DestSecret = "a\tb" }, "dest_secret"},
		{"secret non-ASCII", func(u *Update) { u.DestSecret = "clé" }, "dest_secret"},
		{"short repository password", func(u *Update) { u.RepoPassword = "short" }, "repo_password"},
		{"repository password with a space", func(u *Update) { u.RepoPassword = "sixteen chars long!!" }, "repo_password"},
		{"no item", func(u *Update) { u.Enabled, u.ItemDatabase, u.ItemOverlay = true, false, false }, "items"},
		{"interval", func(u *Update) { u.IntervalS = 7200 }, "interval_s"},
		{"keep_last above", func(u *Update) { u.KeepLast = 101 }, "keep_last"},
		{"keep_last negative", func(u *Update) { u.KeepLast = -1 }, "keep_last"},
		{"keep_daily", func(u *Update) { u.KeepDaily = 366 }, "keep_daily"},
		{"keep_weekly", func(u *Update) { u.KeepWeekly = 521 }, "keep_weekly"},
		{"keep_monthly", func(u *Update) { u.KeepMonthly = 241 }, "keep_monthly"},
		{"restore not whole days", func(u *Update) { u.RestoreIntervalS = Day + 1 }, "restore_interval_s"},
		{"restore 31 days", func(u *Update) { u.RestoreIntervalS = 31 * Day }, "restore_interval_s"},
		{"check percent", func(u *Update) { u.CheckPercent = 101 }, "check_percent"},
		{"S3 enabled without bucket", func(u *Update) { u.Enabled, u.DestBucket = true, "" }, "dest_bucket"},
		{"S3 enabled without key", func(u *Update) { u.Enabled, u.DestUser = true, "" }, "dest_user"},
		{"S3 enabled without secret", func(u *Update) { u.Enabled, u.DestSecret = true, "" }, "dest_secret"},
		{"REST enabled without URL", func(u *Update) { u.Enabled, u.DestKind, u.DestURL = true, DestREST, "" }, "dest_url"},
		{"REST URL with credentials", func(u *Update) { u.DestKind, u.DestURL = DestREST, "https://u:p@rest.example.org/bf" }, "dest_url"},
		{"local enabled without path", func(u *Update) { u.Enabled, u.DestKind, u.DestPath = true, DestLocal, "" }, "dest_path"},
		{"local path with ..", func(u *Update) { u.DestKind, u.DestPath = DestLocal, "../etc" }, "dest_path"},
	}
	for _, c := range cases {
		u := s3Update()
		c.edit(&u)
		_, err := s.Save(ctx, 1, -1, u)
		if got := fieldsOf(err); !slices.Contains(got, c.field) {
			t.Errorf("%s: rejected fields %v (error %v), want %s", c.name, got, err, c.field)
		}
	}
	st, _ := s.Settings(ctx)
	if st.Revision != 0 || st.Configured() {
		t.Errorf("a rejected save wrote: %+v", st)
	}
	// keep_last 0 is accepted: no retention (append-only destination).
	u := s3Update()
	u.KeepLast = 0
	if _, err := s.Save(ctx, 1, -1, u); err != nil {
		t.Errorf("keep_last 0: %v", err)
	}
}

// TestSaveSecrets: the generated password, its keeping, the typed password, the new one; the
// secret of the destination kept, replaced, cleared, dropped with a change of kind; revision,
// conflict and destination change.
func TestSaveSecrets(t *testing.T) {
	s, clk, _ := newStore(t)
	// Not configured: nothing generated.
	r, err := s.Save(ctx, 7, 0, UpdateFrom(Defaults()))
	if err != nil || r.PasswordGenerated || r.RecoverySheet() || r.After.RepoPassword != "" || r.After.Revision != 1 {
		t.Fatalf("save without destination: %+v %v", r, err)
	}
	// A destination: the password is generated, 24 random bytes in base64url.
	clk.t = clk.t.Add(time.Minute)
	r, err = s.Save(ctx, 7, 1, s3Update())
	if err != nil {
		t.Fatal(err)
	}
	pw := r.After.RepoPassword
	if b, err := base64.RawURLEncoding.DecodeString(pw); err != nil || len(b) != 24 || len(pw) != 32 {
		t.Errorf("generated password %q", pw)
	}
	if !r.PasswordGenerated || !r.PasswordChanged || !r.DestinationChanged || !r.RecoverySheet() {
		t.Errorf("first configuration: %+v", r)
	}
	if !slices.Contains(r.Changed, "repo_password") || !slices.Contains(r.Changed, "dest_secret") || !slices.Contains(r.Changed, "dest_kind") {
		t.Errorf("changed: %v", r.Changed)
	}
	st, _ := s.Settings(ctx)
	if st.RepoPassword != pw || st.DestSecret != "secret-key-value" || st.Revision != 2 || st.UpdatedBy != 7 ||
		st.UpdatedAt != clk.t.Unix() || st.Repository() != "s3:https://s3.example.org/bf-backups/prod/main" {
		t.Errorf("stored: %+v", st)
	}
	if red := st.Redacted(); red.RepoPassword != "" || red.DestSecret != "" || !red.HasRepoPassword || !red.HasDestSecret {
		t.Errorf("redacted: %+v", red)
	}
	// Empty secrets keep the stored ones; nothing that names the repository changed: no sheet.
	u := s3Update()
	u.DestSecret, u.Enabled, u.KeepLast = "", true, 20
	r, err = s.Save(ctx, 7, 2, u)
	if err != nil {
		t.Fatal(err)
	}
	if r.After.RepoPassword != pw || r.After.DestSecret != "secret-key-value" || r.RecoverySheet() ||
		!slices.Equal(r.Changed, []string{"enabled", "keep_last"}) {
		t.Errorf("kept secrets: %+v", r)
	}
	// A stale form: conflict, nothing written.
	if _, err := s.Save(ctx, 7, 2, u); !errors.Is(err, ErrConflict) {
		t.Errorf("stale revision: %v", err)
	}
	// Another bucket: the sheet, the same password.
	u.DestBucket = "bf-other"
	if r, err = s.Save(ctx, 7, 3, u); err != nil || !r.DestinationChanged || r.PasswordChanged || !r.RecoverySheet() {
		t.Errorf("other bucket: %+v %v", r, err)
	}
	// A typed password (an existing repository).
	u.RepoPassword = "an-existing-repository-password"
	if r, err = s.Save(ctx, 7, 4, u); err != nil || !r.PasswordChanged || r.PasswordGenerated || r.After.RepoPassword != u.RepoPassword {
		t.Errorf("typed password: %+v %v", r, err)
	}
	// A new password: generated again.
	u.RepoPassword, u.NewRepoPassword = "", true
	if r, err = s.Save(ctx, 7, 5, u); err != nil || !r.PasswordGenerated || r.After.RepoPassword == pw || len(r.After.RepoPassword) != 32 {
		t.Errorf("new password: %+v %v", r, err)
	}
	// REST: the secret of the S3 destination is dropped, bucket and path emptied.
	u = UpdateFrom(r.After)
	u.DestKind, u.DestURL, u.Enabled = DestREST, "https://rest.example.org:8000/bf", false
	if r, err = s.Save(ctx, 7, 6, u); err != nil || r.After.DestSecret != "" || r.After.DestBucket != "" || r.After.DestPath != "" ||
		r.After.Repository() != "rest:https://rest.example.org:8000/bf" {
		t.Errorf("REST: %+v %v", r.After, err)
	}
	// A REST password, then cleared.
	u = UpdateFrom(r.After)
	u.DestSecret = "rest-password"
	if r, err = s.Save(ctx, 7, 7, u); err != nil || r.After.DestSecret != "rest-password" {
		t.Errorf("REST password: %+v %v", r.After, err)
	}
	u = UpdateFrom(r.After)
	u.ClearDestSecret = true
	if r, err = s.Save(ctx, 7, 8, u); err != nil || r.After.DestSecret != "" || !slices.Equal(r.Changed, []string{"dest_secret"}) {
		t.Errorf("cleared REST password: %+v %v", r, err)
	}
	// Local: a sub-folder of /backup, slashes trimmed, no user.
	u = UpdateFrom(r.After)
	u.DestKind, u.DestPath, u.DestUser, u.Enabled = DestLocal, "/bf/main/", "ignored", true
	if r, err = s.Save(ctx, 7, 9, u); err != nil || r.After.DestPath != "bf/main" || r.After.DestURL != "" || r.After.DestUser != "" ||
		r.After.Repository() != "/backup/bf/main" {
		t.Errorf("local: %+v %v", r.After, err)
	}
}

// TestEnqueue: kinds, the settings that allow each kind, the duplicate pending request, a new
// request once the agent took the previous one.
func TestEnqueue(t *testing.T) {
	s, _, d := newStore(t)
	if _, err := s.Enqueue(ctx, "restore", 1); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := s.Enqueue(ctx, KindRepoCheck, 1); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("not configured: %v", err)
	}
	if _, err := s.Save(ctx, 1, -1, s3Update()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue(ctx, KindBackup, 1); !errors.Is(err, ErrDisabled) {
		t.Errorf("backup while disabled: %v", err)
	}
	q, err := s.Enqueue(ctx, KindRepoCheck, 1)
	if err != nil || q.ID == 0 || q.Kind != KindRepoCheck {
		t.Fatalf("repo check while disabled: %+v %v", q, err)
	}
	u := s3Update()
	u.Enabled = true
	if _, err := s.Save(ctx, 1, -1, u); err != nil {
		t.Fatal(err)
	}
	b, err := s.Enqueue(ctx, KindBackup, 3)
	if err != nil || b.ID <= q.ID {
		t.Fatalf("backup: %+v %v", b, err)
	}
	if _, err := s.Enqueue(ctx, KindBackup, 3); !errors.Is(err, ErrPending) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := s.Enqueue(ctx, KindRestoreTest, 3); err != nil {
		t.Errorf("restore test: %v", err)
	}
	pending, err := s.Pending(ctx)
	if err != nil || len(pending) != 3 || pending[0].Kind != KindRepoCheck || pending[1].RequestedBy != 3 {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	// The agent takes the requests (contract statement), then the next one is accepted.
	taken := exec(t, d, "UPDATE backup_requests SET taken_at = 1800000100 WHERE taken_at = 0 RETURNING id, kind;")
	if taken.Len() != 3 {
		t.Errorf("taken: %d", taken.Len())
	}
	if _, err := s.Enqueue(ctx, KindBackup, 3); err != nil {
		t.Errorf("after the agent took it: %v", err)
	}
}

const backupDetails = `{"items": {
  "database": {"snapshot": "1a2b3c4d", "bytes": 12345678, "tables": 111, "users": 4, "seconds": 3},
  "overlay":  {"snapshot": "5e6f7a8b", "files": 18, "bytes": 456789, "seconds": 1},
  "files":    {"snapshot": "9c0d1e2f", "files": 81234, "bytes": 3456789012, "seconds": 120}},
 "repo": {"snapshots": 42, "bytes": 98765432}}`

const restoreDetails = `{"database": {"snapshot": "1a2b3c4d", "snapshot_time": 1797000000, "tables": 111, "users": 4,
              "expected_tables": 111, "expected_users": 4},
 "overlay":  {"snapshot": "5e6f7a8b", "files": 18, "expected_files": 18},
 "check":    {"percent": 5, "ok": true}}`

// TestParseDetails: the examples of the contract, unknown keys, wrong types, bad JSON.
func TestParseDetails(t *testing.T) {
	d := ParseDetails(backupDetails)
	db, _ := d.Item("database")
	ov, _ := d.Item("overlay")
	fi, _ := d.Item("files")
	if !d.Valid || len(d.Items) != 3 || db.Bytes != 12345678 || db.Tables != 111 || db.Users != 4 || db.Snapshot != "1a2b3c4d" ||
		ov.Files != 18 || fi.Bytes != 3456789012 || fi.Seconds != 120 || !d.HasRepo || d.RepoSnapshots != 42 ||
		d.RepoBytes != 98765432 || d.Database != nil {
		t.Errorf("backup: %+v", d)
	}
	r := ParseDetails(restoreDetails)
	if !r.Valid || r.Database == nil || r.Database.SnapshotTime != 1797000000 || !r.Database.OK() || r.Overlay == nil ||
		!r.Overlay.OK() || r.Check == nil || !r.Check.OK || r.Check.Percent != 5 || len(r.Items) != 0 {
		t.Errorf("restore test: %+v", r)
	}
	c := ParseDetails(`{"repo": {"snapshots": 42, "initialized": true}, "extra": [1, 2]}`)
	if !c.Valid || c.RepoSnapshots != 42 || !c.RepoInitialized || c.RepoBytes != -1 {
		t.Errorf("repo check: %+v", c)
	}
	w := ParseDetails(`{"items": {"database": {"bytes": "123", "tables": "many", "users": null}, "overlay": 5}}`)
	if wdb, ok := w.Item("database"); !w.Valid || !ok || wdb.Bytes != 123 || wdb.Tables != 0 || len(w.Items) != 1 {
		t.Errorf("wrong types: %+v", w)
	}
	for _, bad := range []string{"", "not json", "[1,2]", "null", `{"items":`} {
		if ParseDetails(bad).Valid {
			t.Errorf("%q read as valid details", bad)
		}
	}
}

// agentRuns writes what the agent writes, with the statements of the contract.
func agentRuns(t *testing.T, d *db.DB) {
	t.Helper()
	runs := []struct {
		kind, cause, status, details, errText string
		start, end                            int64
	}{
		{KindBackup, CauseSchedule, StatusOK, backupDetails, "", 1_800_000_000, 1_800_000_030},
		{KindBackup, CauseManual, StatusError, "", "restic: repository locked", 1_800_000_100, 1_800_000_110},
		{KindRestoreTest, CauseSchedule, StatusOK, restoreDetails, "", 1_800_000_200, 1_800_000_260},
		{KindRepoCheck, CauseManual, StatusOK, `{"repo": {"snapshots": 3, "initialized": false}}`, "", 1_800_000_300, 1_800_000_301},
	}
	for _, r := range runs {
		res := exec(t, d, "INSERT INTO backup_runs (kind, cause, started_at, status) VALUES ($1, $2, $3, 'running') RETURNING id;",
			r.kind, r.cause, r.start)
		id := res.At(0).Int64("id")
		exec(t, d, "UPDATE backup_runs SET finished_at = $1, status = $2, summary = $3, details = $4, error = $5 WHERE id = $6;",
			r.end, r.status, r.kind+" summary", r.details, r.errText, id)
	}
	// One still running.
	exec(t, d, "INSERT INTO backup_runs (kind, cause, started_at, status) VALUES ('backup', 'schedule', 1800000400, 'running');")
	exec(t, d, "INSERT INTO backup_agent (id, last_seen, version, tools, sources, settings_revision, repo_status, repo_error, repo_checked_at)"+
		" VALUES (1, 1800000400, '1', 'restic 0.18.1, pg_dump 18.6', 'database: postgres', 2, 'ok', '', 1800000300)"+
		" ON CONFLICT (id) DO UPDATE SET last_seen = excluded.last_seen, version = excluded.version, tools = excluded.tools,"+
		" sources = excluded.sources, settings_revision = excluded.settings_revision, repo_status = excluded.repo_status,"+
		" repo_error = excluded.repo_error, repo_checked_at = excluded.repo_checked_at;")
}

// TestRunsAgentAndSnapshot: the history page by page, the latest runs, the agent, the state
// and its warnings.
func TestRunsAgentAndSnapshot(t *testing.T) {
	s, _, d := newStore(t)
	agentRuns(t, d)
	runs, total, err := s.Runs(ctx, 2, 0)
	if err != nil || total != 5 || len(runs) != 2 || runs[0].Status != StatusRunning || runs[0].Seconds() != 0 || runs[1].Kind != KindRepoCheck {
		t.Fatalf("first page: %+v %d %v", runs, total, err)
	}
	runs, _, _ = s.Runs(ctx, 2, 4)
	if len(runs) != 1 || runs[0].Kind != KindBackup || runs[0].Cause != CauseSchedule || runs[0].Seconds() != 30 {
		t.Errorf("last page: %+v", runs)
	}
	last, ok, err := s.LastRun(ctx, KindBackup, StatusError)
	if err != nil || !ok || last.Error != "restic: repository locked" {
		t.Errorf("last failure: %+v %v %v", last, ok, err)
	}
	a, err := s.Agent(ctx)
	if err != nil || !a.Seen || a.LastSeen != 1_800_000_400 || a.RepoStatus != "ok" || a.Tools != "restic 0.18.1, pg_dump 18.6" {
		t.Errorf("agent: %+v %v", a, err)
	}

	u := s3Update()
	u.Enabled = true
	if _, err := s.Save(ctx, 1, -1, u); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Read || snap.Settings.RepoPassword != "" || snap.Settings.DestSecret != "" || !snap.Settings.HasRepoPassword ||
		snap.LastBackup.FinishedAt != 1_800_000_030 || snap.LastBackupFailure.FinishedAt != 1_800_000_110 ||
		snap.LastRestore.FinishedAt != 1_800_000_260 || snap.LastRestoreFailure.ID != 0 ||
		snap.LastDatabaseBytes != 12345678 || snap.LastRestoreUsers != 4 {
		t.Errorf("snapshot: %+v", snap)
	}
	// Warnings: none while fresh; the agent gone quiet; the backup too old.
	if w := snap.Warnings(1_800_000_500); len(w) != 0 {
		t.Errorf("fresh state: %v", w)
	}
	if w := snap.Warnings(1_800_000_400 + 601); len(w) != 1 || !strings.Contains(w[0].String(), "not been seen for 10 minutes") {
		t.Errorf("agent quiet: %v", w)
	}
	late := int64(1_800_000_030 + 2*21600 + 1)
	if w := snap.Warnings(late); len(w) != 2 || !strings.Contains(w[1].String(), "last successful backup is 12 hours old") {
		t.Errorf("late backup: %v", w)
	}
	snap.Settings.Enabled = false
	if w := snap.Warnings(late); len(w) != 0 {
		t.Errorf("disabled: %v", w)
	}
	// Never an agent: its own warning.
	if w := (Snapshot{Read: true, Settings: Settings{Enabled: true, IntervalS: 3600, UpdatedAt: 100}}).Warnings(200); len(w) != 1 ||
		!strings.Contains(w[0].String(), "no bfbackup agent has ever connected") {
		t.Errorf("no agent: %v", w)
	}
}

// TestMonitorGauges: the gauges read the cached state, 0 before any reading.
func TestMonitorGauges(t *testing.T) {
	s, _, d := newStore(t)
	reg := metrics.New()
	m := NewMonitor(s, quiet)
	m.Register(reg)
	var b bytes.Buffer
	reg.Write(&b)
	if !strings.Contains(b.String(), "bf_backup_enabled 0\n") || !strings.Contains(b.String(), "bf_backup_last_success_timestamp_seconds 0\n") {
		t.Errorf("before any reading:\n%s", b.String())
	}
	agentRuns(t, d)
	u := s3Update()
	u.Enabled = true
	if _, err := s.Save(ctx, 1, -1, u); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	reg.Write(&b)
	for name, v := range map[string]float64{
		"bf_backup_enabled": 1, "bf_backup_interval_seconds": 21600, "bf_backup_restore_test_interval_seconds": 604800,
		"bf_backup_agent_last_seen_timestamp_seconds": 1800000400, "bf_backup_last_success_timestamp_seconds": 1800000030,
		"bf_backup_last_failure_timestamp_seconds": 1800000110, "bf_backup_last_database_bytes": 12345678,
		"bf_backup_restore_test_last_success_timestamp_seconds": 1800000260,
		"bf_backup_restore_test_last_failure_timestamp_seconds": 0, "bf_backup_restore_test_last_users": 4,
	} {
		if want := "\n" + name + " " + strconv.FormatFloat(v, 'g', -1, 64) + "\n"; !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
	// The run loop: a first reading at once, then on Kick.
	c, cancel := context.WithCancel(ctx)
	m2 := NewMonitor(s, quiet)
	done := make(chan struct{})
	go func() { m2.Run(c); close(done) }()
	for i := 0; i < 200 && !m2.Snapshot().Read; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !m2.Snapshot().Settings.Enabled {
		t.Error("Run: no first reading")
	}
	cancel()
	<-done
}
