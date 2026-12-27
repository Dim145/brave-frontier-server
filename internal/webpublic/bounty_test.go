package webpublic

// Bounties: the page enabled and disabled, the states, the anchors, the text lists, the
// languages, the cache and the database reads, the automatic section.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/bounty"
	"bfserver/internal/web"
)

// bountyFixture is a site whose bounties page is enabled, on four hand-written bounties;
// reads counts the reads of the bounties, gaps those of the server's gaps.
type bountyFixture struct {
	*fixture
	notices []bounty.Notice
	reads   int
	gaps    int
	readErr error
}

func sampleNotices() []bounty.Notice {
	long := make([]string, 0, 40)
	for i := 1; i <= 40; i++ {
		long = append(long, "mission "+strconv.Itoa(1000+i))
	}
	return []bounty.Notice{
		{ID: 1, Code: "COMBAT-1", Category: "battles", Order: 1, State: bounty.StateWanted, Priority: bounty.PriorityHigh,
			EN: bounty.Text{Title: "Original battles of the quest map", What: "The **waves** of each quest.", Where: "Every quest.",
				Look: "- network captures\n- videos", Accept: "A capture of `MissionStart`.", Found: "192 missions."},
			FR:   bounty.Text{Title: "Combats d'origine de la carte", What: "Les **vagues** de chaque quête.", Look: "- des captures réseau"},
			List: strings.Join(long, "\n"), UpdatedAt: 100},
		{ID: 2, Code: "COMBAT-2", Category: "battles", Order: 2, State: bounty.StatePartial, Priority: bounty.PriorityMedium,
			EN:    bounty.Text{Title: "Dumps of 2014 <not> merged", What: "See the [guide](/p/guide)."},
			List:  "565\n666\t\tversion 2\t0 rows\n776",
			Links: []bounty.Link{{Label: "A public repository", URL: "https://example.org/dumps?a=1&b=2"}, {URL: "https://archive.example.net/x"}}, UpdatedAt: 100},
		{ID: 3, Code: "UNIT-1", Category: "units", Order: 3, State: bounty.StateFound, Priority: bounty.PriorityLow,
			FR: bounty.Text{Title: "Sprites des unités européennes", Found: "Tout est là."}, UpdatedAt: 100},
		{ID: 4, Code: "EFFECT-1", Category: "effects", Order: 4, State: bounty.StateWanted, Priority: bounty.PriorityMedium,
			EN: bounty.Text{Title: "Skill effects"}, UpdatedAt: 100},
	}
}

// newBountyFixture returns the page enabled (bounty.enabled at "true" in the site's
// language); auto: the automatic section too.
func newBountyFixture(t *testing.T, lang string, auto bool, gaps *Gaps) *bountyFixture {
	t.Helper()
	b := &bountyFixture{notices: sampleNotices()}
	b.fixture = newFixture(t, lang, func(c *Config) {
		c.Bounties = func(context.Context) ([]bounty.Notice, error) {
			b.reads++
			return b.notices, b.readErr
		}
		if gaps != nil {
			c.Gaps = func() Gaps {
				b.gaps++
				return *gaps
			}
		}
	})
	b.stored = []StoredText{{Key: keyBounty, Lang: lang, Body: "true"}}
	if auto {
		b.stored = append(b.stored, StoredText{Key: keyBountyAuto, Lang: lang, Body: "true"})
	}
	return b
}

// Disabled (the default): neither the page nor its lists are paths of the site, no link
// leads there, the bounties are not read.
func TestBountyOff(t *testing.T) {
	b := newBountyFixture(t, "en", false, &Gaps{})
	b.stored = nil
	for _, path := range []string{"/bounty", "/bounty/", "/bounty/lists/combat-1.txt", "/bounty/lists/auto-files.txt", "/bountyx", "/b", "/bo"} {
		if b.site.Match(path) {
			t.Errorf("Match(%q): the page is switched off", path)
		}
	}
	for _, path := range []string{"/", "/week", "/gates", "/status", "/?lang=fr"} {
		refuses(t, path, b.body(path, 200), "/bounty", "Bounty hunting", "Avis de recherche")
	}
	if b.reads != 0 || b.gaps != 0 {
		t.Fatalf("page switched off: %d notice reads, %d gap reads", b.reads, b.gaps)
	}
	// The value of a language other than that of the site does not count (like site.indexing).
	b.stored = []StoredText{{Key: keyBounty, Lang: "fr", Body: "true"}}
	b.site.Invalidate()
	if b.site.Match("/bounty") {
		t.Error("the French value enabled an English site")
	}
	// A value other than "true" does not enable it.
	b.stored = []StoredText{{Key: keyBounty, Lang: "en", Body: "oui"}}
	b.site.Invalidate()
	if b.site.Match("/bounty") {
		t.Error("\"oui\" enabled the page")
	}
}

