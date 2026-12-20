package webpublic

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// cardNames returns the names of the list cards, in order.
func cardNames(body string) []string {
	var out []string
	for _, part := range strings.Split(body, `<h2 class="unit-card-name">`)[1:] {
		a := strings.Index(part, ">") + 1
		out = append(out, part[a:a+strings.Index(part[a:], "</a>")])
	}
	return out
}

// The list parameters: wrong, unknown, repeated or oversized values discarded; the canonical
// form reads back identically.
func TestUnitsQueryParsing(t *testing.T) {
	gates := func(id int32) bool { return id == 16920 }
	noPower := unitsParse{gateOK: gates}
	power := unitsParse{gateOK: gates, tiers: []string{"S", "A", "B", "C"}}
	parse := func(raw string, p unitsParse) unitsQuery {
		t.Helper()
		v, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		return parseUnitsQuery(v, p)
	}
	many := strings.Repeat("element=fire&", 40) + "element=water"
	for _, c := range []struct {
		raw  string
		p    unitsParse
		want string // the canonical form
	}{
		{"", noPower, ""},
		{"element=void&element=fire&element=fire&element=dark", noPower, "element=fire&element=dark"},
		{many, noPower, "element=fire"}, // beyond 32 values: ignored
		{"rarity=9&rarity=0&rarity=7&rarity=8&rarity=x", noPower, "rarity=8&rarity=7"},
		{"tier=S&pmin=50&pmax=90&sort=power", noPower, ""}, // without a rating: ignored
		{"tier=X&tier=A&tier=S", power, "tier=S&tier=A"},
		{"pmin=150&pmax=-3", power, ""},
		{"pmin=80&pmax=20", power, "pmax=80&pmin=20"},
		{"pmin=abc&pmax=1000&pmin=0050", power, ""},
		{"pmin=0&pmax=100", power, ""},
		{"sort=power&order=asc", power, "order=asc&sort=power"},
		{"sort=drop&order=sideways&view=list", noPower, ""},
		{"sort=rarity", noPower, ""},
		{"q=vargas&sort=rarity", noPower, "q=vargas&sort=rarity"},
		{"q=vargas&order=asc", noPower, "q=vargas"}, // relevance has no meaning
		{"view=table&page=0", noPower, "view=table"},
		{"page=-3", noPower, ""},
		{"page=1000000000", noPower, ""},
		{"page=7", noPower, "page=7"},
		{"final=yes&kit=sbb&kit=foo&kit=sbb&type=battle&type=x&gender=female&origin=community&origin=mars", noPower,
			"gender=female&kit=sbb&origin=community&type=battle"},
		{"final=1&where=now", noPower, "final=1&where=now"},
		{"where=moon", noPower, ""},
		{"gate=16920", noPower, "gate=16920"},
		{"gate=99999", noPower, ""},
		{"gate=016920", noPower, ""},
		{"gate=-1", noPower, ""},
	} {
		q := parse(c.raw, c.p)
		got := q.values().Encode()
		if got != c.want {
			t.Errorf("%.60s: %q, want %q", c.raw, got, c.want)
		}
		if again := parseUnitsQuery(q.values(), c.p).values().Encode(); again != got {
			t.Errorf("%.60s: reread %q, want %q", c.raw, again, got)
		}
	}
	if q := parse("q="+strings.Repeat("é", 200), noPower); len([]rune(q.Q)) != 64 {
		t.Errorf("search of %d characters", len([]rune(q.Q)))
	}
}

