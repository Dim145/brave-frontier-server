package webpublic

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/web"
)

// The site's paths, its pages with a trailing slash and anything under its own prefixes; any
// other path keeps the C++ server's routing.
func TestMatch(t *testing.T) {
	f := newFixture(t, "en", nil)
	for path, want := range map[string]bool{
		"/": true, "/status": true, "/robots.txt": true, "/week": true, "/gates": true, "/units": true, "/news": true, "/calendar": true,
		"/gates/16920": true, "/gates/1": true, "/units/860217": true, "/p/transfer": true, "/p/guide-installation": true,
		"/img/unit/10017.png": true, "/img/unit/860217-full.png": true,
		// Trailing slash (redirected) and malformed paths under the site's prefixes (its 404).
		"/week/": true, "/gates/": true, "/gates/abc": true, "/gates/007": true, "/gates/1/": true,
		"/gates/12345678901": true, "/units/-1": true, "/units/1.5": true, "/p/": true, "/p/Guide": true, "/p/-x": true,
		"/p/contact": true, "/p/a/b": true, "/p/" + strings.Repeat("a", 41): true,
		"/inexistant": false, "/Status": false, "/Units/abc": false, "/unitsx": false, "/bounty/": false,
		"/img/unit/10017.jpg": false, "/img/unit/../x.png": false, "/img/unit/x-full.png": false, "/img/10017.png": false,
		"/img/unit/10017.png/": false, "/static/x.css": false, "/bf/web/terms.htm": false, "/healthz": false, "//": false, "": false,
		"/content/unit/img/x.png": false,
	} {
		if got := f.site.Match(path); got != want {
			t.Errorf("Match(%q) = %v", path, got)
		}
	}
	if css := f.site.cfg.Engine.Assets().URL("public.css"); !f.site.Match(css) {
		t.Error("asset not recognized")
	}
}

// Security headers, browser cache, no cookie and no inline script or style, on every page;
// read-only.
func TestHeadersAndReadOnly(t *testing.T) {
	f := newFixture(t, "en", nil)
	inline := regexp.MustCompile(`<script>|<style|\sstyle="|\son[a-z]+="`)
	external := regexp.MustCompile(`(?:src|href)="(?:https?:)?//`)
	for _, path := range []string{"/", "/week", "/calendar", "/gates", "/gates/16920", "/gates/2000", "/units", "/units/860217", "/units/20017",
		"/news", "/status", "/p/transfer", "/units?q=var&element=fire&rarity=7&where=summon&sort=atk"} {
		w := f.get(path)
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatalf("%s: %d\n%s", path, w.Code, body)
		}
		h := w.Header()
		if h.Get("Content-Security-Policy") != web.CSPPublic || h.Get("X-Robots-Tag") != "noindex" || h.Get("Cache-Control") != "public, max-age=60" ||
			h.Get("Set-Cookie") != "" || h.Get("ETag") == "" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("%s: headers %v", path, h)
		}
		if m := inline.FindString(body); m != "" {
			t.Errorf("%s: inline %q", path, m)
		}
		if m := external.FindString(body); m != "" {
			t.Errorf("%s: external resource %q", path, m)
		}
		if !strings.Contains(body, `<meta name="robots" content="noindex">`) || !strings.Contains(body, `hreflang="fr"`) ||
			!strings.Contains(body, `hreflang="x-default"`) || strings.Count(body, "<h1") != 1 {
			t.Errorf("%s: noindex, hreflang or main heading", path)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if w := f.do(method, "/", nil); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s /: %d", method, w.Code)
		}
		if w := f.do(method, "/img/unit/10017.png", nil); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s image: %d", method, w.Code)
		}
	}
	if w := f.do(http.MethodHead, "/week", nil); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "0" {
		t.Errorf("HEAD: %d, %d bytes", w.Code, w.Body.Len())
	}
}