func TestBountyMatch(t *testing.T) {
	b := newBountyFixture(t, "en", true, &Gaps{})
	for path, want := range map[string]bool{
		"/bounty": true, "/bounty/lists/combat-1.txt": true, "/bounty/lists/zz-9999.txt": true, "/bounty/lists/auto-files.txt": true,
		"/bounty/lists/auto-missions.txt": true, "/bounty/lists/auto-units.txt": true,
		"/bounty/": true, "/Bounty": false, "/bounty/lists": false, "/bounty/lists/": false, "/bounty/lists/COMBAT-1.txt": false,
		"/bounty/lists/combat-1": false, "/bounty/lists/combat.txt": false, "/bounty/lists/../x.txt": false, "/bounty/lists/a/b-1.txt": false,
		"/bounty/lists/auto-other.txt": false, "/bounty/lists/combat-1.json": false, "/bounty/new": false, "/bountyhunting": false,
	} {
		if got := b.site.Match(path); got != want {
			t.Errorf("Match(%q) = %v", path, got)
		}
	}
}

// The page: categories and counters, states, anchors, fields, links, lists, "how to send"
// and "we already have", navigation.
func TestBountyPage(t *testing.T) {
	b := newBountyFixture(t, "en", false, nil)
	w := b.get("/bounty")
	body := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("/bounty: %d\n%s", w.Code, body)
	}
	h := w.Header()
	if h.Get("Content-Security-Policy") != web.CSPPublic || h.Get("X-Robots-Tag") != "noindex" || h.Get("Cache-Control") != "public, max-age=60" ||
		h.Get("Set-Cookie") != "" || !strings.HasPrefix(h.Get("ETag"), `W/"`) || h.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("headers %v", h)
	}
	if m := regexp.MustCompile(`<script>|<style|\sstyle="|\son[a-z]+="|<form|<input|type="file"`).FindString(strings.Replace(body, `<input type="checkbox" id="calm">`, "", 1)); m != "" {
		// The calm-motion switch of the header is the one control: a checkbox read by CSS only.
		t.Errorf("%q in the page: no inline style or script, no form (the site receives nothing)", m)
	}
	wants(t, "/bounty", body,
		// Title, navigation, footer.
		`<h1 class="plate-title gold-text">Bounty hunting</h1>`, `<a href="/bounty" aria-current="page">`, `<li class="nav-wide"><a href="/bounty"`,
		// Where the search stands: four bounties, two wanted, one partly found, one found.
		"4 notices", `class="seg seg-wanted"`, `class="seg seg-partial"`, `class="seg seg-found"`, "50% of the notices", "25% of the notices",
		// Categories, in order, with their counter.
		`id="cat-battles"`, "2 notices\u00a0· 2 still to find", `id="cat-units"`, `id="cat-effects"`, "1 notice\u00a0· 1 still to find",
		// The heading of the gauge: its two parts apart for a screen reader.
		`<span>Where the hunt stands</span> <strong>4 notices</strong>`,
		`href="#cat-battles"`, `href="#send"`,
		// A bounty: its anchor, its id, its state, its priority, its fields in restricted Markdown.
		`<article class="bounty-card is-wanted" id="combat-1" aria-labelledby="combat-1-title">`, `href="#combat-1"`, ">COMBAT-1</a>",
		`<span class="pill pill-wanted">`, "Wanted</span>", `<span class="bounty-priority is-high">High priority</span>`,
		"Original battles of the quest map", "<dt>What it is</dt>", "The <strong>waves</strong> of each quest.", "<dt>Where it is used</dt>",
		"<dt>What to look for</dt>", "<li>network captures</li>", "<dt>What we accept</dt>", "<code>MissionStart</code>", "<dt>Found so far</dt>",
		// A long list: its plain-text link, without its lines.
		`href="/bounty/lists/combat-1.txt"`, "Open the full list as plain text (40 lines)",
		// A short list: its lines in the page, and the link.
		`<ul class="bounty-lines" role="list"><li>565</li><li><span class="bounty-line-head">666</span> <span class="bounty-line-rest">version 2`+"\u00a0· "+`0 rows</span></li><li>776</li></ul>`, `href="/bounty/lists/combat-2.txt"`, "(3 lines)",
		// The other states, an escaped title, the source links.
		`class="bounty-card is-partial" id="combat-2"`, "Partly found</span>", "Dumps of 2014 &lt;not&gt; merged", "<dt>Sources</dt>",
		`<a href="https://example.org/dumps?a=1&amp;b=2" rel="noopener noreferrer">`, "A public repository", "archive.example.net",
		`class="bounty-card is-found" id="unit-1"`, "Found</span>", `<span class="bounty-priority">Low priority</span>`,
		// A bounty written only in French, on the English page: its text, marked with its language.
		`<h3 id="unit-1-title" class="bounty-title" lang="fr">Sprites des unités européennes</h3>`, `<dd class="prose" lang="fr"><p>Tout est là.</p>`,
		// An internal link of a text stays a link of the site.
		`<a href="/p/guide">guide</a>`,
		// How to send: the title of the catalog, for lack of a default text in this test set.
		`id="send"`, "How to send")
	// Without a text, "we already have" is not shown.
	refuses(t, "/bounty", body, "mission 1001", "Join our Discord", `id="auto"`, "<b>", "bounty.", `id="have"`, `href="#have"`)
	if n := strings.Count(body, "<h1"); n != 1 {
		t.Errorf("%d main headings", n)
	}
	if n := strings.Count(body, `class="bounty-card `); n != 4 {
		t.Errorf("%d notices", n)
	}
	// The order: the category, then the rank.
	order := []string{`id="combat-1"`, `id="combat-2"`, `id="unit-1"`, `id="effect-1"`}
	at := -1
	for _, id := range order {
		i := strings.Index(body, id)
		if i < at {
			t.Errorf("%s out of order", id)
		}
		at = i
	}
	// Each anchor is unique in the page.
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if ids[m[1]] {
			t.Errorf("duplicate id %q", m[1])
		}
		ids[m[1]] = true
	}
	// The site's Discord link, when it is given, is added to "how to send".
	b.stored = append(b.stored, StoredText{Key: keyDiscord, Lang: "en", Body: "https://discord.example/x"},
		StoredText{Key: keyBountyHowto, Lang: "en", Title: "Sending", Body: "Never send a **login**."},
		StoredText{Key: keyBountyIntro, Lang: "en", Title: "The hunt", Body: "We look for *old* files."},
		StoredText{Key: keyBountyHave, Lang: "en", Title: "Already here", Body: "- the last client"})
	b.site.Invalidate()
	wants(t, "edited texts", b.body("/bounty", 200), `<a class="btn btn-gold btn-game" href="https://discord.example/x" rel="noopener noreferrer">`,
		"Join our Discord", `<h2 id="send-title" class="section-title">Sending</h2>`, "Never send a <strong>login</strong>.",
		`<h1 class="plate-title gold-text">The hunt</h1>`, "We look for <em>old</em> files.", "<title>The hunt · ",
		`<section id="have" aria-labelledby="have-title">`, `<h2 id="have-title" class="section-title">Already here</h2>`, "<li>the last client</li>", `href="#have"`)
	// The other pages cite the page in their navigation and their footer.
	home := b.body("/", 200)
	wants(t, "home", home, `<li class="nav-wide"><a href="/bounty">`, `<li><a href="/bounty">Bounty hunting</a></li>`)
	refuses(t, "home", home, `href="/bounty" aria-current`)
}

