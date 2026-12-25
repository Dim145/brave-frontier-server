package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/announce"
	"bfserver/internal/cache"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webgame"
)

// TestGameNewsInFrench: the news page of the game shows the French version to a player whose game
// is in French, the same page as the admin's preview; the English to the others.
func TestGameNewsInFrench(t *testing.T) {
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	root := t.TempDir()
	c.ServerConfig().BalanceRoot = root
	f := &overlay.NewsFile{Page: overlay.DefaultNewsPage(), Posts: []overlay.NewsPost{
		{ID: 1, Title: "Winter gate", Body: "It is **cold**", TitleFR: "Portail d'hiver", BodyFR: "Il fait **froid**", Start: "2026-01-03 08:00:00"},
		{ID: 2, Title: "Only English", Body: "Plain", Start: "2026-01-02 08:00:00"},
	}}
	for i := range f.Posts {
		announce.Render(&f.Posts[i])
	}
	b, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "news"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "news", "posts.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng, err := web.New(web.Options{Log: log, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	lang := ""
	pages, err := webgame.New(webgame.Config{Engine: eng, News: gameNews, Log: log,
		Language: func(*http.Request) string { return lang }})
	if err != nil {
		t.Fatal(err)
	}
	page, posts := overlay.NewsBoardAt(f, time.Now().Unix())
	for _, l := range []struct {
		lang, preview string
		want, no      []string
	}{
		{"fr", "fr", []string{"Portail d&#39;hiver", "<strong>froid</strong>", `lang="en"`, "Only English"}, []string{"Winter gate", "cold"}},
		{"en", "en", []string{"Winter gate", "<strong>cold</strong>", "Only English"}, []string{"Portail", "froid"}},
		{"xx", "en", []string{"Winter gate"}, []string{"Portail"}},
	} {
		lang = l.lang
		served, preview := httptest.NewRecorder(), httptest.NewRecorder()
		pages.ServeWeb(served, httptest.NewRequest("GET", "/bf/web/notice/indexCtrl.php?friendId=1&os=2", nil), "//bf/web/notice/indexCtrl.php")
		newsGameRenderer(pages)(preview, httptest.NewRequest("GET", "/news/preview/x/game", nil), l.preview, page, posts)
		body := served.Body.String()
		if served.Code != 200 || body != preview.Body.String() {
			t.Errorf("%s: the preview is not the page served (%d)", l.lang, served.Code)
		}
		for _, w := range l.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: page without %q:\n%s", l.lang, w, body)
			}
		}
		for _, w := range l.no {
			if strings.Contains(body, w) {
				t.Errorf("%s: page with %q", l.lang, w)
			}
		}
	}
}
