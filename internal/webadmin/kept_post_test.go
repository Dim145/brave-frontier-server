package webadmin

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/adminauth"
)

var keptID = regexp.MustCompile(`name="kept" value="([^"]+)"`)

// confirmPassword re-enters the password on the page of the address at, with the fields its form
// carries, and returns the page it leads to.
func (b *browser) confirmPassword(t *testing.T, at string) resp {
	t.Helper()
	form := url.Values{"password": {"owner passphrase one"}, "next": {"/accounts"}, "posted": {"1"}}
	if m := keptID.FindStringSubmatch(b.get(at).body); m != nil {
		form.Set("kept", m[1])
	}
	r := b.post(at, "/reauth", form)
	if r.code != http.StatusSeeOther {
		t.Fatalf("password: %d %s", r.code, r.body)
	}
	return r
}

// TestKeptPost: a sensitive form stopped by an old password is shown again after it, and carried
// out once, on a click.
func TestKeptPost(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	accounts := func() int {
		list, err := adminauth.Accounts(ctx, e.auth.DB())
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	start := accounts()
	form := url.Values{"login": {"marie"}, "role": {"editor"}}
	e.clock.add(11 * time.Minute)
	r := b.post("/accounts", "/accounts/new", form)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth?") || accounts() != start {
		t.Fatalf("stopped: %d %s", r.code, r.loc)
	}
	reauth := r.loc
	if g := b.get(reauth); !strings.Contains(g.body, "Your form is kept") || strings.Contains(g.body, "Nothing was done:") {
		t.Fatal("the page does not say that the form is kept")
	}
	// A wrong password keeps it.
	id := keptIn(t, reauth)
	if r = b.post(reauth, "/reauth", url.Values{"password": {"bogus"}, "posted": {"1"}, "kept": {id}}); r.code != http.StatusUnauthorized || !strings.Contains(r.body, "Your form is kept") {
		t.Fatalf("wrong password: %d", r.code)
	}
	resume := "/reauth/resume?kept=" + id
	if r = b.confirmPassword(t, reauth); r.loc != resume {
		t.Fatalf("after the password: %s", r.loc)
	}
	page := b.get(resume)
	if page.code != 200 || !strings.Contains(page.body, "Create an admin account") || !strings.Contains(page.body, "marie") || !strings.Contains(page.body, ">editor<") ||
		accounts() != start {
		t.Fatalf("confirmation page: %d %s", page.code, page.body)
	}
	if m := keptID.FindStringSubmatch(page.body); m == nil || m[1] != id {
		t.Fatalf("id of the page: %v, %q expected", m, id)
	}
	// Neither without the CSRF token, nor with another id, nor by a GET.
	if r = b.do(http.MethodPost, "/reauth/resume", url.Values{"kept": {id}, "op": {"send"}}); r.code != http.StatusForbidden {
		t.Fatalf("without the CSRF token: %d", r.code)
	}
	for _, other := range []string{"other", ""} {
		if r = b.post(resume, "/reauth/resume", url.Values{"kept": {other}, "op": {"send"}}); r.code != http.StatusGone || accounts() != start {
			t.Fatalf("id %q: %d", other, r.code)
		}
		if g := b.get("/reauth/resume?kept=" + other); g.code != http.StatusGone || strings.Contains(g.body, "marie") {
			t.Fatalf("page of the id %q: %d", other, g.code)
		}
	}
	if r = b.post(resume, "/reauth/resume", url.Values{"kept": {id}, "op": {"send"}}); r.code >= 400 || accounts() != start+1 {
		t.Fatalf("carried out: %d, %d account(s)", r.code, accounts())
	}
	// Once only.
	if r = b.post("/accounts", "/reauth/resume", url.Values{"kept": {id}, "op": {"send"}}); r.code != http.StatusGone || accounts() != start+1 {
		t.Fatalf("carried out twice: %d", r.code)
	}
	if r = b.get(resume); r.code != http.StatusGone {
		t.Fatalf("page of a form already sent: %d", r.code)
	}
	// Back to the page of the password: it says so, and so does the page after the password.
	if g := b.get(reauth); !strings.Contains(g.body, "is no longer kept") || strings.Contains(g.body, "Nothing was done:") {
		t.Fatal("the page of the password does not say that the form is gone")
	}
	if r = b.confirmPassword(t, reauth); r.loc != resume {
		t.Fatalf("after the password, form gone: %s", r.loc)
	}

	stop := func(path string, form url.Values) string {
		t.Helper()
		e.clock.add(11 * time.Minute)
		r := b.post("/accounts", path, form)
		if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth?") {
			t.Fatalf("%s: %d %s", path, r.code, r.loc)
		}
		return r.loc
	}
	// Given up: nothing is done, nothing is left.
	form.Set("login", "paul")
	loc := stop("/accounts/new", form)
	id, resume = keptIn(t, loc), "/reauth/resume?kept="+keptIn(t, loc)
	b.confirmPassword(t, loc)
	if r = b.post(resume, "/reauth/resume", url.Values{"kept": {id}, "op": {"drop"}}); r.code != http.StatusSeeOther || accounts() != start+1 || b.get(resume).code != http.StatusGone {
		t.Fatalf("given up: %d", r.code)
	}
	// Too old: ten minutes after the form was sent.
	loc = stop("/accounts/new", form)
	e.clock.add(6 * time.Minute)
	b.confirmPassword(t, loc)
	id = keptIn(t, loc)
	e.clock.add(5 * time.Minute)
	if r = b.post("/accounts", "/reauth/resume", url.Values{"kept": {id}, "op": {"send"}}); r.code != http.StatusGone || accounts() != start+1 {
		t.Fatalf("expired: %d", r.code)
	}
	// Another session of the same account does not see it, and signing out forgets it.
	loc = stop("/accounts/new", form)
	other := e.browser()
	other.login("admin", "owner passphrase one")
	id = keptIn(t, loc)
	if r = other.get("/reauth/resume?kept=" + id); r.code != http.StatusGone || strings.Contains(r.body, "paul") {
		t.Fatalf("another session: %d", r.code)
	}
	if r = other.post("/accounts", "/reauth/resume", url.Values{"kept": {id}, "op": {"send"}}); r.code != http.StatusGone || accounts() != start+1 {
		t.Fatalf("sent by another session: %d", r.code)
	}
	if b.confirmPassword(t, loc); b.get("/reauth/resume?kept="+id).code != http.StatusOK {
		t.Fatal("another session took the form")
	}
	b.post("/accounts", "/logout", nil)
	if n := len(e.web.kept.list); n != 0 {
		t.Fatalf("%d form(s) left after the sign-out", n)
	}
}