// In French: the labels, the French texts, English as a fallback, the links that keep the
// language.
func TestBountyLanguage(t *testing.T) {
	b := newBountyFixture(t, "en", false, nil)
	body := b.body("/bounty?lang=fr", 200)
	wants(t, "/bounty?lang=fr", body, `<html lang="fr"`, `<h1 class="plate-title gold-text">Avis de recherche</h1>`,
		`<a href="/bounty?lang=fr" aria-current="page">`, "4 avis", "Recherché</span>", "Trouvé en partie</span>", "Trouvé</span>",
		"Priorité haute", "2 avis\u00a0· 2 encore à trouver", "Combats d&#39;origine de la carte", "<dt>Ce que c&#39;est</dt>", "Les <strong>vagues</strong> de chaque quête.",
		"<dt>Quoi chercher</dt>", "des captures réseau", "<dt>Liste complète</dt>", "Ouvrir la liste complète en texte brut (40 lignes)",
		// Without a French text: English, marked with its language; its internal links keep the
		// language of the page.
		`<h3 id="combat-2-title" class="bounty-title" lang="en">Dumps of 2014 &lt;not&gt; merged</h3>`, `<a href="/p/guide?lang=fr">guide</a>`,
		`<h3 id="unit-1-title" class="bounty-title">Sprites des unités européennes</h3>`,
		"Comment envoyer", `hreflang="en" href="/bounty"`, `hreflang="fr" href="/bounty?lang=fr"`,
		`href="/bounty/lists/combat-1.txt"`, "50\u202f% des avis")
	// The missing French field is not replaced by English: the bounty is written in both
	// languages.
	refuses(t, "/bounty?lang=fr", body, "Every quest.", "192 missions.", "Where it is used", "High priority")
	// Site in French by default: the French value of the switch counts, English goes through
	// ?lang=en.
	f := newBountyFixture(t, "fr", false, nil)
	wants(t, "French site", f.body("/bounty", 200), `<html lang="fr"`, "Avis de recherche", `href="/bounty?lang=en"`)
	wants(t, "French site, in English", f.body("/bounty?lang=en", 200), `<html lang="en"`, "Bounty hunting", `<a href="/bounty?lang=en" aria-current="page">`)
}

