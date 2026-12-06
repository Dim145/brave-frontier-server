package main

// The admin path prefix (BF_WEB_ADMIN_PREFIX, docs/web.md "On a single domain, behind a
// proxy"): the whole admin, modules included, under /admin.

import (
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/web"
)

func init() { setAdminPrefix = func(o *web.Options, prefix string) { o.AdminPrefix = prefix } }

// TestAdminPrefixCrawl checks, under /admin, the end-to-end sign-in (next kept without prefix,
// return inside the prefix), each GET route of the registry and each link of the pages,
// stylesheets and scripts: all under /admin/, none in 404; a POST with CSRF token, sign-out;
// outside the prefix, 404, and the bare prefix redirects to "/admin/".
func TestAdminPrefixCrawl(t *testing.T) {
	a := startCrawlAdmin(t, "/admin")

	// Outside the prefix: nothing is served, not even a resource.
	for _, path := range []string{"/", "/login", "/audit-log", "/static/x.css", "/robots.txt", "/adminx", "/Admin/", "/x/admin/"} {
		res, body := a.do("GET", path, nil)
		if res.StatusCode != http.StatusNotFound || res.Header.Get("Content-Security-Policy") == "" || strings.Contains(body, "Admin") {
			t.Fatalf("GET %s: %d, want a minimal 404", path, res.StatusCode)
		}
	}
	for _, m := range []string{"GET", "POST"} {
		res, _ := a.do(m, "/admin", nil)
		a.expect(res, http.StatusPermanentRedirect, "/admin/")
	}
	// The small HTML body of a redirect (http.Redirect, GET) also carries the prefix.
	if res, body := a.do("GET", a.p("/audit-log"), nil); res.StatusCode != http.StatusSeeOther ||
		!strings.Contains(body, `href="/admin/login?next=%2Faudit-log"`) {
		t.Fatalf("redirect body (%d): %q", res.StatusCode, body)
	}

	a.login()

	// A POST with CSRF token outside sign-in: re-authentication, which returns to "next" (internal
	// path, without prefix) inside the prefix. Without token: rejection.
	if res, _ := a.do("POST", a.p("/reauth"), url.Values{"password": {crawlPassword}, "next": {"/accounts/new"}}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without a CSRF token: %d", res.StatusCode)
	}
	res, _ := a.do("POST", a.p("/reauth"), url.Values{"csrf": {a.csrf}, "password": {crawlPassword}, "next": {"/accounts/new"}})
	a.expect(res, http.StatusSeeOther, "/admin/accounts/new")

	rep := a.crawl(a.seeds())
	rep.verify(t)

	// The crawled pages: the menu links and the stylesheet under the prefix, the stylesheet with
	// relative addresses.
	dash := rep.pages["/admin/"]
	for _, want := range []string{`href="/admin/players"`, `href="/admin/" aria-current="page"`, `action="/admin/logout"`,
		`<link rel="stylesheet" href="/admin/static/admin.`} {
		if !strings.Contains(dash, want) {
			t.Fatalf("dashboard: %q missing", want)
		}
	}
	css := regexp.MustCompile(`href="(/admin/static/admin\.[0-9a-f]+\.css)"`).FindStringSubmatch(dash)
	if css == nil {
		t.Fatal("style sheet not found")
	}
	res, body := a.do("GET", css[1], nil)
	if res.StatusCode != 200 || strings.Contains(body, "url(/static/") || !strings.Contains(body, "url(fonts/") {
		t.Fatalf("style sheet under the prefix (%d): addresses not relative", res.StatusCode)
	}

	// Sign-out, then nothing more without a session.
	res, _ = a.do("POST", a.p("/logout"), url.Values{"csrf": {a.csrf}})
	a.expect(res, http.StatusSeeOther, "/admin/login?ok=signed-out")
	res, _ = a.do("GET", a.p("/players"), nil)
	a.expect(res, http.StatusSeeOther, "/admin/login?next=%2Fplayers")
}

// TestAdminTemplatesUseURL checks that no admin template hard-codes a site path in an
// attribute; each goes through the url function (otherwise it would come out without prefix).
func TestAdminTemplatesUseURL(t *testing.T) {
	raw := regexp.MustCompile(`\s(href|src|action|formaction|data-[a-z-]+)="/`)
	files := []string{"../../internal/web/templates/layouts/admin.html", "../../internal/web/templates/layouts/bare.html",
		"../../internal/web/templates/components/base.html"}
	err := filepath.WalkDir("../../internal/webadmin", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".html") {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 100 {
		t.Fatalf("only %d templates", len(files))
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, loc := range raw.FindAllIndex(b, -1) {
			t.Errorf("%s:%d: hard-coded path, without {{url …}}", f, strings.Count(string(b[:loc[0]]), "\n")+1)
		}
	}
}
