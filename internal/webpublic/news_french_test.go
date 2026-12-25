package webpublic

import (
	"html/template"
	"testing"
	"time"
)

// TestNewsInFrench: the French pages show the French version of an announcement that has one, the
// English of the others, marked as such; the English pages do not change.
func TestNewsInFrench(t *testing.T) {
	f := newFixture(t, "en", nil)
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC).Unix()
	f.posts = []Post{{ID: 9, Title: "Winter gate", Body: "<p>Cold</p>", Start: at, TitleFR: "Portail d'hiver", BodyFR: template.HTML("<p>Froid</p>")},
		{ID: 8, Title: "Only English", Body: "<p>Plain</p>", Start: at - 60}}
	f.site.Invalidate()
	en := f.body("/news", 200)
	wants(t, "news", en, "Winter gate", "<p>Cold</p>", "Only English")
	refuses(t, "news", en, "Portail", "Froid")
	fr := f.body("/news?lang=fr", 200)
	wants(t, "news (fr)", fr, "Portail d&#39;hiver", "<p>Froid</p>", "Only English", `<li class="news-item" id="post-9" lang="fr">`)
	refuses(t, "news (fr)", fr, "Winter gate", "Cold")
	wants(t, "home (fr)", f.body("/?lang=fr", 200), "Portail d&#39;hiver", "Only English")
	refuses(t, "home", f.body("/", 200), "Portail")
}
