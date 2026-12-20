package webpublic

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/forge"
)

// A featured gate that a rule closes is gone from every part of the home page at once: the
// route's Monday count, the versus columns and the unit shelf say the same thing.
func TestFeaturedGateClosedByRule(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	f.image(fullRel(860217), pngHeader(600, 500))
	f.image(thumbRel(860217), pngHeader(102, 102))
	body := f.body("/", 200)
	wants(t, "open", body, "1 featured gate", `href="/gates/16920"`, `href="/units/860217"`)

	open := f.now.Add(72 * time.Hour).Unix()
	f.rules = []forge.ScheduleRule{{ID: "pause", Open: &open, Targets: forge.Targets{Gates: []int32{16920}}}}
	f.now = f.now.Add(time.Second)
	f.site.Invalidate()
	body = f.body("/", 200)
	refuses(t, "closed", body, "featured gate", `href="/gates/16920"`, `href="/units/860217"`)
}

// /gates when every visible gate is featured: the showcase alone, never the "no gate" state.
func TestGatesAllFeatured(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	f.image(fullRel(860217), pngHeader(600, 500))
	open := f.now.Add(72 * time.Hour).Unix()
	f.rules = []forge.ScheduleRule{{ID: "quiet", Open: &open, Targets: forge.Targets{Gates: []int32{11300, 2000, 1000, 3000}}}}
	f.now = f.now.Add(time.Second)
	body := f.body("/gates", 200)
	wants(t, "showcase", body, `id="featured"`, `href="/gates/16920"`)
	refuses(t, "showcase", body, "The server has no summon gate yet.")
	// The showcase opens the page: its first artwork is fetched at once, the home page's lazily.
	wants(t, "eager", f.body("/gates", 200), `class="vs-art" src="/img/unit/860217-full-480.png"`, `alt="" width="576" height="480" fetchpriority="high"`)
	wants(t, "lazy", f.body("/", 200), `class="vs-art" src="/img/unit/860217-full-480.png"`, `alt="" width="576" height="480" loading="lazy"`)
}

// The party setting is split as the admin checks it: a no-break space and a semicolon
// separate ids like a plain space.
func TestPartySeparators(t *testing.T) {
	for in, want := range map[string]string{"860217\u00a010017;20017": "860217 10017 20017", "1,2\u20093\n4\t5 6 7": "1 2 3 4 5 6",
		"10017 x 010017 10017": "10017"} {
		var got []string
		for _, id := range parseParty(in) {
			got = append(got, itoa(int(id)))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("parseParty(%q) = %v, want %s", in, got, want)
		}
	}
	useCppZone(t)
	f := partyFixture(t, "860217\u00a010017;20017")
	wants(t, "party", f.body("/", 200), "has-party", `id="bb-3"`)
}

// Today on the route, on the first and the last day of the game week and across the weekly
// rollover (the game day starts at 08:00 UTC in the C++ zone).
func TestRouteToday(t *testing.T) {
	useCppZone(t)
	for _, tc := range []struct {
		now  time.Time
		at   string
		week string
	}{
		{time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC), "at-0", "9 – 16 November 2026"},
		{time.Date(2026, 11, 15, 20, 0, 0, 0, time.UTC), "at-6", "9 – 16 November 2026"},
		{time.Date(2026, 11, 16, 8, 0, 30, 0, time.UTC), "at-0", "16 – 23 November 2026"},
	} {
		f := newFixture(t, "en", func(c *Config) { now := tc.now; c.Now = func() time.Time { return now } })
		for _, path := range []string{"/", "/week"} {
			body := f.body(path, 200)
			wants(t, tc.now.String()+" "+path, body, `<ol class="route `+tc.at, tc.week)
		}
	}
}

// The header marks the section of a child page as the current location, its own page as the
// current page.
func TestNavCurrent(t *testing.T) {
	f := newFixture(t, "en", nil)
	wants(t, "units", f.body("/units", 200), `<a href="/units" aria-current="page">`)
	for _, path := range []string{"/units/10017", "/units/compare?id=10017"} {
		body := f.body(path, 200)
		wants(t, path, body, `<a href="/units" aria-current="true">`)
		refuses(t, path, body, `<a href="/units" aria-current="page">`)
	}
	wants(t, "gate", f.body("/gates/16920", 200), `<a href="/gates" aria-current="true">`)
}

// The outcome of a search leads the page title, in each language.
func TestOutcomeTitles(t *testing.T) {
	f := newFixture(t, "en", nil)
	for path, want := range map[string]string{
		"/units":                         "<title>Units · ",
		"/units?q=zzzzqq":                "<title>No unit matches · Units · ",
		"/units?q=vargas":                "<title>2 units found · Units · ",
		"/units?rarity=7":                "<title>1 unit found · Units · ",
		"/gates?q=zzzzqq":                "<title>No gate matches · Gates · ",
		"/gates?q=uprising":              "<title>1 gate found · Gates · ",
		"/units?q=zzzzqq&lang=fr":        "<title>Aucune unité ne correspond · Unités · ",
		"/units/compare?id=10017&add=zz": "<title>No unit matches “zz”. · Compare units · ",
	} {
		wants(t, path, f.body(path, 200), want)
	}
}
