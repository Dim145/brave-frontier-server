package webpublic

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

// Home page: the name and the editable texts, the server status, the week in summary, the
// announcements, how to play.
func TestHome(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	body := f.body("/", 200)
	wants(t, "home", body,
		// The name comes from the text site.name; the "private server" mention goes under the logo.
		`<h1 id="hero-title" class="hero-title gold-text">Brave Frontier</h1>`, `<small>Private server</small>`, "<title>Brave Frontier</title>",
		`<p class="hero-kicker">Welcome back, Summoner</p>`, "A fan server for the Global client.",
		`<div class="hero-text"><p>The towers of Grand Gaia are <strong>open</strong> again.</p>`,
		`<a class="btn btn-red btn-game btn-lg btn-cta" href="#how">How to play</a>`,
		`href="/status"`, "<strong>Online</strong>", "<span>1,234 summoners</span>", "<span>283 active in 24 h</span>",
		// This week.
		"Week of 9 – 16 November 2026", "Weekly reset in", `data-countdown="2026-11-16T08:00:00Z">4d 20h 49m</time>`,
		`<time datetime="2026-11-16T08:00:00Z" data-local data-offset="-28800">Mon 16 Nov, 00:00 -08</time>`, `stroke-dasharray="113.6 163.4"`,
		`<li class="gate-card is-featured">`, `<div class="gate-stage light-7" aria-hidden="true">`,
		`<img class="cast-near" src="/img/unit/10017.png" alt="" width="102" height="102" loading="lazy" decoding="async"><img class="cast-lead" src="/img/unit/860217.png"`,
		`<h3 class="gate-title"><a href="/gates/16920">Uprising</a></h3>`, "<span>5 gems</span>", "<span>3 units</span>",
		`<p class="gate-names">Vargas, Fire God, Vargas, Mystery</p>`, "12.5%", "37.5%", `<span class="visually-hidden">7 stars</span>`,
		`<a href="/week#event">Gods</a>`, "Token: God Token. Paying missions: 1. Bazaar offers: 2.",
		`<a href="/week#vortex">Metal Parade</a>`, "Every day: Temple.", `<a href="/week#next">VA4 Thunder</a>`, "Featured event: Summer (Sun Coin).",
		`href="/week">See the whole week`, `href="/calendar"><span>Full calendar</span>`,
		// Announcements: escaped title, summary as text.
		`<a href="/news#post-7">Maintenance &lt;b&gt;</a>`, "<p>The server stops for 30 minutes &amp; restarts.</p>",
		`datetime="2026-11-09"><span class="news-day">09</span><span class="news-month">Nov</span>`, `href="/news"><span>All news</span>`,
		// How to play: the numbered list of the editable text.
		`<div class="howto"><ol>`, `<li>Install the patched client: the <a href="/p/guide">install guide</a> has the steps.</li>`,
		`<a class="btn btn-gold btn-game" href="/p/guide">Install guide</a>`, `<a class="more-link" href="/p/transfer"><span>Account transfer</span>`,
		`<p class="section-more more-row more-row-center">`,
		// Footer.
		"Unofficial fan server, not affiliated with gumi or Alim.", `<a href="/p/guide">Install guide</a>`, `<a href="/p/terms">Terms of use</a>`, `<a href="/p/credits">Credits</a>`,
		"Server version abc1234", `aria-current="page">`)
	refuses(t, "home", body, "Discord", "Source code", "0★", "banner_16920", "Get the patched app", "/p/contact")

	// Links and texts entered by the operator; an address that is not http(s) is ignored.
	f.stored = []StoredText{
		{Key: "site.name", Lang: "en", Body: "Gaia Reborn"},
		{Key: "site.tagline", Lang: "en", Body: "Back to <Elgaia>."},
		{Key: "site.discord_url", Lang: "en", Body: "https://discord.gg/abc"},
		{Key: "site.source_url", Lang: "en", Body: "javascript:alert(1)"},
		{Key: "home.howto", Lang: "en", Title: "Join us", Body: "Read the [guide](/p/guide).\n\n1. One.\n2. Two."},
		{Key: "page.guide", Lang: "en", Title: "Install guide", Body: "Steps."},
		{Key: "page.contact", Lang: "en", Title: "Contact us", Body: "Game only."},
	}
	f.site.Invalidate()
	body = f.body("/", 200)
	wants(t, "edited home", body, `gold-text">Gaia Reborn</h1>`, "<title>Gaia Reborn</title>", "Back to &lt;Elgaia&gt;.", `<small>Private server</small>`,
		`<a class="btn btn-ghost btn-lg" href="https://discord.gg/abc" rel="noopener noreferrer">`, "Join the Discord",
		`<a href="https://discord.gg/abc" rel="noopener noreferrer">Discord</a>`, `class="section-title">Join us</h2>`,
		`<a href="/p/guide">guide</a>`, "<li>One.</li>", `<a href="/p/guide">Install guide</a>`,
		// Discord is only mentioned under the steps because its address is set.
		`<a class="more-link" href="https://discord.gg/abc" rel="noopener noreferrer">`, "<span>Questions? Ask on our Discord</span>")
	refuses(t, "edited home", body, "javascript:", "Source code", "Contact us")
	f.stored = append(f.stored, StoredText{Key: "site.source_url", Lang: "en", Body: "https://git.example.com/bf"})
	f.site.Invalidate()
	wants(t, "source code", f.body("/week", 200), `<a href="https://git.example.com/bf" rel="noopener noreferrer">Source code</a>`)

	// In French: the language's default texts, numbers and percentages in French style.
	fr := f.body("/?lang=fr", 200)
	wants(t, "home (fr)", fr, `gold-text">Brave Frontier</h1>`, "<small>Serveur privé</small>", "Bon retour, invocateur", "Semaine du 9 au 16 novembre 2026",
		"4 j 20 h 49 min", "lun. 16 nov., 00:00 -08", "<span>5 gemmes</span>", "<span>3 unités</span>", "12,5 %", "1 234 invocateurs", "283 actifs sur 24 h",
		`<span class="visually-hidden">7 étoiles</span>`, "Vedette", "Jeton : God Token. Missions qui paient : 1. Offres du Bazar : 2.",
		// The internal links of an editable text keep the language.
		`<li>Installez le client modifié : le <a href="/p/guide?lang=fr">guide d&#39;installation</a> donne les étapes.</li>`,
		`href="/p/guide?lang=fr">Guide d&#39;installation</a>`, `href="/p/transfer?lang=fr"><span>Transfert de compte</span>`, `<span>Semaine</span>`, "nov.</span>")
	refuses(t, "home (fr)", fr, "Discord")
}

