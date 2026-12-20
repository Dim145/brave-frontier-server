package webpublic

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
)

// The selection to compare follows from one page of the list to another (batch 132b): checked
// boxes, units of the other pages recalled, links and filter form that keep it, a "Keep
// selection" button without script, four units at most.
func TestComparePicksAcrossPages(t *testing.T) {
	src := catalog.Sources{Now: func() time.Time { return wednesday }}
	for i := 1; i <= 100; i++ {
		src.Units = append(src.Units, packets.UnitMst{ID: packets.I32Str(1000 + i), UnitName: "Unit " + strconv.Itoa(i), Rarity: 5, Element: 1})
	}
	snap := catalog.Build(src)
	f := newFixture(t, "en", func(c *Config) { c.Catalog = func() *catalog.Snapshot { return snap } })

	body := f.body("/units?sort=number&pick=1001&pick=1050", 200)
	wants(t, "page 1", body,
		`<input type="checkbox" name="pick" value="1001" form="compare-form" checked>`,
		`<input type="checkbox" name="pick" value="1002" form="compare-form">`,
		// The filter form keeps the selection.
		`<input type="hidden" name="pick" value="1001"><input type="hidden" name="pick" value="1050">`,
		// The unit of another page: a hidden field of the comparison form, and the bar recalls it.
		`<form class="compare-bar has-picks" id="compare-form" method="get" action="/units/compare"><input type="hidden" name="pick" value="1050">`,
		`<span class="pick-name">Unit 50</span><a class="pick-remove" href="/units?pick=1001&amp;sort=number">`,
		`<strong data-pick-count>2</strong>/4`,
		// Without script: the same list page, with the checkboxes in the address.
		`<input type="hidden" name="sort" value="number" data-keep>`, `formaction="/units" data-keep-button>Keep selection</button>`,
		// Each link of the list keeps the selection.
		`href="/units?page=2&amp;pick=1001&amp;pick=1050&amp;sort=number" rel="next"`)
	refuses(t, "page 1", body, `<input type="hidden" name="pick" value="1001" data-keep>`, `value="1050" form="compare-form"`)

	body = f.body("/units?sort=number&pick=1001&pick=1050&page=2", 200)
	wants(t, "page 2", body, `<input type="checkbox" name="pick" value="1050" form="compare-form" checked>`,
		`<span class="pick-name">Unit 1</span>`, `<input type="hidden" name="page" value="2" data-keep>`)

	// Wrong, unknown, duplicate values: discarded; four at most, in the order received.
	body = f.body("/units?pick=abc&pick=99999&pick=1004&pick=1004&pick=1003&pick=1002&pick=1001&pick=1005&pick=0", 200)
	wants(t, "four at most", body, `<input type="hidden" name="pick" value="1004"><input type="hidden" name="pick" value="1003"><input type="hidden" name="pick" value="1002"><input type="hidden" name="pick" value="1001">`)
	refuses(t, "four at most", body, `value="1005"><`, `value="99999"`)
	// Clearing the filters keeps the selection; the comparison page reads the checkboxes.
	wants(t, "clear", f.body("/units?element=fire&pick=1001", 200), `<a class="active-clear" href="/units?pick=1001">`)
	wants(t, "compare", f.body("/units/compare?pick=1001&pick=1050", 200), `compare-2`, `<a class="compare-unit" href="/units/1050">`)
	// Without a selection: no recall.
	refuses(t, "without selection", f.body("/units", 200), "has-picks", `class="pick-tray"`)
}

// The calendar highlights the weeks of a chosen rotating gate; a fixed or unknown gate is
// ignored. The page of a rotating gate leads to it.
func TestCalendarGate(t *testing.T) {
	f := newFixture(t, "en", nil)
	plain := f.body("/calendar", 200)
	wants(t, "choice", plain, `<form class="cal-filter" method="get" action="/calendar">`, `<option value="" selected>No gate</option>`,
		`<option value="16920">Uprising</option>`)
	refuses(t, "without choice", plain, "is-marked", `class="cal-pick"`)
	body := f.body("/calendar?gate=16920", 200)
	marked := strings.Count(body, "is-marked")
	if marked == 0 || marked == 17 {
		t.Fatalf("%d weeks marked", marked)
	}
	wants(t, "chosen gate", body, `<option value="16920" selected>Uprising</option>`,
		`<li class="cal-marked"><a href="/gates/16920"><svg`, `<span class="visually-hidden"> (chosen gate)</span>`,
		`<a href="/gates/16920">Uprising</a> — featured `+strconv.Itoa(marked)+` of the weeks shown`, `<a class="cal-clear" href="/calendar">Clear</a>`)
	for _, target := range []string{"/calendar?gate=2000", "/calendar?gate=99999", "/calendar?gate=abc"} {
		if got := f.body(target, 200); got != plain {
			t.Errorf("%s: the calendar changes", target)
		}
	}
	wants(t, "rotating gate page", f.body("/gates/11300", 200), `<a class="btn btn-ghost" href="/calendar?gate=11300">`)
	refuses(t, "fixed gate page", f.body("/gates/2000", 200), "/calendar?gate=")
	wants(t, "fr", f.body("/calendar?gate=16920&lang=fr", 200), `<input type="hidden" name="lang" value="fr">`, "Surligner un portail")
}

