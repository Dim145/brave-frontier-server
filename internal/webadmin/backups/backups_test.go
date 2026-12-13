package backups

import (
	"context"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/backup"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	gme.SetLogger(quiet)
}

const (
	s3Secret = "S3-secret-ACCESS-key-0123456789"
	ownerPW  = "owner passphrase one"
)

// clock is a test clock that the tests move forward (sensitive mode).
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	db    *db.DB
	store *backup.Store
	clock *clock
	pw    string
}

// newEnv mounts the module on a fresh database (SQLite, or PostgreSQL with -tags bfpgtest).
func newEnv(t *testing.T, sqlite bool) *env {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	menv := &db.MigrationEnv{}
	gme.FillMigrationEnv(menv)
	cache.New().FillMigrationEnv(menv)
	if err := d.Migrate(ctx, menv); err != nil {
		t.Fatal(err)
	}
	clk := &clock{t: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: clk.now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, auth: auth, db: d, store: backup.NewStore(d, clk.now), clock: clk, pw: gen}
	mod := Module(Config{Engine: eng, Store: e.store, SQLite: sqlite, Log: quiet})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(srv)
	t.Cleanup(e.srv.Close)
	return e
}

type browser struct {
	e *env
	c *http.Client
}

type resp struct {
	code int
	loc  string
	body string
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) do(req *http.Request) resp {
	b.e.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data)}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.do(req)
}

