package boot

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestNewsInThePlayersLanguage (extension X40): the page of the news in French for a player whose
// game is in French, where the announcement has a whole French version; the English for everyone
// else; the same id, so that a change of language does not light the badge again.
func TestNewsInThePlayersLanguage(t *testing.T) {
	c := useCache(t)
	base := t.TempDir()
	SetDirs("", base)
	t.Cleanup(func() { SetDirs("", "") })
	c.ServerConfig().BalanceRoot = "./balance"
	if err := os.MkdirAll(filepath.Join(base, "balance", "news"), 0o755); err != nil {
		t.Fatal(err)
	}
	const file = `{"posts":[
		{"id":1,"title":"Winter","body":"Cold","html":"<article>Cold</article>","start":"2026-10-04","title_fr":"Hiver","body_fr":"Froid","html_fr":"<article>Froid</article>"},
		{"id":2,"title":"Half title","body":"Text","start":"2026-10-03","title_fr":"Titre seul"},
		{"id":3,"title":"Half page","html":"<article>By hand</article>","start":"2026-10-02","title_fr":"Page","body_fr":"Sans HTML"},
		{"id":4,"title":"Title only","start":"2026-10-01","title_fr":"Titre et rien d'autre"}]}`
	if err := os.WriteFile(filepath.Join(base, "balance", "news", "posts.json"), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC).Unix())
	page := func(lang string) (int32, string) {
		t.Helper()
		n, ok := GetNewsNotice(now, lang)
		html, err := url.PathUnescape(strings.TrimPrefix(n.URL, "data:text/html;charset=utf-8,"))
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		return n.ID, html
	}
	id, en := page("en")
	for _, lang := range []string{"", "es", "xx"} {
		if i, got := page(lang); i != id || got != en {
			t.Errorf("%q does not read the English", lang)
		}
	}
	if strings.Contains(en, "Froid") || !strings.Contains(en, "<article>Cold</article>") || !strings.Contains(en, "Title only") {
		t.Errorf("English:\n%s", en)
	}
	i, fr := page("fr")
	if i != id {
		t.Errorf("the id depends on the language: %d, %d", i, id)
	}
	for _, want := range []string{"<article>Froid</article>", "Half title", "<article>By hand</article>", "Titre et rien d'autre"} {
		if !strings.Contains(fr, want) {
			t.Errorf("French page without %q:\n%s", want, fr)
		}
	}
	for _, no := range []string{"Cold", "Titre seul", "Sans HTML", "Title only"} {
		if strings.Contains(fr, no) {
			t.Errorf("French page with %q", no)
		}
	}
}
