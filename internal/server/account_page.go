package server

// Go extension (player accounts, docs/accounts.md): the "Account" page, opened in the game's
// WebView by the patched client.
//
//	GET  /bf/web/account?t=<token>   the page of the token's player
//	POST /bf/web/account             a form: t (the token, hidden field), action
//	                                 (create, password, rename) and its fields
//
// The token comes from the response of a TransferCodeIssue with an empty password
// (internal/gme/handlers/boot): it proves the player of the game session, which the WebView
// does not pass on. It stays valid until it expires (15 minutes) for other changes in the
// same page.
//
// Safety: escaped text (html/template), no script, inline CSS allowed by its digest
// (Content-Security-Policy), responses never cached nor framed, no dump
// (BF_EXTRA_LOG_DIR): token and passwords do not go there. The form token stands in for
// CSRF protection. Wrong passwords count against the account, as at login
// (playeraccount.Verify).
//
// Shop (batch B3, BF_SHOP): a "Shop" link to /bf/web/shop, with the same token
// (shop_page.go); shop disabled, no link.
//
// Language (batch B4, X14): the one the server kept for the token's player
// (player_languages, written by Initialize), if the page has its texts (web.Langs: English,
// French), otherwise English; English too without a valid token. The texts are in the i18n
// catalogue (internal/web/i18n, keys account.* and game.close).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/playeraccount"
	"bfserver/internal/web"
)

// Messages shown to the player: keys of the i18n catalogue (internal/web/i18n), in the
// page's language.
const (
	pageMsgExpired     = "account.msg.expired"
	pageMsgServer      = "account.msg.server"
	pageMsgBusy        = "account.msg.busy"
	pageMsgMismatch    = "account.msg.mismatch"
	pageMsgTaken       = "account.msg.taken"
	pageMsgWrongOld    = "account.msg.wrong_old"
	pageMsgLocked      = "account.msg.locked"
	pageMsgChanged     = "account.msg.changed"
	pageMsgHasAccount  = "account.msg.has_account"
	pageMsgNoAccount   = "account.msg.no_account"
	pageMsgSameName    = "account.msg.same_name"
	pageMsgUnknown     = "account.msg.unknown"
	pageMsgCreated     = "account.msg.created"
	pageMsgPasswordSet = "account.msg.password_set"
	pageMsgRenamed     = "account.msg.renamed"
	// Input outside the rules of playeraccount (NormalizeUsername, CheckNewPassword).
	pageMsgBadUsername = "account.msg.bad_username"
	pageMsgBadPassword = "account.msg.bad_password"
	// Review 127 (2-04): new password from the list of the most common ones.
	pageMsgCommonPassword = "account.msg.common_password"
)

// newPasswordProblem returns the message key of a rejected new password
// (playeraccount.CheckNewPassword), "" if it is acceptable.
func newPasswordProblem(password string) string {
	switch err := playeraccount.CheckNewPassword(password); {
	case err == nil:
		return ""
	case errors.Is(err, playeraccount.ErrPasswordCommon):
		return pageMsgCommonPassword
	}
	return pageMsgBadPassword
}

// defaultAccountIterations is the default transfer_pbkdf2_iterations, if Deps gives none.
const defaultAccountIterations uint32 = 600000