// A French bounty written with ordinary spaces: the French page shows the no-break spaces of
// French typography in its title, its fields, its list and its link labels, never inside a
// code span or a link address; the English page and the plain-text list keep the text as
// written.
func TestBountyFrenchSpaces(t *testing.T) {
	b := newBountyFixture(t, "en", false, nil)
	b.notices = []bounty.Notice{{ID: 1, Code: "COMBAT-1", Category: "battles", Order: 1, State: bounty.StateWanted, Priority: bounty.PriorityHigh,
		EN:   bounty.Text{Title: "Battles : where ?"},
		FR:   bounty.Text{Title: "Combats « perdus » : où ?", What: "Tapez `a : b` ; voir le [guide ?](/p/guide) !"},
		List: "Carte 1 : ok\nCarte 2 ?", Links: []bounty.Link{{Label: "Dépôt !", URL: "https://example.org/x?y=1"}}, UpdatedAt: 100}}
	body := b.body("/bounty?lang=fr", 200)
	wants(t, "/bounty?lang=fr", body,
		"Combats «\u202fperdus\u202f»\u00a0: où\u202f?",
		"Tapez <code>a : b</code>\u202f; voir le <a href=\"/p/guide?lang=fr\">guide\u202f?</a>\u202f!",
		"Carte 1\u00a0: ok", "Carte 2\u202f?", "Dépôt\u202f!", `href="https://example.org/x?y=1"`)
	refuses(t, "/bounty?lang=fr", body, "perdus » :", "Carte 2 ?")
	wants(t, "/bounty", b.body("/bounty", 200), "Battles : where ?")
	if got := b.body("/bounty/lists/combat-1.txt?lang=fr", 200); got != "Carte 1 : ok\nCarte 2 ?\n" {
		t.Errorf("plain-text list changed: %q", got)
	}
}