// The home page: search for a unit, and shortcuts to the list with their count.
func TestHomeFind(t *testing.T) {
	f := newFixture(t, "en", nil)
	body := f.body("/", 200)
	wants(t, "search", body, `<form class="home-find-form" method="get" action="/units">`, `id="home-q" name="q"`,
		`<a class="shortcut" href="/units?where=now">`, `<a class="shortcut" href="/units?final=1&amp;rarity=8">`,
		`<a class="shortcut" href="/units/compare">`)
	refuses(t, "without rating", body, "Tier ")
	g, _ := powerFixture(t, writePower(t, powerJSON), "", "")
	body = g.body("/", 200)
	wants(t, "with rating", body, `<a class="shortcut" href="/units?sort=power&amp;tier=S">`, `<span>Tier S units</span><span class="shortcut-count">0</span>`,
		`<a class="shortcut" href="/units?sort=power&amp;where=now">`)
	wants(t, "fr", f.body("/?lang=fr", 200), "Trouver une unité", `<input type="hidden" name="lang" value="fr">`)
}

// The gate list: search (title, name, units of the pool), state, price, counts, active
// filters.
func TestGatesFilter(t *testing.T) {
	f := newFixture(t, "en", nil)
	all := f.body("/gates", 200)
	wants(t, "form", all, `<form class="filters units-filters" method="get" action="/gates">`, `name="state" value="featured"`, `name="price" value="honor"`)
	refuses(t, "without filter", all, `class="active-filters"`, `class="result-count"`)
	body := f.body("/gates?price=honor", 200)
	wants(t, "honor", body, `href="/gates/1000"`, `<a class="active-chip" href="/gates">`, "1 gate")
	refuses(t, "honor", body, `href="/gates/2000"`, `href="/gates/16920"`)
	body = f.body("/gates?state=rotation", 200)
	refuses(t, "rotation", body, `href="/gates/2000"`, `href="/gates/1000"`)
	body = f.body("/gates?q=eze", 200) // the unit of the pool of gate 11300
	wants(t, "unit of the pool", body, `href="/gates/11300"`)
	refuses(t, "unit of the pool", body, `href="/gates/2000"`, `href="/gates/1000"`)
	body = f.body("/gates?q=zzzz", 200)
	wants(t, "none", body, "No gate matches")
	if a, b := f.body("/gates?state=moon&price=gold", 200), all; a != b {
		t.Errorf("unknown values: the page changes")
	}
	wants(t, "fr", f.body("/gates?price=gems&lang=fr", 200), "Gemmes", `href="/gates?lang=fr"`)
}

// The announcements by month: the most recent by default (with the undated announcements), the
// others by ?month=; the link of an announcement on the home page leads to its month.
func TestNewsMonths(t *testing.T) {
	f := newFixture(t, "en", nil)
	f.posts = []Post{
		{ID: 9, Title: "November news", Start: time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC).Unix(), Body: "<p>a</p>"},
		{ID: 8, Title: "October news", Start: time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC).Unix(), Body: "<p>b</p>"},
		{ID: 7, Title: "Old October news", Start: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC).Unix(), Body: "<p>c</p>"},
		{ID: 6, Title: "September news", Start: time.Date(2026, 9, 5, 9, 0, 0, 0, time.UTC).Unix(), Body: "<p>d</p>"},
		{ID: 5, Title: "Undated news", Body: "<p>e</p>"},
	}
	body := f.body("/news", 200)
	wants(t, "default", body, "November news", "Undated news", `<h2 class="news-month-title">November 2026</h2>`,
		`<span class="archive-link" aria-current="page"><span>November 2026`, `<a class="archive-link" href="/news?month=2026-10"><span>October 2026<span class="sr-inline">: </span></span><span class="chip-count">2</span>`,
		`<a class="btn btn-ghost btn-sm" href="/news?month=2026-10" rel="next">`)
	refuses(t, "default", body, "October news", "rel=\"prev\"")
	body = f.body("/news?month=2026-10", 200)
	wants(t, "October", body, "October news", "Old October news", `href="/news" rel="prev"`, `href="/news?month=2026-09" rel="next"`)
	refuses(t, "October", body, "November news", "Undated news")
	if a, b := f.body("/news?month=2026-11", 200), f.body("/news", 200); a != b {
		t.Errorf("the most recent month is not the default page")
	}
	if a, b := f.body("/news?month=1999-01", 200), f.body("/news", 200); a != b {
		t.Errorf("a month without posts changes the page")
	}
	wants(t, "home", f.body("/", 200), `href="/news#post-9"`, `href="/news?month=2026-10#post-8"`)
}

// The page of a mission: captures (the best chance first), first-clear reward, its Vortex day;
// what the game hides has no page; the unit pages lead to it.
func TestMissionPage(t *testing.T) {
	f := newFixture(t, "en", nil)
	body := f.body("/missions/1001", 200)
	wants(t, "mission", body, `<h1 class="mission-name">Leaving Home</h1>`, "Mission 1001", "Mistral\u00a0· Adventurer&#39;s Prairie", "Energy</dt><dd>3</dd>",
		`<a class="unit-row-name" href="/units/60017">Magress</a>`, `<a class="unit-row-name" href="/units/50605">Lucius</a>`, "×1")
	if i, j := strings.Index(body, "/units/60017"), strings.Index(body, "/units/10017"); i < 0 || j < i {
		t.Error("order of the captures")
	}
	wants(t, "Vortex", f.body("/missions/9100", 200), "Vortex, open today", "Metal Parade")
	f.body("/missions/424242", http.StatusNotFound)
	for _, path := range []string{"/missions/0", "/missions/abc", "/missions/"} { // the site's 404 page
		f.body(path, http.StatusNotFound)
	}
	wants(t, "unit page", f.body("/units/60017", 200), `<a class="source-gate" href="/missions/9100">Metal Slimes</a>`)
	wants(t, "fr", f.body("/missions/1001?lang=fr", 200), "Capture en mission")
	g := newFixture(t, "en", nil)
	g.closed[1001] = true
	g.body("/missions/1001", http.StatusNotFound)
}
