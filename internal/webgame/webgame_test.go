package webgame

import (
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bfserver/internal/web"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func newPages(t *testing.T, news NewsFunc) *Pages {
	t.Helper()
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{Engine: eng, News: news, Log: quiet, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func get(p *Pages, method, target string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	w := httptest.NewRecorder()
	p.ServeWeb(w, r, r.URL.Path)
	return w
}

func TestMatch(t *testing.T) {
	p := newPages(t, nil)
	for path, want := range map[string]bool{
		"/bf/web/terms.htm": true, "//bf/web/terms.htm": true,
		"/bf/web/Terms.htm": false, "/BF/WEB/terms.htm": false, // terms.htm: case-sensitive, like the C++ server
		"/bf/web_th/terms.htm": true, "//bf/web_pt/terms.htm": true, "/bf/web_fr/terms.htm": false, "/bf/web_es/Terms.htm": false,
		"/bf/web/info/html/credit.html": true, "//BF/web/Info/HTML/Credit.HTML": true,
		"//bf/web/notice/indexCtrl.php": true, "/bf/web/notice/indexctrl.php": true,
		// Batch W11: each path in its plain form and in the client's "//" form.
		"/bf/web/contact": true, "//bf/web/contact": true, "/bf/web/Contact": true,
		"/bf/web/frontier_hunter/html/index.php": true, "//bf/web/frontier_hunter/html/index.php": true,
		"/bf/web/friend.php": true, "//bf/web/friend.php": true,
		"/bf/web/slots/html/index.php": true, "//bf/web/slots/html/index.php": true,
		"/bf/web/gacha/html/index.php": true, "//bf/web/gacha/html/index.php": true,
		// Exact routes: nothing else under /bf/web/.
		"/bf/web/account": false, "/bf/web/contact/": false, "/bf/web/contact.php": false, "/bf/web/notice/indexCtrl.php/x": false,
		"/bf/web/frontier_hunter/html/": false, "/bf/web/slots/html/index.php5": false, "/bf/web/friend": false,
		"/bf/web/": false, "/content/x.png": false, "///bf/web/terms.htm": false, "///bf/web/contact": false, "/static/unknown.css": false,
		"/": false, "/bf/contact": false,
	} {
		if got := p.Match(path); got != want {
			t.Errorf("Match(%q) = %v", path, got)
		}
	}
	if css := p.cfg.Engine.Assets().URL("game.css"); !p.Match(css) {
		t.Errorf("asset %s not recognized", css)
	}
}

func TestPages(t *testing.T) {
	news := func(uint64, string) (string, string, []Post) {
		return "What's new", "Nothing", []Post{
			{ID: 2, Title: "Maintenance <b>", Date: "2027-01-14", Body: template.HTML("<article><p>Down <em>30 min</em></p></article>")},
			{ID: 1, Title: "Welcome", Date: "2027-01-10", Body: template.HTML("Line 1<br>Line 2")},
		}
	}
	p := newPages(t, news)
	w := get(p, http.MethodGet, "/bf/web/terms.htm")
	body := w.Body.String()
	// terms.htm: the client's native window has its buttons, the page adds no Close.
	if w.Code != 200 || !strings.Contains(body, "AGPL v3.0") || strings.Contains(body, "bfcall://") {
		t.Fatalf("terms: %d", w.Code)
	}
	h := w.Header()
	if h.Get("Content-Security-Policy") != web.CSPGame || h.Get("Strict-Transport-Security") != "" || h.Get("Set-Cookie") != "" ||
		h.Get("Server") != "" || h.Get("Cache-Control") != "no-cache" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers: %v", h)
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "style=\"") {
		t.Fatal("inline script or style")
	}
	// Credits: Friend ID as escaped text, only if it has the right form.
	w = get(p, http.MethodGet, "/bf/web/info/html/credit.html?friendId=271828182&os=2")
	if !strings.Contains(w.Body.String(), "271828182") || !strings.Contains(w.Body.String(), "Your Friend ID") {
		t.Fatal("Friend ID")
	}
	w = get(p, http.MethodGet, "/bf/web/info/html/credit.html?friendId=%3Cscript%3E1")
	if strings.Contains(w.Body.String(), "<script>") || strings.Contains(w.Body.String(), "Your Friend ID") {
		t.Fatal("invalid Friend ID shown")
	}
	// News: title escaped, HTML of the announcement kept (without script: CSP).
	w = get(p, http.MethodGet, "/bf/web/notice/indexCtrl.php?friendId=1&os=2")
	body = w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Maintenance &lt;b&gt;") || !strings.Contains(body, "<em>30 min</em>") ||
		strings.Index(body, "Maintenance") > strings.Index(body, "Welcome") {
		t.Fatalf("news: %d\n%s", w.Code, body)
	}
	empty := newPages(t, func(uint64, string) (string, string, []Post) { return "", "", nil })
	if body := get(empty, http.MethodGet, "/bf/web/notice/indexCtrl.php").Body.String(); !strings.Contains(body, "No news right now.") {
		t.Fatal("no news")
	}
	// Methods.
	if w := get(p, http.MethodPost, "/bf/web/terms.htm"); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST: %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodHead, "/bf/web/terms.htm", nil)
	hw := httptest.NewRecorder()
	p.ServeWeb(hw, r, "/bf/web/terms.htm")
	if hw.Code != 200 || hw.Body.Len() != 0 {
		t.Fatalf("HEAD: %d %d", hw.Code, hw.Body.Len())
	}
	// Resources served under /static/.
	css := p.cfg.Engine.Assets().URL("game.css")
	if w := get(p, http.MethodGet, css); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("style sheet: %d", w.Code)
	}
}

func TestPreview(t *testing.T) {
	p := newPages(t, nil)
	if len(p.PreviewPages()) != len(all) || len(all) != 8 {
		t.Fatal("preview pages")
	}
	w := httptest.NewRecorder()
	if !p.RenderPreview(w, httptest.NewRequest(http.MethodGet, "/preview/game/credits", nil), "credits") || !strings.Contains(w.Body.String(), "Credits") {
		t.Fatal("preview")
	}
	if p.RenderPreview(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), "x") {
		t.Fatal("unknown preview")
	}
}
