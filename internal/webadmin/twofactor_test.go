package webadmin

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
)

var (
	totpKeyRe = regexp.MustCompile(`id="key-totp">([A-Z2-7 ]+)<`)
	ticketRe  = regexp.MustCompile(`name="ticket" value="([^"]+)"`)
	codeRe    = regexp.MustCompile(`<li class="mono">([a-z2-7-]+)</li>`)
)

// enrollHTTP enables two-factor authentication through the pages; it returns the secret and the
// recovery codes.
func enrollHTTP(t *testing.T, e *env, b *browser) (string, []string) {
	t.Helper()
	if r := b.post("/two-factor", "/two-factor/activate", nil); r.code != http.StatusSeeOther || r.loc != "/two-factor" {
		t.Fatalf("enrollment: %d %s", r.code, r.loc)
	}
	page := b.get("/two-factor")
	m := totpKeyRe.FindStringSubmatch(page.body)
	if m == nil || !strings.Contains(page.body, "otpauth://totp/") {
		t.Fatalf("key missing from the enrollment page (%d)", page.code)
	}
	secret := strings.ReplaceAll(m[1], " ", "")
	if r := b.post("/two-factor", "/two-factor/confirm", url.Values{"code": {"12"}}); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong confirmation code: %d", r.code)
	}
	r := b.post("/two-factor", "/two-factor/confirm", url.Values{"code": {adminauth.TOTPCode(secret, e.clock.now())}})
	codes := codeRe.FindAllStringSubmatch(r.body, -1)
	if r.code != http.StatusOK || len(codes) != adminauth.RecoveryCodeCount {
		t.Fatalf("confirmation: %d, %d recovery codes", r.code, len(codes))
	}
	var out []string
	for _, c := range codes {
		out = append(out, c[1])
	}
	// Shown only once: the page does not show them again, nor the key.
	if again := b.get("/two-factor"); strings.Contains(again.body, out[0]) || strings.Contains(again.body, m[1]) ||
		!strings.Contains(again.body, "10 of 10") {
		t.Fatal("the page shows the key or the recovery codes again")
	}
	e.clock.add(31 * time.Second)
	return secret, out
}

// Two-factor authentication end to end: enrollment, two-step login, replayed code rejected,
// recovery code, sensitive mode, disabling.
func TestTwoFactorHTTP(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	secret, codes := enrollHTTP(t, e, b)
	if r := b.post("/two-factor", "/logout", nil); r.code != http.StatusSeeOther {
		t.Fatalf("logout: %d", r.code)
	}

	// First step: code page, no session.
	nb := e.browser()
	r := nb.login("admin", "owner passphrase one")
	tm := ticketRe.FindStringSubmatch(r.body)
	if r.code != http.StatusOK || tm == nil || !strings.Contains(r.body, "Two-factor authentication") {
		t.Fatalf("first step: %d\n%s", r.code, r.body)
	}
	if g := nb.get("/"); g.code != http.StatusSeeOther || !strings.HasPrefix(g.loc, "/login") {
		t.Fatalf("page served before the code: %d %s", g.code, g.loc)
	}
	// Wrong code: same page, 401; right code: session.
	wrong := "000000"
	if adminauth.TOTPCode(secret, e.clock.now()) == wrong {
		wrong = "111111"
	}
	if r = nb.do(http.MethodPost, "/login/code", url.Values{"ticket": {tm[1]}, "code": {wrong}}); r.code != http.StatusUnauthorized ||
		!strings.Contains(r.body, "Wrong or already used code.") {
		t.Fatalf("wrong code: %d", r.code)
	}
	code := adminauth.TOTPCode(secret, e.clock.now())
	if r = nb.do(http.MethodPost, "/login/code", url.Values{"ticket": {tm[1]}, "code": {code}}); r.code != http.StatusSeeOther || r.loc != "/" {
		t.Fatalf("second step: %d %s\n%s", r.code, r.loc, r.body)
	}
	if g := nb.get("/"); g.code != http.StatusOK {
		t.Fatalf("dashboard after the code: %d", g.code)
	}
	// Replayed code (new ticket, same step): rejected.
	rb := e.browser()
	r = rb.login("admin", "owner passphrase one")
	tm = ticketRe.FindStringSubmatch(r.body)
	if r = rb.do(http.MethodPost, "/login/code", url.Values{"ticket": {tm[1]}, "code": {code}}); r.code != http.StatusUnauthorized {
		t.Fatalf("replayed code: %d", r.code)
	}
	// Recovery code: passes once.
	if r = rb.do(http.MethodPost, "/login/code", url.Values{"ticket": {tm[1]}, "code": {codes[0]}}); r.code != http.StatusSeeOther {
		t.Fatalf("recovery code: %d\n%s", r.code, r.body)
	}
	if g := rb.get("/two-factor"); !strings.Contains(g.body, "9 of 10") {
		t.Fatal("recovery code not used up")
	}
	// Sensitive mode: beyond 10 minutes, password and code.
	e.clock.add(11 * time.Minute)
	if r = nb.post("/two-factor", "/two-factor/deactivate", nil); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("disabling without re-entry: %d %s", r.code, r.loc)
	}
	if g := nb.get("/reauth"); !strings.Contains(g.body, `name="code"`) {
		t.Fatal("the re-authentication does not ask for the code")
	}
	if r = nb.post("/reauth", "/reauth", url.Values{"password": {"owner passphrase one"}}); r.code != http.StatusUnauthorized ||
		!strings.Contains(r.body, "Wrong password or code.") {
		t.Fatalf("re-authentication without a code: %d", r.code)
	}
	if r = nb.post("/reauth", "/reauth", url.Values{"password": {"owner passphrase one"},
		"code": {adminauth.TOTPCode(secret, e.clock.now())}}); r.code != http.StatusSeeOther {
		t.Fatalf("re-authentication: %d\n%s", r.code, r.body)
	}
	if r = nb.post("/two-factor", "/two-factor/deactivate", nil); r.code != http.StatusSeeOther || r.loc != "/two-factor?ok=two-factor" {
		t.Fatalf("disabling: %d %s", r.code, r.loc)
	}
	// Without two-factor authentication: login opens the session right away.
	if r = e.browser().login("admin", "owner passphrase one"); r.code != http.StatusSeeOther || r.loc != "/" {
		t.Fatalf("login after the disabling: %d %s", r.code, r.loc)
	}
	for _, action := range []string{"auth.two_factor.enable", "auth.two_factor.recovery_code.use", "auth.two_factor.disable"} {
		if recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Action: action}); len(recs) == 0 {
			t.Errorf("%s not audited", action)
		}
	}
}