// Language: English by default, French with ?lang=fr, without a cookie; every internal link
// keeps the language; absolute hreflang when the public address is known.
func TestLanguage(t *testing.T) {
	f := newFixture(t, "en", func(c *Config) { c.BaseURL = "https://bf.example.com/" })
	body := f.body("/", 200)
	wants(t, "home", body, `<html lang="en"`, `<link rel="alternate" hreflang="en" href="https://bf.example.com/">`,
		`<link rel="alternate" hreflang="fr" href="https://bf.example.com/?lang=fr">`,
		`<link rel="alternate" hreflang="x-default" href="https://bf.example.com/">`, `href="/week"`, `href="/?lang=fr" lang="fr"`)
	internal := regexp.MustCompile(`href="(/[^"#]*)`)
	for _, path := range []string{"/?lang=fr", "/week?lang=fr", "/gates?lang=fr", "/gates/16920?lang=fr", "/units?lang=fr&rarity=7", "/units/860217?lang=fr",
		"/calendar?lang=fr", "/news?lang=fr", "/status?lang=fr", "/p/terms?lang=fr"} {
		body := f.body(path, 200)
		if !strings.Contains(body, `<html lang="fr"`) {
			t.Errorf("%s: not in French", path)
		}
		for _, m := range internal.FindAllStringSubmatch(body, -1) {
			href := m[1]
			if strings.HasPrefix(href, "/static/") || strings.HasPrefix(href, "/img/") {
				continue
			}
			if !strings.Contains(href, "lang=fr") && !strings.Contains(body, `href="`+href+`" lang="en"`) {
				t.Errorf("%s: the link %s loses the language", path, href)
			}
		}
	}
	body = f.body("/units?lang=fr&rarity=7&element=fire", 200)
	wants(t, "list in French", body, `<input type="hidden" name="lang" value="fr">`, `href="/units?element=fire&amp;rarity=7" lang="en"`,
		`hreflang="en" href="https://bf.example.com/units?element=fire&amp;rarity=7"`, "Unités", "Portails", "Semaine")
	refuses(t, "list in French", body, ">This week<")
	// An unknown language falls back to the default one.
	if !strings.Contains(f.body("/?lang=de", 200), `<html lang="en"`) {
		t.Error("unknown language")
	}

	fr := newFixture(t, "fr", nil)
	body = fr.body("/", 200)
	wants(t, "French site", body, `<html lang="fr"`, `href="/?lang=en" lang="en"`, `href="/week"`, `hreflang="x-default" href="/"`, "Serveur privé", "Brave Frontier")
	if !strings.Contains(fr.body("/?lang=en", 200), `href="/week?lang=en"`) {
		t.Error("English on a French site")
	}
}

