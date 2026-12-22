package themes

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	core "bfserver/internal/themes"
)

var goldRe = regexp.MustCompile(`class="btn [^"]*btn-gold`)

// oneGold checks that a view has one filled button at most.
func oneGold(t *testing.T, path string, r resp) {
	t.Helper()
	if n := len(goldRe.FindAllString(r.body, -1)); n != 1 {
		t.Errorf("%s: %d filled buttons", path, n)
	}
}

func q(kv ...string) string {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return "?" + v.Encode()
}

// TestDressDates: an archived look, the dates of Christmas, the check, the write, the receipt
// and its undo; then the same theme again, whose dates change.
func TestDressDates(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	p := b.get("/themes")
	checkPage(t, "/themes", p, "Its own look", "No theme yet", `href="/themes/dress"`, "No theme is planned today", "nothing planned")
	oneGold(t, "/themes", p)

	p = b.get("/themes/dress")
	checkPage(t, "/themes/dress", p, `value="archive-christmas2016"`, `value="archive-halloween2015"`, `src="/themes/archive/preview/christmas2016?small=1"`,
		`src="/themes/archive/title/christmas2016?small=1"`, "Changes the title screen, the home background", "the music stays the game", "files are missing on this server")
	oneGold(t, "/themes/dress", p)
	for _, img := range []string{"/themes/archive/preview/christmas2016", "/themes/archive/title/christmas2016", "/themes/game/preview"} {
		if r := b.get(img); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %d", img, r.code)
		}
	}
	if r := b.get("/themes/archive/preview/unknown"); r.code != http.StatusNotFound {
		t.Errorf("unknown archive: %d", r.code)
	}
	if r := b.get("/themes/dress/when"); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose what the game will wear first.") {
		t.Errorf("nothing chosen: %d", r.code)
	}

	// The dates of Christmas are suggested; the occasions are links.
	p = b.get("/themes/dress/when?what=archive-christmas2016")
	checkPage(t, "when", p, `value="2026-12-24T00:00"`, `value="2026-12-26T23:59"`, "24 Dec", "the game wears <strong>Christmas 2016</strong>",
		"start=2026-12-31T00%3A00", "end=2027-01-02T23%3A59", "Every year, on the same days", "/themes/dress/dress.js?v=")
	oneGold(t, "when", p)
	if r := b.get(regexp.MustCompile(`/themes/dress/dress\.js\?v=\w+`).FindString(p.body)); r.code != http.StatusOK || !strings.Contains(r.h.Get("Content-Type"), "javascript") {
		t.Errorf("script: %d", r.code)
	}
	for _, x := range []struct{ start, end, want string }{
		{"2026-12-26T00:00", "2026-12-24T00:00", "The end must come after the start."},
		{"2026-11-01T00:00", "2026-11-02T00:00", "These dates are already over."},
		{"", "", "Give the day and the time it starts."},
	} {
		at := q("what", "archive-christmas2016", "asked", "1", "start", x.start, "end", x.end)
		checkPage(t, "when "+x.want, b.get("/themes/dress/when"+at), x.want, "The sentence appears here")
		if r := b.get("/themes/dress/check" + at); r.code != http.StatusUnprocessableEntity {
			t.Errorf("check of %q: %d", x.want, r.code)
		}
	}

	at := url.Values{"what": {"archive-christmas2016"}, "asked": {"1"}, "start": {"2026-12-24T00:00"}, "end": {"2026-12-26T23:59"}}
	p = b.get("/themes/dress/check?" + at.Encode())
	checkPage(t, "check", p, "Read this before you confirm", "Schedule &#34;Christmas 2016&#34;", "Nothing hides it on its dates", "The server has every file", `action="/themes/dress"`)
	oneGold(t, "check", p)
	if l, _ := e.svc.List(ctx); len(l) != 0 {
		t.Fatalf("a theme was written before the last step: %+v", l)
	}
	r := b.post("/themes/dress/check?"+at.Encode(), "/themes/dress", at)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/themes/dress/done?seal=") || !strings.Contains(r.loc, "&theme=1&") {
		t.Fatalf("schedule: %d %s\n%s", r.code, r.loc, r.body)
	}
	th, err := e.svc.Get(ctx, 1)
	if err != nil || !th.Enabled || th.Rule != core.RuleWindow || th.Starts != "2026-12-24 00:00" || th.Ends != "2026-12-26 23:59" || th.Name != "Christmas 2016" {
		t.Fatalf("theme: %v %+v", err, th)
	}
	p = b.get(r.loc)
	checkPage(t, "done", p, "It is scheduled.", "Undo: keep it as a draft", "/news/announce?", "start=2026-12-24T00%3A00", "end=2026-12-26T23%3A59", `action="/themes/1"`)
	checkPage(t, "/themes", b.get("/themes"), "Next: &#34;Christmas 2016&#34;", "Scheduled")

	// Again, every year: its own dates change, and the undo gives the previous ones back.
	p = b.get("/themes/dress/when?what=theme-1")
	checkPage(t, "when theme", p, `value="2026-12-24T00:00"`, "its dates will be replaced")
	again := url.Values{"what": {"theme-1"}, "asked": {"1"}, "start": {"2026-12-20T00:00"}, "end": {"2027-01-05T23:59"}, "yearly": {"1"}}
	if r = b.post("/themes", "/themes/dress", again); r.code != http.StatusConflict {
		t.Errorf("without the revision: %d", r.code)
	}
	again.Set("revision", revision(t, b.get("/themes/dress/check?"+again.Encode()).body))
	if r = b.post("/themes", "/themes/dress", again); r.code != http.StatusSeeOther {
		t.Fatalf("yearly: %d\n%s", r.code, r.body)
	}
	if th, _ = e.svc.Get(ctx, 1); th.Rule != core.RuleYearly || th.Starts != "12-20 00:00" || th.Ends != "01-05 23:59" {
		t.Fatalf("yearly: %+v", th)
	}
	p = b.get(r.loc)
	checkPage(t, "done", p, "every year", "Undo: go back to the previous dates")
	// The state the "Undo" button goes back to is taken only as this session was given it: a link
	// written elsewhere, with other dates, gets the button that keeps the theme as a draft.
	done, _ := url.Parse(r.loc)
	forged := done.Query()
	forged.Set("was", url.Values{"rule": {core.RuleWindow}, "starts": {"2031-01-01 00:00"}, "ends": {"2031-12-31 23:59"}, "on": {"1"}}.Encode())
	if p := b.get(done.Path + "?" + forged.Encode()); strings.Contains(p.body, "2031-01-01") || !strings.Contains(p.body, "Undo: keep it as a draft") {
		t.Errorf("a previous state without its seal was taken:\n%s", p.body)
	}
	undo := url.Values{}
	form := p.body[strings.Index(p.body, `action="/themes/1"`):]
	form = form[:strings.Index(form, "</form>")]
	for _, m := range regexp.MustCompile(`name="(\w+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
		undo.Add(m[1], strings.ReplaceAll(m[2], "&#43;", "+"))
	}
	if r = b.post("/themes", "/themes/1", undo); r.code != http.StatusSeeOther {
		t.Fatalf("undo: %d\n%s", r.code, r.body)
	}
	if th, _ = e.svc.Get(ctx, 1); th.Rule != core.RuleWindow || th.Starts != "2026-12-24 00:00" || !th.Enabled {
		t.Fatalf("after the undo: %+v", th)
	}
}

// TestDressConflict: another theme already planned on these days, and which one wins.
func TestDressConflict(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	a, _, err := e.svc.FromPreset(ctx, core.Actor{}, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.Update(ctx, core.Actor{}, a.ID, a.Revision, core.Input{Name: "Snow", Enabled: true, Priority: 7, Rule: core.RuleWindow,
		Starts: "2026-12-25 00:00", Ends: "2026-12-31 23:59"}); err != nil {
		t.Fatal(err)
	}
	at := url.Values{"what": {"archive-christmas2016"}, "asked": {"1"}, "start": {"2026-12-24T00:00"}, "end": {"2026-12-26T23:59"}}
	checkPage(t, "when", b.get("/themes/dress/when?"+at.Encode()), "&#34;Snow&#34; is already planned on these days", "Show &#34;Christmas 2016&#34; instead", "Leave it as it is")
	at.Set("win", "1")
	checkPage(t, "check", b.get("/themes/dress/check?"+at.Encode()), "It keeps its dates.", "Nothing hides it on its dates")
	if r := b.post("/themes", "/themes/dress", at); r.code != http.StatusSeeOther {
		t.Fatalf("schedule: %d\n%s", r.code, r.body)
	}
	if th, _ := e.svc.Get(ctx, 2); th.Priority != 8 {
		t.Errorf("priority %d", th.Priority)
	}
	checkPage(t, "/themes", b.get("/themes"), "Planned but hidden", "Snow")
}

// TestDressNow: at once, until someone stops it; the stop and the return to the calendar.
func TestDressNow(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	p := b.get("/themes/dress/check" + q("what", "archive-christmas2016", "asked", "1", "when", "now"))
	checkPage(t, "check", p, "until you stop it", `action="/themes/switch"`, `name="preset" value="christmas2016"`, "Dress the game now")
	now := url.Values{"mode": {"theme"}, "from": {"dress"}, "preset": {"christmas2016"}, "until": {"2026-12-01T00:00"}}
	if r := b.post("/themes", "/themes/switch", now); r.code != http.StatusUnprocessableEntity {
		t.Errorf("past end: %d", r.code)
	}
	if l, _ := e.svc.List(ctx); len(l) != 0 {
		t.Fatal("a refused switch created a theme")
	}
	now.Set("until", "")
	r := b.post("/themes", "/themes/switch", now)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/themes/dress/done?now=1&seal=") || !strings.Contains(r.loc, "&theme=1&") {
		t.Fatalf("now: %d %s", r.code, r.loc)
	}
	checkPage(t, "done", b.get(r.loc), "The game is dressed.", "Undo: stop it now", `name="mode" value="auto"`)
	checkPage(t, "/themes", b.get("/themes"), "Someone chose it by hand", "Stop it now", `name="mode" value="auto"`)
	if r = b.post("/themes", "/themes/switch", url.Values{"mode": {"auto"}}); r.code != http.StatusSeeOther {
		t.Fatalf("stop: %d", r.code)
	}
	checkPage(t, "/themes", b.get("/themes"), "Its own look")

	// A planned theme: stopped until its end, the calendar kept.
	th, _ := e.svc.Get(ctx, 1)
	if _, err := e.svc.Update(ctx, core.Actor{}, 1, th.Revision, core.Input{Name: "Snow", Enabled: true, Rule: core.RuleWindow,
		Starts: "2026-12-01 00:00", Ends: "2026-12-31 23:59"}); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "/themes", b.get("/themes"), "It is planned on these days", `name="mode" value="none"`, `name="until" value="2027-01-01T00:00"`)
	b.post("/themes", "/themes/switch", url.Values{"mode": {"none"}, "until": {"2027-01-01T00:00"}})
	checkPage(t, "/themes", b.get("/themes"), "Let the calendar decide", "Planned but hidden")
}

// TestThemeReview: the page of a theme says what is missing, and draws what it replaces.
func TestThemeReview(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if _, _, err := e.svc.FromPreset(ctx, core.Actor{}, "christmas2016"); err != nil {
		t.Fatal(err)
	}
	p := b.get("/themes/1")
	checkPage(t, "/themes/1", p, "Is it ready?", "It is a draft: choose when it shows.", "Draft", `href="/themes/dress/when?what=theme-1"`, "Instead of",
		`src="/themes/1/file/squad_frame"`, `src="/themes/game/file/squad_frame"`, "The game keeps its own here")
	oneGold(t, "/themes/1", p)
	viewer := e.account("eye", "viewer")
	for _, path := range []string{"/themes/dress", "/themes/dress/when?what=theme-1", "/themes/dress/check?what=theme-1"} {
		if r := viewer.get(path); r.code != http.StatusForbidden {
			t.Errorf("viewer on %s: %d", path, r.code)
		}
	}
	if r := viewer.get("/themes"); strings.Contains(r.body, "/themes/dress") || r.code != http.StatusOK {
		t.Errorf("viewer on /themes: %d", r.code)
	}
}