// Facets, counts, active filters, "More filters" panel, sort value on the cards, table view
// and pool of a gate, on the rendered list.
func TestUnitsFacets(t *testing.T) {
	f := newFixture(t, "en", nil)
	check := func(target string, want ...string) string {
		t.Helper()
		body := f.body(target, 200)
		if got := cardNames(body); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %v, want %v", target, got, want)
		}
		return body
	}
	body := check("/units?element=fire", "Vargas, Fire God", "Vargas")
	// The count of each element ignores the element filter; that of the rarities keeps it.
	wants(t, "counts", body,
		`<input type="checkbox" name="element" value="fire" checked><span class="chip-face"><span class="chip-label"><span class="el-mark el-fire" aria-hidden="true"></span>Fire<span class="sr-inline">: </span></span><span class="chip-count">2</span>`,
		`value="water"><span class="chip-face"><span class="chip-label"><span class="el-mark el-water" aria-hidden="true"></span>Water<span class="sr-inline">: </span></span><span class="chip-count">1</span>`,
		`<label class="chip chip-zero"><input type="checkbox" name="rarity" value="8">`,
		`value="7"><span class="chip-face"><span class="chip-label"><span aria-hidden="true">7★</span><span class="sr-inline">7 stars</span><span class="sr-inline">: </span></span><span class="chip-count">1</span>`,
		// Active filters: the link that removes fire, the one that clears everything.
		`<nav class="active-filters" aria-label="Active filters">`, `<a class="active-chip" href="/units"><span class="visually-hidden">Remove filter: </span><span class="el-label">`,
		`<a class="active-clear" href="/units">Clear filters</a>`,
		`<details class="filters-more">`)
	refuses(t, "without rating", body, `name="tier"`, `name="pmin"`, `value="power"`)
	body = check("/units?element=fire&rarity=7", "Vargas, Fire God")
	wants(t, "two filters", body, `<a class="active-chip" href="/units?rarity=7">`, `<a class="active-chip" href="/units?element=fire">`)

	// The other facets (the test bench units are all combat units and genderless); the panel
	// opens by itself when one of its filters is active, and says so.
	body = check("/units?kit=sbb&kit=ubb", "Vargas, Fire God")
	wants(t, "skills", body, `<details class="filters-more" open>`, `<span class="visually-hidden">, </span>2 active</span>`,
		`name="kit" value="es"><span class="chip-face"><span class="chip-label">Extra Skill<span class="sr-inline">: </span></span><span class="chip-count">1</span>`)
	check("/units?final=1&element=fire", "Vargas, Fire God")
	check("/units?type=battle&gender=other&rarity=7", "Vargas, Fire God")
	check("/units?type=fusion")
	check("/units?where=now&element=fire", "Vargas, Fire God", "Vargas")
	refuses(t, "origin without a community unit", f.body("/units", 200), `name="origin"`)

	// The sort: its value on each card, the direction, the number.
	body = check("/units?sort=atk&element=fire", "Vargas, Fire God", "Vargas")
	wants(t, "sort value", body, `<p class="unit-card-metric">ATK <strong>2,600</strong></p>`, `<span class="unit-card-id">#860217</span>`,
		`<option value="atk" selected>Sort: ATK</option>`, `<option value="" selected>Default direction</option>`)
	check("/units?sort=atk&order=asc&element=fire", "Vargas", "Vargas, Fire God")
	check("/units?sort=number&rarity=5", "Vargas", "Selena &lt;b&gt;")
	check("/units?sort=total&rarity=5", "Selena &lt;b&gt;", "Vargas")
	check("/units?sort=name&order=desc&element=fire", "Vargas, Fire God", "Vargas")

	// The table view: headers that sort (in the other direction on the current column).
	body = f.body("/units?view=table&sort=atk&element=fire", 200)
	wants(t, "table", body, `<input type="hidden" name="view" value="table">`, `<table class="table unit-table">`,
		`<th scope="col" class="num" aria-sort="descending"><a href="/units?element=fire&amp;order=asc&amp;sort=atk&amp;view=table">ATK`,
		`<th scope="col"><a href="/units?element=fire&amp;sort=name&amp;view=table">Unit`,
		`<th scope="col"><a href="/units?element=fire&amp;view=table">Rarity`,
		`<a class="unit-table-name" href="/units/860217">`, `<td class="num">2,600</td>`,
		`<input type="checkbox" name="pick" value="860217" form="compare-form">`,
		`<a href="/units?element=fire&amp;sort=atk">`)
	refuses(t, "table", body, `<ul class="unit-grid"`)
	if strings.Count(body, "<tr>") != 3 {
		t.Errorf("table: %d rows", strings.Count(body, "<tr>"))
	}

	// The pool of a gate: only if it is shown; it follows the form.
	body = check("/units?gate=16920", "Vargas, Fire God", "Vargas")
	wants(t, "gate", body, `<input type="hidden" name="gate" value="16920">`, "Gate: Uprising<svg")
	wants(t, "gate link", f.body("/gates/16920", 200), `<a class="btn btn-gold" href="/units?gate=16920">`)
	if a, b := f.body("/units?gate=4000", 200), f.body("/units", 200); a != b {
		t.Errorf("gate without a pool: the list changes")
	}

	// No result: the link clears the filters.
	body = f.body("/units?element=dark&rarity=8", 200)
	wants(t, "no result", body, "No unit matches", `<a class="active-clear" href="/units">Clear filters</a>`)

	// In French: the labels, the language kept in each link.
	body = f.body("/units?element=fire&kit=sbb&lang=fr", 200)
	wants(t, "fr", body, "Plus de filtres", "Filtres actifs", `href="/units?kit=sbb&amp;lang=fr"`, `href="/units?element=fire&amp;lang=fr"`,
		`<input type="hidden" name="lang" value="fr">`, "Dernières formes seulement", "Unités de combat",
		`<span aria-hidden="true">7★</span><span class="sr-inline">7 étoiles</span><span class="sr-inline"> : </span></span><span class="chip-count">`)
}