// Render cache: a page is rendered only once per period and per generation; ETag and 304;
// compression; a changed rollover, announcement or text redoes the render.
func TestRenderCache(t *testing.T) {
	f := newFixture(t, "en", nil)
	w := f.get("/gates/16920")
	etag := w.Header().Get("ETag")
	if !strings.HasPrefix(etag, `W/"`) || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("ETag %q, Vary %q", etag, w.Header().Get("Vary"))
	}
	finds := f.finds
	if w2 := f.get("/gates/16920"); w2.Header().Get("ETag") != etag || w2.Body.String() != w.Body.String() || f.finds != finds {
		t.Fatal("the cached page was not served")
	}
	if n := f.site.cache.len(); n != 1 {
		t.Fatalf("%d cached pages", n)
	}
	// 304 for whoever already has the page, including in a list of entity tags.
	for _, inm := range []string{etag, strings.TrimPrefix(etag, "W/"), `"other", ` + etag, "*"} {
		w := f.do(http.MethodGet, "/gates/16920", map[string]string{"If-None-Match": inm})
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("ETag") != etag || w.Header().Get("Cache-Control") != "public, max-age=60" {
			t.Errorf("If-None-Match %q: %d", inm, w.Code)
		}
	}
	if w := f.do(http.MethodGet, "/gates/16920", map[string]string{"If-None-Match": `"other"`}); w.Code != 200 {
		t.Errorf("other fingerprint: %d", w.Code)
	}
	// Compression on demand, same body.
	zw := f.do(http.MethodGet, "/gates/16920", map[string]string{"Accept-Encoding": "gzip, br"})
	if zw.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("no gzip")
	}
	zr, err := gzip.NewReader(bytes.NewReader(zw.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if plain, _ := io.ReadAll(zr); string(plain) != w.Body.String() {
		t.Fatal("the compressed body differs")
	}
	if w := f.do(http.MethodGet, "/gates/16920", map[string]string{"Accept-Encoding": "gzip;q=0"}); w.Header().Get("Content-Encoding") != "" {
		t.Error("gzip refused but served")
	}

	// The language and the filters make distinct pages; unknown parameters do not.
	f.get("/gates/16920?lang=fr")
	f.get("/gates/16920?utm_source=x&page=9")
	f.get("/units?rarity=7&element=fire")
	f.get("/units?element=fire&rarity=7&x=1&sort=rarity&page=1&where=")
	if n := f.site.cache.len(); n != 3 {
		t.Fatalf("%d cached pages, want 3", n)
	}
	// A free-text search is not kept.
	f.get("/units?q=vargas")
	if n := f.site.cache.len(); n != 3 {
		t.Fatalf("search cached: %d pages", n)
	}
	// Nor is a page not found.
	f.body("/gates/999", 404)
	if n := f.site.cache.len(); n != 3 {
		t.Fatalf("not-found page cached: %d pages", n)
	}

	// 60 s: the page is redone (countdown refreshed).
	before := f.body("/week", 200)
	f.now = f.now.Add(59 * time.Second)
	if f.body("/week", 200) != before {
		t.Error("page rebuilt before 60 s")
	}
	f.now = f.now.Add(2 * time.Second)
	if f.body("/week", 200) == before {
		t.Error("page cached beyond 60 s")
	}
	// A published announcement changes the generation: the page is redone from the next second.
	news := f.body("/news", 200)
	f.posts = append([]Post{{ID: 9, Title: "Fresh news", Start: f.now.Unix(), Body: "<p>New.</p>"}}, f.posts...)
	f.now = f.now.Add(time.Second)
	if got := f.body("/news", 200); got == news || !strings.Contains(got, "Fresh news") {
		t.Error("new post missing")
	}
	// A rollover too: Monday 08:00 UTC, the featured ones change.
	wants(t, "gates", f.body("/gates", 200), `id="featured"`, "Uprising")
	f.now = time.Date(2026, 11, 16, 8, 0, 1, 0, time.UTC)
	body := f.body("/gates", 200)
	i, j := strings.Index(body, `id="featured"`), strings.Index(body, `id="open"`)
	if k := strings.Index(body, `class="sealed-row"`); k > i && k < j {
		j = k // next week's gates, still sealed, follow the featured ones
	}
	if i < 0 || j < i || !strings.Contains(body[i:j], "VA4 Thunder") || strings.Contains(body[i:j], "Uprising") {
		t.Error("featured items after the switch")
	}

	// Bounded table.
	c := newRenderCache(8)
	for i := 0; i < 50; i++ {
		c.put("k"+itoa(i), &entry{gen: 1, expires: f.now.Add(time.Minute)}, f.now)
	}
	if c.len() > 8 {
		t.Fatalf("%d entries", c.len())
	}
	if c.get("k49", 2, f.now) != nil || c.get("k49", 1, f.now.Add(2*time.Minute)) != nil {
		t.Fatal("entry of another generation or stale")
	}
}

// No SQL query per page: the state counters and the editable texts are read at most once
// every 30 seconds, whatever the number of pages served.
func TestNoQueryPerPage(t *testing.T) {
	f := newFixture(t, "en", nil)
	paths := []string{"/", "/week", "/calendar", "/gates", "/gates/16920", "/gates/2000", "/gates/1000", "/units", "/units?rarity=7", "/units?q=var",
		"/units/860217", "/units/10017", "/news", "/status", "/p/transfer", "/p/terms", "/?lang=fr", "/units?lang=fr", "/robots.txt", "/img/unit/10017.png"}
	for round := 0; round < 3; round++ {
		for _, p := range paths {
			if w := f.get(p); w.Code != 200 {
				t.Fatalf("%s: %d", p, w.Code)
			}
		}
		f.now = f.now.Add(9 * time.Second)
	}
	if f.status != 1 || f.texts != 1 {
		t.Fatalf("in 27 s and %d requests: %d status reads, %d text reads (want 1 and 1)", 3*len(paths), f.status, f.texts)
	}
	// Apart from the home page and the status page, no page reads the counters.
	g := newFixture(t, "en", nil)
	for _, p := range paths {
		if p != "/" && p != "/status" && p != "/?lang=fr" {
			g.get(p)
		}
	}
	if g.status != 0 || g.texts != 1 {
		t.Fatalf("outside home and status: %d status reads, %d text reads", g.status, g.texts)
	}
	// 30 s later: one more read, no more.
	f.now = f.now.Add(5 * time.Second)
	for _, p := range paths {
		f.get(p)
	}
	if f.status != 2 || f.texts != 2 {
		t.Fatalf("after 32 s: %d status reads, %d text reads", f.status, f.texts)
	}
	// Database down: the last known texts stay, the page is served.
	f.stored = []StoredText{{Key: "site.name", Lang: "en", Body: "Gaia Reborn"}}
	f.now = f.now.Add(31 * time.Second)
	wants(t, "edited name", f.body("/week", 200), "Gaia Reborn")
	f.textsErr = errors.New("database unreachable")
	f.now = f.now.Add(31 * time.Second)
	wants(t, "database down", f.body("/week", 200), "Gaia Reborn")
}

// Per-address rate limiting: 10 requests per second, burst of 30; images have their own,
// larger bucket.
// In IPv6, the bucket counts per /64 network: changing address within one's own /64 on every
// request does not get around the limit (review of batch W14).
func TestRateLimitIPv6Prefix(t *testing.T) {
	f := newFixture(t, "en", nil)
	limited := 0
	for i := 0; i < 45; i++ {
		r := httptest.NewRequest(http.MethodGet, "/week", nil)
		r.RemoteAddr = "[2001:db8:1:2::" + strconv.FormatInt(int64(i+1), 16) + "]:4000"
		w := httptest.NewRecorder()
		f.site.ServeWeb(w, r, "/week")
		if w.Code == http.StatusTooManyRequests {
			limited++
			if w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), "Too many requests") {
				t.Fatalf("429: %v", w.Header())
			}
		}
	}
	if limited != 15 {
		t.Fatalf("%d requests limited out of 45 from the same /64, want 15", limited)
	}
	// Another /64 is not affected.
	r := httptest.NewRequest(http.MethodGet, "/week", nil)
	r.RemoteAddr = "[2001:db8:1:3::1]:4000"
	w := httptest.NewRecorder()
	f.site.ServeWeb(w, r, "/week")
	if w.Code != 200 {
		t.Fatalf("other /64: %d", w.Code)
	}
}