// This week: featured gates and event, Vortex over seven days, clocks, what comes next.
func TestWeek(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	body := f.body("/week", 200)
	wants(t, "week", body, `gold-text">This week</h1>`, "9 – 16 November 2026. Featured gates and the featured event change every Monday at midnight, server time.",
		`<div class="seal seal-lg">`, `<a href="#gates">`, `<a href="/calendar">`, "Until Mon 16 Nov, 00:00 -08",
		`<h3 class="gate-title"><a href="/gates/16920">Uprising</a></h3>`, ">Featured</p>",
		// Featured event.
		`class="section-title">Gods</h2>`, "pays its token, the <strong>God Token</strong>, and opens its Bazaar",
		`<caption id="payout-caption" class="visually-hidden">God Token paid by each mission</caption>`,
		`<tr><th scope="row">Leaving Home</th><td class="num">3</td><td class="num"><strong>10</strong></td><td>every clear</td></tr>`,
		`<span class="count">2 offers</span>`, `<span class="offer-name">Vargas</span><span class="offer-price">2,000<span class="visually-hidden"> God Token</span></span><span class="offer-limit">×1</span>`,
		`<span class="offer-name">Cure</span>`, "Prices are in the token of the event (God Token).",
		// Vortex: Wednesday is today.
		"The day changes at midnight, server time (-08).", `<th scope="col" class="is-today">Wed<span class="visually-hidden"> (today)</span></th>`,
		`<tr><th scope="row">Metal Parade</th><td class="off">`, `<tr><th scope="row">Jewel Parade</th>`, `<td class="on is-today">`,
		`<ul class="tag-list"><li>Temple</li></ul>`,
		// Clocks.
		">Weekly</p>", ">Daily</p>", ">Vortex day</p>", ">6★ selector</p>", ">Frontier Hunter cycle</p>", ">Colosseum season</p>", "November 2026",
		// Resets: daily tasks, Vortex (test time zone), 6★ selector (Friday at midnight, server
		// time zone: 08:00 UTC in the C++ server's).
		`data-countdown="2026-11-12T08:00:00Z">20h 49m</time>`, `data-countdown="2026-11-12T00:00:00Z"`, `data-countdown="2026-11-13T08:00:00Z"`,
		`<a class="unit-row-name" href="/units/50605">Lucius</a>`,
		// Next week.
		"From Mon 16 Nov, 00:00 -08", "Featured event: <strong>Summer</strong> (<strong>Sun Coin</strong>).",
		`<p class="gate-flag gate-flag-next">`, "From Mon 16 Nov</p>", `<a href="/gates/11300">VA4 Thunder</a>`, `href="/calendar"><span>Full calendar</span>`)
	if n := strings.Count(body, `<td class="on`); n != 2 {
		t.Errorf("%d open slots in the Vortex", n)
	}
	fr := f.body("/week?lang=fr", 200)
	wants(t, "week (fr)", fr, `gold-text">Cette semaine</h1>`, "9 au 16 novembre 2026", "à chaque victoire", "mer.<span", "Jusqu&#39;au lun. 16 nov., 00:00 -08",
		"Dès le lun. 16 nov.", "×1")
}

