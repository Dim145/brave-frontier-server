package news

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/announce"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
	"bfserver/internal/web"
)

func (e *env) step(b *browser, path string, form url.Values, want string) resp {
	e.t.Helper()
	from := "/news"
	if draft, ok := strings.CutSuffix(path, "/publish"); ok {
		from = draft + "/check" // the page that carries the fingerprint of what was read
	}
	r := b.post(from, path, form)
	if r.code != http.StatusSeeOther || r.loc != want {
		e.t.Fatalf("%s: %d %q, want %q\n%s", path, r.code, r.loc, want, r.body)
	}
	return r
}

// TestAnnounceJourney: another page opens the journey with a text and dates; the draft is left,
// taken up again, checked, published; then what follows.
func TestAnnounceJourney(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	start := web.InZone(e.clock.Add(48 * time.Hour).Unix())
	day := start.Format("2006-01-02T15:04")
	q := url.Values{"title": {"Winter <gate>"}, "text": {"Come and **see**"}, "link": {"https://example.com/g"}, "start": {day}, "push": {"1"}, "category": {"gift"}}
	r := b.get("/news/announce?" + q.Encode())
	checkPage(t, "prefilled", r, `value="Winter &lt;gate&gt;"`, ">Come and **see**</textarea>", `value="https://example.com/g"`, `name="start" value="`+day+`"`,
		`name="push" value="1"`, `name="category" value="gift"`, `aria-current="step"`)
	if list, _ := announceList(e); len(list) != 0 {
		t.Fatal("reading the page created a draft")
	}
	what := url.Values{"title": {"Winter <gate>"}, "body": {"Come and **see**"}, "link": {"https://example.com/g"}, "image": {"banner/w.png"},
		"news": {"1"}, "push": {"1"}, "category": {"gift"}, "start": {day}}
	e.step(b, "/news/announce", what, "/news/announce/1/where")
	checkPage(t, "where", b.get("/news/announce/1/where"), `name="news" id="news" value="1" checked`, `value="gift" selected`, "/news/preview/draft-1/game")
	game := b.get("/news/preview/draft-1/game")
	if game.code != 200 || !strings.Contains(game.body, "Winter &lt;gate&gt;") {
		t.Fatalf("preview of the draft: %d", game.code)
	}

	// Left, then taken up again from the list: nothing is online.
	e.step(b, "/news/announce/1/where", url.Values{"news": {"1"}, "op": {"leave"}}, "/news?done=draft")
	checkPage(t, "list", b.get("/news?show=draft"), "Winter &lt;gate&gt;", "state-draft", "Take it up", "/news/announce/1", "Come and see")
	if len(e.news().Posts) != 0 {
		t.Fatal("a draft is online")
	}
	if r := b.post("/news", "/news/announce/1/where", url.Values{}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose at least one place.") {
		t.Fatalf("no place: %d", r.code)
	}
	bad := url.Values{"when": {"at"}, "start": {day}, "end": {web.InZone(e.clock.Unix()).Format("2006-01-02T15:04")}}
	if r := b.post("/news", "/news/announce/1/when", bad); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The end must come after the start") ||
		!strings.Contains(r.body, `value="`+day+`"`) {
		t.Fatalf("end before start: %d", r.code)
	}
	end := web.InZone(start.Add(72 * time.Hour).Unix()).Format("2006-01-02T15:04")
	e.step(b, "/news/announce/1/when", url.Values{"when": {"at"}, "start": {day}, "end": {end}}, "/news/announce/1/check")
	checkPage(t, "check", b.get("/news/announce/1/check"), "will be published on", "on the public site, until", ">Schedule</button>", "A notification cannot be taken back", `class="checklist"`)

	// A request that sends back no fingerprint has read nothing.
	if r := b.post("/news", "/news/announce/1/publish", url.Values{}); r.code != http.StatusConflict || !strings.Contains(r.body, "Nothing was published") {
		t.Fatalf("published without the fingerprint of the page read: %d", r.code)
	}
	e.step(b, "/news/announce/1/publish", url.Values{}, "/news/announce/1/done")
	p, ok := e.news().Post(1)
	if !ok || overlay.NewsStatus(p, e.clock.Unix()) != overlay.NewsUpcoming || !strings.HasSuffix(p.Body, "[Read more](https://example.com/g)") {
		t.Fatalf("published: %+v", p)
	}
	checkPage(t, "done", b.get("/news/announce/1/done"), "is scheduled for", "And now?", "/news/1", "/news/announce?again=1", "/gifts/new?")
	if r := b.get("/news/announce/1/when"); r.loc != "/news/announce/1/done" {
		t.Errorf("a published draft is still editable: %d %s", r.code, r.loc)
	}
	checkPage(t, "list", b.get("/news?show=scheduled"), "state-scheduled", "/news/announce?copy=1")
	checkPage(t, "duplicate", b.get("/news/announce?copy=1"), `value="Winter &lt;gate&gt;"`, `value="banner/w.png"`)

	// A second one, deleted before it is published.
	e.step(b, "/news/announce", url.Values{"title": {"Oops"}, "news": {"1"}, "op": {"stay"}}, "/news/announce/2/what")
	checkPage(t, "saved for the preview", b.get("/news/announce/2/what"), "/news/preview/draft-2/game", `value="Oops"`)
	e.step(b, "/news/announce/2/delete", url.Values{}, "/news?done=draft-deleted")
	if r := b.get("/news/announce/2/what"); r.code != http.StatusNotFound {
		t.Errorf("deleted draft: %d", r.code)
	}
	if r := b.post("/news", "/news/announce", url.Values{"title": {""}, "body": {"kept"}}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, ">kept</textarea>") {
		t.Errorf("without a title: %d", r.code)
	}

	// Models: a text to start from.
	checkPage(t, "model", b.get("/news/announce?model=maintenance"), `value="Scheduled maintenance"`, `name="category" value="server"`)
	checkPage(t, "hint of the models", b.get("/news/announce"), "Players read them exactly as you leave them")
	u, _ := url.Parse(e.srv.URL)
	b.c.Jar.SetCookies(u, []*http.Cookie{{Name: "bfadmin-lang", Value: "fr", Path: "/"}})
	checkPage(t, "model in French", b.get("/news/announce?model=maintenance"), `value="Maintenance prévue"`, "Terminez votre quête")
	if r := e.viewer().get("/news/announce"); r.code != http.StatusForbidden {
		t.Errorf("a viewer opens the journey: %d", r.code)
	}
}