func (b *browser) send(path string, form url.Values) resp {
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

// post sends the form with the CSRF token of page from.
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	m := csrfRe.FindStringSubmatch(b.get(from).body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	return b.send(path, form)
}

func (e *env) login(login, pw, newPW string) *browser {
	e.t.Helper()
	b := e.browser()
	if r := b.send("/login", url.Values{"login": {login}, "password": {pw}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("login %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {newPW}, "confirm": {newPW}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change for %s: %d", login, r.code)
	}
	return b
}

func (e *env) owner() *browser { return e.login("admin", e.pw, ownerPW) }

func (e *env) as(login string, role adminauth.Role) *browser {
	e.t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		e.t.Fatal(err)
	}
	_, pw, err := e.auth.CreateAccount(ctx, acc, adminauth.NewAccount{Login: login, Role: role}, "127.0.0.1")
	if err != nil {
		e.t.Fatal(err)
	}
	return e.login(login, pw, login+" passphrase two")
}

func (e *env) count(sql string, args ...any) int64 {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return res.At(0).Int64("n")
}

// audits returns the summaries and values of the audit lines of an action.
func (e *env) audits(action string) []string {
	e.t.Helper()
	res, err := e.db.Exec(ctx, "SELECT summary, before_json, after_json FROM admin_audit_log WHERE action = $1 ORDER BY id;", action)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, r := range res.Rows() {
		out = append(out, r.String("summary")+" "+r.String("before_json")+" "+r.String("after_json"))
	}
	return out
}

// s3Form is a complete, enabled S3 destination with no repository password (generated).
func s3Form(revision int64) url.Values {
	return url.Values{"revision": {itoa(revision)}, "enabled": {"1"}, "dest_kind": {"s3"},
		"dest_url": {"https://s3.example.org"}, "dest_bucket": {"bucket-one"}, "dest_path": {"bf"},
		"dest_region": {"eu-west-3"}, "dest_bucket_lookup": {"path"}, "dest_user": {"AKIAEXAMPLE"},
		"dest_secret": {s3Secret}, "item_database": {"1"}, "item_overlay": {"1"}, "interval_s": {"21600"},
		"restore_days": {"7"}, "check_percent": {"5"}, "keep_last": {"8"}, "keep_daily": {"14"},
		"keep_weekly": {"8"}, "keep_monthly": {"12"}}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func (e *env) settings() backup.Settings {
	e.t.Helper()
	st, err := e.store.Settings(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// TestEmptyState: a fresh database renders (no settings, no agent, no runs), with the SQLite
// banner when the game database is SQLite.
func TestEmptyState(t *testing.T) {
	e := newEnv(t, true)
	b := e.owner()
	r := b.get("/backups")
	if r.code != http.StatusOK {
		t.Fatalf("index: %d\n%s", r.code, r.body)
	}
	for _, want := range []string{"No destination", "No agent connected", "deploy the bfbackup service", "No runs yet",
		"the bfbackup agent supports PostgreSQL only for now", `href="/backups/settings"`} {
		if !strings.Contains(strings.ToLower(r.body), strings.ToLower(want)) {
			t.Errorf("index: %q missing", want)
		}
	}
	if strings.Contains(r.body, "Back up now") {
		t.Error("index: \"Back up now\" offered with no destination")
	}
	if r = b.get("/backups/settings"); r.code != http.StatusOK || !strings.Contains(r.body, `name="revision" value="0"`) {
		t.Fatalf("settings: %d\n%s", r.code, r.body)
	}
	if strings.Contains(newEnvBody(t, false), "PostgreSQL only") {
		t.Error("SQLite banner shown on a PostgreSQL server")
	}
}

func newEnvBody(t *testing.T, sqlite bool) string {
	e := newEnv(t, sqlite)
	return e.owner().get("/backups").body
}

// TestNonOwner: an editor or a viewer sees the state, but not the settings, and can post
// nothing.
func TestNonOwner(t *testing.T) {
	e := newEnv(t, false)
	owner := e.owner()
	if r := owner.post("/backups/settings", "/backups/settings", s3Form(0)); r.code != http.StatusOK {
		t.Fatalf("owner save: %d", r.code)
	}
	for _, role := range []adminauth.Role{adminauth.RoleEditor, adminauth.RoleViewer} {
		b := e.as(string(role), role)
		r := b.get("/backups")
		if r.code != http.StatusOK {
			t.Fatalf("%s index: %d", role, r.code)
		}
		if strings.Contains(r.body, "/backups/settings") || strings.Contains(r.body, "/backups/request") {
			t.Errorf("%s: settings link or request buttons shown", role)
		}
		if !strings.Contains(r.body, "bucket-one") {
			t.Errorf("%s: destination summary missing", role)
		}
		if r = b.get("/backups/settings"); r.code != http.StatusForbidden {
			t.Errorf("%s settings form: %d", role, r.code)
		}
		if r = b.post("/backups", "/backups/settings", s3Form(1)); r.code != http.StatusForbidden {
			t.Errorf("%s save: %d", role, r.code)
		}
		if r = b.post("/backups", "/backups/request", url.Values{"kind": {"backup"}}); r.code != http.StatusForbidden {
			t.Errorf("%s request: %d", role, r.code)
		}
	}
	if n := e.count("SELECT COUNT(*) AS n FROM backup_requests;"); n != 0 {
		t.Errorf("%d requests written by non-owners", n)
	}
	if st := e.settings(); st.Revision != 1 {
		t.Errorf("revision %d after non-owner saves, expected 1", st.Revision)
	}
}

// TestSensitiveSave: the form and its save need the password entered in the last 10 minutes.
func TestSensitiveSave(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	e.clock.add(11 * time.Minute)
	if r := b.get("/backups/settings"); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("form after 11 min: %d %q", r.code, r.loc)
	}
	if r := b.post("/backups", "/backups/settings", s3Form(0)); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("save after 11 min: %d %q", r.code, r.loc)
	}
	if st := e.settings(); st.Revision != 0 || st.DestKind != "" {
		t.Fatalf("saved without re-authentication: %+v", st.Redacted())
	}
	if r := b.post("/reauth", "/reauth", url.Values{"password": {ownerPW}, "next": {"/backups/settings"}}); r.code != http.StatusSeeOther {
		t.Fatalf("reauth: %d", r.code)
	}
	if r := b.post("/backups/settings", "/backups/settings", s3Form(0)); r.code != http.StatusOK {
		t.Fatalf("save after reauth: %d", r.code)
	}
	if st := e.settings(); st.Revision != 1 || st.DestKind != "s3" {
		t.Fatalf("not saved after reauth: %+v", st.Redacted())
	}
}

// TestRecoverySheetOnce: the first save with a destination shows the sheet (password, restic
// commands, no destination secret); later pages never show a secret; a save that changes
// neither the password nor the destination shows no sheet; a new destination shows it again.
func TestRecoverySheetOnce(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	r := b.post("/backups/settings", "/backups/settings", s3Form(0))
	if r.code != http.StatusOK {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	st := e.settings()
	if len(st.RepoPassword) < 32 {
		t.Fatalf("no generated password: %q", st.RepoPassword)
	}
	body := html.UnescapeString(r.body)
	for _, want := range []string{"Recovery sheet", "shown only once", "password manager", st.RepoPassword,
		"restic -r 's3:https://s3.example.org/bucket-one/bf' -o s3.bucket-lookup=path snapshots",
		"dump --tag database latest /bf.dump > bf.dump", "restore latest:/stage/overlay --tag overlay --target balance",
		"export AWS_ACCESS_KEY_ID='AKIAEXAMPLE'", "export AWS_DEFAULT_REGION='eu-west-3'", "eu-west-3"} {
		if !strings.Contains(body, want) {
			t.Errorf("sheet: %q missing", want)
		}
	}
	if strings.Contains(body, s3Secret) {
		t.Error("sheet: destination secret shown")
	}
	// No secret anywhere afterwards: state, form, audit log.
	for _, p := range []string{"/backups", "/backups/settings"} {
		g := html.UnescapeString(b.get(p).body)
		if strings.Contains(g, st.RepoPassword) || strings.Contains(g, s3Secret) {
			t.Errorf("%s: a secret is shown", p)
		}
	}
	if !strings.Contains(b.get("/backups/settings").body, "Set. S3: secret access key") {
		t.Error("form: secret not shown as set")
	}
	lines := e.audits("backups.settings.update")
	if len(lines) != 1 {
		t.Fatalf("%d audit lines, expected 1", len(lines))
	}
	if strings.Contains(lines[0], st.RepoPassword) || strings.Contains(lines[0], s3Secret) {
		t.Errorf("audit: a secret is logged: %s", lines[0])
	}
	for _, want := range []string{"dest_secret", "repo_password", "dest_bucket", "bucket-one", `"generated":true`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("audit: %q missing in %s", want, lines[0])
		}
	}
	// Same destination, empty secrets: kept, no sheet.
	f := s3Form(1)
	f.Set("dest_secret", "")
	f.Set("keep_last", "0")
	if r = b.post("/backups/settings", "/backups/settings", f); r.code != http.StatusSeeOther || r.loc != "/backups?done=saved" {
		t.Fatalf("second save: %d %q", r.code, r.loc)
	}
	st2 := e.settings()
	if st2.RepoPassword != st.RepoPassword || st2.DestSecret != s3Secret || st2.KeepLast != 0 {
		t.Fatalf("secrets not kept or keep_last not saved: keep_last %d", st2.KeepLast)
	}
	if g := b.get("/backups?done=saved").body; !strings.Contains(g, "Settings saved.") || !strings.Contains(g, "append-only") {
		t.Error("index: notice or keep-everything retention missing")
	}
	// A new bucket: the sheet again, with the same password.
	f = s3Form(2)
	f.Set("dest_secret", "")
	f.Set("dest_bucket", "bucket-two")
	if r = b.post("/backups/settings", "/backups/settings", f); r.code != http.StatusOK || !strings.Contains(r.body, st.RepoPassword) {
		t.Fatalf("new destination: %d, sheet with password: %v", r.code, strings.Contains(r.body, st.RepoPassword))
	}
}

// TestValidationAndConflict: a rejected save shows the field messages and keeps nothing typed
// in a secret field; a stale revision is refused.
func TestValidationAndConflict(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	f := s3Form(0)
	f.Set("dest_bucket", "No")
	f.Set("repo_password", "short")
	r := b.post("/backups/settings", "/backups/settings", f)
	if r.code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid save: %d", r.code)
	}
	for _, want := range []string{`href="#dest_bucket"`, `id="dest_bucket-err"`, `href="#repo_password"`, `value="No"`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("invalid save: %q missing", want)
		}
	}
	if strings.Contains(r.body, s3Secret) || strings.Contains(r.body, `value="short"`) {
		t.Error("invalid save: a typed secret is shown back")
	}
	if st := e.settings(); st.Revision != 0 {
		t.Fatal("invalid save written")
	}
	if r = b.post("/backups/settings", "/backups/settings", s3Form(0)); r.code != http.StatusOK {
		t.Fatalf("save: %d", r.code)
	}
	if r = b.post("/backups/settings", "/backups/settings", s3Form(0)); r.code != http.StatusConflict ||
		!strings.Contains(r.body, "changed meanwhile") {
		t.Fatalf("stale revision: %d", r.code)
	}
}

