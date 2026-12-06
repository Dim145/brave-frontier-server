package webadmin

// Language of the admin (docs/web.md "Language of the admin"): BF_WEB_ADMIN_LANG (Config.Lang)
// sets it for everyone, and a browser can choose its own with the switch of the account bar
// (or of the login page), POST /lang, which sets a cookie that wins over the setting.
//
// Texts: English in the code and the templates, French in the catalogs of internal/i18n, one
// per package (i18n_fr.json next to the code, registered by an init under the package's
// domain). The core's domain is i18n.Admin, shared by every module: a lookup tries the
// module's domain, then admin, then web. A handler writes c.T("Text") (domain of the module
// that owns the route), a template {{tr "Text"}} (domain of its namespace).

import (
	_ "embed"
	"net/http"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the domain of the core's texts (its pages are the "admin" namespace).
var tr = i18n.Admin

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// vocabulary are words of the core catalog that the modules use through the shared domain
// (a lookup tries the module's domain, then admin) while no page of the core shows them yet:
// listed here so that the completeness test of the catalogs (cmd/bfserver) counts them as used.
// The other shared words (Dashboard, Cancel, Delete, Name, State…) are used by the core's own
// pages.
var vocabulary = []i18n.Msg{tr.N("Save"), tr.N("Edit"), tr.N("Create"), tr.N("Search"), tr.N("Back"), tr.N("Yes"),
	tr.N("No"), tr.N("None"), tr.N("All"), tr.N("Title"), tr.N("Preview"), tr.N("Publish"), tr.N("Export"),
	tr.N("Import"), tr.N("See"), tr.N("Send"), tr.N("Enable")}

// Vocabulary returns the shared words listed for the modules (vocabulary).
func Vocabulary() []i18n.Msg { return append([]i18n.Msg(nil), vocabulary...) }

// DefaultLang is the language of an admin whose configuration does not set one (Config.Lang
// empty). Only the tests of cmd/bfserver change it (BF_TEST_ADMIN_LANG, lang_test.go), to crawl
// the admin pages in French.
var DefaultLang = "en"

// Language cookies: __Host- prefix over HTTPS, as the session cookie (cookieName).
const (
	langCookieHTTPS = "__Host-bfadmin-lang"
	langCookieHTTP  = "bfadmin-lang"
)

// langCookieAge is the lifetime of the language cookie (one year).
const langCookieAge = 365 * 24 * 60 * 60

func langCookieName(https bool) string {
	if https {
		return langCookieHTTPS
	}
	return langCookieHTTP
}

// requestLang returns the language of a request: the language cookie of this transport if it
// names a language of the admin, otherwise the language of the server.
func (s *Server) requestLang(r *http.Request, https bool) string {
	if ck, err := r.Cookie(langCookieName(https)); err == nil && i18n.Valid(ck.Value) {
		return ck.Value
	}
	return s.lang
}

// setLang handles POST /lang (lang, next): sets the language cookie, then goes back to the
// page of the switch (a site path only, safeNext). No session needed (login page); with one,
// the CSRF token is checked as for any form (route.csrf). An unknown language changes nothing.
func (s *Server) setLang(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if lang := r.PostFormValue("lang"); i18n.Valid(lang) {
		http.SetCookie(w, &http.Cookie{Name: langCookieName(c.HTTPS), Value: lang, Path: "/", MaxAge: langCookieAge,
			HttpOnly: true, Secure: c.HTTPS, SameSite: http.SameSiteStrictMode})
	}
	to := safeNext(r.PostFormValue("next"))
	if to == "/login/code" { // second step of the login, POST only: start again
		to = ""
	}
	if to == "" {
		// safeNext refuses /login (and /reauth): without a session, back to the login
		// page; with one, the dashboard.
		to = "/"
		if c.Account == nil {
			to = "/login"
		}
	}
	redirect(w, r, to)
}
