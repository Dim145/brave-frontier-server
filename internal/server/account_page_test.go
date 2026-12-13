package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"bfserver/internal/gme"
	"bfserver/internal/playeraccount"
	"bfserver/internal/web"
)

// Go extension (accounts): the Account page, docs/accounts.md.

const pageNow int64 = 1_800_000_000

// accountPageServer returns a server with a migrated database, two players (u1 with a trap
// name, u2) and a frozen clock; it also returns a page token for u1.
func accountPageServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, _ := testServer(t, nil)
	d := testDB(t)
	s.d.DB = d
	s.d.AccountIterations = func() uint32 { return 1000 }
	s.now = func() time.Time { return time.Unix(pageNow, 0) }
	ctx := context.Background()
	for _, p := range [][2]string{{"u1", `<b>&"Hero'</b>`}, {"u2", "Bob"}} {
		if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ($1, $2, '', $3);",
			p[0], "g-"+p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	tok, err := playeraccount.NewPageToken(ctx, d, "u1", pageNow)
	if err != nil {
		t.Fatal(err)
	}
	return s, tok
}

func postAccount(s *Server, form url.Values) result {
	return do(s, http.MethodPost, "/bf/web/account", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
}

func form(tok, action string, kv ...string) url.Values {
	v := url.Values{"t": {tok}, "action": {action}}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

// checkPageHeaders checks the safety headers, and that the CSP allows exactly the page's
// stylesheet.
func checkPageHeaders(t *testing.T, r result) {
	t.Helper()
	for k, want := range map[string]string{
		"Content-Type": ctHTML, "Cache-Control": "no-store", "X-Frame-Options": "DENY",
		"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
	} {
		if got := r.header.Get(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	body := string(r.body)
	i, j := strings.Index(body, "<style>"), strings.Index(body, "</style>")
	if i < 0 || j < i {
		t.Fatal("no stylesheet")
	}
	sum := sha256.Sum256([]byte(body[i+len("<style>") : j]))
	csp := r.header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") ||
		!strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "form-action 'self'") ||
		!strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP: %s", csp)
	}
	if strings.Contains(strings.ToLower(body), "<script") || strings.Contains(body, "style=") {
		t.Error("inline script or style in the page")
	}
	if !strings.Contains(body, `href="bfcall://closewebview"`) {
		t.Error("Close button missing")
	}
}

func TestAccountPageRender(t *testing.T) {
	s, tok := accountPageServer(t)
	r := do(s, http.MethodGet, "/bf/web/account?t="+tok, "")
	if r.status != 200 {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	checkPageHeaders(t, r)
	body := string(r.body)
	for _, want := range []string{
		`Account: <span class="player">&lt;b&gt;&amp;&#34;Hero&#39;&lt;/b&gt;</span>`,
		`<input type="hidden" name="t" value="` + tok + `">`,
		`<input type="hidden" name="action" value="create">`,
		`name="username"`, `name="password"`, `name="confirm"`, `action="account"`, "Create account",
		`<meta name="viewport" content="width=device-width, initial-scale=1">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing: %s", want)
		}
	}
	if strings.Contains(body, "<b>&") {
		t.Error("player name not escaped")
	}
	// HEAD: same headers, no body.
	if h := do(s, http.MethodHead, "/bf/web/account?t="+tok, ""); h.status != 200 || len(h.body) != 0 {
		t.Errorf("HEAD: %d %d bytes", h.status, len(h.body))
	}
}

func TestAccountPageExpired(t *testing.T) {
	s, tok := accountPageServer(t)
	for _, target := range []string{"/bf/web/account", "/bf/web/account?t=", "/bf/web/account?t=" + strings.Repeat("0", 64),
		"/bf/web/account?t=" + tok[:10], "/bf/web/account?t=%3Cscript%3E"} {
		r := do(s, http.MethodGet, target, "")
		if r.status != 403 || !strings.Contains(string(r.body), "This page has expired") ||
			strings.Contains(string(r.body), `name="t"`) || strings.Contains(string(r.body), "<script") {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
		checkPageHeaders(t, r)
	}
	// Fifteen minutes later, the token is worth nothing, in GET as in POST.
	s.now = func() time.Time { return time.Unix(pageNow+playeraccount.PageTokenSeconds, 0) }
	if r := do(s, http.MethodGet, "/bf/web/account?t="+tok, ""); r.status != 403 {
		t.Errorf("expired token: %d", r.status)
	}
	r := postAccount(s, form(tok, "create", "username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth1"))
	if r.status != 403 {
		t.Errorf("expired POST: %d", r.status)
	}
	if acc, _ := playeraccount.Get(context.Background(), s.d.DB, "u1"); acc != nil {
		t.Error("account created with an expired token")
	}
}

func TestAccountPageCreate(t *testing.T) {
	s, tok := accountPageServer(t)
	ctx := context.Background()
	if err := playeraccount.Create(ctx, s.d.DB, "u2", "Bob", "bob", "x", 1); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kv   []string
		want string
	}{
		{[]string{"username", "12345", "password", "Lunarmoth1", "confirm", "Lunarmoth1"}, pageMsgBadUsername},
		{[]string{"username", `<i>x</i>`, "password", "Lunarmoth1", "confirm", "Lunarmoth1"}, pageMsgBadUsername},
		{[]string{"username", "Alice", "password", "short", "confirm", "short"}, pageMsgBadPassword},
		{[]string{"username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth2"}, pageMsgMismatch},
		{[]string{"username", "BOB", "password", "Lunarmoth1", "confirm", "Lunarmoth1"}, pageMsgTaken},
	} {
		r := postAccount(s, form(tok, "create", c.kv...))
		if r.status != 200 || !strings.Contains(string(r.body), en(c.want)) {
			t.Errorf("%v: %d, want %q\n%s", c.kv, r.status, en(c.want), r.body)
		}
		if strings.Contains(string(r.body), "<i>x</i>") {
			t.Error("input echoed without escaping")
		}
	}
	if acc, _ := playeraccount.Get(ctx, s.d.DB, "u1"); acc != nil {
		t.Fatal("account created despite the rejections")
	}

	r := postAccount(s, form(tok, "create", "username", " Alice ", "password", "p@ss-Word1", "confirm", "p@ss-Word1"))
	body := string(r.body)
	if r.status != 200 || !strings.Contains(body, en(pageMsgCreated)) || !strings.Contains(body, "Username: <strong>Alice</strong>") ||
		!strings.Contains(body, `value="password"`) || !strings.Contains(body, `value="rename"`) {
		t.Fatalf("creation: %d %s", r.status, body)
	}
	checkPageHeaders(t, r)
	acc, err := playeraccount.Get(ctx, s.d.DB, "u1")
	if err != nil || acc == nil || acc.Username != "Alice" || acc.UsernameKey != "alice" || acc.CreatedAt != pageNow {
		t.Fatalf("account: %+v %v", acc, err)
	}
	if ok, _ := playeraccount.VerifyPassword("p@ss-Word1", acc.PasswordHash); !ok || !strings.HasPrefix(acc.PasswordHash, "pbkdf2-sha256$1000$") {
		t.Errorf("digest: %s", acc.PasswordHash)
	}
	// A second account for the same player is rejected.
	r = postAccount(s, form(tok, "create", "username", "Other", "password", "Lunarmoth1", "confirm", "Lunarmoth1"))
	if !strings.Contains(string(r.body), en(pageMsgHasAccount)) {
		t.Errorf("second account: %s", r.body)
	}
	// The token is still usable, and the page shows the account.
	if r := do(s, http.MethodGet, "/bf/web/account?t="+tok, ""); r.status != 200 || !strings.Contains(string(r.body), "Username: <strong>Alice</strong>") {
		t.Errorf("reload: %d %s", r.status, r.body)
	}
}

// htmlEscaped returns the message as html/template writes it.
func htmlEscaped(s string) string {
	return strings.NewReplacer("&", "&amp;", "'", "&#39;", `"`, "&#34;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// en returns the message of a catalogue key as the English page writes it.
func en(key string) string { return htmlEscaped(web.T("en", key)) }

func TestAccountPageChanges(t *testing.T) {
	s, tok := accountPageServer(t)
	ctx := context.Background()
	if r := postAccount(s, form(tok, "create", "username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth1")); r.status != 200 {
		t.Fatal(r.status)
	}
	if err := playeraccount.Create(ctx, s.d.DB, "u2", "Bob", "bob", "x", 1); err != nil {
		t.Fatal(err)
	}

	// Password: wrong old one (counted), rules, then changed.
	r := postAccount(s, form(tok, "password", "old_password", "wrong-one", "password", "Lunarmoth2", "confirm", "Lunarmoth2"))
	if !strings.Contains(string(r.body), en(pageMsgWrongOld)) || !strings.Contains(string(r.body), "<details open>") {
		t.Errorf("wrong old password: %s", r.body)
	}
	if acc, _ := playeraccount.Get(ctx, s.d.DB, "u1"); acc.FailedAttempts != 1 {
		t.Errorf("failures: %d", acc.FailedAttempts)
	}
	r = postAccount(s, form(tok, "password", "old_password", "Lunarmoth1", "password", "pass 2", "confirm", "pass 2"))
	if !strings.Contains(string(r.body), en(pageMsgBadPassword)) {
		t.Errorf("rule: %s", r.body)
	}
	r = postAccount(s, form(tok, "password", "old_password", "Lunarmoth1", "password", "Lunarmoth2", "confirm", "Lunarmoth3"))
	if !strings.Contains(string(r.body), en(pageMsgMismatch)) {
		t.Errorf("confirmation: %s", r.body)
	}
	r = postAccount(s, form(tok, "password", "old_password", "Lunarmoth1", "password", "Lunarmoth2", "confirm", "Lunarmoth2"))
	if !strings.Contains(string(r.body), en(pageMsgPasswordSet)) {
		t.Fatalf("change: %s", r.body)
	}
	acc, _ := playeraccount.Get(ctx, s.d.DB, "u1")
	if ok, _ := playeraccount.VerifyPassword("Lunarmoth2", acc.PasswordHash); !ok || acc.FailedAttempts != 0 {
		t.Errorf("new password: %+v", acc)
	}

	// Username: taken, wrong password, identical, then changed (same token).
	for _, c := range []struct {
		kv   []string
		want string
	}{
		{[]string{"username", "bob", "old_password", "Lunarmoth2"}, pageMsgTaken},
		{[]string{"username", "Zed", "old_password", "Lunarmoth1"}, pageMsgWrongOld},
		{[]string{"username", "Alice", "old_password", "Lunarmoth2"}, pageMsgSameName},
		{[]string{"username", "no way", "old_password", "Lunarmoth2"}, pageMsgBadUsername},
	} {
		if r := postAccount(s, form(tok, "rename", c.kv...)); !strings.Contains(string(r.body), en(c.want)) {
			t.Errorf("%v: %s", c.kv, r.body)
		}
	}
	r = postAccount(s, form(tok, "rename", "username", "Zed_9", "old_password", "Lunarmoth2"))
	if !strings.Contains(string(r.body), en(pageMsgRenamed)) || !strings.Contains(string(r.body), "Username: <strong>Zed_9</strong>") {
		t.Fatalf("rename: %s", r.body)
	}
	if acc, _ := playeraccount.FindByUsername(ctx, s.d.DB, "zed_9"); acc == nil || acc.UserID != "u1" {
		t.Error("new username missing")
	}
	if r := postAccount(s, form(tok, "delete")); !strings.Contains(string(r.body), en(pageMsgUnknown)) {
		t.Errorf("unknown action: %s", r.body)
	}
}

// Review ACC-1: while an action of the same address or of the same player runs (its PBKDF2
// derivation), another one is refused without a derivation; once it ends, it goes through.
func TestAccountPageOneActionInFlight(t *testing.T) {
	s, tok := accountPageServer(t)
	ctx := context.Background()
	postAccount(s, form(tok, "create", "username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth1"))
	change := form(tok, "password", "old_password", "Lunarmoth1", "password", "Lunarmoth2", "confirm", "Lunarmoth2")
	for _, key := range []string{"addr:192.0.2.1", "user:u1"} {
		if !accountPageInFlight.enter(key) {
			t.Fatalf("%s already taken", key)
		}
		r := postAccount(s, change)
		accountPageInFlight.leave(key)
		if !strings.Contains(string(r.body), en(pageMsgBusy)) {
			t.Errorf("%s held: %s", key, r.body)
		}
		if acc, _ := playeraccount.Get(ctx, s.d.DB, "u1"); acc.FailedAttempts != 0 {
			t.Errorf("%s held: failures %d", key, acc.FailedAttempts)
		}
	}
	if r := postAccount(s, change); !strings.Contains(string(r.body), en(pageMsgPasswordSet)) {
		t.Errorf("after release: %s", r.body)
	}
	if len(accountPageInFlight.busy) != 0 {
		t.Errorf("places left: %v", accountPageInFlight.busy)
	}
}

// Limited attempts on the old password: at the tenth failure, the account locks (same
// counter as the login), and even the right password is rejected.
func TestAccountPageAttemptsLimited(t *testing.T) {
	s, tok := accountPageServer(t)
	ctx := context.Background()
	postAccount(s, form(tok, "create", "username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth1"))
	for i := int64(0); i < playeraccount.MaxFailedPasswords; i++ {
		r := postAccount(s, form(tok, "password", "old_password", "nope", "password", "Lunarmoth2", "confirm", "Lunarmoth2"))
		if !strings.Contains(string(r.body), en(pageMsgWrongOld)) {
			t.Fatalf("attempt %d: %s", i, r.body)
		}
	}
	r := postAccount(s, form(tok, "password", "old_password", "Lunarmoth1", "password", "Lunarmoth2", "confirm", "Lunarmoth2"))
	if !strings.Contains(string(r.body), en(pageMsgLocked)) {
		t.Fatalf("lock: %s", r.body)
	}
	r = postAccount(s, form(tok, "rename", "username", "Other", "old_password", "Lunarmoth1"))
	if !strings.Contains(string(r.body), en(pageMsgLocked)) {
		t.Errorf("lock (username): %s", r.body)
	}
	if acc, _ := playeraccount.Get(ctx, s.d.DB, "u1"); acc.Username != "Alice" ||
		acc.LockedUntil != pageNow+playeraccount.LockSeconds {
		t.Errorf("account: %+v", acc)
	}
}

func TestAccountPageBadRequests(t *testing.T) {
	s, tok := accountPageServer(t)
	// Body that is not a form.
	r := do(s, http.MethodPost, "/bf/web/account", `{"t":"`+tok+`"}`, "Content-Type", "application/json")
	if r.status != 400 {
		t.Errorf("JSON: %d", r.status)
	}
	r = do(s, http.MethodPost, "/bf/web/account", "t=%zz", "Content-Type", "application/x-www-form-urlencoded")
	if r.status != 400 {
		t.Errorf("unreadable form: %d", r.status)
	}
	// Without a token.
	if r := postAccount(s, url.Values{"action": {"create"}}); r.status != 403 {
		t.Errorf("without token: %d", r.status)
	}
	// Other methods: those of the router.
	if r := do(s, http.MethodPut, "/bf/web/account", ""); r.status != 405 {
		t.Errorf("PUT: %d", r.status)
	}
	// Without a database, the page is absent.
	s.d.DB = nil
	if r := do(s, http.MethodGet, "/bf/web/account?t="+tok, ""); r.status != 404 {
		t.Errorf("without database: %d", r.status)
	}
}

// The page follows the language the server kept for the token's player (batch B4, X14): in
// French, the catalogue texts (batch 102); in English, or in a language without texts, the
// previous page, byte for byte; without a valid token, English.
func TestAccountPageLanguage(t *testing.T) {
	s, tok := accountPageServer(t)
	ctx := context.Background()
	setLang := func(user, lang string) {
		t.Helper()
		if _, err := gme.RecordPlayerLanguage(ctx, s.d.DB, user, lang); err != nil {
			t.Fatal(err)
		}
	}
	page := func() string {
		t.Helper()
		r := do(s, http.MethodGet, "/bf/web/account?t="+tok, "")
		if r.status != 200 {
			t.Fatalf("status %d", r.status)
		}
		checkPageHeaders(t, r)
		return string(r.body)
	}
	has := func(body string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("missing: %s", w)
			}
		}
	}
	hasNot := func(body string, bad ...string) {
		t.Helper()
		for _, w := range bad {
			if strings.Contains(body, w) {
				t.Errorf("present: %s", w)
			}
		}
	}

	// Each message of the page has its text in both languages.
	for _, key := range []string{pageMsgExpired, pageMsgServer, pageMsgBusy, pageMsgMismatch, pageMsgTaken, pageMsgWrongOld, pageMsgLocked,
		pageMsgChanged, pageMsgHasAccount, pageMsgNoAccount, pageMsgSameName, pageMsgUnknown, pageMsgCreated, pageMsgPasswordSet,
		pageMsgRenamed, pageMsgBadUsername, pageMsgBadPassword, pageMsgCommonPassword} {
		if web.T("en", key) == key || web.T("fr", key) == key || web.T("fr", key) == web.T("en", key) {
			t.Errorf("%s: %q, %q", key, web.T("en", key), web.T("fr", key))
		}
	}

	// English, Spanish (no texts): the page without a kept language, byte for byte.
	ref := page()
	has(ref, `<html lang="en">`, "<title>Account</title>", "Create account",
		`<small>8-32 characters, no spaces or &quot; # &#39; * , &lt; &gt; \</small>`, `<a class="btn close" href="bfcall://closewebview">Close</a>`)
	for _, l := range []string{"en", "es"} {
		setLang("u1", l)
		if got := page(); got != ref {
			t.Errorf("language %s: the English page changed", l)
		}
	}

	// French: creation.
	setLang("u1", "fr")
	b := page()
	has(b, `<html lang="fr">`, "<title>Compte</title>", `<h1>Compte : <span class="player">`,
		htmlEscaped("Choisissez un pseudo et un mot de passe. Sur un autre téléphone, saisissez-les à la place d'un ID de transfert pour récupérer ce compte."),
		`<label for="u">Pseudo</label>`, "<small>3 à 16 lettres, chiffres, _ ou -</small>", `<label for="p">Mot de passe</label>`,
		`<small>8 à 32 caractères, sans espace ni &quot; # &#39; * , &lt; &gt; \</small>`, `<label for="c">Confirmer le mot de passe</label>`,
		`<button type="submit">Créer le compte</button>`, `href="bfcall://closewebview">Fermer</a>`)
	hasNot(b, "Account", "Choose a username", ">Username<", ">Password<", "Confirm password", "8-32 characters", "3-16 letters",
		"Create account", ">Close<")
	// Rejections and success.
	for _, c := range []struct {
		kv   []string
		want string
	}{
		{[]string{"username", "12345", "password", "Lunarmoth1", "confirm", "Lunarmoth1"},
			"Le pseudo doit compter 3 à 16 lettres, chiffres, _ ou -, dont au moins une lettre."},
		{[]string{"username", "Alice", "password", "short", "confirm", "short"},
			`Le mot de passe doit compter 8 à 32 caractères : lettres, chiffres ou symboles, sans espace ni " # ' * , < > \.`},
		{[]string{"username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth2"}, "Les deux mots de passe ne correspondent pas."},
	} {
		r := postAccount(s, form(tok, "create", c.kv...))
		has(string(r.body), `<html lang="fr">`, htmlEscaped(c.want))
		hasNot(string(r.body), "Username must", "Password must", "do not match")
	}
	b = string(postAccount(s, form(tok, "create", "username", "Alice", "password", "Lunarmoth1", "confirm", "Lunarmoth1")).body)
	has(b, htmlEscaped("Votre compte est prêt. Gardez votre pseudo et votre mot de passe en lieu sûr : vous en aurez besoin sur un autre téléphone."),
		`<p class="who">Pseudo : <strong>Alice</strong></p>`,
		htmlEscaped("Sur un autre téléphone, saisissez ce pseudo et votre mot de passe à la place d'un ID de transfert."),
		"<summary>Changer de mot de passe</summary>", `<label for="op">Mot de passe actuel</label>`, `<label for="np">Nouveau mot de passe</label>`,
		`<label for="nc">Confirmer le nouveau mot de passe</label>`, `<button type="submit">Changer de mot de passe</button>`,
		"<summary>Changer de pseudo</summary>", `<label for="nu">Nouveau pseudo</label>`, `<label for="rp">Mot de passe actuel</label>`,
		`<button type="submit">Changer de pseudo</button>`)
	hasNot(b, "Your account is ready", "Username:", "On another phone", "Change password", "Current password", "New password",
		"Change username", "New username")
	for _, c := range []struct {
		action string
		kv     []string
		want   string
	}{
		{"create", []string{"username", "Other", "password", "Lunarmoth1", "confirm", "Lunarmoth1"}, "Ce joueur a déjà un compte."},
		{"password", []string{"old_password", "wrong-one", "password", "Lunarmoth2", "confirm", "Lunarmoth2"}, "Le mot de passe actuel est incorrect."},
		{"password", []string{"old_password", "Lunarmoth1", "password", "Lunarmoth2", "confirm", "Lunarmoth2"}, "Votre mot de passe a été modifié."},
		{"rename", []string{"username", "Alice", "old_password", "Lunarmoth2"}, "C'est déjà votre pseudo."},
		{"rename", []string{"username", "Zed", "old_password", "Lunarmoth2"}, "Votre pseudo a été modifié."},
		{"delete", nil, "Action inconnue."},
	} {
		has(string(postAccount(s, form(tok, c.action, c.kv...)).body), htmlEscaped(c.want))
	}
	if err := playeraccount.Create(ctx, s.d.DB, "u2", "Bob", "bob", "x", 1); err != nil {
		t.Fatal(err)
	}
	has(string(postAccount(s, form(tok, "rename", "username", "BOB", "old_password", "Lunarmoth2")).body), "Ce pseudo est déjà pris.")
	for i := int64(0); i < playeraccount.MaxFailedPasswords; i++ {
		postAccount(s, form(tok, "password", "old_password", "nope", "password", "Lunarmoth3", "confirm", "Lunarmoth3"))
	}
	has(string(postAccount(s, form(tok, "password", "old_password", "Lunarmoth2", "password", "Lunarmoth3", "confirm", "Lunarmoth3")).body),
		"Trop de tentatives échouées : ce compte est bloqué pendant 24 heures.")
	// A player without an account, in French.
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ('u3', 'g-u3', '', 'Cid');"); err != nil {
		t.Fatal(err)
	}
	tok2, err := playeraccount.NewPageToken(ctx, s.d.DB, "u3", pageNow)
	if err != nil {
		t.Fatal(err)
	}
	setLang("u3", "fr")
	has(string(postAccount(s, form(tok2, "password", "old_password", "x", "password", "Lunarmoth2", "confirm", "Lunarmoth2")).body),
		"Ce joueur n&#39;a pas encore de compte.")

	// Without a valid token: no player, hence English.
	for _, target := range []string{"/bf/web/account", "/bf/web/account?t=" + strings.Repeat("0", 64)} {
		r := do(s, http.MethodGet, target, "")
		has(string(r.body), `<html lang="en">`, "<title>Account</title>", "<h1>Account</h1>", "This page has expired")
	}
	s.now = func() time.Time { return time.Unix(pageNow+playeraccount.PageTokenSeconds, 0) }
	has(string(do(s, http.MethodGet, "/bf/web/account?t="+tok, "").body), `<html lang="en">`, "This page has expired")
}

// The input sent back into the field stays short and in valid UTF-8.
func TestAccountPageTypedName(t *testing.T) {
	long := strings.Repeat("é", 40) // 80 bytes: the cut falls in the middle of a character
	if got := typedName("  " + long + "x"); !utf8.ValidString(got) || len(got) > 64 || !strings.HasPrefix(got, "é") {
		t.Errorf("%q", got)
	}
	if got := typedName(" Alice "); got != "Alice" {
		t.Errorf("%q", got)
	}
}
