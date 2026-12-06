package mcpui

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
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

type env struct {
	t   *testing.T
	srv *httptest.Server
	c   *http.Client
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// newEnv mounts the module on a fresh database and logs in as the owner.
func newEnv(t *testing.T) *env {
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
	now := func() time.Time { return time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC) }
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, pw, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	mod := Module(Config{Engine: eng, Keys: mcpkeys.NewStore(d, now), Enabled: true, Path: "/mcp", Log: quiet})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, srv: httptest.NewServer(srv)}
	t.Cleanup(e.srv.Close)
	jar, _ := cookiejar.New(nil)
	e.c = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if code, _ := e.send(http.MethodPost, "/login", url.Values{"login": {"admin"}, "password": {pw}}); code != http.StatusSeeOther {
		t.Fatalf("login: %d", code)
	}
	if code, _ := e.post("/password", "/password", url.Values{"new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); code != http.StatusSeeOther {
		t.Fatalf("forced password change: %d", code)
	}
	return e
}

func (e *env) send(method, path string, form url.Values) (int, string) {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func (e *env) post(from, path string, form url.Values) (int, string) {
	e.t.Helper()
	_, page := e.send(http.MethodGet, from, nil)
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	return e.send(http.MethodPost, path, form)
}

// TestRejectedFieldShowsItsMessage: a rejected name, scope or lifetime shows its message under
// its own field (id "<field>-err"), and the error summary links to that field. Before the fix,
// mcpkeys named the fields "nom", "portees" and "duree" and the page showed no message.
func TestRejectedFieldShowsItsMessage(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name  string
		form  url.Values
		field string
		msg   string
	}{
		{"name", url.Values{"name": {"bad\x01name"}, "scopes": {mcpkeys.ScopeServerRead}, "duration": {"30"}}, "name", "control character"},
		{"scopes", url.Values{"name": {"k1"}, "duration": {"30"}}, "scopes", "Choose at least one scope."},
		{"unknown scope", url.Values{"name": {"k1"}, "scopes": {"nope.read"}, "duration": {"30"}}, "scopes", "Unknown scope: nope.read."},
		{"duration", url.Values{"name": {"k1"}, "scopes": {mcpkeys.ScopeServerRead}, "duration": {"999"}}, "duration", "The lifetime is 1 to 365 days."},
	}
	for _, c := range cases {
		code, body := e.post("/mcp-keys/new", "/mcp-keys/new", c.form)
		if code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d", c.name, code)
		}
		re := regexp.MustCompile(`<p class="field-error" id="` + c.field + `-err">.*?<span>([^<]*)</span>`)
		m := re.FindStringSubmatch(body)
		if m == nil || !strings.Contains(m[1], c.msg) {
			t.Errorf("%s: no message %q under the field %s (found %v)", c.name, c.msg, c.field, m)
		}
		if !strings.Contains(body, `<a href="#`+c.field+`">`) {
			t.Errorf("%s: the error summary does not link to #%s", c.name, c.field)
		}
	}
}