func announceList(e *env) ([]*announce.Announcement, error) {
	return announce.New(announce.Config{DB: e.db, Log: quiet}).List(ctx)
}

// TestAnnounceStates: the state of each announcement, and a planned notification that follows it.
func TestAnnounceStates(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	now := e.clock
	at := func(d time.Duration) string { return overlay.FormatNewsTime(now.Add(d)) }
	f := e.news()
	f.Posts = []overlay.NewsPost{{ID: 1, Title: "Online", Start: at(-time.Hour)}, {ID: 2, Title: "Nearly", Start: at(-time.Hour), End: at(time.Hour)},
		{ID: 3, Title: "Over", Start: at(-48 * time.Hour), End: at(-time.Hour)}, {ID: 4, Title: "Broken", Start: "tomorrow"}}
	c, err := e.svc.NewsChange(f, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{}, overlay.OriginAdmin, "", []overlay.Change{c}); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "list", b.get("/news"), "state-live", "state-ending", "state-ended", "state-fix", "without an end", "the server cannot read it")
	if r := b.get("/news?show=ended"); strings.Contains(r.body, "Nearly") || !strings.Contains(r.body, "Over") {
		t.Error("filter")
	}

	svc := announce.New(announce.Config{DB: e.db, Overlay: func() *overlay.Service { return e.svc }, Now: func() time.Time { return e.clock }, Log: quiet})
	id, err := svc.Save(ctx, overlay.Actor{Login: "x"}, &announce.Announcement{Title: "Gate", News: true, Push: true, Start: now.Unix() + 86400})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, overlay.Actor{Login: "x"}, id); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "planned", b.get("/news?show=scheduled"), "The notification goes out on")
	checkPage(t, "edit", b.get("/news/5"), "The notification goes out on", "state-scheduled")
	if r := b.post("/news/5", "/news/5/delete", url.Values{"base": {e.sha("news/posts.json")}}); r.loc != "/news?done=deleted" {
		t.Fatalf("delete: %d %s", r.code, r.loc)
	}
	if a, _ := svc.Get(ctx, id); a.PushState != announce.PushCancelled {
		t.Errorf("the notification of a deleted announcement still goes out: %+v", a)
	}
}

func TestReportWords(t *testing.T) {
	got := ReportWords("en", push.Report{"queued": 2, "in_game": 1, "failed": 0})
	if len(got) != 2 || got[0] != "2 phones are being notified" || got[1] != "1 player is in the game: not disturbed" {
		t.Errorf("%q", got)
	}
	if s := ReachWords("en", push.Audience{Registered: 5, Reach: 2, InGame: 2, TurnedOff: 1}); s !=
		"5 players have registered a phone. 2 would get this notification now. Not the others: 2 are playing, 1 turned this kind off." {
		t.Errorf("%q", s)
	}
}