// accountPageCSS is the page's stylesheet, in the game's style (night background, gold
// frame and titles). It is allowed by its digest (accountPageCSP): no style="" in the page.
const accountPageCSS = `:root{color-scheme:dark}
*{box-sizing:border-box}
html{-webkit-text-size-adjust:100%}
body{margin:0;min-height:100vh;padding:10px;color:#efe6cf;
background:#070a14 radial-gradient(ellipse at 50% 0,#27315c 0,#131833 48%,#070a14 100%) fixed;
font:15px/1.45 system-ui,-apple-system,"Segoe UI",Roboto,"Noto Sans",sans-serif}
main{max-width:420px;margin:0 auto;padding:12px 14px 14px;border:2px solid #b08a36;border-radius:10px;
background:linear-gradient(180deg,rgba(29,35,64,.97),rgba(11,14,28,.97));
box-shadow:inset 0 0 0 1px #3d2e0f,0 0 0 3px rgba(176,138,54,.16),0 6px 22px rgba(0,0,0,.6)}
h1{margin:0 0 10px;padding-bottom:7px;border-bottom:1px solid #6b5422;color:#f4d27a;
font:700 19px/1.25 Georgia,"Times New Roman",serif;letter-spacing:.02em;overflow-wrap:anywhere;
text-shadow:0 1px 0 #000,0 0 8px rgba(244,210,122,.25)}
h1 .player{color:#fff4d6}
p{margin:8px 0}
.hint{color:#b9b09a;font-size:13px}
.who{font-size:16px}
.who strong{color:#f4d27a;overflow-wrap:anywhere}
.msg{padding:8px 10px;border-radius:6px;border-left:4px solid;font-size:14px}
.ok{border-color:#7ccf86;background:rgba(56,120,66,.22);color:#dff5e1}
.err{border-color:#e46a5e;background:rgba(150,40,30,.26);color:#ffe1dc}
details{margin-top:10px;border:1px solid #4a3b17;border-radius:8px;background:rgba(6,8,18,.45)}
summary{padding:9px 10px;cursor:pointer;color:#f4d27a;font-weight:700}
details form{padding:0 10px 10px}
label{display:block;margin:9px 0 3px;color:#d8cdb0;font-size:13px}
input{display:block;width:100%;padding:9px 10px;border:1px solid #6b5422;border-radius:6px;
background:#070a15;color:#fff7e2;font:16px/1.2 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
input:focus{outline:2px solid #f4d27a;outline-offset:1px;border-color:#f4d27a}
small{display:block;margin-top:3px;color:#948b76;font-size:12px}
button,.btn{display:block;width:100%;margin-top:12px;padding:10px;border-radius:8px;text-align:center;
font:700 15px/1.2 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;text-decoration:none;cursor:pointer}
button{border:1px solid #7a5212;color:#2b1a02;text-shadow:0 1px 0 rgba(255,255,255,.35);
background:linear-gradient(180deg,#ffe8a3 0,#e8b24a 55%,#b97a1d 100%);
box-shadow:inset 0 1px 0 rgba(255,255,255,.55),0 2px 0 #4a3108}
button:active{transform:translateY(1px);box-shadow:inset 0 1px 0 rgba(255,255,255,.4)}
.close{border:1px solid #59618a;color:#efe6cf;background:linear-gradient(180deg,#46507a,#262c48)}
.shop{margin-top:18px;border:1px solid #b08a36;color:#f4d27a;background:rgba(176,138,54,.14)}
`

// accountPageCSP is the page's policy: nothing but its stylesheet (by its digest) and the
// submission of its forms to itself.
var accountPageCSP = func() string {
	sum := sha256.Sum256([]byte(accountPageCSS))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; " +
		"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
}()

