package webadmin

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/web"
)

// TestMenuByTask checks the menu by task: every entry has a place, the group of the page is the
// only one open, a page attached to an entry lights it, and "Advanced" is kept by the browser.
func TestMenuByTask(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Pending = func(context.Context) Pending {
			return Pending{CanRestart: true, Files: []PendingFile{{Path: "server/a.json", Label: tr.N("Gates")}, {Path: "server/b.json"}}}
		}
		c.Modules = append(c.Modules, Module{ID: "x", Label: tr.N("Overlay"), Icon: "layers", Path: "/x", Perm: adminauth.PermView,
			Tasks: []TaskEntry{{Group: TaskServer, Order: 1, Label: tr.N("Gates"), Path: "/restart"}, {Under: "/restart"}},
			Mount: func(m *Mux) {
				m.Page("/x", adminauth.PermView, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
					p := m.NewPage(r, c, "The page")
					p.Lead = "What it is for."
					Guide(p, "A line of its own.", web.MoodWorried)
					p.Data = Module{}
					m.Render(w, r, http.StatusOK, "admin/soon", p)
				})
			}})
	})
	b := e.ownerBrowser()
	body := b.get("/x").body
	menu, _, _ := strings.Cut(body, "</aside>")
	if n := strings.Count(menu, `<details class="nav-group" open>`); n != 1 {
		t.Errorf("%d open group(s), expected 1", n)
	}
	for _, want := range []string{`<a href="/restart" aria-current="true">`, `<li class="nav-sub"><a href="/x" aria-current="page">`,
		`<span class="nav-badge"><span aria-hidden="true">2</span>`, `<span class="nav-group-title">Home</span>`} {
		if !strings.Contains(menu, want) {
			t.Errorf("menu: %q missing", want)
		}
	}
	for _, want := range []string{`<h1 class="band-title">The page</h1>`, `<p class="band-lead">What it is for.</p>`, "A line of its own.",
		"2 changes wait for a restart", `href="/overlay/file/server/a.json"`, `class="admin place-server"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page: %q missing", want)
		}
	}
	if n := strings.Count(body, "<h1"); n != 1 {
		t.Errorf("%d h1, expected 1", n)
	}
	// The preferences: a cookie each, back to the page, unknown values ignored.
	if r := b.post("/x", "/preferences", url.Values{"menu": {"advanced"}, "guide": {"folded"}, "next": {"/x"}}); r.code != http.StatusSeeOther || r.loc != "/x" {
		t.Fatalf("preferences: %d %q", r.code, r.loc)
	}
	body = b.get("/x").body
	menu, _, _ = strings.Cut(body, "</aside>")
	if !strings.Contains(menu, `<p class="nav-group-title">Game</p>`) || strings.Contains(menu, "<details") || !strings.Contains(body, `<details class="guide">`) {
		t.Error("advanced view or folded guide not kept")
	}
	b.post("/x", "/preferences", url.Values{"menu": {"evil"}, "next": {"//evil.example"}})
	if menu, _, _ = strings.Cut(b.get("/x").body, "</aside>"); strings.Contains(menu, "<details") {
		t.Error("an unknown value changed the preference")
	}
	// The pages of one's own account and the password asked again keep a place in the menu; the
	// header of a page says what it is for.
	b.post("/x", "/preferences", url.Values{"menu": {"tasks"}, "next": {"/x"}})
	for path, want := range map[string]string{"/password": "/sessions", "/two-factor": "/sessions", "/reauth": "/sessions",
		"/reauth?next=%2Faccounts%2Fnew": "/accounts", "/sessions": "", "/accounts": "", "/accounts/new": "", "/system": "", "/styleguide": "", "/audit-log": ""} {
		body := b.get(path).body
		if want != "" && !strings.Contains(body, `<a href="`+want+`" aria-current="true">`) || strings.Count(body, `aria-current="page">`) == 0 && want == "" {
			t.Errorf("%s: no entry of the menu shows where one is", path)
		}
		if !strings.Contains(body, `class="admin place-server"`) || !strings.Contains(body, `<p class="band-lead">`) {
			t.Errorf("%s: no place or no sentence in the header", path)
		}
	}
	// A link leads nowhere for an account that may not open it.
	for _, x := range []struct {
		role adminauth.Role
		href string
		want bool
	}{{adminauth.RoleViewer, "/audit-log/12", false}, {adminauth.RoleViewer, "/accounts/new?x=1", false}, {adminauth.RoleViewer, "/sessions", true},
		{adminauth.RoleViewer, "/x", true}, {adminauth.RoleOwner, "/audit-log/12", true}} {
		if c := (&Ctx{s: e.web, Account: &adminauth.Account{Role: x.role}}); c.Opens(x.href) != x.want {
			t.Errorf("%s opens %s: want %t", x.role, x.href, x.want)
		}
	}
	// An error page has no guide.
	if r := b.get("/nothing-here"); strings.Contains(r.body, `class="guide"`) || strings.Count(r.body, "<h1") != 1 {
		t.Error("error page: guide, or not exactly one h1")
	}
}
