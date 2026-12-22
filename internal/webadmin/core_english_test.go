package webadmin

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// frenchRe finds a letter that only a French text of the core would print.
var frenchRe = regexp.MustCompile(`[àâçéèêëîïôûùüœÀÉ«»]`)

// visibleText returns the text nodes and the text attributes of a page (no script).
func visibleText(page string) string {
	page = regexp.MustCompile(`(?s)<script.*?</script>`).ReplaceAllString(page, "")
	var b strings.Builder
	for _, m := range regexp.MustCompile(`>([^<>]+)<`).FindAllStringSubmatch(page, -1) {
		b.WriteString(html.UnescapeString(m[1]) + "\n")
	}
	for _, m := range regexp.MustCompile(`(?:title|aria-label|placeholder|data-confirm[a-z-]*|data-label)="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		b.WriteString(html.UnescapeString(m[1]) + "\n")
	}
	return b.String()
}

// TestCoreEnglish renders the states of the core that the crawl does not reach (sign-in
// page and its rejections, forced password change, error pages, flashes, two-factor
// enrolment, account forms) with the admin in English: no French text is left.
func TestCoreEnglish(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Lang = "en" })
	check := func(what string, r resp, want ...string) {
		t.Helper()
		// The language button names the other language in that language.
		text := visibleText(strings.ReplaceAll(r.body, `<span lang="fr">Français</span>`, ""))
		if loc := frenchRe.FindStringIndex(text); loc != nil {
			from := max(0, loc[0]-60)
			t.Errorf("%s: French text left: %q", what, text[from:min(len(text), loc[1]+60)])
		}
		for _, w := range want {
			if !strings.Contains(r.body, w) {
				t.Errorf("%s: %q missing:\n%s", what, w, r.body)
			}
		}
	}
	b := e.browser()
	check("sign-in page", b.get("/login"), "Sign in", "Forgotten password")
	check("wrong password", b.login("admin", "wrong password here"), "Wrong username or password.")

	// Forced change: the page without menu, then a rejected new password.
	if r := b.login("admin", e.pw); r.code != http.StatusSeeOther {
		t.Fatalf("sign-in: %d", r.code)
	}
	check("forced change", b.get("/password"), "Choose your password", "has a temporary password")
	check("rejected password", b.post("/password", "/password", url.Values{"new": {"short"}, "confirm": {"short"}}),
		"The password was not changed", "at least 12 characters")
	if r := b.post("/password", "/password", url.Values{"new": {"owner passphrase one"},
		"confirm": {"owner passphrase one"}}); r.code != http.StatusSeeOther {
		t.Fatalf("forced change: %d", r.code)
	}

	check("flash", b.get("/?ok=password"), "Password changed.", "Dashboard")
	check("not found", b.get("/nexiste/pas"), "Page not found", "Code 404")
	check("unknown account", b.get("/accounts/999"), "Account not found")
	check("new account", b.get("/accounts/new"), "New account", "Owner", "Editor", "Viewer")
	check("rejected account", b.post("/accounts/new", "/accounts/new", url.Values{"login": {"x"}, "role": {"editor"}}),
		"The account was not created", "The username must be 3 to 32 characters long")
	r := b.post("/accounts/new", "/accounts/new", url.Values{"login": {"helper"}, "role": {"viewer"}})
	check("account created", r, "Account helper created", "This password is shown only once.")
	check("account page", b.get("/accounts/2"), "Reset the password", "Disable the account")
	check("two-factor", b.get("/two-factor"), "Start the activation")
	if r := b.post("/two-factor", "/two-factor/activate", nil); r.code != http.StatusSeeOther {
		t.Fatalf("two-factor activation: %d", r.code)
	}
	check("two-factor enrolment", b.get("/two-factor"), "by scanning this QR code:", "Cannot scan it?", "Confirm and enable")
	check("two-factor code", b.post("/two-factor", "/two-factor/confirm", url.Values{"code": {"000000"}}),
		"Wrong or already used code.")
	check("purge rejected", b.post("/audit-log", "/audit-log/purge", url.Values{"jours": {"1"}}), "Purge rejected")
	check("journal", b.get("/audit-log?from=bad"), "Filter partly ignored: invalid start date (YYYY-MM-DD).")
	check("reauth", b.get("/reauth"), "Confirm your identity")
	check("sessions", b.get("/sessions?ok=session-closed"), "Session closed.", "Sign out everywhere")
	if r := b.do(http.MethodPost, "/logout", url.Values{"csrf": {b.csrf("/")}}); r.code != http.StatusSeeOther {
		t.Fatalf("sign-out: %d", r.code)
	}
	check("signed out", b.get("/login?ok=signed-out"), "You are signed out.")
}