func TestRateLimit(t *testing.T) {
	f := newFixture(t, "en", nil)
	got429 := false
	for i := 0; i < 40; i++ {
		w := f.do(http.MethodGet, "/week", nil)
		if w.Code == http.StatusTooManyRequests {
			got429 = true
			if w.Header().Get("Retry-After") != "1" || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "Too many requests") {
				t.Fatalf("429: %v", w.Header())
			}
			if i != 30 {
				t.Errorf("limited at request %d", i+1)
			}
			break
		}
	}
	if !got429 {
		t.Fatal("no limit after a burst of 30")
	}
	// Images and resources do not count in the pages' bucket.
	for i := 0; i < 100; i++ {
		if w := f.do(http.MethodGet, "/img/unit/10017.png", nil); w.Code != 200 {
			t.Fatalf("image %d: %d", i, w.Code)
		}
	}
	if w := f.do(http.MethodGet, f.site.cfg.Engine.Assets().URL("public.css"), nil); w.Code != 200 {
		t.Fatalf("asset: %d", w.Code)
	}
	// Another address is not affected.
	r := httptest.NewRequest(http.MethodGet, "/week", nil)
	r.RemoteAddr = "203.0.113.9:1234"
	w := httptest.NewRecorder()
	f.site.ServeWeb(w, r, "/week")
	if w.Code != 200 {
		t.Fatalf("other address: %d", w.Code)
	}
	f.now = f.now.Add(2 * time.Second)
	if w := f.do(http.MethodGet, "/week", nil); w.Code != 200 {
		t.Fatalf("after 2 s: %d", w.Code)
	}
	l := newLimiter(10, 30)
	for i := 0; i < maxBuckets+10; i++ {
		l.allow("ip"+string(rune(i)), f.now)
	}
	if len(l.buckets) > maxBuckets {
		t.Fatalf("%d buckets", len(l.buckets))
	}
}