// TestRoutes mounts every route of the module on the real mux of the admin (Go's mux panics on
// two overlapping patterns, such as POST /news/{id}/remove and POST /news/announce/{id}), then
// checks that each address of the journey leads to its own handler.
func TestRoutes(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	e.step(b, "/news/announce", url.Values{"title": {"Draft"}, "news": {"1"}}, "/news/announce/1/where")
	for _, path := range []string{"/news", "/news/announce", "/news/announce/announce.js", "/news/announce/1", "/news/announce/1/what",
		"/news/announce/1/where", "/news/announce/1/when", "/news/announce/1/check", "/news/page", "/pages", "/links"} {
		if r := b.get(path); r.code != http.StatusOK {
			t.Errorf("GET %s: %d", path, r.code)
		}
	}
	for _, path := range []string{"/news/announce/1/what", "/news/announce/1/where", "/news/announce/1/when", "/news/announce/9/publish",
		"/news/announce/9/delete", "/news/9/remove", "/news/9/delete"} {
		if r := b.post("/news", path, url.Values{}); r.code == http.StatusMethodNotAllowed || r.code >= 500 {
			t.Errorf("POST %s: %d", path, r.code)
		}
	}
}

// TestAnnounceChangedSinceRead: what goes out is what the check page read back; a draft changed
// meanwhile (another tab, another account) is read again. A published one is not said deleted.
func TestAnnounceChangedSinceRead(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	read := func() string {
		t.Helper()
		m := regexp.MustCompile(`name="seen" value="([0-9a-f]+)"`).FindStringSubmatch(b.get("/news/announce/1/check").body)
		if m == nil {
			t.Fatal("no fingerprint on the check page")
		}
		return m[1]
	}
	e.step(b, "/news/announce", url.Values{"title": {"Gate"}, "body": {"Come"}, "news": {"1"}}, "/news/announce/1/where")
	seen := read()
	e.step(b, "/news/announce/1/what", url.Values{"title": {"Gate"}, "body": {"Unread text"}}, "/news/announce/1/where")
	r := b.post("/news", "/news/announce/1/publish", url.Values{"seen": {seen}})
	if r.code != http.StatusConflict || !strings.Contains(r.body, "This announcement changed since you read it") || len(e.news().Posts) != 0 {
		t.Fatalf("published unread: %d, %d online", r.code, len(e.news().Posts))
	}
	e.step(b, "/news/announce/1/publish", url.Values{"seen": {read()}}, "/news/announce/1/done")
	if p, _ := e.news().Post(1); p.Body != "Unread text" {
		t.Errorf("published: %+v", p)
	}
	e.step(b, "/news/announce/1/delete", url.Values{}, "/news/announce/1/done")
	if len(e.news().Posts) != 1 {
		t.Error("the published announcement left the news")
	}
}

// TestAnnouncePublishAsksPassword: the notification of an announcement goes to every registered
// phone and nothing takes it back; publishing it asks for the password again when it was entered
// too long ago, and nothing is published before.
func TestAnnouncePublishAsksPassword(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	start := web.InZone(e.clock.Add(48 * time.Hour).Unix())
	day := start.Format("2006-01-02T15:04")
	end := web.InZone(start.Add(72 * time.Hour).Unix()).Format("2006-01-02T15:04")
	e.step(b, "/news/announce", url.Values{"title": {"Winter gate"}, "body": {"Come and see"}, "link": {"https://example.com/g"}, "image": {"banner/w.png"},
		"news": {"1"}, "push": {"1"}, "category": {"gift"}, "start": {day}}, "/news/announce/1/where")
	e.step(b, "/news/announce/1/where", url.Values{"news": {"1"}, "push": {"1"}, "category": {"gift"}, "op": {"leave"}}, "/news?done=draft")
	e.step(b, "/news/announce/1/when", url.Values{"when": {"at"}, "start": {day}, "end": {end}}, "/news/announce/1/check")
	if _, err := e.db.Exec(t.Context(), "UPDATE admin_sessions SET reauth_at = 0;"); err != nil {
		t.Fatal(err)
	}
	r := b.post("/news/announce/1/check", "/news/announce/1/publish", url.Values{})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("published with a notification without re-entering the password: %d %s", r.code, r.loc)
	}
	if len(e.news().Posts) != 0 {
		t.Fatal("published before the password was entered again")
	}
}
