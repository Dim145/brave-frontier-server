package webadmin

// The form kept during a re-authentication (docs/web/security.md § "Sensitive mode"). A sensitive
// POST stopped because the password is older than ten minutes is kept in memory, shown again once
// the password is confirmed, and carried out on the operator's click.
//
// What keeps it safe:
//   - it is kept only after every other check passed (session, role, origin, CSRF token), and it
//     goes through all of them again when it is carried out: it is sent back to the router;
//   - it belongs to one session and its CSRF token, and to one request for the password: an
//     unguessable id, carried by the address of /reauth, its form and the confirmation page. Two
//     tabs that each keep a form get their own back, never the other's; it is taken once;
//   - it lives in memory only, for keptTTL at most, in bounded number and size;
//   - a form that holds a password, a code or a key is never kept, nor one with a file: the page
//     then says that nothing was done, as before.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

const (
	keptTTL    = 10 * time.Minute
	keptMax    = 32        // forms, all sessions
	keptOwn    = 4         // forms of one session, the oldest gives way
	keptBytes  = 256 << 10 // one form, encoded
	keptTotal  = 2 << 20   // all forms
	keptFields = 2000      // values of one form
	keptShown  = 400       // characters of a value on the confirmation page
)

type keptPost struct {
	session int64
	csrf    [sha256.Size]byte
	at      time.Time
	id      string // unguessable, of the password request that stopped the form
	target  string // path and query, without the prefix
	pattern string // the route that stopped it
	back    string // page the form came from
	body    string // encoded, without the CSRF token
}

// keptPosts holds the kept forms, the oldest first.
type keptPosts struct {
	mu    sync.Mutex
	list  []*keptPost
	bytes int
}

func (k *keptPosts) drop(match func(*keptPost) bool) {
	k.list = slices.DeleteFunc(k.list, func(p *keptPost) bool {
		if match(p) {
			k.bytes -= len(p.body)
			return true
		}
		return false
	})
}

func (k *keptPosts) put(p *keptPost, now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drop(func(o *keptPost) bool { return now.Sub(o.at) >= keptTTL })
	k.list = append(k.list, p)
	k.bytes += len(p.body)
	own := 0
	for _, o := range slices.Backward(k.list) {
		if o.session != p.session {
			continue
		}
		if own++; own > keptOwn {
			k.drop(func(x *keptPost) bool { return x == o })
			break
		}
	}
	for len(k.list) > keptMax || k.bytes > keptTotal {
		oldest := k.list[0]
		k.drop(func(o *keptPost) bool { return o == oldest })
	}
}