// The daily tasks on /week: the day's rotation, the midnight reset (08:00 UTC in the C++
// server's time zone), without reading the database; the next day, other tasks.
func TestWeekDailyTasks(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	body := f.body("/week", 200)
	wants(t, "daily tasks", body, `<a href="#daily">`, `id="daily-title" class="section-title">Daily tasks</h2>`, "Until Thu 12 Nov, 00:00 -08",
		"Three tasks a day, the same for everyone.", `Today&#39;s tasks <span class="count">3 tasks</span>`,
		`<p class="task-name">Quest Explorer</p><p class="task-desc">Complete 3 Missions</p><p class="task-desc task-note">The game picks two areas for each player, among those already cleared.</p>`,
		`<p class="task-name">Vortex Venturer</p><p class="task-desc">Complete 1 Mission within the Vortex</p></div><p class="task-points">25 Brave Points</p>`,
		`<p class="task-name">Power &lt;Up&gt;</p>`, "1,500 Brave Points", "All of them done: 10 more Brave Points.",
		">New tasks</p>", "The tasks change every day at midnight, server time.")
	refuses(t, "daily tasks", body, "Arena Victory", "No daily task")
	if n := strings.Count(body, `<p class="task-name">`); n != 3 {
		t.Errorf("%d tasks", n)
	}
	// Page order: Vortex, daily tasks, resets.
	if v, d, r := strings.Index(body, `id="vortex"`), strings.Index(body, `id="daily"`), strings.Index(body, `id="resets"`); !(v < d && d < r) {
		t.Errorf("order of the sections: %d %d %d", v, d, r)
	}
	fr := f.body("/week?lang=fr", 200)
	wants(t, "daily tasks (fr)", fr, `class="section-title">Tâches du jour</h2>`, `Tâches d&#39;aujourd&#39;hui <span class="count">3 tâches</span>`,
		"Quest Explorer", "Le jeu choisit deux zones pour chaque joueur", "1\u202f500 Brave Points", "Toutes finies : 10 Brave Points de plus.",
		">Nouvelles tâches</p>", "Jusqu&#39;au jeu. 12 nov., 00:00 -08")
	// No request per page: the status is not read, the texts were read once.
	if f.status != 0 || f.texts != 1 {
		t.Errorf("database reads: status %d, texts %d", f.status, f.texts)
	}

	// The next day, past 08:00 UTC: the kept page is redone, with the day's tasks.
	f.now = time.Date(2026, 11, 12, 8, 0, 1, 0, time.UTC)
	next := f.body("/week", 200)
	wants(t, "next day's tasks", next, `<p class="task-name">Arena Victory</p>`, `<span class="count">2 tasks</span>`, "Until Fri 13 Nov, 00:00 -08")
	refuses(t, "next day's tasks", next, "Quest Explorer", "The game picks two areas")

	// Without a task table: the page says so.
	catalog.SetDailyTables(func() catalog.DailyTables { return catalog.DailyTables{} })
	f.site.Invalidate()
	wants(t, "without tasks", f.body("/week", 200), "No daily task is offered today.")
}