// A plain-text list: its type, its body, its fingerprint, the site's 404 page for an
// unknown or empty list.
func TestBountyList(t *testing.T) {
	b := newBountyFixture(t, "en", false, nil)
	w := b.get("/bounty/lists/combat-2.txt")
	if w.Code != 200 || w.Body.String() != "565\n666\t\tversion 2\t0 rows\n776\n" {
		t.Fatalf("list: %d %q", w.Code, w.Body.String())
	}
	h := w.Header()
	if h.Get("Content-Type") != "text/plain; charset=utf-8" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "public, max-age=60" ||
		h.Get("ETag") == "" || h.Get("Set-Cookie") != "" || h.Get("Content-Security-Policy") != web.CSPPublic {
		t.Errorf("headers %v", h)
	}
	etag := h.Get("ETag")
	if w := b.do(http.MethodGet, "/bounty/lists/combat-2.txt", map[string]string{"If-None-Match": etag}); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Errorf("If-None-Match: %d", w.Code)
	}
	if w := b.do(http.MethodHead, "/bounty/lists/combat-1.txt", nil); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("HEAD: %d, %d bytes", w.Code, w.Body.Len())
	}
	if w := b.do(http.MethodPost, "/bounty/lists/combat-1.txt", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
	if w := b.do(http.MethodPost, "/bounty", nil); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /bounty: %d", w.Code)
	}
	long := b.body("/bounty/lists/combat-1.txt", 200)
	if strings.Count(long, "\n") != 40 || !strings.HasPrefix(long, "mission 1001\n") {
		t.Errorf("long list: %d lines", strings.Count(long, "\n"))
	}
	// The language does not change a list; a list is kept only once.
	if fr := b.body("/bounty/lists/combat-1.txt?lang=fr", 200); fr != long {
		t.Error("the list depends on the language")
	}
	// A bounty without a list, an unknown bounty, an automatic list when the section is
	// disabled: the site's 404 page.
	for _, path := range []string{"/bounty/lists/effect-1.txt", "/bounty/lists/nope-1.txt", "/bounty/lists/auto-files.txt"} {
		w := b.get(path)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Page not found") || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

// Cache and reads: the bounties are read in one block, at most every 30 s, never per page;
// a change followed by Invalidate shows right away; a database that is down keeps the last
// known bounties.
func TestBountyCacheAndReads(t *testing.T) {
	b := newBountyFixture(t, "en", false, nil)
	paths := []string{"/bounty", "/bounty?lang=fr", "/bounty/lists/combat-1.txt", "/bounty/lists/combat-2.txt", "/", "/week", "/gates"}
	for round := 0; round < 3; round++ {
		for _, p := range paths {
			if w := b.get(p); w.Code != 200 {
				t.Fatalf("%s: %d", p, w.Code)
			}
		}
		b.now = b.now.Add(9 * time.Second)
	}
	if b.reads != 1 || b.texts != 1 {
		t.Fatalf("in 27 s and %d requests: %d notice reads, %d text reads (want 1 and 1)", 3*len(paths), b.reads, b.texts)
	}
	// The kept page is served without rendering: same fingerprint, 304.
	etag := b.get("/bounty").Header().Get("ETag")
	if w := b.do(http.MethodGet, "/bounty", map[string]string{"If-None-Match": etag}); w.Code != http.StatusNotModified {
		t.Errorf("If-None-Match: %d", w.Code)
	}
	// A changed bounty, without notifying the site: the kept page stays, the read waits 30 s.
	b.notices[3].State = bounty.StateFound
	b.notices[3].UpdatedAt = 200
	refuses(t, "before 30 s", b.body("/bounty", 200), `class="bounty-card is-found" id="effect-1"`)
	b.now = b.now.Add(5 * time.Second)
	after := b.body("/bounty", 200)
	wants(t, "after 32 s", after, `class="bounty-card is-found" id="effect-1"`, "2 notices\u00a0· 2 still to find")
	refuses(t, "after 32 s", after, "1 notice\u00a0· 1 still to find")
	if b.reads != 2 {
		t.Fatalf("after 32 s: %d notice reads", b.reads)
	}
	// The admin notifies the site (Invalidate): the change is served on the next request.
	b.notices = append(b.notices, bounty.Notice{ID: 9, Code: "ARCHIVE-1", Category: "tables", Order: 9, State: bounty.StateWanted,
		Priority: bounty.PriorityHigh, EN: bounty.Text{Title: "A lost archive"}, UpdatedAt: 300})
	b.site.Invalidate()
	wants(t, "after Invalidate", b.body("/bounty", 200), `id="archive-1"`, "A lost archive", "5 notices", `id="cat-tables"`)
	// Database down: the last known bounties are still served.
	b.readErr = errors.New("database unreachable")
	b.now = b.now.Add(31 * time.Second)
	wants(t, "database down", b.body("/bounty", 200), `id="archive-1"`, "5 notices")
	// The page disabled from the admin: it leaves the site, and its reading stops.
	b.readErr = nil
	b.stored = nil
	b.site.Invalidate()
	reads := b.reads
	if b.site.Match("/bounty") || b.site.Match("/bounty/lists/combat-1.txt") {
		t.Fatal("the switched-off page still answers")
	}
	refuses(t, "home, page switched off", b.body("/", 200), "/bounty")
	if b.reads != reads {
		t.Errorf("page switched off: %d notice read(s)", b.reads-reads)
	}
	// No bounty: the page says so, without a gauge.
	e := newBountyFixture(t, "en", false, nil)
	e.notices = nil
	empty := e.body("/bounty", 200)
	wants(t, "no notice", empty, "No notice right now.", "they may still help: see below how to send them.", `id="send"`)
	refuses(t, "no notice", empty, "rate-split", "bounty-card", `id="cat-`)
}

// The weight of the page: a hundred well-filled bounties fit the budget of a site page.
func TestBountyBudget(t *testing.T) {
	b := newBountyFixture(t, "en", true, &Gaps{Misses: map[string]int{"/content/unit/img/a.png": 1}, Missions: 10})
	b.notices = nil
	text := strings.Repeat("Network captures of the game, made while the official servers were running. ", 6)
	for i := 1; i <= 100; i++ {
		b.notices = append(b.notices, bounty.Notice{ID: int64(i), Code: "COMBAT-" + strconv.Itoa(i), Category: bounty.Categories[i%len(bounty.Categories)].Key,
			Order: i, State: bounty.States[i%3], Priority: bounty.Priorities[i%3],
			EN:    bounty.Text{Title: "Notice " + strconv.Itoa(i), What: text, Where: text, Look: text, Accept: text, Found: text},
			List:  strings.Repeat("unit_cgg_710247.csv\n", 500),
			Links: []bounty.Link{{Label: "Source", URL: "https://example.org/" + strconv.Itoa(i)}}})
	}
	heaviest, weight := checkBudgets(t, b.site, []string{"/bounty", "/bounty?lang=fr"})
	t.Logf("a hundred notices: %s, %d compressed bytes (budget %d)", heaviest, weight, maxPageGzip)
}

// The automatic section: what the server knows of its gaps, its text lists, the filter of
// the paths coming from requests, and its own separate switch.
func TestBountyAuto(t *testing.T) {
	gaps := &Gaps{
		Misses: map[string]int{
			"/content/unit/img/unit_ills_thum_710247.png": 7, "/content/sam/bb_10017.sam": 2, "/mst/Ver21900_XkBhe70R.dat": 1,
			// None of this has the form of a game file: never published.
			"/content/<script>alert(1)</script>.png": 9, "/content/visit http://evil.example/now.png": 9, "/content/../../etc/passwd": 3,
			"/content/a/b/c/d/e/f/g/h.png": 1, "/content/noextension": 4, "/other/x.png": 5, "/content/.DS_Store": 2,
			"/content/" + strings.Repeat("a", 80) + ".png": 1, "/content/é.png": 1,
		},
		Missions: 3433, NoBattle: []GapMission{{ID: 8301402, Name: "Tower\tof Trials"}, {ID: 25600008, Name: "A lost quest"}},
		Units: 2600, ArtKnown: true, NoArt: []GapUnit{{ID: 710247, Name: "Htilit", Thumb: true, Full: true, Sprite: true}, {ID: 10202, Name: "Fencer", Sprite: true}},
	}
	b := newBountyFixture(t, "en", true, gaps)
	body := b.body("/bounty", 200)
	wants(t, "automatic section", body, `id="auto"`, `href="#auto"`, "What the server knows it lacks", "Files the game asked for", `<span class="stat-value">3</span>`,
		"missing from this server&#39;s files; 10 requests since it last started", `href="/bounty/lists/auto-files.txt"`,
		"Missions without a battle", `<span class="stat-value">2</span>`, "out of 3,433 missions in the game&#39;s table", `href="/bounty/lists/auto-missions.txt"`,
		"Units with a missing image", "out of 2,600 named units: 1 without a thumbnail, 1 without an illustration, 2 without a battle sprite",
		`href="/bounty/lists/auto-units.txt"`,
		// Each "List as plain text" link is named after its tile for a screen reader.
		`<span>List as plain text<span class="visually-hidden">: Files the game asked for</span></span>`)
	// No path coming from a request enters the HTML of the page.
	refuses(t, "automatic section", body, "unit_ills_thum_710247", "evil.example", "alert(1)", "passwd")
	files := b.get("/bounty/lists/auto-files.txt")
	if files.Code != 200 || files.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("auto-files: %d %s", files.Code, files.Header().Get("Content-Type"))
	}
	want := "# files the game asked for and this server does not have (path under the game's content root)\n" +
		"/content/sam/bb_10017.sam\n/content/unit/img/unit_ills_thum_710247.png\n/mst/Ver21900_XkBhe70R.dat\n"
	if files.Body.String() != want {
		t.Errorf("auto-files:\n%s", files.Body.String())
	}
	if got := b.body("/bounty/lists/auto-missions.txt", 200); !strings.HasSuffix(got, "\n8301402\tTower of Trials\n25600008\tA lost quest\n") {
		t.Errorf("auto-missions:\n%s", got)
	}
	if got := b.body("/bounty/lists/auto-units.txt", 200); !strings.HasSuffix(got, "\n710247\tHtilit\tthumb,full,sprite\n10202\tFencer\tsprite\n") {
		t.Errorf("auto-units:\n%s", got)
	}
	// The gaps are collected only at render time: a kept page or list does not ask again.
	n := b.gaps
	for i := 0; i < 5; i++ {
		b.get("/bounty")
		b.get("/bounty/lists/auto-files.txt")
		b.get("/")
	}
	if b.gaps != n {
		t.Errorf("cached pages: %d more gap read(s)", b.gaps-n)
	}
	if b.reads != 1 {
		t.Errorf("%d notice reads", b.reads)
	}
	// In French.
	wants(t, "automatic section, in French", b.body("/bounty?lang=fr", 200), "Ce que le serveur sait qu&#39;il lui manque", "Fichiers demandés par le jeu",
		"sur 3\u202f433 missions de la table du jeu", "Liste en texte brut")
	// Beyond the bound: the most requested are kept, and the page says so.
	many := map[string]int{}
	for i := 0; i < maxGapFiles+50; i++ {
		many["/content/sam/fx_"+strconv.Itoa(i)+".sam"] = 1 + i%3
	}
	gaps.Misses = many
	b.site.Invalidate()
	wants(t, "bound", b.body("/bounty", 200), `<span class="stat-value">over 2,000</span>`)
	if got := b.body("/bounty/lists/auto-files.txt", 200); strings.Count(got, "\n") != maxGapFiles+1 {
		t.Errorf("auto-files bounded: %d lines", strings.Count(got, "\n"))
	}
	// Extension X42: a file the server serves with a stand-in counts with the missing ones, the
	// tile says how many, and the text list names them apart, with their kind. A path that has
	// not the form of a game file, or a kind that is not a code, is never published.
	gaps.Misses = map[string]int{"/content/unit/img/unit_ills_thum_710247.png": 7, "/content/event/Listed_Twice.txt": 1}
	gaps.StandIns = []GapStandIn{{Path: "/content/event/2019_Winter_M02.txt", Kind: "empty-scene"}, {Path: "/content/dungeon/dungeon_battle_103100.jpg", Kind: "copy"},
		{Path: "/content/event/<b>.txt", Kind: "copy"}, {Path: "/content/event/odd_kind.txt", Kind: "<i>kind</i>"}, {Path: "/content/event/Listed_Twice.txt", Kind: "copy"}}
	b.site.Invalidate()
	body = b.body("/bounty", 200)
	wants(t, "stand-ins", body, `<span class="stat-value">4</span>`,
		"2 missing from this server&#39;s files (8 requests since it last started); 2 served by a stand-in, the original still wanted")
	refuses(t, "stand-ins", body, "2019_Winter_M02", "dungeon_battle_103100")
	want = "# files the game asked for and this server does not have (path under the game's content root)\n" +
		"/content/event/Listed_Twice.txt\n/content/unit/img/unit_ills_thum_710247.png\n" +
		"# files this server serves with a stand-in, the original is still wanted: path, kind of stand-in\n" +
		"/content/dungeon/dungeon_battle_103100.jpg\tcopy\n/content/event/2019_Winter_M02.txt\tempty-scene\n"
	if got := b.body("/bounty/lists/auto-files.txt", 200); got != want {
		t.Errorf("auto-files with stand-ins:\n%s", got)
	}
	wants(t, "stand-ins, in French", b.body("/bounty?lang=fr", 200), "2 servis par un remplaçant, l&#39;original reste recherché")
	// Stand-ins alone: nothing is missing, their originals are wanted.
	gaps.Misses, gaps.StandIns = map[string]int{}, gaps.StandIns[:2]
	b.site.Invalidate()
	wants(t, "stand-ins alone", b.body("/bounty", 200), `<span class="stat-value">2</span>`,
		"served by a stand-in (an empty scene, a filler image, a copy of another file): the original is still wanted", `href="/bounty/lists/auto-files.txt"`)
	if got := b.body("/bounty/lists/auto-files.txt", 200); !strings.HasPrefix(got, "# files this server serves with a stand-in") || strings.Count(got, "\n") != 3 {
		t.Errorf("auto-files, stand-ins alone:\n%s", got)
	}
	gaps.StandIns = nil
	// Nothing to list: the tile stays, without a link, and the list responds 404.
	gaps.Misses, gaps.NoBattle = map[string]int{}, nil
	b.site.Invalidate()
	body = b.body("/bounty", 200)
	wants(t, "nothing to list", body, "none missing since the server last started", `<span class="stat-value">0</span>`)
	refuses(t, "nothing to list", body, "auto-files.txt", "auto-missions.txt")
	if w := b.get("/bounty/lists/auto-files.txt"); w.Code != http.StatusNotFound {
		t.Errorf("empty list: %d", w.Code)
	}
	// The section's own switch: disabled, neither section nor lists, and no collection.
	b.stored = b.stored[:1]
	b.site.Invalidate()
	n = b.gaps
	refuses(t, "section switched off", b.body("/bounty", 200), `id="auto"`, "auto-units.txt", "What the server knows it lacks")
	if w := b.get("/bounty/lists/auto-units.txt"); w.Code != http.StatusNotFound {
		t.Errorf("automatic list, section switched off: %d", w.Code)
	}
	if b.gaps != n {
		t.Errorf("section switched off: %d gap read(s)", b.gaps-n)
	}
	// Without a record from the server (Config.Gaps nil): no section, even when enabled.
	g := newBountyFixture(t, "en", true, nil)
	refuses(t, "without a gap source", g.body("/bounty", 200), `id="auto"`)
}