// Indexing: disabled by default (robots.txt, header, tag); the text site.indexing enables
// it.
func TestIndexing(t *testing.T) {
	f := newFixture(t, "en", nil)
	if w := f.get("/robots.txt"); w.Body.String() != "User-agent: *\nDisallow: /\n" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("robots: %q", w.Body.String())
	}
	f.stored = []StoredText{{Key: "site.indexing", Lang: "en", Body: "true"}}
	f.site.Invalidate()
	if w := f.get("/robots.txt"); w.Body.String() != "User-agent: *\nAllow: /\n" {
		t.Fatalf("robots, indexing allowed: %q", w.Body.String())
	}
	w := f.get("/week")
	if w.Header().Get("X-Robots-Tag") != "" || strings.Contains(w.Body.String(), `name="robots"`) {
		t.Error("noindex despite site.indexing")
	}
	// The setting is that of the site's default language, and applies to all its pages.
	if w := f.get("/week?lang=fr"); w.Header().Get("X-Robots-Tag") != "" {
		t.Error("indexing closed for the other language")
	}
	f.stored = []StoredText{{Key: "site.indexing", Lang: "fr", Body: "true"}}
	f.site.Invalidate()
	if w := f.get("/week?lang=fr"); w.Header().Get("X-Robots-Tag") != "noindex" {
		t.Error("indexing opened by the text of a language other than the site's")
	}
	g := newFixture(t, "en", func(c *Config) { c.Indexing = true })
	if w := g.get("/"); w.Header().Get("X-Robots-Tag") != "" {
		t.Error("Config.Indexing ignored")
	}
}

// Unit images: served from the content, without a cookie, cached one day; 404 without a
// file.
func TestImages(t *testing.T) {
	f := newFixture(t, "en", nil)
	w := f.get("/img/unit/10017.png")
	h := w.Header()
	if w.Code != 200 || h.Get("Content-Type") != "image/png" || h.Get("Cache-Control") != "public, max-age=86400" || h.Get("Set-Cookie") != "" ||
		h.Get("X-Content-Type-Options") != "nosniff" || !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("thumbnail: %d %v", w.Code, h)
	}
	if w := f.get("/img/unit/860217-full.png"); w.Code != 200 || w.Body.Len() != len(pngHeader(1, 1)) {
		t.Fatalf("illustration: %d", w.Code)
	}
	// Conditional request.
	if w2 := f.do(http.MethodGet, "/img/unit/10017.png", map[string]string{"If-Modified-Since": h.Get("Last-Modified")}); w2.Code != http.StatusNotModified {
		t.Errorf("If-Modified-Since: %d", w2.Code)
	}
	for _, p := range []string{"/img/unit/20017.png", "/img/unit/10017-full.png", "/img/unit/424242.png"} {
		if w := f.get(p); w.Code != http.StatusNotFound || w.Body.Len() != 0 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	// Without content: no image, the pages keep their CSS fallback.
	g := newFixture(t, "en", func(c *Config) { c.Images = nil })
	if w := g.get("/img/unit/10017.png"); w.Code != http.StatusNotFound {
		t.Errorf("without content: %d", w.Code)
	}
	body := g.body("/gates/16920", 200)
	refuses(t, "without content", body, "<img", "/img/unit/")
	wants(t, "without content", body, "thumb-fallback el-fire", `<div class="gate-stage is-rare" aria-hidden="true"><span class="gate-door stone-door"></span>`)
	refuses(t, "unit page without content", g.body("/units/860217", 200), "<img")
	// Whether a file exists is kept in memory: no lookup on every render.
	f.site.Invalidate()
	f.get("/units")
	finds := f.finds
	f.site.cache.clear()
	f.get("/units")
	if f.finds != finds {
		t.Errorf("%d file lookups on the second render", f.finds-finds)
	}
}

