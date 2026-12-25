package announce

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/gme/boot"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
)

// TestFrenchNotification: the phones get the French when both its title and its text have one,
// written or taken from the French of the announcement; the English otherwise, never one of each.
func TestFrenchNotification(t *testing.T) {
	en := push.Text{Title: "Winter gate", Body: "Come and see"}
	base := Announcement{Title: "Winter gate", Body: "Come and **see**", News: true, Push: true}
	for name, c := range map[string]struct {
		edit func(a *Announcement)
		fr   push.Text // zero: the English
	}{
		"no French":               {func(*Announcement) {}, push.Text{}},
		"from the French news":    {func(a *Announcement) { a.TitleFR, a.BodyFR = "Portail d'hiver", "Venez **voir**" }, push.Text{Title: "Portail d'hiver", Body: "Venez voir"}},
		"French title alone":      {func(a *Announcement) { a.TitleFR = "Portail d'hiver" }, push.Text{}},
		"French text alone":       {func(a *Announcement) { a.BodyFR = "Venez voir" }, push.Text{}},
		"written for the phones":  {func(a *Announcement) { a.PushTitleFR, a.PushTextFR = "Ouvert", "C'est l'heure" }, push.Text{Title: "Ouvert", Body: "C'est l'heure"}},
		"phone title alone":       {func(a *Announcement) { a.PushTitleFR = "Ouvert" }, push.Text{}},
		"phone text, news title":  {func(a *Announcement) { a.TitleFR, a.PushTextFR = "Portail d'hiver", "C'est l'heure" }, push.Text{Title: "Portail d'hiver", Body: "C'est l'heure"}},
		"title only, both tongue": {func(a *Announcement) { a.Body, a.TitleFR = "", "Portail d'hiver" }, push.Text{Title: "Portail d'hiver", Body: "Portail d'hiver"}},
		"English text of its own": {func(a *Announcement) { a.Body, a.PushText, a.TitleFR = "", "Come and see", "Portail d'hiver" }, push.Text{}},
	} {
		a := base
		c.edit(&a)
		n := a.Notification()
		got, ok := n.Texts["fr"]
		if ok != (c.fr != push.Text{}) || got != c.fr {
			t.Errorf("%s: French %+v (%v), want %+v", name, got, ok, c.fr)
		}
		if len(n.Texts) > 1 || (a.Body != "" && (push.Text{Title: n.Title, Body: n.Body}) != en) {
			t.Errorf("%s: the English changed: %+v", name, n)
		}
	}
	long := Announcement{Title: "x", TitleFR: strings.Repeat("é", 200), BodyFR: strings.Repeat("à", 400), Push: true}
	if fr := long.Notification().Texts["fr"]; len([]rune(fr.Title)) > MaxPushTitle || len([]rune(fr.Body)) > 160 {
		t.Errorf("not cut: %d, %d", len([]rune(fr.Title)), len([]rune(fr.Body)))
	}
}

// TestFrenchMissing: what keeps a chosen place of the announcement in English.
func TestFrenchMissing(t *testing.T) {
	for name, c := range map[string]struct {
		a       Announcement
		missing string
		started bool
	}{
		"nothing, news":        {Announcement{Title: "a", Body: "b", News: true}, "title_fr body_fr", false},
		"nothing, both":        {Announcement{Title: "a", Body: "b", News: true, Push: true}, "title_fr body_fr", false},
		"nothing, phones":      {Announcement{Title: "a", Body: "b", Push: true}, "push_title_fr push_text_fr", false},
		"title without a text": {Announcement{Title: "a", TitleFR: "x", News: true, Push: true}, "", true},
		"half":                 {Announcement{Title: "a", Body: "b", TitleFR: "x", News: true, Push: true}, "body_fr", true},
		"phones, half":         {Announcement{Title: "a", Body: "b", PushTitleFR: "x", Push: true}, "push_text_fr", true},
		"whole":                {Announcement{Title: "a", Body: "b", TitleFR: "x", BodyFR: "y", News: true, Push: true}, "", true},
		"own text of phones":   {Announcement{Title: "a", PushText: "b", TitleFR: "x", News: true, Push: true}, "push_text_fr", true},
	} {
		missing, started := c.a.FrenchMissing()
		if got := strings.Join(missing, " "); got != c.missing || started != c.started {
			t.Errorf("%s: %q %v, want %q %v", name, got, started, c.missing, c.started)
		}
	}
}

// TestFrenchPublished: the French is saved, read back, written in news/posts.json and sent; an
// announcement without French writes the very same file as before this version existed.
func TestFrenchPublished(t *testing.T) {
	e := newFixture(t)
	a := e.publish(e.save(Announcement{Title: "Winter", Body: "The **cold** gate", TitleFR: "Hiver", BodyFR: "Le portail **froid**",
		Link: "https://example.com/x", News: true, Push: true, PushTitleFR: "C'est ouvert"}))
	if a.TitleFR != "Hiver" || a.PushTitleFR != "C'est ouvert" {
		t.Fatalf("read back: %+v", a)
	}
	f, _, err := e.o.News()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := f.Post(a.PostID)
	if p.TitleFR != "Hiver" || p.BodyFR != "Le portail **froid**\n\n[En savoir plus](https://example.com/x)" ||
		!strings.Contains(p.HTMLFR, "<strong>froid</strong>") || !strings.Contains(p.HTMLFR, "<h2>Hiver</h2>") || strings.Contains(p.HTML, "Hiver") {
		t.Errorf("news: %+v", p)
	}
	if len(e.sent) != 1 || e.sent[0].Title != "Winter" || e.sent[0].Texts["fr"].Title != "C'est ouvert" ||
		!strings.HasPrefix(e.sent[0].Texts["fr"].Body, "Le portail froid") {
		t.Errorf("sent: %+v", e.sent)
	}

	// Half a French version is kept, for whoever finishes it, and not shown.
	half := e.publish(e.save(Announcement{Title: "Half", Body: "All in English", TitleFR: "Moitié", News: true}))
	f, _, _ = e.o.News()
	p, _ = f.Post(half.PostID)
	if p.TitleFR != "Moitié" || p.HTMLFR != "" {
		t.Errorf("half: %+v", p)
	}
	b := boot.NewsPost{Title: p.Title, Body: p.Body, HTML: p.HTML, TitleFR: p.TitleFR, BodyFR: p.BodyFR, HTMLFR: p.HTMLFR}
	if got := b.In("fr"); got.Title != "Half" || got.HTML != p.HTML {
		t.Errorf("half shown in French: %+v", got)
	}

	plain := overlay.NewsFile{Page: overlay.DefaultNewsPage(), Posts: []overlay.NewsPost{e.s.PostOf(&Announcement{Title: "Old", Body: "As before"}, 1)}}
	raw, err := plain.Marshal()
	if err != nil || strings.Contains(string(raw), "_fr") {
		t.Errorf("an announcement without French writes French fields: %v\n%s", err, raw)
	}

	for field, bad := range map[string]Announcement{"title_fr": {TitleFR: strings.Repeat("x", 201)}, "body_fr": {BodyFR: strings.Repeat("x", MaxBody+1)},
		"push_title_fr": {PushTitleFR: strings.Repeat("x", 81)}, "push_text_fr": {PushTextFR: strings.Repeat("x", 501)}} {
		var refused *Error
		if _, err := e.s.Save(ctx, lin, &bad); !errors.As(err, &refused) || refused.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	list, err := e.s.List(ctx)
	if err != nil || !slices.ContainsFunc(list, func(a *Announcement) bool { return a.TitleFR == "Hiver" }) {
		t.Errorf("list: %v", err)
	}
}
