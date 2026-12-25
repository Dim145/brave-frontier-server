package news

import (
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/announce"
	"bfserver/internal/overlay"
)

// TestAnnounceInFrench: the French goes from the first step to the news and to the phones; the
// models come in both languages; a half French version is kept and said, not shown.
func TestAnnounceInFrench(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "model", b.get("/news/announce?model=maintenance"), `name="title" value="Scheduled maintenance"`, `name="title_fr" value="Maintenance prévue"`, "Terminez votre quête", `class="nw-fr" open`)
	if r := b.get("/news/announce"); !strings.Contains(r.body, `name="title_fr"`) || strings.Contains(r.body, `class="nw-fr" open`) {
		t.Error("the French fields are missing, or unfolded for nothing")
	}
	checkPage(t, "from another page", b.get("/news/announce?"+url.Values{"model": {"maintenance"}, "title": {"Tonight"}}.Encode()), `name="title" value="Tonight"`, `name="title_fr" value=""`)

	what := url.Values{"title": {"Winter gate"}, "body": {"Come"}, "title_fr": {"Portail d'hiver"}, "body_fr": {"Venez **voir**"},
		"news": {"1"}, "push": {"1"}, "category": {"event"}, "push_title_fr": {"C'est ouvert"}}
	e.step(b, "/news/announce", what, "/news/announce/1/where")
	checkPage(t, "where", b.get("/news/announce/1/where"), `name="push_title_fr"`, `value="C&#39;est ouvert"`, `placeholder="Venez voir"`,
		"/news/preview/draft-1/game?lang=fr", `id="notif-fr-title">C&#39;est ouvert</p>`)
	if r := b.get("/news/preview/draft-1/game?lang=fr"); r.code != 200 || !strings.Contains(r.body, "Portail d&#39;hiver") || strings.Contains(r.body, "Winter gate") {
		t.Errorf("French preview: %d\n%s", r.code, r.body)
	}
	if r := b.get("/news/preview/draft-1/game"); !strings.Contains(r.body, "Winter gate") || strings.Contains(r.body, "Portail") {
		t.Error("English preview")
	}
	e.step(b, "/news/announce/1/where", url.Values{"news": {"1"}, "push": {"1"}, "category": {"event"}, "push_title_fr": {"Ouvert"}, "push_text_fr": {"Vite"}}, "/news/announce/1/when")
	list, err := announceList(e)
	if err != nil || len(list) != 1 || list[0].TitleFR != "Portail d'hiver" || list[0].BodyFR != "Venez **voir**" || list[0].PushTitleFR != "Ouvert" || list[0].PushTextFR != "Vite" {
		t.Fatalf("draft: %+v %v", list, err)
	}
	e.step(b, "/news/announce/1/when", url.Values{"when": {"now"}}, "/news/announce/1/check")
	checkPage(t, "check", b.get("/news/announce/1/check"), "The language of each player", `id="notif-fr-title">Ouvert</p>`)
	e.step(b, "/news/announce/1/publish", url.Values{}, "/news/announce/1/done")
	p, _ := e.news().Post(1)
	if p.TitleFR != "Portail d'hiver" || !strings.Contains(p.HTMLFR, "<strong>voir</strong>") || strings.Contains(p.HTML, "voir") {
		t.Errorf("published: %+v", p)
	}
	checkPage(t, "done", b.get("/news/announce/1/done"), "title_fr=Portail")
	checkPage(t, "again", b.get("/news/announce?again=1"), `name="title_fr" value="Portail d&#39;hiver"`, "Venez **voir**")
	checkPage(t, "copy", b.get("/news/announce?copy=1"), `name="title_fr" value="Portail d&#39;hiver"`)

	// The editor of an announcement already online.
	r := b.get("/news/1")
	checkPage(t, "editor", r, `id="title_fr" name="title_fr" value="Portail d&#39;hiver"`, "Venez **voir**")
	form := url.Values{"base": {e.sha("news/posts.json")}, "title": {"Winter gate"}, "body": {"Come"}, "start": {p.Start}, "priority": {"0"}, "title_fr": {"Portail"}, "body_fr": {""}, "op": {"publish"}}
	form.Set("start", strings.Replace(p.Start[:16], " ", "T", 1))
	form.Set("op", "check")
	if r = b.post("/news/1", "/news/1", form); strings.Contains(r.body, "?lang=fr") {
		t.Error("a French preview of half a version")
	}
	form.Set("body_fr", "Venez")
	r = b.post("/news/1", "/news/1", form)
	checkPage(t, "preview", r, "/game?lang=fr", "/data?lang=fr")
	m := previewRe.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatal("no preview")
	}
	if d := b.get("/news/preview/" + m[1] + "/data?lang=fr"); !strings.Contains(d.body, "<h2>Portail</h2>") || strings.Contains(d.body, "Winter gate") {
		t.Errorf("French page of the raid screen:\n%s", d.body)
	}
	form.Set("body_fr", "")
	form.Set("op", "publish")
	if r = b.post("/news/1", "/news/1", form); r.code != 303 {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	if p, _ = e.news().Post(1); p.TitleFR != "Portail" || p.HTMLFR != "" || p.HTML == "" {
		t.Errorf("half a French version is shown: %+v", p)
	}
	checkPage(t, "half", b.get("/news/1"), "The French is not complete: everyone reads the English for now.")
	form.Set("base", e.sha("news/posts.json"))
	form.Set("title_fr", strings.Repeat("x", 201))
	if r = b.post("/news/1", "/news/1", form); r.code != 422 || !strings.Contains(r.body, `id="title_fr-err"`) {
		t.Errorf("too long: %d", r.code)
	}
}