// All gates, by state; a gate without a pool is not there.
func TestGates(t *testing.T) {
	f := newFixture(t, "en", nil)
	body := f.body("/gates", 200)
	wants(t, "gates", body, `gold-text">Gates</h1>`, `<a href="#featured">`, `<a href="#open">`, `<a href="#rotation">`,
		`id="featured-title" class="section-title">Featured this week</h2>`, `id="open-title" class="section-title">Always open</h2>`,
		`id="rotation-title" class="section-title">In rotation</h2>`,
		"<span>200 honor points</span>", "<span>1 unit</span>", "Back on Mon 16 Nov</p>")
	// What the game hides (off the rail and the rotation) is not listed.
	refuses(t, "gates", body, "Empty Gate", "Other gates", `href="#other"`, "Ticket Gate")
	section := func(id string) string {
		i := strings.Index(body, `<section class="section gate-group" id="`+id+`"`)
		if i < 0 {
			t.Fatalf("group %s missing", id)
		}
		rest := body[i+1:]
		if j := strings.Index(rest, `<section class="section gate-group"`); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	for id, titles := range map[string][]string{"featured": {"Uprising"}, "open": {"Rare Summon", "Honor Summon"}, "rotation": {"VA4 Thunder"}} {
		s := section(id)
		if n := strings.Count(s, `<li class="gate-card`); n != len(titles) {
			t.Errorf("group %s: %d cards", id, n)
		}
		wants(t, "group "+id, s, titles...)
	}
}

// A gate: price, state, rates by rarity, each unit and its chance.
func TestGate(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	body := f.body("/gates/16920", 200)
	wants(t, "featured gate", body, "<title>Uprising · Brave Frontier</title>",
		`<li><a href="/">Home</a></li><li><a href="/gates">Gates</a></li><li aria-current="page">Uprising</li>`,
		`<p class="eyebrow">Summon gate · Featured</p>`, `<h1 id="gate-title" class="gate-name">Uprising</h1>`,
		`<p class="gate-note">Rates up for heroes!</p>`, "<strong>5</strong> gems per summon", "<strong>3</strong> units",
		`<span class="pill pill-gold">`, "Featured this week</span>", `Ends in <strong><time class="countdown"`,
		// The scene: five figures at most, without lazy loading.
		`<img class="cast-near" src="/img/unit/10017.png" alt="" width="102" height="102" decoding="async">`,
		// Segmented gauge and legend.
		`<rect class="seg seg-7" x="0.0" width="124.0" height="16"/>`, `<rect class="seg seg-gold" x="128.0" width="372.0" height="16"/>`,
		`<rect class="seg seg-silver2" x="504.0" width="496.0" height="16"/>`,
		`<strong class="rate-legend-value">12.5%</strong><span class="rate-legend-units">1 unit</span>`, `<span class="visually-hidden">Unknown rarity</span>`,
		// Groups by rarity.
		`<a href="#r7">`, `<section class="rarity-group" id="r7" aria-labelledby="r7-title">`, `<header class="rarity-head light-7">`,
		`<p class="rarity-count">1 unit · 12.50% each</p>`, `<span class="visually-hidden">Total for this rarity </span><strong>37.5%</strong>`,
		`<img class="thumb" src="/img/unit/860217.png" alt="" width="102" height="102" loading="lazy" decoding="async">`,
		`<a class="unit-row-name" href="/units/860217">Vargas, Fire God</a>`, `<span class="el-mark el-fire" aria-hidden="true"></span>Fire</span>`,
		`<span class="unit-row-chance">12.50%</span>`, `<span class="unit-row-chance">50.00%</span>`,
		// A unit missing from unit_mst: named, without a unit page or thumbnail.
		`<span class="thumb thumb-fallback el-none" aria-hidden="true">`, `<span class="unit-row-name">Mystery</span>`)
	refuses(t, "featured gate", body, "featured_until", "7★ Vargas", "<b>heroes</b>", "/units/99999")

	body = f.body("/gates/2000", 200)
	wants(t, "fixed gate", body, `<span class="pill pill-active">`, "Open now</span>", "Always open: it does not rotate.",
		`<a class="unit-row-name" href="/units/20017">Selena &lt;b&gt;</a>`, `<p class="rarity-count">1 unit · 50.00% each</p>`, `id="r4"`, `id="r3"`, `id="r5"`,
		// A pull name left as a translation key: the unit_mst name in its place.
		`<a class="unit-row-name" href="/units/60017">Magress</a>`,
		`<p class="eyebrow">Summon gate</p>`)
	if i, j, k := strings.Index(body, `id="r5"`), strings.Index(body, `id="r4"`), strings.Index(body, `id="r3"`); !(i < j && j < k) {
		t.Error("rarities out of order")
	}
	wants(t, "honor gate", f.body("/gates/1000", 200), "<strong>200</strong> honor points per summon", "1 unit</span>", "100.00%")
	wants(t, "rotating gate", f.body("/gates/11300", 200), `<span class="pill pill-info">`, "In rotation</span>",
		`Back on <time datetime="2026-11-16T08:00:00Z" data-local data-offset="-28800">Mon 16 Nov, 00:00 -08</time>`, `class="gate-stage light-omni"`, `<span class="rarity rarity-omni">Omni</span>`)
	wants(t, "gate not listed: not found", f.body("/gates/3000", 404), "Page not found")
	empty := f.body("/gates/4000", 200)
	wants(t, "empty gate", empty, "Closed</span>", "This gate has no unit to summon right now.")
	refuses(t, "empty gate", empty, "pool-title", "rate-split")
	wants(t, "unknown gate", f.body("/gates/999", 404), "Page not found", `href="/">Back to the home page</a>`)

	// The tutorial gate: the game removes it from the rail once the tutorial is done;
	// the site does not list it, its page answers 404, it is the source of no unit.
	tut := newFixture(t, "en", func(c *Config) {
		src := (&fixture{}).sources()
		src.TutorialGate = 2000
		snap := catalog.Build(src)
		c.Catalog = func() *catalog.Snapshot { return snap }
	})
	wants(t, "tutorial gate: not found", tut.body("/gates/2000", 404), "Page not found")
	list := tut.body("/gates", 200)
	refuses(t, "list, tutorial gate", list, `href="/gates/2000"`, "Rare Summon")
	wants(t, "list, tutorial gate", list, `href="/gates/1000"`, `href="/gates/16920"`)
	refuses(t, "unit page, tutorial gate", tut.body("/units/30017", 200), `href="/gates/2000"`)

	// A window of rules.json closes the fixed gate: the game hides its tile, the site hides it
	// too (neither page nor card in the list).
	open := f.now.Add(72 * time.Hour).Unix()
	f.rules = []forge.ScheduleRule{{ID: "pause", Open: &open, Message: "Back <soon>.", Targets: forge.Targets{Gates: []int32{2000}}}}
	f.now = f.now.Add(time.Second)
	wants(t, "closed gate: not found", f.body("/gates/2000", 404), "Page not found")
	refuses(t, "list, closed gate", f.body("/gates", 200), "Rare Summon", "gate-flag-closed")
	// A unit that is only in closed gates is no longer "summonable".
	if strings.Contains(f.body("/units?where=summon", 200), "Magress") {
		t.Error("unit of a closed gate still summonable")
	}
}

// Where to get it, outside gates and Bazaar: the missions where the unit is captured and the
// rewards, read from the catalog index; what the game hides is not there.
func TestUnitCapturesAndRewards(t *testing.T) {
	f := newFixture(t, "en", nil)
	// Magress: a gate, and two missions; the best chance first (the Vortex, open on Wednesday).
	body := f.body("/units/60017", 200)
	wants(t, "captures", body, "Chance for one summon, price at the Bazaar, chance of capture for one encounter.",
		`<a class="source-gate" href="/gates/2000">Rare Summon</a>`, `Capture in a mission</h3>`,
		`<a class="source-gate" href="/missions/9100">Metal Slimes</a>`, `<span class="source-form">Vortex, open today · Metal Parade · 10 energy</span>`, `<span class="source-chance">80%</span>`,
		`<a class="source-gate" href="/missions/1001">Leaving Home</a>`, `<span class="source-form">Mistral · Adventurer&#39;s Prairie · 3 energy</span>`, `<span class="source-chance">40%</span>`)
	refuses(t, "captures", body, "Rewards</h3>", "more mission")
	if i, j := strings.Index(body, "Metal Slimes"), strings.Index(body, `href="/missions/1001">Leaving Home`); i < 0 || j < i {
		t.Error("order of the captures")
	}
	if i, j := strings.Index(body, `href="/gates/2000"`), strings.Index(body, "Capture in a mission"); i < 0 || j < i {
		t.Error("the captures come after the gates")
	}
	// The gate, and each mission (batch 132b: its page).
	if strings.Count(body, `class="source-gate"`) != 3 {
		t.Errorf("source links: %d", strings.Count(body, `class="source-gate"`))
	}
	// Vargas, Fire God: its earlier form is captured.
	wants(t, "capture of an earlier form", f.body("/units/860217", 200), `<a class="source-gate" href="/missions/1001">Leaving Home</a>`,
		`<span class="source-form">as Vargas <span class="rarity rarity-gold">`, ` · Mistral · Adventurer&#39;s Prairie · 3 energy</span>`, `<span class="source-chance">15%</span>`)
	// Lucius: the first-clear reward, with no gate or Bazaar open.
	body = f.body("/units/50605", 200)
	wants(t, "mission reward", body, "Rewards</h3>", `<a class="source-gate" href="/missions/1001">Leaving Home</a>`,
		`<span class="source-form">first-clear reward · Mistral · Adventurer&#39;s Prairie · 3 energy</span>`, `<span class="source-chance">×1</span>`)
	// Lance: the Brave Points tiers; the login campaign is not running here.
	body = f.body("/units/30017", 200)
	wants(t, "Brave Points prizes", body, `<span class="source-name">Brave Points reward</span>`, `<span class="source-form">milestone at 650 Brave Points earned</span>`,
		`<span class="source-form">for 1,200 Brave Points</span>`, `<span class="source-chance">×3</span>`)
	refuses(t, "Brave Points prizes", body, "Login campaign", "of the campaign")
	fr := f.body("/units/60017?lang=fr", 200)
	wants(t, "captures (fr)", fr, "Capture en mission</h3>", "Vortex, ouvert aujourd&#39;hui · Metal Parade · 10 d&#39;énergie", "80\u202f%",
		"la chance de capture pour une rencontre")

	// The list: filters and labels.
	body = f.body("/units", 200)
	wants(t, "filters", body, `<input type="radio" name="where" value="capture">`, `<input type="radio" name="where" value="reward">`)
	names := func(target string) string {
		var out []string
		for _, part := range strings.Split(f.body(target, 200), `<h2 class="unit-card-name">`)[1:] {
			a := strings.Index(part, ">") + 1
			out = append(out, part[a:a+strings.Index(part[a:], "</a>")])
		}
		return strings.Join(out, "|")
	}
	if got := names("/units?where=capture"); got != "Vargas|Magress" {
		t.Errorf("to capture: %s", got)
	}
	if got := names("/units?where=reward"); got != "Lucius|Lance" {
		t.Errorf("as a reward: %s", got)
	}
	wants(t, "label", f.body("/units?where=reward", 200), `<input type="radio" name="where" value="reward" checked>`, "Reward</span>")
	// No database read for these pages.
	if f.status != 0 || f.texts != 1 {
		t.Errorf("database reads: status %d, texts %d", f.status, f.texts)
	}

	// On Thursday, the Wednesday dungeon is closed: said in plain words, and placed after what
	// is open.
	f.now = f.now.Add(24 * time.Hour)
	body = f.body("/units/60017", 200)
	wants(t, "Vortex closed", body, "Vortex, not open today · Metal Parade · 10 energy")
	if i, j := strings.Index(body, `href="/missions/1001">Leaving Home`), strings.Index(body, "Metal Slimes"); i < 0 || j < i {
		t.Error("order of the captures on Thursday")
	}
	// A window closes "Leaving Home": the game hides the mission, the site too (capture and
	// reward).
	f.closed[1001] = true
	f.site.Invalidate()
	refuses(t, "closed mission", f.body("/units/60017", 200), "Leaving Home")
	body = f.body("/units/50605", 200)
	refuses(t, "reward of a closed mission", body, "Leaving Home", "Rewards</h3>")
	if got := names("/units?where=reward"); got != "Lance" {
		t.Errorf("as a reward, closed mission: %s", got)
	}

	// Beyond six missions: the six best chances, and the count of the rest.
	catalog.SetObtainTables(func() catalog.ObtainTables {
		tables := f.obtainTables()
		tables.Captures = func() func(int32) []catalog.Capture {
			return func(mission int32) []catalog.Capture { return []catalog.Capture{{Unit: 60017, Percent: mission % 97}} }
		}
		return tables
	})
	g := newFixture(t, "en", func(c *Config) {
		src := f.sources()
		for i := int32(0); i < 9; i++ {
			src.Missions = append(src.Missions, packets.MissionMst{ID: packets.I32Str(2000 + i), NameKey: "Extra " + strconv.Itoa(int(i)), LandID: 1, AreaID: 100, DungeonID: 1000})
		}
		src.LoginCampaign = catalog.LoginCampaign{StartMs: wednesday.Add(-72 * time.Hour).UnixMilli(), TotalDays: 25, Days: 25}
		snap := catalog.Build(src)
		c.Catalog = func() *catalog.Snapshot { return snap }
	})
	catalog.SetObtainTables(func() catalog.ObtainTables {
		tables := g.obtainTables()
		tables.Captures = func() func(int32) []catalog.Capture {
			return func(mission int32) []catalog.Capture { return []catalog.Capture{{Unit: 60017, Percent: mission % 97}} }
		}
		return tables
	})
	body = g.body("/units/60017", 200)
	wants(t, "more than six missions", body, "and 5 more missions")
	if n := strings.Count(body, `class="source-gate" href="/missions/`); n != 6 {
		t.Errorf("captures shown: %d", n)
	}
	// The login campaign running: its day is given.
	wants(t, "login campaign", g.body("/units/30017", 200), `<span class="source-name">Login campaign</span>`,
		`<span class="source-form">day 4 of the campaign</span>`, `<span class="source-chance">×2</span>`)
}

// Unit list: search, filters, sort, no script.
func TestUnits(t *testing.T) {
	f := newFixture(t, "en", nil)
	names := func(body string) []string {
		var out []string
		for _, part := range strings.Split(body, `<h2 class="unit-card-name">`)[1:] {
			a := strings.Index(part, ">") + 1
			out = append(out, part[a:a+strings.Index(part[a:], "</a>")])
		}
		return out
	}
	check := func(target string, want ...string) string {
		t.Helper()
		body := f.body(target, 200)
		if got := names(body); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %v, want %v", target, got, want)
		}
		return body
	}
	body := check("/units", "Eze", "Vargas, Fire God", "Lucius", "Vargas", "Selena &lt;b&gt;", "Magress", "Lance")
	wants(t, "list", body, `gold-text">Units</h1>`, "7 units, with their stats", `<search class="filters-wrap" aria-label="Filter units">`, `<form class="filters" method="get" action="/units">`,
		`<input class="input" type="search" id="q" name="q" value=""`, `<input type="checkbox" name="element" value="fire">`,
		`<input type="checkbox" name="rarity" value="8"><span class="chip-face">Omni<span class="chip-count"><span class="visually-hidden">: </span>1</span></span>`, `<input type="radio" name="where" value="" checked>`,
		`<option value="rarity" selected>Sort: rarity</option>`, `<button class="btn btn-blue" type="submit">`,
		`<p class="result-count" role="status"><strong>7</strong> units · showing <strong>1</strong> to <strong>7</strong></p>`,
		`<li class="unit-card edge-omni">`, `<a href="/units/860217">Vargas, Fire God</a>`, `<span class="visually-hidden">Summonable now in </span>1 gate</span>`,
		"2 gates</span>", `<img class="thumb" src="/img/unit/10017.png"`, "thumb-fallback el-thunder")
	refuses(t, "list", body, `name="lang"`, "pagination", `value="match"`)

	check("/units?rarity=7", "Vargas, Fire God")
	wants(t, "one unit", f.body("/units?rarity=7", 200), "<strong>1 unit</strong>", `<input type="checkbox" name="rarity" value="7" checked>`)
	check("/units?element=fire&element=dark", "Vargas, Fire God", "Vargas", "Magress")
	check("/units?rarity=8&rarity=6", "Eze", "Lucius")
	check("/units?where=bazaar", "Vargas")
	check("/units?where=summon", "Vargas, Fire God", "Vargas", "Selena &lt;b&gt;", "Magress", "Lance")
	check("/units?sort=name", "Eze", "Lance", "Lucius", "Magress", "Selena &lt;b&gt;", "Vargas", "Vargas, Fire God")
	check("/units?sort=def", "Lance", "Eze", "Vargas, Fire God", "Lucius", "Magress", "Selena &lt;b&gt;", "Vargas")
	check("/units?sort=cost&element=fire", "Vargas, Fire God", "Vargas")
	// Unknown or invalid parameters: ignored.
	check("/units?rarity=9&element=void&where=x&sort=drop&page=-3", "Eze", "Vargas, Fire God", "Lucius", "Vargas", "Selena &lt;b&gt;", "Magress", "Lance")

	// Search: by name (case- and accent-insensitive) or by id; relevance first.
	body = check("/units?q=VARGAS", "Vargas", "Vargas, Fire God")
	wants(t, "search", body, `name="q" value="VARGAS"`, `<option value="" selected>Sort: best match</option>`, `<a class="btn btn-link" href="/units">Reset</a>`)
	check("/units?q=860217", "Vargas, Fire God")
	check("/units?q=vargas&sort=rarity", "Vargas, Fire God", "Vargas")
	body = check("/units?q=%3Cscript%3E")
	wants(t, "empty search", body, "No unit matches", "Try another name, or remove a filter.", `value="&lt;script&gt;"`)
	refuses(t, "empty search", body, "<script>", "result-count")
	body = f.body("/units?where=bazaar&lang=fr", 200)
	wants(t, "list (fr)", body, `<input type="hidden" name="lang" value="fr">`, "<strong>1 unité</strong>", "Tri : rareté", "Bazar", `href="/units?lang=fr">Réinitialiser</a>`)
}