// accountPageTmpl is the page. The forms target "account", relative to the page's address:
// it also works under a BF_WEB_BASE_URL prefix. Its texts: t, a key of the i18n catalogue in
// the page's language; parts, a text split around its values, formatted here. The
// characters that a password rejects stay written here, as HTML entities, in place of the
// value of account.password.rule.
var accountPageTmpl = template.Must(template.New("account").Funcs(template.FuncMap{"t": web.T, "parts": web.Parts}).Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark">
<meta name="referrer" content="no-referrer">
<title>{{t .Lang "account.title"}}</title>
<style>{{.CSS}}</style>
</head>
<body>
<main>
{{- if .Expired}}
<h1>{{t .Lang "account.title"}}</h1>
<p class="msg err" role="alert">{{t .Lang .Problem}}</p>
{{- else}}
<h1>{{t .Lang "account.title.player"}} <span class="player">{{.Player}}</span></h1>
{{- with .Notice}}
<p class="msg ok" role="status">{{t $.Lang .}}</p>
{{- end}}
{{- with .Problem}}
<p class="msg err" role="alert">{{t $.Lang .}}</p>
{{- end}}
{{- if .Username}}
<p class="who">{{range parts .Lang "account.username.current" .Username}}{{if .Value}}<strong>{{.Text}}</strong>{{else}}{{.Text}}{{end}}{{end}}</p>
<p class="hint">{{t .Lang "account.username.hint"}}</p>
<details{{if eq .Open "password"}} open{{end}}>
<summary>{{t .Lang "account.password.change"}}</summary>
<form method="post" action="account" autocomplete="off">
<input type="hidden" name="t" value="{{.Token}}">
<input type="hidden" name="action" value="password">
<label for="op">{{t .Lang "account.password.current"}}</label>
<input id="op" type="password" name="old_password" maxlength="32" autocomplete="current-password" required>
<label for="np">{{t .Lang "account.password.new"}}</label>
<input id="np" type="password" name="password" minlength="8" maxlength="32" autocomplete="new-password" required>
<small>{{range parts .Lang "account.password.rule" ""}}{{if .Value}}&quot; # &#39; * , &lt; &gt; \{{else}}{{.Text}}{{end}}{{end}}</small>
<label for="nc">{{t .Lang "account.password.confirm_new"}}</label>
<input id="nc" type="password" name="confirm" minlength="8" maxlength="32" autocomplete="new-password" required>
<button type="submit">{{t .Lang "account.password.change"}}</button>
</form>
</details>
<details{{if eq .Open "rename"}} open{{end}}>
<summary>{{t .Lang "account.username.change"}}</summary>
<form method="post" action="account" autocomplete="off">
<input type="hidden" name="t" value="{{.Token}}">
<input type="hidden" name="action" value="rename">
<label for="nu">{{t .Lang "account.username.new"}}</label>
<input id="nu" name="username" value="{{.Typed}}" minlength="3" maxlength="16" pattern="[A-Za-z0-9_\-]{3,16}" autocapitalize="off" autocorrect="off" spellcheck="false" required>
<small>{{t .Lang "account.username.rule"}}</small>
<label for="rp">{{t .Lang "account.password.current"}}</label>
<input id="rp" type="password" name="old_password" maxlength="32" autocomplete="current-password" required>
<button type="submit">{{t .Lang "account.username.change"}}</button>
</form>
</details>
{{- else}}
<p class="hint">{{t .Lang "account.create.hint"}}</p>
<form method="post" action="account" autocomplete="off">
<input type="hidden" name="t" value="{{.Token}}">
<input type="hidden" name="action" value="create">
<label for="u">{{t .Lang "account.username"}}</label>
<input id="u" name="username" value="{{.Typed}}" minlength="3" maxlength="16" pattern="[A-Za-z0-9_\-]{3,16}" autocapitalize="off" autocorrect="off" spellcheck="false" required>
<small>{{t .Lang "account.username.rule"}}</small>
<label for="p">{{t .Lang "account.password"}}</label>
<input id="p" type="password" name="password" minlength="8" maxlength="32" autocomplete="new-password" required>
<small>{{range parts .Lang "account.password.rule" ""}}{{if .Value}}&quot; # &#39; * , &lt; &gt; \{{else}}{{.Text}}{{end}}{{end}}</small>
<label for="c">{{t .Lang "account.password.confirm"}}</label>
<input id="c" type="password" name="confirm" minlength="8" maxlength="32" autocomplete="new-password" required>
<button type="submit">{{t .Lang "account.create"}}</button>
</form>
{{- end}}
{{- if .Shop}}
<a class="btn shop" href="shop?t={{.Token}}">{{t .Lang "account.shop"}}</a>
{{- end}}
{{- end}}
<a class="btn close" href="bfcall://closewebview">{{t .Lang "game.close"}}</a>
</main>
</body>
</html>
`))

// accountView is what the page shows.
type accountView struct {
	// Shop is the "Shop" link to the shop (batch B3, BF_SHOP), with the same token
	// (shop_page.go); set by sendAccountPage.
	Shop     bool
	CSS      template.CSS
	Lang     string // page language ("": English)
	Expired  bool   // unknown or expired token: only the message and Close
	Token    string // the token, sent back by each form
	Player   string // the player's name in the game
	Username string // the username, "": no account yet
	Notice   string // success (catalogue key)
	Problem  string // error (catalogue key)
	Open     string // form to keep open: "password" or "rename"
	Typed    string // typed username, put back in its field after an error
	status   int
}

// accountLang returns the page language of player userID: the one the server kept for them
// (gme.PlayerLanguage), if the page has its texts, otherwise English. An unreadable language
// gives English: the page is still served.
func (s *Server) accountLang(ctx context.Context, userID string) string {
	lang, err := func() (lang string, err error) {
		defer db.Recover(&err)
		return gme.PlayerLanguage(ctx, s.d.DB, userID)
	}()
	if err != nil {
		s.log.Warn("Account page: language of user " + userID + " unreadable, English: " + err.Error())
		return "en"
	}
	return web.PickLang(lang, "en")
}

// sendAccountPage writes the page with its safety headers.
func (s *Server) sendAccountPage(rc *reqCtx, v *accountView) {
	v.CSS = template.CSS(accountPageCSS)
	if v.Lang == "" {
		v.Lang = "en"
	}
	v.Shop = s.d.Shop != nil && !v.Expired && v.Token != ""
	if v.status == 0 {
		v.status = http.StatusOK
	}
	var b bytes.Buffer
	if err := accountPageTmpl.Execute(&b, v); err != nil {
		s.log.Error("Account page: render failed: " + err.Error())
		rc.send(statusResponse(http.StatusInternalServerError))
		return
	}
	resp := newResponse()
	resp.status = v.status
	resp.body = b.Bytes()
	resp.headers = append(resp.headers,
		[2]string{"Cache-Control", "no-store"},
		[2]string{"Pragma", "no-cache"},
		[2]string{"X-Frame-Options", "DENY"},
		[2]string{"X-Content-Type-Options", "nosniff"},
		[2]string{"Referrer-Policy", "no-referrer"},
		[2]string{"Content-Security-Policy", accountPageCSP})
	rc.send(resp)
}

func (s *Server) accountIterations() uint32 {
	if s.d.AccountIterations != nil {
		return s.d.AccountIterations()
	}
	return defaultAccountIterations
}

// loadAccountView returns the page of a token's player, or the "expired" page.
func (s *Server) loadAccountView(ctx context.Context, token string, now int64) (*accountView, *playeraccount.Account, string) {
	userID, err := playeraccount.PageUser(ctx, s.d.DB, token, now)
	if err != nil {
		s.log.Error("Account page: " + err.Error())
		return &accountView{Expired: true, Problem: pageMsgServer, status: http.StatusInternalServerError}, nil, ""
	}
	if userID == "" {
		return &accountView{Expired: true, Problem: pageMsgExpired, status: http.StatusForbidden}, nil, ""
	}
	v, acc, err := s.accountState(ctx, token, userID)
	if err != nil {
		s.log.Error("Account page: " + err.Error())
		return &accountView{Expired: true, Problem: pageMsgServer, status: http.StatusInternalServerError}, nil, ""
	}
	if v == nil {
		return &accountView{Expired: true, Problem: pageMsgExpired, status: http.StatusForbidden}, nil, ""
	}
	v.Lang = s.accountLang(ctx, userID)
	return v, acc, userID
}

// accountState returns the player and their account; nil if the player no longer exists.
func (s *Server) accountState(ctx context.Context, token, userID string) (v *accountView, acc *playeraccount.Account, err error) {
	defer db.Recover(&err)
	player, err := s.d.DB.Exec(ctx, "SELECT username FROM user_info WHERE id=$1;", userID)
	if err != nil || player.Empty() {
		return nil, nil, err
	}
	acc, err = playeraccount.Get(ctx, s.d.DB, userID)
	if err != nil {
		return nil, nil, err
	}
	v = &accountView{Token: token, Player: player.At(0).String("username")}
	if acc != nil {
		v.Username = acc.Username
	}
	return v, acc, nil
}

// handleAccountPage is GET /bf/web/account?t=<token>.
func (s *Server) handleAccountPage(rc *reqCtx) {
	if s.d.DB == nil {
		rc.send(notFound())
		return
	}
	q, _ := url.ParseQuery(rc.query)
	v, _, _ := s.loadAccountView(context.WithoutCancel(rc.r.Context()), q.Get("t"), s.now().Unix())
	s.sendAccountPage(rc, v)
}

// handleAccountPagePost is POST /bf/web/account, a form of the page.
func (s *Server) handleAccountPagePost(rc *reqCtx) {
	if s.d.DB == nil {
		rc.send(notFound())
		return
	}
	ct := lowerASCII(rc.r.Header.Get("Content-Type"))
	form, err := url.ParseQuery(string(rc.body))
	if err != nil || (ct != "" && !strings.HasPrefix(ct, "application/x-www-form-urlencoded")) {
		s.sendAccountPage(rc, &accountView{Expired: true, Problem: pageMsgServer, status: http.StatusBadRequest})
		return
	}
	ctx := context.WithoutCancel(rc.r.Context())
	now := s.now().Unix()
	v, acc, userID := s.loadAccountView(ctx, form.Get("t"), now)
	if v.Expired {
		s.sendAccountPage(rc, v)
		return
	}

	var changed bool
	action := form.Get("action")
	if action == "create" || action == "password" || action == "rename" {
		// Review ACC-1: one derivation in flight per address and per player.
		ip, _ := web.ClientAddr(rc.r, s.d.TrustedProxies)
		keys := []string{"addr:" + web.RateKey(ip), "user:" + userID}
		if ip == "" {
			keys[0] = ""
		}
		if !accountPageInFlight.enter(keys...) {
			s.log.Warn("Account page: an action of this address or player is already running, request refused")
			v.Problem = pageMsgBusy
			s.sendAccountPage(rc, v)
			return
		}
		defer accountPageInFlight.leave(keys...)
	}
	switch action {
	case "create":
		changed = s.accountCreate(ctx, v, acc, userID, form, now)
	case "password":
		changed = s.accountPassword(ctx, v, acc, userID, form, now)
	case "rename":
		changed = s.accountRename(ctx, v, acc, userID, form, now)
	default:
		v.Problem = pageMsgUnknown
	}
	if changed {
		// The page shows the new state; the token is still usable.
		fresh, _, err := s.accountState(ctx, v.Token, userID)
		if err != nil || fresh == nil {
			s.log.Error("Account page: reload failed for " + userID)
		} else {
			fresh.Notice, fresh.Lang = v.Notice, v.Lang
			v = fresh
		}
	}
	s.sendAccountPage(rc, v)
}

// accountPageGate lets at most one action of the page run at a time per client address and
// per player (review ACC-1). Each action runs one or two PBKDF2 derivations through the
// global KDF queue (account.OffLoop, account.MaxKdfJobs places): without this gate, one
// player sending parallel requests kept that queue full, and every other player's transfer,
// code issue and page action was refused. An entry lives only while its action runs, so the
// map holds no more keys than requests in progress.
type accountPageGate struct {
	mu   sync.Mutex
	busy map[string]bool
}

var accountPageInFlight = &accountPageGate{busy: map[string]bool{}}

// enter takes the places of keys ("" ignored); false (nothing taken) if one is taken.
func (g *accountPageGate) enter(keys ...string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		if k != "" && g.busy[k] {
			return false
		}
	}
	for _, k := range keys {
		if k != "" {
			g.busy[k] = true
		}
	}
	return true
}

// leave frees the places taken by enter.
func (g *accountPageGate) leave(keys ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		delete(g.busy, k)
	}
}

// typedName returns the typed username as it is put back in its field (bounded, valid UTF-8).
func typedName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 64 {
		s = s[:64]
	}
	return strings.ToValidUTF8(s, "")
}

// checkOldPassword validates the old password (counted on failure); false with v.Problem
// filled in if it is rejected.
func (s *Server) checkOldPassword(ctx context.Context, v *accountView, acc *playeraccount.Account, password string, now int64) bool {
	verdict, err := playeraccount.Verify(ctx, s.d.DB, acc, password, now, false)
	switch {
	case err != nil:
		s.log.Error("Account page: " + err.Error())
		v.Problem = pageMsgServer
	case verdict == playeraccount.Locked:
		v.Problem = pageMsgLocked
	case verdict == playeraccount.Busy:
		s.log.Warn("Account page: KDF queue full, request refused")
		v.Problem = pageMsgBusy
	case verdict == playeraccount.WrongPassword:
		s.log.Warn("Account page: wrong current password for user " + acc.UserID)
		v.Problem = pageMsgWrongOld
	default:
		if err := playeraccount.ResetFailures(ctx, s.d.DB, acc.UserID); err != nil {
			s.log.Error("Account page: " + err.Error())
		}
		return true
	}
	return false
}

// hashNew returns the digest of the new password; "" with v.Problem if the queue is full.
func (s *Server) hashNew(v *accountView, password string) string {
	hash, ok := playeraccount.HashPassword(password, s.accountIterations())
	if !ok {
		s.log.Warn("Account page: KDF queue full, request refused")
		v.Problem = pageMsgBusy
	}
	return hash
}

// storeError sets the message of a storage rejection.
func (s *Server) storeError(v *accountView, err error) {
	switch {
	case errors.Is(err, playeraccount.ErrUsernameTaken):
		v.Problem = pageMsgTaken
	case errors.Is(err, playeraccount.ErrHasAccount):
		v.Problem = pageMsgHasAccount
	case errors.Is(err, playeraccount.ErrNoAccount):
		v.Problem = pageMsgNoAccount
	case errors.Is(err, playeraccount.ErrChanged):
		v.Problem = pageMsgChanged
	case errors.Is(err, playeraccount.ErrNoPlayer):
		v.Expired, v.Problem, v.status = true, pageMsgExpired, http.StatusForbidden
	default:
		s.log.Error("Account page: " + err.Error())
		v.Problem = pageMsgServer
	}
}

// accountCreate sets the username and password of a player who has no account yet.
func (s *Server) accountCreate(ctx context.Context, v *accountView, acc *playeraccount.Account, userID string, form url.Values, now int64) bool {
	if acc != nil {
		v.Problem = pageMsgHasAccount
		return false
	}
	v.Typed = typedName(form.Get("username"))
	display, key, ok := playeraccount.NormalizeUsername(form.Get("username"))
	password := form.Get("password")
	problem := newPasswordProblem(password)
	switch {
	case !ok:
		v.Problem = pageMsgBadUsername
		return false
	case problem != "":
		v.Problem = problem
		return false
	case password != form.Get("confirm"):
		v.Problem = pageMsgMismatch
		return false
	}
	// A taken username is rejected before the derivation (Create checks it again).
	if taken, err := playeraccount.FindByUsername(ctx, s.d.DB, key); err != nil || taken != nil {
		if err != nil {
			s.storeError(v, err)
		} else {
			v.Problem = pageMsgTaken
		}
		return false
	}
	hash := s.hashNew(v, password)
	if hash == "" {
		return false
	}
	if err := playeraccount.Create(ctx, s.d.DB, userID, display, key, hash, now); err != nil {
		s.storeError(v, err)
		return false
	}
	s.log.Info("Account page: user " + userID + " created a username account")
	v.Notice, v.Typed = pageMsgCreated, ""
	return true
}

// accountPassword sets a new password, checked against the old one.
func (s *Server) accountPassword(ctx context.Context, v *accountView, acc *playeraccount.Account, userID string, form url.Values, now int64) bool {
	if acc == nil {
		v.Problem = pageMsgNoAccount
		return false
	}
	v.Open = "password"
	password := form.Get("password")
	switch problem := newPasswordProblem(password); {
	case problem != "":
		v.Problem = problem
		return false
	case password != form.Get("confirm"):
		v.Problem = pageMsgMismatch
		return false
	}
	if !s.checkOldPassword(ctx, v, acc, form.Get("old_password"), now) {
		return false
	}
	hash := s.hashNew(v, password)
	if hash == "" {
		return false
	}
	if err := playeraccount.SetPassword(ctx, s.d.DB, userID, acc.PasswordHash, hash, now); err != nil {
		s.storeError(v, err)
		return false
	}
	s.log.Info("Account page: user " + userID + " changed the account password")
	v.Notice, v.Open = pageMsgPasswordSet, ""
	return true
}

// accountRename sets a new username, checked against the password.
func (s *Server) accountRename(ctx context.Context, v *accountView, acc *playeraccount.Account, userID string, form url.Values, now int64) bool {
	if acc == nil {
		v.Problem = pageMsgNoAccount
		return false
	}
	v.Open = "rename"
	v.Typed = typedName(form.Get("username"))
	display, key, ok := playeraccount.NormalizeUsername(form.Get("username"))
	switch {
	case !ok:
		v.Problem = pageMsgBadUsername
		return false
	case display == acc.Username:
		v.Problem = pageMsgSameName
		return false
	}
	if taken, err := playeraccount.FindByUsername(ctx, s.d.DB, key); err != nil || (taken != nil && taken.UserID != userID) {
		if err != nil {
			s.storeError(v, err)
		} else {
			v.Problem = pageMsgTaken
		}
		return false
	}
	if !s.checkOldPassword(ctx, v, acc, form.Get("old_password"), now) {
		return false
	}
	if err := playeraccount.Rename(ctx, s.d.DB, userID, display, key, acc.PasswordHash, now); err != nil {
		s.storeError(v, err)
		return false
	}
	s.log.Info("Account page: user " + userID + " changed the account username")
	v.Notice, v.Open, v.Typed = pageMsgRenamed, "", ""
	return true
}
