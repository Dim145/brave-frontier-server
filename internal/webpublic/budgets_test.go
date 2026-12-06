package webpublic

// Performance budgets of the public site (plan § 2.5, batch W14): a rendered page weighs at most
// 60 KiB compressed, and the home page comes out of the cache in under 50 ms. On the package's
// test data set, then on the oracle data (the real sizes: a gate of several hundred units, the
// unit list, a unit page with its captures).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/catalog"
	"bfserver/internal/config"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/web"
)

const (
	// maxPageGzip is the weight of a public site page, compressed.
	maxPageGzip = 60 << 10
	// maxCachedHome is the time of the home page served from the cache.
	maxCachedHome = 50 * time.Millisecond
	// maxFirstRender is a safeguard on the first render of a page (outside the cache), loose: a
	// loaded test machine must not fail the suite, a page ten times too slow must.
	maxFirstRender = 2 * time.Second
)

// pageWeight returns the compressed weight of the page, and the time it took to render.
func pageWeight(t *testing.T, s *Site, target string) (gz int, took time.Duration) {
	t.Helper()
	s.pages = newLimiter(10, 30) // outside rate limiting: it has its own test
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.RemoteAddr = "198.51.100.4:5555"
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	start := time.Now()
	s.ServeWeb(w, r, r.URL.Path)
	took = time.Since(start)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d", target, w.Code)
	}
	if w.Body.Len() > 1<<10 && w.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("%s: %d bytes served without compression", target, w.Body.Len())
	}
	return w.Body.Len(), took
}

// checkBudgets checks that each page holds the weight budget; returns the heaviest.
func checkBudgets(t *testing.T, s *Site, targets []string) (heaviest string, weight int) {
	t.Helper()
	for _, target := range targets {
		gz, took := pageWeight(t, s, target)
		if gz > maxPageGzip {
			t.Errorf("%s: %d compressed bytes (budget %d)", target, gz, maxPageGzip)
		}
		if took > maxFirstRender {
			t.Errorf("%s: first render in %s (safeguard %s)", target, took, maxFirstRender)
		}
		if gz > weight {
			heaviest, weight = target, gz
		}
	}
	return heaviest, weight
}

// checkCachedHome checks that the home page, already rendered, comes out of the cache in under
// 50 ms (the slowest of fifty requests).
func checkCachedHome(t *testing.T, s *Site) {
	t.Helper()
	pageWeight(t, s, "/")
	var worst time.Duration
	for i := 0; i < 50; i++ {
		_, took := pageWeight(t, s, "/")
		worst = max(worst, took)
	}
	t.Logf("home from the cache: %s at most over 50 requests", worst.Round(time.Microsecond))
	if worst > maxCachedHome {
		t.Errorf("home from the cache: %s (budget %s)", worst, maxCachedHome)
	}
}

func TestPageBudgets(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		f := newFixture(t, lang, nil)
		heaviest, weight := checkBudgets(t, f.site, []string{"/", "/week", "/gates", "/gates/16920", "/units", "/units/860217",
			"/calendar", "/news", "/status", "/p/guide"})
		t.Logf("%s: heaviest page %s, %d compressed bytes", lang, heaviest, weight)
		checkCachedHome(t, f.site)
	}
}

var oracleBudgetsOnce sync.Once

// oracleSite returns the site on the catalog of the oracle data, loaded as at server startup
// (cache, archives, rotations). Skips the test without data.
func oracleSite(t *testing.T) *Site {
	t.Helper()
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	oracleBudgetsOnce.Do(func() {
		gme.SetLogger(quiet)
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		archive.MissionArchiverInstance().Setup(context.Background(), server, l.Cache, opts)
		archive.GachaArchiverInstance().Setup(server, l.Cache, opts)
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		dir := l.File.Resolve(root)
		summon.LoadSelectorRotation()
		summon.LoadSummonRotation(dir)
		events.LoadLoginCampaignArchive(dir)
		if err := events.LoadEventRotation(dir); err != nil {
			t.Fatal(err)
		}
	})
	eng, err := web.New(web.Options{Log: quiet, Version: "budgets"})
	if err != nil {
		t.Fatal(err)
	}
	snap := catalog.Build(catalog.ServerSources())
	now := cachetest.OracleBoot
	site, err := New(Config{Engine: eng, Lang: "en", Log: quiet, Now: func() time.Time { return now },
		Status:      func(context.Context) Status { return Status{Players: 1831, StartedAt: now.Unix() - 3600} },
		News:        func(time.Time) []Post { return nil },
		Texts:       func(context.Context) ([]StoredText, error) { return nil, nil },
		DefaultText: defaultText,
		Catalog:     func() *catalog.Snapshot { return snap }})
	if err != nil {
		t.Fatal(err)
	}
	return site
}

// TestOraclePageBudgets checks the budgets on the real data. Each gate of the list and of the
// week, the pages of the unit list, the unit pages they cite.
func TestOraclePageBudgets(t *testing.T) {
	s := oracleSite(t)
	html := func(target string) string {
		s.pages = newLimiter(10, 30)
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.RemoteAddr = "198.51.100.4:5555"
		w := httptest.NewRecorder()
		s.ServeWeb(w, r, r.URL.Path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", target, w.Code)
		}
		return w.Body.String()
	}
	targets := []string{"/", "/?lang=fr", "/week", "/gates", "/calendar", "/units", "/units?page=2", "/units?page=3", "/units?lang=fr&q=a", "/status"}
	linked := func(body string, pattern string) {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(body, -1) {
			if !slices.Contains(targets, m[1]) {
				targets = append(targets, m[1])
			}
		}
	}
	for _, page := range []string{"/gates", "/week", "/"} {
		linked(html(page), `href="(/gates/\d+)"`)
	}
	for _, page := range []string{"/units", "/units?page=2", "/units?page=3"} {
		linked(html(page), `href="(/units/\d+)"`)
	}
	gates, units := 0, 0
	for _, target := range targets {
		switch {
		case len(target) > 7 && target[:7] == "/gates/":
			gates++
		case len(target) > 7 && target[:7] == "/units/":
			units++
		}
	}
	if gates < 5 || units < 40 {
		t.Fatalf("%d gate(s) and %d unit page(s) found through the links", gates, units)
	}
	heaviest, weight := checkBudgets(t, s, targets)
	t.Logf("%d page(s) including %d gate(s) and %d unit page(s); the heaviest: %s, %d compressed bytes (budget %d)",
		len(targets), gates, units, heaviest, weight, maxPageGzip)
	checkCachedHome(t, s)
}