// Pagination: 48 units per page, the filters kept from one page to the next.
func TestUnitsPagination(t *testing.T) {
	src := catalog.Sources{Now: func() time.Time { return wednesday }}
	for i := 1; i <= 100; i++ {
		src.Units = append(src.Units, packets.UnitMst{ID: packets.I32Str(1000 + i), UnitName: "Unit " + strconv.Itoa(i), Rarity: packets.I32Str(1 + i%2), Element: 1})
	}
	snap := catalog.Build(src)
	f := newFixture(t, "en", func(c *Config) { c.Catalog = func() *catalog.Snapshot { return snap } })
	body := f.body("/units", 200)
	wants(t, "page 1", body, "<strong>100</strong> units · showing <strong>1</strong> to <strong>48</strong>", `<span class="pagination-text">Page 1 of 3</span>`,
		`<a class="btn btn-ghost btn-sm" href="/units?page=2" rel="next">`, `<span class="btn btn-ghost btn-sm" aria-disabled="true">`)
	if n := strings.Count(body, `<li class="unit-card`); n != 48 {
		t.Fatalf("%d cards", n)
	}
	body = f.body("/units?page=3&rarity=1&rarity=2&sort=name", 200)
	wants(t, "page 3", body, "showing <strong>97</strong> to <strong>100</strong>", `<span class="pagination-text">Page 3 of 3</span>`,
		`href="/units?page=2&amp;rarity=2&amp;rarity=1&amp;sort=name" rel="prev"`)
	if n := strings.Count(body, `<li class="unit-card`); n != 4 {
		t.Fatalf("%d cards on the last page", n)
	}
	// Beyond the last page: the last one.
	wants(t, "page 99", f.body("/units?page=99", 200), `<span class="pagination-text">Page 3 of 3</span>`)
	wants(t, "page 2 (fr)", f.body("/units?page=2&lang=fr", 200), "Page 2 sur 3", `href="/units?lang=fr" rel="prev"`, `href="/units?lang=fr&amp;page=3" rel="next"`)
}