// With a rating file: the tier (with its counts) and the rating bounds, the sort by rating,
// the tier on the cards and in the table; without a file, its parameters are ignored and the
// page is that of /units, byte-for-byte.
func TestUnitsPower(t *testing.T) {
	plain := newFixture(t, "en", nil)
	if a, b := plain.body("/units?tier=A&sort=power&pmin=50&pmax=90", 200), plain.body("/units", 200); a != b {
		t.Errorf("without rating: the rating parameters change the page")
	}
	f, _ := powerFixture(t, writePower(t, powerJSON), "", "")
	body := f.body("/units", 200)
	wants(t, "tier facet", body, `<span class="chip-group-label" id="f-tier">Tier</span>`,
		`name="tier" value="A"><span class="chip-face"><span class="chip-label">A<span class="sr-inline">: </span></span><span class="chip-count">1</span>`,
		`<label class="chip chip-zero"><input type="checkbox" name="tier" value="S">`, `name="pmin"`, `name="pmax"`,
		`<option value="power">Sort: power rating</option>`,
		`<span class="unit-card-rating">Power 71</span></p>`,
		`<p class="unit-card-power"><span class="tier-mark"><span class="visually-hidden">Tier </span>A</span></p>`)
	if got := cardNames(f.body("/units?tier=A&tier=C", 200)); strings.Join(got, "|") != "Vargas, Fire God|Vargas" {
		t.Errorf("tiers A and C: %v", got)
	}
	if got := cardNames(f.body("/units?pmin=50", 200)); strings.Join(got, "|") != "Vargas, Fire God" {
		t.Errorf("rating of 50: %v", got)
	}
	got := cardNames(f.body("/units?sort=power", 200))
	if len(got) != 7 || got[0] != "Vargas, Fire God" || got[1] != "Vargas" {
		t.Errorf("sort by rating: %v", got)
	}
	if got := cardNames(f.body("/units?sort=power&order=asc", 200)); got[0] != "Vargas" || got[1] != "Vargas, Fire God" {
		t.Errorf("sort by ascending rating: %v", got)
	}
	wants(t, "active filter", f.body("/units?pmin=20&pmax=80", 200), "Rating 20 to 80", `<details class="filters-more" open>`)
	wants(t, "table", f.body("/units?view=table&rarity=7", 200), `<td><span class="tier-mark">A</span></td>`, `<td class="num">71</td>`)
	wants(t, "unit page", f.body("/units/860217", 200), `<a class="more-link" href="/units?tier=A">`, "All tier A units")
}

// Numbered pages: the first, the neighbours of the current page, the last.
func TestUnitsPager(t *testing.T) {
	f := newFixture(t, "en", nil)
	c := &pageCtx{s: f.site, w: f.site.world(t.Context(), f.now), lang: "en", now: f.now, path: "/units"}
	labels := func(page, pages int) string {
		var out []string
		for _, p := range c.unitsPager(unitsQuery{Page: page, PMax: 100}, pages).Pages {
			switch {
			case p.Gap:
				out = append(out, "…")
			case p.Current:
				out = append(out, "["+p.Label+"]")
			default:
				out = append(out, p.Label)
			}
		}
		return strings.Join(out, " ")
	}
	for _, x := range []struct {
		page, pages int
		want        string
	}{{1, 2, "[1] 2"}, {1, 55, "[1] 2 3 … 55"}, {6, 55, "1 … 4 5 [6] 7 8 … 55"}, {4, 55, "1 2 3 [4] 5 6 … 55"}, {55, 55, "1 … 53 54 [55]"}} {
		if got := labels(x.page, x.pages); got != x.want {
			t.Errorf("page %d of %d: %s, want %s", x.page, x.pages, got, x.want)
		}
	}
}