// TestRequests: one pending request per kind; backup and restore test need backups enabled,
// the destination check only a destination; each recorded request is audited.
func TestRequests(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	req := func(kind string) string {
		t.Helper()
		r := b.post("/backups", "/backups/request", url.Values{"kind": {kind}})
		if r.code != http.StatusSeeOther {
			t.Fatalf("request %s: %d", kind, r.code)
		}
		return strings.TrimPrefix(r.loc, "/backups?done=")
	}
	if got := req("repo_check"); got != "unconfigured" {
		t.Errorf("check without destination: %s", got)
	}
	f := s3Form(0)
	f.Del("enabled")
	if r := b.post("/backups/settings", "/backups/settings", f); r.code != http.StatusOK {
		t.Fatalf("save: %d", r.code)
	}
	if body := b.get("/backups").body; strings.Contains(body, "Back up now") || !strings.Contains(body, "Check destination") {
		t.Error("disabled: wrong buttons")
	}
	for kind, want := range map[string]string{"backup": "disabled", "restore_test": "disabled", "repo_check": "requested", "nope": "unknown"} {
		if got := req(kind); got != want {
			t.Errorf("disabled, %s: %s, expected %s", kind, got, want)
		}
	}
	if got := req("repo_check"); got != "pending" {
		t.Errorf("second check: %s", got)
	}
	if r := b.post("/backups/settings", "/backups/settings", s3Form(1)); r.code != http.StatusSeeOther {
		t.Fatalf("enable: %d", r.code)
	}
	if got := req("backup"); got != "requested" {
		t.Errorf("backup: %s", got)
	}
	if got := req("backup"); got != "pending" {
		t.Errorf("duplicate backup: %s", got)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM backup_requests WHERE taken_at = 0;"); n != 2 {
		t.Errorf("%d pending requests, expected 2", n)
	}
	if lines := e.audits("backups.request.create"); len(lines) != 2 {
		t.Errorf("%d request audit lines, expected 2: %v", len(lines), lines)
	}
	body := b.get("/backups?done=pending").body
	for _, want := range []string{"already waiting", "Destination check", "waiting for the agent", "Back up now"} {
		if !strings.Contains(body, want) {
			t.Errorf("index: %q missing", want)
		}
	}
}