// Unit page: stats on a robust scale, skills, evolution line, where to get it now.
func TestUnit(t *testing.T) {
	f := newFixture(t, "en", nil)
	body := f.body("/units/860217", 200)
	wants(t, "unit page", body, "<title>Vargas, Fire God · Brave Frontier</title>",
		`<li><a href="/units">Units</a></li><li aria-current="page">Vargas, Fire God</li>`, `<div class="unit-stage light-el-fire">`,
		`<img src="/img/unit/860217-full.png" alt="Vargas, Fire God, full illustration" width="640" height="480" loading="lazy" decoding="async">`,
		`<p class="eyebrow">Unit 860217</p>`, `<h1 id="unit-title" class="unit-name">Vargas, Fire God</h1>`,
		`<span class="stars-row stars-row-7" role="img" aria-label="7 stars">★★★★★★★</span>`, `<span class="element element-fire">`,
		"Cost <strong>30</strong>", "Max level <strong>120</strong>",
		// Gauges: measured at the 99th percentile (here the maximum, for lack of
		// samples), capped.
		`<dt>HP</dt><dd><span class="stat-num">7,000</span>`, `<rect class="fill" width="92.1" height="12"/>`, `<rect class="fill" width="21.0" height="12"/>`,
		"99th percentile of the 9 units of the game",
		// Where to get it: itself, then its earlier form, the Bazaar of the week.
		`<a class="source-gate" href="/gates/16920">Uprising</a>`, `<span class="source-form">featured until Mon 16 Nov</span>`, `<span class="source-chance">12.50%</span>`,
		`<span class="source-form">as Vargas <span class="rarity rarity-gold">`, ` · featured until Mon 16 Nov</span>`, `<span class="source-chance">37.50%</span>`,
		`<a class="source-gate" href="/week#event">Bazaar: Gods</a>`, " · open now · limit 1</span>", `<span class="source-chance">2,000 God Token</span>`,
		"Chance for one summon, price at the Bazaar, chance of capture for one encounter.",
		// Skills.
		`<p class="skill-kind">Leader Skill</p><h3 class="skill-name">Eidolon</h3><p class="skill-desc">50% boost</p>`,
		`<p class="skill-kind">Brave Burst</p><h3 class="skill-name">Ragna Break</h3><p class="skill-desc">15 combo Fire attack</p>`,
		"Super Brave Burst", "Ultimate Brave Burst", `<p class="skill-kind">Extra Skill</p><h3 class="skill-name">Heartfelt Flame</h3></li>`,
		// Evolution line and lore.
		`<p class="eyebrow">2 forms</p>`, `<a class="evo-step" href="/units/10017">`, `<span class="evo-step is-current" aria-current="true">`,
		`<blockquote class="lore-quote"><p>A swordsman of &lt;Agni&gt;.</p></blockquote>`)
	// Among what is open, the best chance first: here the earlier form.
	if i, j := strings.Index(body, `<span class="source-chance">37.50%</span>`), strings.Index(body, `<span class="source-chance">12.50%</span>`); i < 0 || i > j {
		t.Error("order of the sources")
	}

	// A unit without a table: no skill, no evolution line, no artwork; name escaped.
	body = f.body("/units/20017", 200)
	wants(t, "simple unit page", body, `class="unit-name">Selena &lt;b&gt;</h1>`, `<span class="unit-stage-fallback" aria-hidden="true">`, "This unit has no named skill.",
		`<a class="source-gate" href="/gates/2000">Rare Summon</a>`, `<span class="source-form">always open</span>`, `<div class="unit-stage light-el-water">`)
	refuses(t, "simple unit page", body, "evo-chain", "lore-quote", "<img src=", "Selena <b>")

	// The base form says it is obtained directly; its out-of-range DEF fills the gauge.
	body = f.body("/units/30017", 200)
	wants(t, "Lance", body, `<span class="stat-num">9,999</span>`, `<rect class="fill" width="100.0" height="12"/>`,
		`<a class="source-gate" href="/gates/1000">Honor Summon</a>`, `<span class="source-chance">100.00%</span>`)
	// Rotating, not featured: the return date; at the Bazaar of an upcoming event too.
	wants(t, "Eze", f.body("/units/40017", 200), `<span class="source-form">back on Mon 16 Nov</span>`, `aria-label="Omni, 7 stars"`, "rarity-omni")
	body = f.body("/units/50605", 200)
	// Its only gate is off the rail and the rotation: hidden in the game, so absent here.
	refuses(t, "Lucius", body, "not on the gate list", "Ticket Gate", `href="/gates/3000"`)
	wants(t, "Lucius", body, `<a class="source-gate" href="/calendar">Bazaar: Summer</a>`,
		"back on Mon 16 Nov · limit 2</span>", "1,500 Sun Coin")
	// Gates only (Selena has no capture or reward): the intro only talks about them.
	wants(t, "gates only", f.body("/units/20017", 200), "Chance for one summon, or price at the Bazaar.")
	// Without a source: said in plain words.
	g := newFixture(t, "en", func(c *Config) {
		snap := catalog.Build(catalog.Sources{Now: func() time.Time { return wednesday },
			Units: []packets.UnitMst{{ID: 5, UnitName: "Loner", Rarity: 2, Element: 6}}})
		c.Catalog = func() *catalog.Snapshot { return snap }
	})
	wants(t, "without source", g.body("/units/5", 200), "Not in any gate or Bazaar right now, and no mission or reward gives it.", `aria-label="2 stars">★★</span>`)
	// Unknown, or without a name: not found.
	f.body("/units/5", 404)
	f.body("/units/77", 404)
	f.body("/units/70017", 404)
	wants(t, "unit page (fr)", f.body("/units/860217?lang=fr", 200), "Niveau max <strong>120</strong>", "Compétence de meneur", "vedette jusqu&#39;au lun. 16 nov.",
		"Bazar : Gods", "en Vargas ", "7 000", `href="/units/10017?lang=fr"`, "99e centile")
}