// find returns the form id of the session of c; nil: unknown, expired, already taken, or of
// another session. take: it is removed.
func (k *keptPosts) find(c *Ctx, id string, now time.Time, take bool) *keptPost {
	if c.Session == nil || id == "" {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drop(func(o *keptPost) bool { return now.Sub(o.at) >= keptTTL })
	csrf := sha256.Sum256([]byte(c.Session.CSRFToken))
	for _, p := range k.list {
		if p.session != c.Session.ID || subtle.ConstantTimeCompare(p.csrf[:], csrf[:]) != 1 ||
			subtle.ConstantTimeCompare([]byte(p.id), []byte(id)) != 1 {
			continue
		}
		if take {
			k.drop(func(o *keptPost) bool { return o == p })
		}
		return p
	}
	return nil
}

// forget drops the forms of a session (sign-out).
func (k *keptPosts) forget(session int64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drop(func(o *keptPost) bool { return o.session == session })
}

// secretField reports whether a field may hold a secret. "token" alone is the single-use mark of a
// preview, not a secret.
func secretField(name string) bool {
	n := strings.ToLower(name)
	if n == "token" || n == "csrf" {
		return false
	}
	for _, s := range []string{"pass", "pwd", "secret", "token", "credential", "totp", "otp", "cookie", "private", "apikey", "api_key", "jwt"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return strings.HasSuffix(n, "_key") || slices.Contains([]string{"current", "new", "code", "pin", "key"}, n)
}

// keepPost keeps the POST that r carries and returns its id; "": it cannot be kept, nothing is.
func (s *Server) keepPost(r *http.Request, c *Ctx, back string) string {
	if r.Method != http.MethodPost || r.Header.Get("X-CSRF-Token") != "" || strings.HasPrefix(r.URL.Path, "/two-factor") || strings.HasPrefix(r.URL.Path, "/password") {
		return ""
	}
	target := safeNext(r.URL.RequestURI())
	if target == "" || r.PostForm == nil { // an address too long, or a body nobody parsed
		return ""
	}
	if r.MultipartForm != nil {
		for _, files := range r.MultipartForm.File {
			for _, f := range files {
				if f.Size > 0 || f.Filename != "" {
					return ""
				}
			}
		}
	}
	form, n := url.Values{}, 0
	for name, values := range r.PostForm {
		if name == "csrf" {
			continue
		}
		if secretField(name) {
			if slices.ContainsFunc(values, func(v string) bool { return v != "" }) {
				return ""
			}
			continue // empty: the form reads the same without it
		}
		if n += len(values); n > keptFields {
			return ""
		}
		form[name] = values
	}
	body := form.Encode()
	if len(body) > keptBytes {
		return ""
	}
	id := rand.Text()
	s.kept.put(&keptPost{session: c.Session.ID, csrf: sha256.Sum256([]byte(c.Session.CSRFToken)), at: s.auth.Now(), id: id,
		target: target, pattern: r.Pattern, back: back, body: body}, s.auth.Now())
	return id
}

// ---- Confirmation page ---------------------------------------------------------------------

type keptField struct{ Name, Value string }

type resumeView struct {
	ID     string
	Title  string // what the form does
	Path   string
	Back   string
	Fields []keptField
	// Marks are the values that only serve the server (fingerprints, single-use marks).
	Marks []keptField
	Until int64
}

func (s *Server) resumePage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	p := s.kept.find(c, r.URL.Query().Get("kept"), s.auth.Now(), false)
	if p == nil {
		s.noKept(w, r, c)
		return
	}
	v := resumeView{ID: p.id, Title: c.T("Send the form"), Path: strings.SplitN(p.target, "?", 2)[0], Back: p.back, Until: p.at.Add(keptTTL).Unix()}
	if m, ok := keptActions[p.pattern]; ok {
		v.Title = c.Text(m)
	}
	if v.Back == "" {
		v.Back = "/"
	}
	form, _ := url.ParseQuery(p.body)
	names := make([]string, 0, len(form))
	for n := range form {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		value := strings.Join(slices.DeleteFunc(slices.Clone(form[n]), func(x string) bool { return x == "" }), ", ")
		if value == "" {
			continue
		}
		if r := []rune(value); len(r) > keptShown {
			value = string(r[:keptShown]) + "…"
		}
		_, named := keptNames[n]
		// A form that says what it does ("about") needs no other field without a name in words.
		if keptMark(n) || !named && form.Get("about") != "" {
			v.Marks = append(v.Marks, keptField{n, value})
			continue
		}
		label := strings.ReplaceAll(n, "_", " ")
		label = strings.ToUpper(label[:1]) + label[1:]
		if m, ok := keptNames[n]; ok {
			label = c.Text(m)
		}
		if m, ok := keptValues[value]; ok && (value != "1" && value != "0" || keptFlag(n)) {
			value = c.Text(m)
		}
		if t, err := time.ParseInLocation("2006-01-02T15:04", value, gme.LocalZone()); err == nil {
			value = c.moment(t.Unix())
		}
		v.Fields = append(v.Fields, keptField{label, value})
	}
	if len(v.Fields) == 0 && p.back != "" { // an account, a player: its page names it
		v.Fields = append(v.Fields, keptField{c.T("Page##kept"), p.back})
	}
	page := s.page(r, c, c.T("Here is what you were about to do"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Confirm")})
	page.Lead = c.T("Your password is confirmed and your form was kept. Nothing has been done yet.")
	page.Data = v
	NoGuide(page)
	s.render(w, r, http.StatusOK, "reauth-resume", page)
}

// noKept says that no form waits.
func (s *Server) noKept(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.renderError(w, r, c, http.StatusGone, c.T("This form is no longer kept"),
		c.T("It was already sent, ten minutes have passed, or it belongs to another sign-in. Check whether your change was made; if not, go back to its page and fill it in again."))
}

// resumePost carries the kept form out: the request goes back to the router, which checks the
// session, the role, the origin, the CSRF token and the sensitive mode again.
func (s *Server) resumePost(w http.ResponseWriter, r *http.Request, c *Ctx) {
	p := s.kept.find(c, r.PostFormValue("kept"), s.auth.Now(), true)
	if p == nil {
		s.noKept(w, r, c)
		return
	}
	if r.PostFormValue("op") == "drop" {
		to := p.back
		if to == "" {
			to = "/"
		}
		redirect(w, r, to)
		return
	}
	u, err := url.Parse(p.target)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	body := p.body
	if body != "" {
		body += "&"
	}
	body += "csrf=" + url.QueryEscape(c.Session.CSRFToken)
	again, err := http.NewRequestWithContext(r.Context(), http.MethodPost, p.target, strings.NewReader(body))
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	again.Header = r.Header.Clone()
	again.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	again.Header.Del("Content-Length")
	if p.back != "" { // the page the form came from, as in the first request
		ref, _ := url.Parse(r.Referer())
		if ref != nil && ref.Host != "" {
			again.Header.Set("Referer", ref.Scheme+"://"+ref.Host+web.Prefixed(s.prefix, p.back))
		}
	}
	again.Host, again.RemoteAddr, again.TLS = r.Host, r.RemoteAddr, r.TLS
	again.URL, again.RequestURI = u, p.target
	s.mux.ServeHTTP(w, again)
}

// keptMark reports whether a field only serves the server.
func keptMark(name string) bool {
	return name == "token" || name == "op" || name == "sha" || name == "revision" || name == "version" || strings.HasPrefix(name, "base") || strings.HasSuffix(name, "_sha")
}

// keptFlag reports whether a field answers yes or no: elsewhere, 1 and 0 are a number or an id.
func keptFlag(name string) bool {
	return slices.Contains([]string{"enabled", "restart", "replace", "item_database", "item_overlay", "item_files"}, name) ||
		slices.ContainsFunc([]string{"server_enabled_", "server_new_", "server_remove_", "model_enabled_", "model_new_", "model_remove_"},
			func(p string) bool { return strings.HasPrefix(name, p) })
}

// keptValues are the values that read better in words; 1 and 0, in the fields of keptFlag only.
var keptValues = map[string]i18n.Msg{"1": tr.N("yes##value"), "on": tr.N("yes##value"), "true": tr.N("yes##value"),
	"0": tr.N("no##value"), "false": tr.N("no##value"), "owner": tr.N("owner##role value"), "editor": tr.N("editor##role value"), "viewer": tr.N("viewer##role value")}

// keptNames are the fields of the sensitive forms, in words.
var keptNames = map[string]i18n.Msg{"login": tr.N("Username"), "role": tr.N("Role"), "reason": tr.N("Reason"), "label": tr.N("Label##kept"),
	"at": tr.N("Date##kept"), "until": tr.N("Until##kept"), "restart": tr.N("Restart the server after"), "days": tr.N("Keep the last days"),
	"title": tr.N("Title##kept"), "title_en": tr.N("English title"), "title_fr": tr.N("French title"), "text": tr.N("Text##kept"), "name": tr.N("Name##kept"),
	"scopes": tr.N("Rights"), "scope": tr.N("Rights"), "enabled": tr.N("Active##kept"), "player": tr.N("Player##kept"), "count": tr.N("Quantity##kept"),
	"note": tr.N("Note##kept"), "expires": tr.N("Expires##kept"),
	// What a form without a value of its own acts on: a hidden field of the page, no handler reads it.
	"about": tr.N("What##kept")}

// keptActions say what the sensitive forms do, by route.
var keptActions = map[string]i18n.Msg{
	"POST /accounts/new":                          tr.N("Create an admin account"),
	"POST /accounts/{id}/role":                    tr.N("Change the role of an account"),
	"POST /accounts/{id}/deactivate":              tr.N("Disable an account"),
	"POST /accounts/{id}/reactivate":              tr.N("Enable an account again"),
	"POST /accounts/{id}/reset":                   tr.N("Give an account a temporary password"),
	"POST /accounts/{id}/unlock":                  tr.N("Unlock an account"),
	"POST /accounts/{id}/sessions/close":          tr.N("Sign an account out everywhere"),
	"POST /accounts/{id}/two-factor/deactivate":   tr.N("Remove the two-factor authentication of an account"),
	"POST /audit-log/purge":                       tr.N("Delete the old log entries"),
	"POST /restart":                               tr.N("Restart the server"),
	"POST /overlay/versions/{id}/restore":         tr.N("Go back to an earlier version of a file"),
	"POST /overlay/schedule/{token}":              tr.N("Schedule a change with a restart"),
	"POST /import/{token}/apply":                  tr.N("Apply an import"),
	"POST /backups/settings":                      tr.N("Change the backup settings"),
	"POST /mcp-keys/new":                          tr.N("Create an MCP key"),
	"POST /mcp-keys/{id}":                         tr.N("Change the rights of an MCP key"),
	"POST /mcp-keys/{id}/revoke":                  tr.N("Revoke an MCP key"),
	"POST /workshop/publish":                      tr.N("Publish content of the workshop"),
	"POST /players/{id}/delete":                   tr.N("Delete a player"),
	"POST /players/{id}/export":                   tr.N("Export the data of a player"),
	"POST /shop/purchases/{id}/refund":            tr.N("Refund a purchase"),
	"POST /gifts/campaigns/{id}/cancel":           tr.N("Cancel a gift campaign"),
	"POST /bounties/{id}/delete":                  tr.N("Delete a bounty"),
	"POST /bounties/import/apply":                 tr.N("Import bounties"),
	"POST /gates/import/apply":                    tr.N("Import gates"),
	"POST /themes/switch":                         tr.N("Change the theme of the game now"),
	"POST /themes/reload":                         tr.N("Make the phones load the theme again"),
	"POST /themes/{id}/delete":                    tr.N("Delete a theme"),
	"POST /challenges/frontier-hunter/plan":       tr.N("Schedule a Frontier Hunter event with a restart"),
	"POST /challenges/raids/rooms/{id}/close":     tr.N("Close a raid room"),
	"POST /challenges/players/{id}/frontier-gate": tr.N("Reset a player's Frontier Gate"),
}