// The comparison: two to four units, adding by a search (redirect), the rejections.
func TestCompare(t *testing.T) {
	f := newFixture(t, "en", nil)
	wants(t, "empty", f.body("/units/compare", 200), "Pick units to compare", `<input class="input" type="search" id="add" name="add"`)
	body := f.body("/units/compare?id=10017&id=860217", 200)
	wants(t, "two units", body, `<table class="table compare-table compare-2">`, `<a class="compare-unit" href="/units/10017">`,
		`<a class="compare-remove" href="/units/compare?id=860217">`, `<a class="compare-remove" href="/units/compare?id=10017">`,
		`<td class="num is-best"><span class="compare-value">7,000<span class="best-mark">`, `<td class="num"><span class="compare-value">4,000</span>`,
		`<p class="skill-name">Helios Vanguard</p>`, `<input type="hidden" name="id" value="10017"><input type="hidden" name="id" value="860217">`)
	// Duplicates, unknown, unnamed, malformed: discarded; four at most.
	if a, b := f.body("/units/compare?id=10017&id=10017&id=77&id=70017&id=abc&id=999&id=0010017", 200), f.body("/units/compare?id=10017", 200); a != b {
		t.Errorf("dropped identifiers: the page changes")
	}
	wants(t, "four at most", f.body("/units/compare?id=10017&id=860217&id=20017&id=30017&id=40017", 200),
		`compare-4`, "Four units at most", `name="add" maxlength="64" placeholder="Name or number" autocomplete="off" autocapitalize="none" autocorrect="off" spellcheck="false" enterkeyhint="go" disabled`)
	// Add: the best match that is not already there, then the canonical address.
	for target, want := range map[string]string{
		"/units/compare?id=10017&add=selena":          "/units/compare?id=10017&id=20017",
		"/units/compare?id=10017&add=vargas":          "/units/compare?id=10017&id=860217",
		"/units/compare?add=30017":                    "/units/compare?id=30017",
		"/units/compare?id=10017&add=lance&lang=fr":   "/units/compare?id=10017&id=30017&lang=fr",
		"/units/compare?id=10017&add=%20Lucius%20%20": "/units/compare?id=10017&id=50605",
	} {
		w := f.get(target)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, want 303 %q", target, w.Code, w.Header().Get("Location"), want)
		}
	}
	wants(t, "not found", f.body("/units/compare?id=10017&add=%3Cscript%3E", 200), "No unit matches “&lt;script&gt;”.")
	refuses(t, "not found", f.body("/units/compare?id=10017&add=%3Cscript%3E", 200), "<script>")
	// The list checkboxes lead here; the unit page too, and its evolution line.
	body = f.body("/units", 200)
	wants(t, "cases", body, `<form class="compare-bar" id="compare-form" method="get" action="/units/compare">`,
		`<label class="compare-pick"><input type="checkbox" name="pick" value="860217" form="compare-form"><span>Compare<span class="visually-hidden"> Vargas, Fire God</span></span></label>`)
	wants(t, "unit page", f.body("/units/10017", 200), `<a class="more-link" href="/units/compare?id=10017">`,
		`<a class="more-link" href="/units/compare?id=10017&amp;id=860217">`, `<a class="more-link" href="/units?element=fire&amp;rarity=5">`)
	refuses(t, "unit page without lineage", f.body("/units/20017", 200), "Compare its evolutions", "All tier")
}

// No broken link: each internal link of the site's pages (and of the pages they cite, one
// level further) answers 200.
func TestNoBrokenLinks(t *testing.T) {
	f, _ := powerFixture(t, writePower(t, powerJSON), "", "")
	hrefRe := regexp.MustCompile(`(?:href|src)="(/[^"]*)"`)
	seen := map[string]bool{}
	queue := []string{"/", "/week", "/calendar", "/gates", "/gates/16920", "/units", "/units?view=table&sort=atk", "/units?element=fire&kit=sbb&sort=power",
		"/units/860217", "/units/10017?lang=fr", "/units/compare?id=10017&id=860217", "/units/compare", "/news", "/status", "/units?page=2&sort=name",
		"/missions/1001", "/calendar?gate=16920", "/gates?q=vargas&price=gems", "/units?pick=10017&pick=860217&sort=number"}
	for depth := 0; depth < 2 && len(queue) > 0; depth++ {
		var next []string
		for _, target := range queue {
			if seen[target] {
				continue
			}
			seen[target] = true
			w := f.get(target)
			if w.Code != http.StatusOK {
				t.Errorf("%s: %d", target, w.Code)
				continue
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				continue
			}
			for _, m := range hrefRe.FindAllStringSubmatch(w.Body.String(), -1) {
				link := html.UnescapeString(m[1])
				if i := strings.IndexByte(link, '#'); i >= 0 {
					link = link[:i]
				}
				if link == "" || seen[link] || slices.Contains(next, link) {
					continue
				}
				u, err := url.Parse(link)
				if err != nil || !f.site.Match(u.Path) {
					t.Errorf("%s: link %q outside the site", target, link)
					continue
				}
				next = append(next, link)
			}
		}
		queue = next
	}
	if len(seen) < 60 {
		t.Errorf("only %d pages crawled", len(seen))
	}
}