// Calendar: four past weeks, the current week, twelve upcoming.
func TestCalendar(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	body := f.body("/calendar", 200)
	if n := strings.Count(body, `<th scope="row">`); n != 17 {
		t.Fatalf("%d weeks", n)
	}
	if n := strings.Count(body, `class="is-past"`); n != 4 {
		t.Errorf("%d past weeks", n)
	}
	wants(t, "calendar", body, `gold-text">Calendar</h1>`,
		`<tr id="now" class="is-current">`, `<a href="/week"><time datetime="2026-11-09T08:00:00Z">9 – 16 November 2026</time></a> <span class="calendar-now">this week</span>`,
		`<li><a href="/gates/16920">Uprising</a></li>`, `<li><a href="/gates/11300">VA4 Thunder</a></li>`, `Gods<span class="calendar-token">God Token</span>`,
		`Summer<span class="calendar-token">Sun Coin</span>`, "12 – 19 October 2026", "28 December 2026 – 4 January 2027", "1 – 8 February 2027",
		">Frontier Hunter cycle</p>", ">Colosseum season</p>", `<p class="reset-title">November 2026</p>`, `data-countdown="2026-12-01T08:00:00Z"`)
	wants(t, "calendar (fr)", f.body("/calendar?lang=fr", 200), "9 au 16 novembre 2026", "28 décembre 2026 au 4 janvier 2027", "cette semaine", `href="/week?lang=fr"`)
}

