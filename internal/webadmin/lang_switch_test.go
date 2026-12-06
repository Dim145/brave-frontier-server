package webadmin

import (
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// TestAdminLanguage checks the language of the admin: the setting, the switch of the login page
// (no session) and of the account bar (CSRF token), the cookie and the return address.
func TestAdminLanguage(t *testing.T) {
	other := map[string]string{"fr": "en", "en": "fr"}

	// The setting wins over DefaultLang.
	for _, lang := range []string{"en", "fr"} {
		e := newEnv(t, func(c *Config) { c.Lang = lang })
		r := e.browser().get("/login")
		if r.code != 200 || !strings.Contains(r.body, `<html lang="`+lang+`"`) ||
			!strings.Contains(r.body, `name="lang" value="`+other[lang]+`"`) {
			t.Fatalf("Lang %s: login page %d:\n%s", lang, r.code, r.body)
		}
	}
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Auth: newEnv(t, nil).auth, Engine: eng, Lang: "de"}); err == nil {
		t.Fatal("unknown language accepted")
	}

	e := newEnv(t, func(c *Config) { c.Lang = "fr" })
	b := e.browser()
	r := b.get("/login")
	if !strings.Contains(r.body, `title="`+html.EscapeString(i18n.Web.T("fr", "Show the admin in English"))+`"`) ||
		strings.Contains(r.body, `name="csrf"`) {
		t.Fatalf("switch of the login page:\n%s", r.body)
	}

	// Without a session: origin check only; back to the login page.
	r = b.do(http.MethodPost, "/lang", url.Values{"lang": {"en"}, "next": {"/login"}})
	ck := r.h.Get("Set-Cookie")
	if r.code != http.StatusSeeOther || r.loc != "/login" || !strings.HasPrefix(ck, "bfadmin-lang=en;") ||
		!strings.Contains(ck, "Path=/") || !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "SameSite=Strict") ||
		strings.Contains(ck, "Secure") {
		t.Fatalf("POST /lang: %d %q %q", r.code, r.loc, ck)
	}
	if r = b.get("/login"); !strings.Contains(r.body, `<html lang="en"`) ||
		!strings.Contains(r.body, `title="Show the admin in French"`) {
		t.Fatalf("cookie ignored:\n%s", r.body)
	}
	// Cross-site: refused.
	b.header.Set("Sec-Fetch-Site", "cross-site")
	if r = b.do(http.MethodPost, "/lang", url.Values{"lang": {"fr"}}); r.code != http.StatusForbidden {
		t.Fatalf("cross-site POST /lang: %d", r.code)
	}
	b.header.Del("Sec-Fetch-Site")
	// Unknown language: nothing changes; an address outside the site: the login page.
	for _, next := range []string{"//evil.example/x", "https://evil.example/", "/login/code", ""} {
		r = b.do(http.MethodPost, "/lang", url.Values{"lang": {"de"}, "next": {next}})
		if r.code != http.StatusSeeOther || r.loc != "/login" || r.h.Get("Set-Cookie") != "" {
			t.Fatalf("next %q: %d %q %q", next, r.code, r.loc, r.h.Get("Set-Cookie"))
		}
	}

	// With a session: the CSRF token is required; back to the page of the switch.
	o := e.ownerBrowser()
	if r = o.do(http.MethodPost, "/lang", url.Values{"lang": {"en"}, "next": {"/audit-log"}}); r.code != http.StatusForbidden {
		t.Fatalf("POST /lang without the CSRF token: %d", r.code)
	}
	page := o.get("/audit-log")
	if !strings.Contains(page.body, `<html lang="fr"`) || !strings.Contains(page.body, `action="/lang"`) ||
		!strings.Contains(page.body, `name="next" value="/audit-log"`) {
		t.Fatalf("account bar:\n%s", page.body)
	}
	if r = o.post("/audit-log", "/lang", url.Values{"lang": {"en"}, "next": {"/audit-log"}}); r.code != http.StatusSeeOther || r.loc != "/audit-log" {
		t.Fatalf("POST /lang with a session: %d %q", r.code, r.loc)
	}
	if page = o.get("/audit-log"); !strings.Contains(page.body, `<html lang="en"`) {
		t.Fatal("the session does not follow the cookie")
	}

	// A cookie that names no language: the setting.
	jar := o.c.Jar
	u, _ := url.Parse(e.srv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: "bfadmin-lang", Value: "xx", Path: "/"}})
	if page = o.get("/audit-log"); !strings.Contains(page.body, `<html lang="fr"`) {
		t.Fatal("invalid cookie not ignored")
	}
}

// TestCtxLanguage checks Ctx.T and Ctx.Localize, and the fallback of a Ctx built without the
// chain.
func TestCtxLanguage(t *testing.T) {
	c := &Ctx{Lang: "fr"}
	if got := c.T("Show the admin in French"); got != "Afficher l'administration en français" {
		t.Fatalf("T: %q", got)
	}
	if got := c.Localize(i18n.Web.Errorf("Show the admin in English")); got != "Afficher l'administration en anglais" {
		t.Fatalf("Localize: %q", got)
	}
	if got := (&Ctx{Lang: "en"}).T("Show the admin in French"); got != "Show the admin in French" {
		t.Fatalf("en: %q", got)
	}
	if got, want := (&Ctx{}).T("Show the admin in French"), i18n.Web.T(DefaultLang, "Show the admin in French"); got != want {
		t.Fatalf("no language: %q, want %q", got, want)
	}
}

// TestStoredTexts checks that the audit summaries and errors stored with i18n.Encode show in
// the language of the reader on the pages that print them (journal, entry, dashboard), and in
// English in the exports.
func TestStoredTexts(t *testing.T) {
	td := i18n.Domain("webadmin-test")
	if err := i18n.Register("fr", string(td), map[string]string{
		"Admin test: notification \"%s\" sent": "Admin test : notification « %s » envoyée",
		"Admin test: refused, %d left":         "Admin test : refusé, %d restant(s)",
	}); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *Config) { c.Lang = "fr" })
	id, err := audit.Write(ctx, e.auth.DB(), audit.Entry{ActorKind: audit.ActorAdmin, ActorID: "1", ActorName: "admin",
		Action: "push.send", TargetKind: "push", TargetID: "P1", Result: audit.ResultRefused,
		Summary: i18n.Encode(td.M("Admin test: notification \"%s\" sent", "<news>")),
		Error:   i18n.Encode(td.M("Admin test: refused, %d left", 3))})
	if err != nil {
		t.Fatal(err)
	}
	o := e.ownerBrowser()
	for _, path := range []string{"/audit-log", "/audit-log/" + strconv.FormatInt(id, 10), "/"} {
		r := o.get(path)
		if r.code != 200 || strings.Contains(r.body, "i18n:1:") ||
			!strings.Contains(r.body, "Admin test : notification « &lt;news&gt; » envoyée") {
			t.Fatalf("%s: %d\n%s", path, r.code, r.body)
		}
	}
	if r := o.get("/audit-log/" + strconv.FormatInt(id, 10)); !strings.Contains(r.body, "Admin test : refusé, 3 restant(s)") {
		t.Fatalf("error of the entry:\n%s", r.body)
	}
	for _, path := range []string{"/audit-log/export.csv", "/audit-log/export.json"} {
		r := o.get(path)
		if r.code != 200 || strings.Contains(r.body, "i18n:1:") || !strings.Contains(r.body, "Admin test: refused, 3 left") ||
			!strings.Contains(r.body, "Admin test: notification") {
			t.Fatalf("%s: %d\n%s", path, r.code, r.body)
		}
	}
}