// The filter of the requested and missing files.
func TestCleanMisses(t *testing.T) {
	files, requests, capped := cleanMisses(map[string]int{
		"/content/unit/img/unit_anime_10017.png": 3, "/content/_dlcbundle/X/x.png": 1, "/mst/Ver1_a.dat": 2, "/content/sound/bgm-01.mp3": 0,
		"/content/a b.png": 1, "/content/a%20b.png": 1, "/content/x.png?y=1": 1, "/content/x.toolongext": 1, "content/x.png": 1, "/content//x.png": 1,
		"/content/x/.hidden.png": 1, "/content/x.": 1, "/content/\"x\".png": 1, "/content/x.png\n/content/y.png": 1,
	})
	var got []string
	for _, f := range files {
		got = append(got, f.path)
	}
	want := []string{"/content/_dlcbundle/X/x.png", "/content/unit/img/unit_anime_10017.png", "/mst/Ver1_a.dat"}
	if strings.Join(got, " ") != strings.Join(want, " ") || requests != 6 || capped {
		t.Errorf("cleanMisses = %v, %d requests, bounded %v", got, requests, capped)
	}
}

// The gauge of the states: the shares follow the numbers, an empty share is not drawn.
func TestBountySplit(t *testing.T) {
	b := newBountyFixture(t, "en", false, nil)
	c := &pageCtx{s: b.site, w: b.site.world(context.Background(), b.now), lang: "en", now: b.now}
	v := c.bountySplit(map[string]int{bounty.StateWanted: 3, bounty.StateFound: 1}, 4)
	if len(v.Segs) != 2 || v.Segs[0].Class != "wanted" || v.Segs[1].Class != "found" || len(v.Legend) != 3 {
		t.Fatalf("gauge: %+v", v)
	}
	if v.Legend[0].Value != "3" || v.Legend[1].Value != "0" || v.Legend[1].Units != "0% of the notices" || v.Legend[2].Units != "25% of the notices" {
		t.Errorf("legend: %+v", v.Legend)
	}
	if v.Segs[0].X != "0.0" || v.Segs[0].W != "747.0" || v.Segs[1].X != "751.0" || v.Segs[1].W != "249.0" {
		t.Errorf("parts: %+v", v.Segs)
	}
}

// A line of a short list: its tab-separated cells read as a head and the rest, joined by the
// no-break dot; a line without a tab stays whole.
func TestBountyLine(t *testing.T) {
	for line, want := range map[string]bountyLineView{
		"F_X_MST\tversion 2\t0 rows": {Head: "F_X_MST", Rest: "version 2\u00a0· 0 rows"},
		"mission 1001":               {Head: "mission 1001"},
		"a\t\t b \t":                 {Head: "a", Rest: "b"},
		"\t":                         {Head: ""},
		" lone\t":                    {Head: "lone"},
	} {
		if got := bountyLine(line); got != want {
			t.Errorf("bountyLine(%q) = %+v, want %+v", line, got, want)
		}
	}
}
