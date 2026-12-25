package main

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webgame"
)

// TestNewsPreviewLikeServed (batch W9) checks that the preview of the announcements page in
// the admin equals, byte for byte, the page the game port serves for the same posts.json; an
// announcement written by the admin shows its title only once there, hand-written HTML stays
// as is, a body without HTML stays escaped.
func TestNewsPreviewLikeServed(t *testing.T) {
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	root := t.TempDir()
	c.ServerConfig().BalanceRoot = root

	f := &overlay.NewsFile{Page: overlay.DefaultNewsPage(), Posts: []overlay.NewsPost{
		{ID: 1, Title: "Admin post", Body: "**Bold** and [a link](https://example.org)", Start: "2026-01-02 08:00:00", Published: "2026-01-02 08:00:00"},
		{ID: 2, Title: "Hand written", Body: "x", HTML: "<article><h2>Hand</h2><p>kept</p></article>", Start: "2026-01-03 08:00:00", Priority: 1},
		{ID: 3, Title: "Plain", Body: "line1\nline2 <b>", Start: "2026-01-01 08:00:00"},
	}}
	f.Posts[0].HTML = news.ArticleHTML(f.Posts[0].Title, f.Posts[0].Start, f.Posts[0].Body)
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
	pages, err := webgame.New(webgame.Config{Engine: eng, News: gameNews, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	const path = "//bf/web/notice/indexCtrl.php"
	served := httptest.NewRecorder()
	pages.ServeWeb(served, httptest.NewRequest("GET", "/bf/web/notice/indexCtrl.php?friendId=1&os=2", nil), path)

	preview := httptest.NewRecorder()
	page, posts := overlay.NewsBoardAt(f, time.Now().Unix())
	newsGameRenderer(pages)(preview, httptest.NewRequest("GET", "/news/preview/x/game", nil), "en", page, posts)

	if served.Code != 200 || preview.Code != 200 || served.Body.String() != preview.Body.String() {
		t.Fatalf("served page (%d) and preview (%d) differ:\n%s\n----\n%s", served.Code, preview.Code, served.Body, preview.Body)
	}
	body := served.Body.String()
	if strings.Count(body, "Admin post") != 1 || !strings.Contains(body, "<strong>Bold</strong>") ||
		!strings.Contains(body, "<article><h2>Hand</h2><p>kept</p></article>") || !strings.Contains(body, "line1<br>line2 &lt;b&gt;") {
		t.Fatalf("page :\n%s", body)
	}
	// Game order: priority, then most recent start.
	if i, j, k := strings.Index(body, "Hand written"), strings.Index(body, "Admin post"), strings.Index(body, "Plain"); !(i < j && j < k) {
		t.Fatalf("order: %d %d %d", i, j, k)
	}
}