// Announcements: the game's, safe body as provided.
func TestNews(t *testing.T) {
	f := newFixture(t, "en", nil)
	body := f.body("/news", 200)
	wants(t, "news", body, `gold-text">News</h1>`, `<li class="news-item" id="post-7">`, `<h2 class="news-title">Maintenance &lt;b&gt;</h2>`,
		`<div class="prose"><p>The server stops for <strong>30 minutes</strong> &amp; restarts.</p></div>`,
		`<time datetime="2026-11-09T11:11:00Z" data-local>Mon 9 Nov, 11:11 UTC</time>`, `id="post-3"`, `<span class="news-day">01</span><span class="news-month">Nov</span>`)
	if i, j := strings.Index(body, `id="post-7"`), strings.Index(body, `id="post-3"`); i > j {
		t.Error("order of the posts")
	}
	// In French, the announcements stay in the game's language.
	wants(t, "news (fr)", f.body("/news?lang=fr", 200), `<ol class="news-list news-full" role="list" lang="en">`, `lang="fr"><time`, "lun. 9 nov., 11:11 UTC")
}

// Free pages: editable texts rendered in restricted Markdown; the in-game pages are not
// there.
func TestFreePages(t *testing.T) {
	f := newFixture(t, "en", nil)
	wants(t, "transfer", f.body("/p/transfer", 200), "<title>Account transfer · Brave Frontier</title>", `gold-text">Account transfer</h1>`,
		`<div class="prose page-prose"><p>Choose a username and a password in <strong>Menu › Account</strong>.</p>`)
	wants(t, "terms", f.body("/p/terms", 200), "<li>Play fair.</li>")
	wants(t, "terms (fr)", f.body("/p/terms?lang=fr", 200), "Conditions d&#39;utilisation", "<li>Jouez loyalement.</li>")
	wants(t, "guide", f.body("/p/guide", 200), `gold-text">Install guide</h1>`, "<li>Get the patched app.</li>")
	f.body("/p/faq", 404)

	f.stored = []StoredText{
		{Key: "page.guide", Lang: "en", Title: "Install guide", Body: "# Android\n\n1. Download.\n2. <script>alert(1)</script>\n\n[Discord](https://discord.gg/abc) [x](javascript:alert(1))"},
		{Key: "page.terms", Lang: "fr", Title: "Règles", Body: "Soyez **sympas**, lisez le [guide](/p/guide)."},
		{Key: "page.faq", Lang: "en", Title: "FAQ", Body: "Ask."},
		{Key: "page.empty", Lang: "en", Title: "Empty", Body: "  "},
	}
	f.site.Invalidate()
	body := f.body("/p/guide", 200)
	wants(t, "free page", body, `gold-text">Install guide</h1>`, "<h3>Android</h3>", "<li>Download.</li>", "&lt;script&gt;alert(1)&lt;/script&gt;",
		`<a href="https://discord.gg/abc"`, `<a href="/p/guide">Install guide</a>`)
	refuses(t, "free page", body, "<script>alert", `href="javascript:`, "<article lang=")
	// Written in one language only: served as is to the other, its language declared.
	wants(t, "free page (fr)", f.body("/p/faq?lang=fr", 200), `<article lang="en">`, "FAQ", `<a href="/p/faq?lang=fr">FAQ</a>`)
	refuses(t, "free page (en)", f.body("/p/faq", 200), "<article lang=")
	// A text modified in one language does not change the other.
	wants(t, "edited terms (fr)", f.body("/p/terms?lang=fr", 200), "Règles", `Soyez <strong>sympas</strong>, lisez le <a href="/p/guide?lang=fr">guide</a>.`)
	wants(t, "terms (en)", f.body("/p/terms", 200), "<li>Play fair.</li>")
	f.body("/p/empty", 404)
}