// TestFrenchChecks: the check page says which players will read the English, and lets it go.
func TestFrenchChecks(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	for _, sql := range []string{
		"INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ('F1', 'G-F1', '', 'Fleur');",
		"INSERT INTO player_languages (user_id, lang, updated_at) VALUES ('F1', 'fr', 1);",
	} {
		if _, err := e.db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	e.step(b, "/news/announce", url.Values{"title": {"Gate"}, "body": {"Come"}, "news": {"1"}}, "/news/announce/1/where")
	checkPage(t, "missing", b.get("/news/announce/1/check"), "1 player has the game in French and will read this one in English.", ">Publish now</button>")
	e.step(b, "/news/announce/1/what", url.Values{"title": {"Gate"}, "body": {"Come"}, "title_fr": {"Portail"}}, "/news/announce/1/where")
	checkPage(t, "partial", b.get("/news/announce/1/check"), "The French is not complete", "Still to write: the text.")
	e.step(b, "/news/announce/1/publish", url.Values{}, "/news/announce/1/done")
	if p, ok := e.news().Post(1); !ok || p.HTMLFR != "" {
		t.Errorf("published: %+v", p)
	}
}

// TestPostWithoutFrench: an announcement written before the French version existed is saved again
// without any new field.
func TestPostWithoutFrench(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	f := e.news()
	f.Posts = []overlay.NewsPost{{ID: 1, Title: "Old", Body: "As before", Start: "2026-01-02 08:00:00", HTML: announce.ArticleHTML("Old", "2026-01-02 08:00:00", "As before")}}
	c, err := e.svc.NewsChange(f, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{}, overlay.OriginAdmin, "", []overlay.Change{c}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(c.Content), "_fr") {
		t.Errorf("%s", c.Content)
	}
	form := url.Values{"base": {e.sha("news/posts.json")}, "title": {"Old"}, "body": {"As before, once more"}, "start": {"2026-01-02T08:00"}, "priority": {"0"}, "op": {"publish"}}
	if r := b.post("/news/1", "/news/1", form); r.code != 303 {
		t.Fatalf("save: %d", r.code)
	}
	raw, _, err := e.svc.ReadFile("news/posts.json")
	if err != nil || strings.Contains(string(raw), "_fr") || !strings.Contains(string(raw), "once more") {
		t.Errorf("%v\n%s", err, raw)
	}
}