// keptIn returns the id of the kept form in an address of /reauth.
func keptIn(t *testing.T, at string) string {
	t.Helper()
	u, err := url.Parse(at)
	if err != nil || u.Query().Get("kept") == "" {
		t.Fatalf("no kept form in %q (%v)", at, err)
	}
	return u.Query().Get("kept")
}

// TestKeptPostTwoTabs: two tabs of one session each get their own form back, whatever the order,
// and one click sends one form once, even pressed many times together.
func TestKeptPostTwoTabs(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	logins := func() map[string]int {
		list, err := adminauth.Accounts(ctx, e.auth.DB())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, a := range list {
			out[a.Login]++
		}
		return out
	}
	e.clock.add(11 * time.Minute)
	stop := func(login string) string {
		t.Helper()
		r := b.post("/accounts", "/accounts/new", url.Values{"login": {login}, "role": {"viewer"}})
		if r.code != http.StatusSeeOther {
			t.Fatalf("%s: %d", login, r.code)
		}
		return r.loc
	}
	first, second := stop("marie"), stop("paul")
	if keptIn(t, first) == keptIn(t, second) {
		t.Fatal("the two forms share an id")
	}
	// The password typed in the first tab brings the first form back, although the second one was
	// kept later; the second tab still has its own.
	one, two := b.confirmPassword(t, first).loc, b.confirmPassword(t, second).loc
	if p := b.get(one).body; !strings.Contains(p, "marie") || strings.Contains(p, "paul") {
		t.Fatal("first tab: not its own form")
	}
	if p := b.get(two).body; !strings.Contains(p, "paul") || strings.Contains(p, "marie") {
		t.Fatal("second tab: not its own form")
	}
	b.post(two, "/reauth/resume", url.Values{"kept": {keptIn(t, second)}, "op": {"send"}})
	if l := logins(); l["paul"] != 1 || l["marie"] != 0 {
		t.Fatalf("second tab sent: %v", l)
	}
	if r := b.get(one); r.code != http.StatusOK || !strings.Contains(r.body, "marie") {
		t.Fatalf("the first form went with the second: %d", r.code)
	}

	// Taken once, whoever is first.
	s := e.web
	c := &Ctx{Session: &adminauth.Session{ID: s.kept.list[0].session, CSRFToken: b.csrf(one)}}
	var wg sync.WaitGroup
	var taken atomic.Int32
	for range 50 {
		wg.Go(func() {
			if s.kept.find(c, keptIn(t, first), e.clock.now(), true) != nil {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if n := taken.Load(); n != 1 || len(s.kept.list) != 0 {
		t.Fatalf("taken %d time(s), %d left", n, len(s.kept.list))
	}
}

// TestKeptPostRefusals: what is never kept; the page then says that nothing was done.
func TestKeptPostRefusals(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	big := url.Values{"login": {strings.Repeat("a", keptBytes+1)}}
	many := url.Values{}
	for range keptFields + 1 {
		many.Add("x", "1")
	}
	for name, c := range map[string]struct {
		path string
		form url.Values
	}{
		"password":          {"/accounts/new", url.Values{"login": {"x"}, "password": {"hunter2 hunter2"}}},
		"secret":            {"/accounts/new", url.Values{"dest_secret": {"s"}}},
		"key":               {"/accounts/new", url.Values{"fal_key": {"s"}}},
		"token of a server": {"/accounts/new", url.Values{"server_token_0": {"s"}}},
		"code":              {"/accounts/new", url.Values{"code": {"123456"}}},
		"two-factor":        {"/two-factor/deactivate", nil},
		"too large":         {"/accounts/new", big},
		"too many values":   {"/accounts/new", many},
	} {
		e.clock.add(11 * time.Minute)
		r := b.post("/accounts", c.path, c.form)
		if r.code != http.StatusSeeOther {
			t.Fatalf("%s: %d", name, r.code)
		}
		if n := len(e.web.kept.list); n != 0 {
			t.Errorf("%s: kept", name)
		}
		if g := b.get(r.loc); !strings.Contains(g.body, "Nothing was done:") {
			t.Errorf("%s: the page does not say that nothing was done", name)
		}
		if r = b.confirmPassword(t, r.loc); r.loc != "/accounts" {
			t.Errorf("%s: after the password: %s", name, r.loc)
		}
	}
	// An empty secret does not prevent it, and is not kept.
	e.clock.add(11 * time.Minute)
	b.post("/accounts", "/accounts/new", url.Values{"login": {"x"}, "dest_secret": {""}})
	if l := e.web.kept.list; len(l) != 1 || strings.Contains(l[0].body, "secret") || strings.Contains(l[0].body, "csrf") {
		t.Errorf("empty secret: %+v", l)
	}
	// A form that cannot be kept has no id: the one before does not come back in its place, and
	// stays for its own tab.
	r := b.post("/accounts", "/accounts/new", url.Values{"password": {"s"}})
	if strings.Contains(r.loc, "kept=") || len(e.web.kept.list) != 1 {
		t.Errorf("form that cannot be kept: %s, %d kept", r.loc, len(e.web.kept.list))
	}
	if r = b.confirmPassword(t, r.loc); r.loc != "/accounts" {
		t.Errorf("after the password: %s", r.loc)
	}
}

// TestKeptBounds: number, total size, a few per session.
func TestKeptBounds(t *testing.T) {
	var k keptPosts
	now := time.Unix(1_800_000_000, 0)
	for i := range keptMax + 5 {
		k.put(&keptPost{session: int64(i), at: now, body: "x"}, now)
	}
	if len(k.list) != keptMax || k.list[0].session != 5 || k.bytes != keptMax {
		t.Fatalf("number: %d, %d byte(s)", len(k.list), k.bytes)
	}
	for i := range keptOwn + 3 {
		k.put(&keptPost{session: 200, id: strconv.Itoa(i), at: now, body: "yy"}, now)
	}
	var own []string
	for _, p := range k.list {
		if p.session == 200 {
			own = append(own, p.id)
		}
	}
	if strings.Join(own, " ") != "3 4 5 6" || len(k.list) != keptMax || k.bytes != keptMax+keptOwn {
		t.Fatalf("one session: %v, %d form(s), %d byte(s)", own, len(k.list), k.bytes)
	}
	for i := range 20 {
		k.put(&keptPost{session: int64(100 + i), at: now, body: strings.Repeat("z", keptBytes)}, now)
	}
	if k.bytes > keptTotal {
		t.Fatalf("total size: %d", k.bytes)
	}
	c := &Ctx{Session: &adminauth.Session{ID: 119, CSRFToken: "other"}}
	k.put(&keptPost{session: 119, id: "a", at: now, body: "x"}, now)
	if k.find(c, "a", now, false) != nil {
		t.Fatal("found with another CSRF token")
	}
	k.put(&keptPost{session: 1, at: now.Add(keptTTL), body: "x"}, now.Add(keptTTL))
	if len(k.list) != 1 || k.bytes != 1 {
		t.Fatalf("expired forms: %d, %d byte(s)", len(k.list), k.bytes)
	}
}

// TestKeptAbout: a form that says what it does shows that and the fields named in words; the
// others stay behind "Technical details".
func TestKeptAbout(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	e.clock.add(11 * time.Minute)
	r := b.post("/accounts", "/accounts/new", url.Values{"login": {"nina"}, "about": {"One more admin"}, "zz_place": {"7"}})
	page := b.confirmPassword(t, r.loc)
	body := b.get(page.loc).body
	shown, details, ok := strings.Cut(body, "Technical details")
	if !ok || !strings.Contains(shown, "One more admin") || !strings.Contains(shown, "nina") || strings.Contains(shown, "zz_place") || !strings.Contains(details, "zz_place") {
		t.Errorf("kept form with what it does:\n%s", body)
	}
}

// TestKeptValues: 1 and 0 read as yes and no in a yes or no field only, a number stays a number.
func TestKeptValues(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	e.clock.add(11 * time.Minute)
	r := b.post("/accounts", "/accounts/new", url.Values{"theme": {"1"}, "count": {"1"}, "keep_last": {"0"},
		"enabled": {"1"}, "item_files": {"1"}, "server_remove_2": {"1"}, "sandbox": {"on"}})
	body := b.get(b.confirmPassword(t, r.loc).loc).body
	for label, want := range map[string]string{"Theme": "1", "Quantity": "1", "Keep last": "0",
		"Active": "yes", "Item files": "yes", "Server remove 2": "yes", "Sandbox": "yes"} {
		if !regexp.MustCompile(`<dt>` + label + `</dt>\s*<dd[^>]*>` + want + `</dd>`).MatchString(body) {
			t.Errorf("%s: %q expected", label, want)
		}
	}
}