// TestHistory: the runs of the agent, newest first, with their key numbers, their error and
// the last successes; a page of 20.
func TestHistory(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	if r := b.post("/backups/settings", "/backups/settings", s3Form(0)); r.code != http.StatusOK {
		t.Fatalf("save: %d", r.code)
	}
	base := e.clock.now().Unix()
	for i := 0; i < 22; i++ {
		if _, err := e.db.Exec(ctx, "INSERT INTO backup_runs (kind, cause, started_at, finished_at, status, summary, details, error) VALUES ('backup', 'schedule', $1, $2, 'ok', $3, '', '');",
			base-int64(10000-i*100), base-int64(10000-i*100-30), "old run"); err != nil {
			t.Fatal(err)
		}
	}
	details := `{"items":{"database":{"bytes":12345678,"tables":142,"users":3},"overlay":{"files":40,"bytes":2048}},"repo":{"snapshots":9,"bytes":99000000}}`
	if _, err := e.db.Exec(ctx, "INSERT INTO backup_runs (kind, cause, started_at, finished_at, status, summary, details, error) VALUES ('backup', 'manual', $1, $2, 'ok', 'backup made', $3, '');",
		base-100, base-40, details); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(ctx, "INSERT INTO backup_runs (kind, cause, started_at, finished_at, status, summary, details, error) VALUES ('restore_test', 'schedule', $1, $2, 'error', 'restore failed', 'not json', 'pg_restore: <boom>');",
		base-30, base-10); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(ctx, "INSERT INTO backup_agent (id, last_seen, version, tools, sources, settings_revision, repo_status, repo_error, repo_checked_at) VALUES (1, $1, '1.0.0', 'restic 0.18.1', 'postgres', 1, 'ok', '', $1);",
		base-20); err != nil {
		t.Fatal(err)
	}
	body := b.get("/backups").body
	for _, want := range []string{"pg_restore: &lt;boom&gt;", "restore failed", "12.3 MB", "142 tables", "repository: 9 snapshots, 99.0 MB",
		"restic 0.18.1", "yes (revision 1)", "No successful restore test yet.", "page=2"} {
		if !strings.Contains(body, want) {
			t.Errorf("history: %q missing", want)
		}
	}
	if i, j := strings.Index(body, "restore failed"), strings.Index(body, "old run"); i < 0 || j < 0 || i > j {
		t.Error("history: not newest first")
	}
	page2 := b.get("/backups?page=2").body
	if strings.Contains(page2, "restore failed") || strings.Count(page2, "old run") != 4 {
		t.Errorf("page 2: %d old runs", strings.Count(page2, "old run"))
	}
}