// Without catalog or texts: every page renders, with its empty messages.
func TestEmptySite(t *testing.T) {
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	now := wednesday
	s, err := New(Config{Engine: eng, Lang: "en", Log: quiet, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, site: s, now: now}
	wants(t, "empty home", f.body("/", 200), "No featured gates this week.", "No featured event this week.", "Brave Frontier", "Private server",
		"Get the patched app", "Weekly reset in")
	// Without any post the news block is left out, not shown empty.
	refuses(t, "empty home", f.body("/", 200), `id="news-title"`)
	wants(t, "empty week", f.body("/week", 200), "No featured gates this week.", "No dungeon rotates in the Vortex this week.")
	wants(t, "empty gates", f.body("/gates", 200), "The server has no summon gate yet.")
	wants(t, "empty units", f.body("/units", 200), "No unit matches")
	wants(t, "empty news", f.body("/news", 200), "No news right now.")
	wants(t, "status", f.body("/status", 200), "Server status", "dev")
	f.body("/calendar", 200)
	f.body("/gates/1", 404)
	f.body("/units/1", 404)
	f.body("/p/transfer", 404)
}

// A kept page is served well under 50 ms; the first render is measured.
func TestCachedPagesAreFast(t *testing.T) {
	f := newFixture(t, "en", nil)
	for _, p := range []string{"/", "/week", "/gates", "/gates/16920", "/units", "/units/860217", "/calendar"} {
		start := time.Now()
		f.get(p)
		first := time.Since(start)
		const n = 200
		start = time.Now()
		for i := 0; i < n; i++ {
			if w := f.get(p); w.Code != 200 {
				t.Fatalf("%s: %d", p, w.Code)
			}
		}
		each := time.Since(start) / n
		t.Logf("%-16s first render %8s, cached page %8s", p, first.Round(10*time.Microsecond), each.Round(time.Microsecond))
		if each > 5*time.Millisecond {
			t.Errorf("%s: %s per cached request", p, each)
		}
	}
}

// Status: the database counters, cached 30 seconds.
func TestStatusCache(t *testing.T) {
	f := newFixture(t, "en", nil)
	body := f.body("/status", 200)
	wants(t, "status", body, "1,234", "283", "abc1234", "data-countdown", "7 units, 6 gates, 2 events.", "Next daily reset", "Wed 11 Nov, 11:11 UTC")
	f.now = f.now.Add(29 * time.Second)
	f.get("/status")
	f.get("/")
	if f.status != 1 {
		t.Fatalf("%d status reads in 29 s", f.status)
	}
	f.now = f.now.Add(2 * time.Second)
	f.get("/status")
	if f.status != 2 {
		t.Fatalf("%d reads after 31 s", f.status)
	}
	// Silent database: dashes, not an error.
	g := newFixture(t, "en", func(c *Config) {
		c.Status = func(context.Context) Status { return Status{Players: -1, Active24h: -1} }
	})
	wants(t, "unknown status", g.body("/status", 200), `<span class="stat-value">—</span>`)
	refuses(t, "home, unknown status", g.body("/", 200), "summoners")
}

// The game server's paths are never the site's: the game client gets no page it did not get
// before (internal/server registers these, plus /bf/web/*, /content/*, /mst/*, /app/*).
func TestMatchLeavesGamePaths(t *testing.T) {
	f := newFixture(t, "en", nil)
	for _, path := range []string{"/bf/gme/action.php", "/bf/gme/featureCheck.php", "/bf/gme/action/getServerTime.php",
		"/bf/gme/action/getServerTimeZone.php", "/bf/gme/action/Daily_login.php", "/bf/gme/maintenanceClient.php",
		"/bf/gme/summonRotation.php", "/bf/gme/summonUnits.php", "/bf/gme/eventRotation.php", "/bf/gme/forgeStatus.php",
		"/bf/gme/forgeClears.php", "/bf/gme/languageCheck.php", "/accounts/guest/login/", "/accounts/game_user/update/",
		"/accounts/guest/get/", "/accounts/facebook/login/", "/dls", "/offline_mod/fps_cap", "/bf/web/account", "/bf/web/shop",
		"/bf/web/shop/img/unit/1.png", "/bf/web/terms.htm", "//bf/web/terms.htm", "/content/unit/img/unit_ills_full_10017.png",
		"//content/x", "/mst/x", "/contentevent_exchange_0001_label1.png", "/app/key", "/bf/pusher/pres-auth.php", "/bf/push/config",
		"/healthz", "/favicon.ico", "/index.html"} {
		if f.site.Match(path) {
			t.Errorf("Match(%q): a game server path taken by the site", path)
		}
	}
}

// A malformed path under the site's prefixes gets the site's 404 page (no cookie); a page with
// one trailing slash is redirected to the page, its query kept.
func TestSiteNotFoundAndSlash(t *testing.T) {
	f := newFixture(t, "en", nil)
	for _, path := range []string{"/units/abc", "/units/0", "/units/-1", "/gates/abc", "/p/", "/p/Bad%20Slug", "/p/contact",
		"/missions/abc", "/missions/", "/week/x", "/units/compare/x"} {
		w := f.get(path)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `<main id="content"`) {
			t.Errorf("%s: %d, want the site's 404 page", path, w.Code)
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: a cookie", path)
		}
		if !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: %q", path, w.Header().Get("Content-Type"))
		}
	}
	for target, want := range map[string]string{"/week/": "/week", "/units/": "/units", "/units/10017/": "/units/10017",
		"/units/compare/?id=10017": "/units/compare?id=10017", "/gates/1/?lang=fr": "/gates/1?lang=fr", "/p/transfer/": "/p/transfer"} {
		w := f.get(target)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != want {
			t.Errorf("%s: %d → %q, want 301 → %q", target, w.Code, w.Header().Get("Location"), want)
		}
	}
	// A slash after a file is not a page: not the site's.
	if f.site.Match("/robots.txt/") {
		t.Error("/robots.txt/ taken by the site")
	}
}

// Development mode (templates and resources read from disk): no page is kept, so a page never
// points at a style sheet address that changed since; the default mode keeps them.
func TestRenderCacheOffInDevMode(t *testing.T) {
	kept := newFixture(t, "en", nil)
	kept.body("/units", 200)
	if kept.site.cache.len() == 0 {
		t.Fatal("default mode: the page was not kept")
	}
	dev := newFixture(t, "en", func(c *Config) {
		eng, err := web.New(web.Options{Log: quiet, Version: "abc1234", DevDir: "../.."})
		if err != nil {
			t.Fatal(err)
		}
		c.Engine = eng
	})
	dev.body("/units", 200)
	dev.body("/units", 200)
	if n := dev.site.cache.len(); n != 0 {
		t.Fatalf("development mode: %d pages kept", n)
	}
}