// BF_WEB_ADMIN_REQUIRE_TOTP: no page before enrollment; an owner removes another account's
// two-factor authentication.
func TestRequireTOTP(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.RequireTOTP = true })
	b := e.ownerBrowser()
	for _, path := range []string{"/", "/accounts", "/audit-log", "/system"} {
		if r := b.get(path); r.code != http.StatusSeeOther || r.loc != "/two-factor" {
			t.Fatalf("%s served without two-factor: %d %s", path, r.code, r.loc)
		}
	}
	if r := b.get("/two-factor"); r.code != http.StatusOK || !strings.Contains(r.body, "BF_WEB_ADMIN_REQUIRE_TOTP") {
		t.Fatalf("enrollment page: %d", r.code)
	}
	enrollHTTP(t, e, b)
	if r := b.get("/"); r.code != http.StatusOK {
		t.Fatalf("dashboard after the enrollment: %d", r.code)
	}
	// A second account, enrolled, then removed by the owner.
	r := b.post("/accounts/new", "/accounts/new", url.Values{"login": {"edith"}, "role": {"editor"}})
	m := regexp.MustCompile(`id="temporary-password">([^<]+)<`).FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("creation: %d", r.code)
	}
	eb := e.browser()
	eb.login("edith", m[1])
	if r := eb.post("/password", "/password", url.Values{"new": {"edith passphrase one"}, "confirm": {"edith passphrase one"}}); r.code != http.StatusSeeOther {
		t.Fatalf("forced change: %d", r.code)
	}
	enrollHTTP(t, e, eb)
	acc, _ := adminauth.AccountByKey(ctx, e.auth.DB(), "edith")
	path := "/accounts/" + itoa64(acc.ID)
	if page := b.get(path); !strings.Contains(page.body, "Remove the two-factor authentication") {
		t.Fatal("account page without the removal button")
	}
	if r := eb.post("/two-factor", path+"/two-factor/deactivate", nil); r.code != http.StatusForbidden {
		t.Fatalf("manager removing a two-factor: %d", r.code)
	}
	if r := b.post(path, path+"/two-factor/deactivate", nil); r.code != http.StatusSeeOther {
		t.Fatalf("removal by the owner: %d\n%s", r.code, r.body)
	}
	if got, _ := adminauth.AccountByKey(ctx, e.auth.DB(), "edith"); got.HasTOTP() {
		t.Fatal("two-factor still active")
	}
}

func itoa64(n int64) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{digits[n%10]}, b...)
	}
	return string(b)
}

// Review of batch W14: a loop of anonymous requests coming from another site does not write
// one audit row per request.
func TestAnonymousOriginRefusalsThrottled(t *testing.T) {
	e := newEnv(t, nil)
	b := e.browser()
	b.header.Set("Origin", "https://evil.example")
	b.header.Set("Sec-Fetch-Site", "cross-site")
	for i := 0; i < 40; i++ {
		if r := b.login("admin", "whatever whatever"); r.code != http.StatusForbidden {
			t.Fatalf("request from another site: %d", r.code)
		}
	}
	recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Action: "auth.csrf.reject", Limit: 500})
	if len(recs) == 0 || len(recs) > 5 {
		t.Fatalf("%d audit rows for 40 anonymous refusals, want 1 to 5", len(recs))
	}
}

// Dashboard: owner without two-factor authentication on an exposed admin.
func TestDashboardTOTPWarning(t *testing.T) {
	const warn = "without two-factor authentication"
	local := newEnv(t, nil)
	if r := local.ownerBrowser().get("/"); strings.Contains(r.body, warn) {
		t.Fatal("warning on the local loopback")
	}
	e := newEnv(t, func(c *Config) { c.AllowHTTP = true })
	b := e.ownerBrowser()
	if r := b.get("/"); !strings.Contains(r.body, warn) || !strings.Contains(r.body, "admin") {
		t.Fatal("no warning on an exposed admin")
	}
	enrollHTTP(t, e, b)
	if r := b.get("/"); strings.Contains(r.body, warn) {
		t.Fatal("warning although the owner has a two-factor")
	}
}
