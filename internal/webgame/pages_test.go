package webgame

// Pages of batch W11 (plan § 5.5): rendering with and without parameters, escaping,
// headers, "//" variants, editable texts, missing sources.

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"bfserver/internal/crypto"
	"bfserver/internal/web"
)

// testTexts returns texts "in the database", with HTML in the body (Markdown escapes it).
func testTexts(ctx context.Context, key, lang string) (string, string, bool) {
	if lang != "en" {
		if lang == "fr" && key == "page.terms" {
			return "Règles de la maison", "Soyez *aimables*.", true
		}
		return "", "", false
	}
	switch key {
	case "page.contact":
		return "Support desk", "Write to **the team**.\n\n<script>alert(1)</script>", true
	case "page.terms":
		return "House rules", "Be *kind*.\n\n- No cheats", true
	case "page.credits":
		return "", "Thanks to [the community](https://example.org/thanks).", true
	case "page.friend":
		return "Bring a friend", "Share your ID.", true
	case "page.slots":
		return "Slots help", "Spin and win.", true
	case "site.name":
		return "", "Ada <b>server</b>", true
	case "footer.disclaimer":
		return "", "Fan server.", true
	case "site.source_url":
		return "", "https://example.org/src", true
	case "site.discord_url":
		return "", "https://discord.gg/example", true
	}
	return "", "", false
}

func testHunter(eventID int32, now time.Time) (Hunter, bool) {
	hr := func(n int64) Reward { return Reward{Type: 10, Count: n} }
	h := Hunter{EventID: 97, Running: true, WeekStart: 1_799_625_600, WeekEnd: 1_799_625_600 + 7*86400,
		Quests: []HunterQuest{{ID: 1009700, Name: "Entrance <1>"}, {ID: 1009701}},
		Boards: []HunterBoard{{Board: 101, Quest: 1009700}, {Board: 201}},
		Rank: []HunterRankRow{
			{Board: 1, Min: 1, Max: 100, Reward: hr(8)},
			{Board: 1, Min: 101, Max: 500, Reward: hr(6)},
			{Board: 1, Min: 20001, Max: 0, Reward: hr(3)},
			{Board: 1, Min: 1, Max: 100, Reward: Reward{Type: 4, Name: "Hunter Token", Count: 40}},
			{Board: 1, Min: 1, Max: 100, Reward: Reward{Type: 4, Name: "Hunter Token", Count: 40}}, // duplicate in the table
			{Board: 101, Min: 1, Max: 1, Reward: Reward{Type: 7, Name: "Heaven's Edge", Count: 1}, Note: "MVP Heaven Sword"},
			{Board: 1, Min: 1, Max: 1, Reward: Reward{Type: 7, Name: "Hunter's Crown", Count: 1}, Note: "MVP God Hunter"},
			{Board: 201, Min: 1, Max: 1, Reward: Reward{Type: 7, Name: "Spark Geyser", Count: 1}, Note: "MVP Spark Geyser"},
			{Board: 1, Min: 0, Max: 0, Reward: hr(0), Note: "You're here!"},
			{Board: 1, Min: 1, Max: 10, Reward: hr(1)},
			{Board: 1, Min: 111, Max: 111, Reward: hr(1)}, {Board: 1, Min: 222, Max: 222, Reward: hr(1)},
			{Board: 1, Min: 3333, Max: 3333, Reward: hr(1)},
		},
		Points: []HunterPointRow{
			{Quest: 1009700, Points: 50000, Reward: Reward{Type: 3, Count: 1000000}},
			{Quest: 1009700, Points: 10000, Reward: Reward{Type: 6, Name: "Burst Frog", Count: 1, Stars: 3}},
			{Quest: 1009701, Points: 20000, Reward: Reward{Type: 8, Count: 1}},
		},
		Ladder: []HunterLadderRow{{Rank: 3, Reward: Reward{Type: 3, Count: 1000000}}, {Rank: 2, Reward: Reward{Type: 7, Name: "Medulla Gem", Count: 1}},
			{Rank: 4, Reward: hr(1)}},
	}
	if eventID == 12 {
		h.EventID, h.Running = 12, false
	}
	return h, true
}

func testSlots() (Slots, bool) {
	return Slots{Cost: 3, Daily: 120, Seed: 100, Prizes: []SlotPrize{
		{Name: "Jewel God", Count: 1, Weight: 1, Tier: 4, Stars: 5},
		{Name: "Burst Frog", Count: 1, Weight: 24, Tier: 2, Stars: 3},
		{Name: "Beacon", Count: 10, Weight: 25, Tier: 1},
		{Name: "1 Raid Medal", Count: 1, Weight: 50, Tier: 1},
		{Name: "Never", Count: 1, Weight: 0, Tier: 3},
	}}, true
}

func testGate(id int32) (Gate, bool) {
	if id != 77 {
		return Gate{}, false
	}
	return Gate{ID: 77, Title: "Rare <Summon>", Shares: []GateShare{{Rarity: 7, Units: 1, Percent: 12.5}, {Rarity: 5, Units: 2, Percent: 87.5}},
		Units: []GateUnit{{Name: "Vargas", Rarity: 7, Percent: 12.5}, {Name: "Selena", Rarity: 5, Percent: 50}, {Name: "Lance", Rarity: 5, Percent: 37.5}}}, true
}

func testGateList() []GateRef {
	return []GateRef{{ID: 77, Title: "Rare <Summon>", Units: 3}, {ID: 78, Title: "Honor Summon", Units: 40}}
}

func fullPages(t *testing.T) *Pages {
	t.Helper()
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{Engine: eng, Log: quiet, Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Texts: testTexts, Hunter: testHunter, Slots: testSlots, Gate: testGate, GateList: testGateList})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// page returns the body of a served page, after the checks common to all of them.
func body(t *testing.T, p *Pages, target string) string {
	t.Helper()
	w := get(p, http.MethodGet, target)
	b := w.Body.String()
	h := w.Header()
	if w.Code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Fatalf("%s: %d %s", target, w.Code, h.Get("Content-Type"))
	}
	// Headers: CSP without script, no HSTS, no cookie, no emulation of drogon.
	if h.Get("Content-Security-Policy") != web.CSPGame || strings.Contains(web.CSPGame, "script-src") || strings.Contains(web.CSPGame, "unsafe") ||
		h.Get("Strict-Transport-Security") != "" || h.Get("Set-Cookie") != "" || h.Get("Server") != "" ||
		h.Get("Cache-Control") != "no-cache" || h.Get("Referrer-Policy") != "no-referrer" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%s: headers %v", target, h)
	}
	if strings.Contains(b, "<script") || strings.Contains(b, "style=\"") || strings.Contains(b, "<style") {
		t.Fatalf("%s: inline script or style\n%s", target, b)
	}
	return b
}

func has(t *testing.T, b string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(b, w) {
			t.Errorf("missing: %q", w)
		}
	}
}

func hasNot(t *testing.T, b string, bad ...string) {
	t.Helper()
	for _, w := range bad {
		if strings.Contains(b, w) {
			t.Errorf("present: %q", w)
		}
	}
}

const closeLink = `href="bfcall://closewebview"`

func TestEditableTexts(t *testing.T) {
	p := fullPages(t)
	// Terms: the text of web_content, the AGPL notice of the C++ server kept, Close.
	b := body(t, p, "/bf/web/terms.htm")
	has(t, b, "<title>House rules</title>", "<em>kind</em>", "<li>No cheats</li>", "AGPL v3.0", "Brave Frontier Offline Mod")
	hasNot(t, b, "bfcall://") // native window: its own buttons
	// Footer: server name escaped, disclaimer, source code.
	has(t, b, "Ada &lt;b&gt;server&lt;/b&gt;", "Fan server.", `href="https://example.org/src"`)
	hasNot(t, b, "Friend ID")
	if th := body(t, p, "//bf/web_th/terms.htm"); th != b {
		t.Error("terms.htm in another language: different page")
	}
	// Credits: text, licenses, Friend ID received (once: no reminder in the footer).
	b = body(t, p, "//bf/web/info/html/credit.html?friendId=271828182&os=2")
	has(t, b, `<a href="https://example.org/thanks"`, "SIL Open Font License", "Your Friend ID", "271828182", closeLink)
	if strings.Count(b, "271828182") != 1 {
		t.Error("credits: Friend ID repeated")
	}
	// News: the same page with or without parameters (the admin preview is equal to it).
	b = body(t, p, "//bf/web/notice/indexCtrl.php?friendId=271828182&os=2")
	has(t, b, "No news right now.", "Fan server.", closeLink)
	if b != body(t, p, "//bf/web/notice/indexCtrl.php?os=2") {
		t.Error("news: the page depends on the parameters")
	}
	// Without a text source: the fallback texts.
	bare := newPages(t, nil)
	has(t, body(t, bare, "/bf/web/terms.htm"), "<title>Terms of Use</title>", "Play fair", "AGPL v3.0", "Unofficial fan server")
	has(t, body(t, bare, "/bf/web/contact"), "<title>Contact</title>", "Reach the team")
	hasNot(t, body(t, bare, "/bf/web/contact"), "Discord", "Your details")
}

func TestContact(t *testing.T) {
	p := fullPages(t)
	// Without a parameter: the text and the link, no identity block.
	b := body(t, p, "/bf/web/contact")
	has(t, b, "<title>Support desk</title>", "<strong>the team</strong>", `href="https://discord.gg/example"`, closeLink)
	hasNot(t, b, "<script>alert", "Your details")
	// Help › Contact Us: contact_id, model, handle_name, player_id, friendId, os.
	b = body(t, p, "//bf/web/contact?contact_id=&model=Pixel%207&handle_name=Ada%20%3Cb%3E&player_id=271828182&friendId=271828182&os=2")
	has(t, b, "Your details", "<strong>271828182</strong>", "Ada &lt;b&gt;", "Pixel 7")
	hasNot(t, b, "Ada <b>")
	// Support of the title screen: neither friendId nor os; player_id stands for the Friend ID.
	b = body(t, p, "/bf/web/contact?contact_id=&model=sdk_gphone64&handle_name=Ada&player_id=42")
	has(t, b, "<strong>42</strong>", "sdk_gphone64")
	// Hostile values: escaped, bounded, never in a link or an active attribute.
	evil := url.QueryEscape(`"><img src=x onerror=alert(1)><script>x</script>`)
	b = body(t, p, "/bf/web/contact?handle_name="+evil+"&model="+strings.Repeat("A", 500)+"&player_id=%3Cscript%3E&friendId=12ab")
	has(t, b, "&lt;img src=x onerror=alert(1)&gt;")
	hasNot(t, b, "<img", strings.Repeat("A", 61), "Friend ID</dt>")
	if c := clean("a\x00b\u202e  c\n\td"+strings.Repeat("é", 80), 10); c != "ab c déééééé" {
		t.Errorf("clean: %q", c)
	}
}

func TestFriend(t *testing.T) {
	p := fullPages(t)
	// Opened by the browser with friend_id: no bfcall:// bridge, so no Close.
	b := body(t, p, "//bf/web/friend.php?friend_id=271828182")
	has(t, b, "<title>Bring a friend</title>", "Your Friend ID", "271828182", "Share your ID.")
	hasNot(t, b, "bfcall://")
	b = body(t, p, "/bf/web/friend.php")
	has(t, b, "Open this page from the game")
	hasNot(t, b, "Your Friend ID", "bfcall://")
	hasNot(t, body(t, p, "/bf/web/friend.php?friend_id=1%3Cscript%3E"), "Your Friend ID", "<script>")
}

func TestHunter(t *testing.T) {
	p := fullPages(t)
	// Reward List, first button: ranking of the week.
	b := body(t, p, "//bf/web/frontier_hunter/html/index.php?friendId=271828182&frohunId=97&frohunInfo=1&os=2")
	has(t, b, "<title>Reward List</title>", "Weekly ranking", "Jan 11 – Jan 17", "<strong>Jan 18</strong>",
		`<th scope="row">1st</th>`, "Hunter&#39;s Crown", `<th scope="row">1 – 10</th>`, `<th scope="row">1 – 100</th>`, "Hunter Rank &#43;8",
		`<th scope="row">101 – 500</th>`, `<th scope="row">20,001 and below</th>`, "Lucky places", "111, 222, 3,333",
		"MVP Heaven Sword", "Best run on Entrance &lt;1&gt;, 1st", "Most sparks this week", closeLink,
		`href="?friendId=271828182&amp;frohunId=97&amp;frohunInfo=2"`, `aria-current="page">Ranking`, `Friend ID <strong>271828182</strong>`)
	hasNot(t, b, "You&#39;re here", "Entrance <1>")
	if strings.Count(b, "Hunter Token") != 1 || !strings.Contains(b, "×40") {
		t.Error("duplicate line not merged")
	}
	// Second button: points rewards, by quest, in the order of the scores.
	b = body(t, p, "/bf/web/frontier_hunter/html/index.php?frohunId=97&frohunInfo=2")
	has(t, b, "Entrance &lt;1&gt;", "Quest 2", "10,000", "Burst Frog", "1,000,000 Zel", "1 Gem", `aria-current="page">Points`)
	if strings.Index(b, "10,000") > strings.Index(b, "50,000") {
		t.Error("scores out of order")
	}
	hasNot(t, b, "Friend ID")
	// Hunter Rank ladder (our tab); a rank paid in ranks is not listed.
	b = body(t, p, "/bf/web/frontier_hunter/html/index.php?frohunInfo=3")
	has(t, b, "Hunter Rank rewards", "Medulla Gem", `<th scope="row">2</th>`, `<th scope="row">3</th>`)
	hasNot(t, b, `<th scope="row">4</th>`)
	// Any other value: the first tab; another event: without a week.
	for _, target := range []string{"/bf/web/frontier_hunter/html/index.php", "/bf/web/frontier_hunter/html/index.php?frohunId=%3Cb%3E&frohunInfo=%22%3E",
		"/bf/web/frontier_hunter/html/index.php?frohunId=99999999999999999999&frohunInfo=9"} {
		b = body(t, p, target)
		has(t, b, "Weekly ranking", "Survey week")
		hasNot(t, b, "<b>", "99999999999999999999")
	}
	hasNot(t, body(t, p, "/bf/web/frontier_hunter/html/index.php?frohunId=12"), "Survey week")
	// Without a source: the page says so.
	has(t, body(t, newPages(t, nil), "/bf/web/frontier_hunter/html/index.php?frohunId=97"), "No Frontier Hunter event right now.", closeLink)
}

func TestSlots(t *testing.T) {
	p := fullPages(t)
	b := body(t, p, "/bf/web/slots/html/index.php?friendId=271828182&os=2")
	has(t, b, "<title>Slots help</title>", "Spin and win.", "3 Brave Medals", "120 medals", "Jackpot", "Jewel God", "1.0%", "Rare", "24.0%",
		"Common", "Beacon", "×10", "25.0%", "1 Raid Medal", "50.0%", "75.0%", closeLink, `Friend ID <strong>271828182</strong>`)
	hasNot(t, b, "Never", "Super rare")
	if strings.Index(b, "Jackpot") > strings.Index(b, "Common") {
		t.Error("tiers out of order")
	}
	has(t, body(t, newPages(t, nil), "//bf/web/slots/html/index.php"), "The prize list is not available right now.", "Line up the symbols")
}

func TestGate(t *testing.T) {
	p := fullPages(t)
	// gachaInfo of the client: AES-128-ECB, key Zy3MDURw, base64, "id@detail@time".
	info := crypto.EncryptECB(gachaInfoKey, []byte("77@3@1800000000"))
	for _, q := range []string{"gachaInfo=" + url.QueryEscape(info), "gachaInfo=" + info, "gate=77", "gachaInfo=77"} {
		b := body(t, p, "//bf/web/gacha/html/index.php?friendId=271828182&"+q+"&os=2")
		has(t, b, "<title>Rare &lt;Summon&gt;</title>", "Rates by rarity", "12.5%", "87.5%", "Vargas", "Selena", "50.0%", "2 units", closeLink)
		if strings.Index(b, "Vargas") > strings.Index(b, "Selena") {
			t.Errorf("%s: rarities out of order", q)
		}
	}
	// Unknown gate, gachaInfo unreadable or missing: the list of gates.
	for _, q := range []string{"", "?gachaInfo=%3Cscript%3E", "?gachaInfo=" + url.QueryEscape(crypto.EncryptECB(gachaInfoKey, []byte("5@1@2"))),
		"?gate=78abc", "?gachaInfo=" + url.QueryEscape(crypto.EncryptECB("other-key", []byte("77@3@1")))} {
		b := body(t, p, "/bf/web/gacha/html/index.php"+q)
		has(t, b, "<title>Unit Lineup</title>", "Choose a gate", `href="?gate=77"`, "Rare &lt;Summon&gt;", "Honor Summon", "40 units")
		hasNot(t, b, "<script>", "Rates by rarity")
	}
	has(t, body(t, newPages(t, nil), "/bf/web/gacha/html/index.php?gate=77"), "The unit lineup is not available right now.")
	if id := gateID(url.Values{"gachaInfo": {strings.ReplaceAll(info, "+", " ")}}); id != 77 {
		t.Errorf("gachaInfo with spaces: %d", id)
	}
}

// TestGateListHidesWhatTheGameHides checks that the fallback list does not show a gate that
// the game hides (GateRef.Hidden); its page is still served to whoever names it, as the
// client of the player who opens it with a ticket does.
func TestGateListHidesWhatTheGameHides(t *testing.T) {
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	ticket := Gate{ID: 79, Title: "Ticket Gate", Shares: []GateShare{{Rarity: 6, Units: 1, Percent: 100}},
		Units: []GateUnit{{Name: "Lucius", Rarity: 6, Percent: 100}}}
	list := []GateRef{{ID: 77, Title: "Rare Summon", Units: 3}, {ID: 79, Title: "Ticket Gate", Units: 1, Hidden: true},
		{ID: 80, Title: "Closed Gate", Units: 2, Hidden: true}, {ID: 78, Title: "Honor Summon", Units: 40}}
	p, err := New(Config{Engine: eng, Log: quiet, Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Gate:     func(id int32) (Gate, bool) { return ticket, id == 79 },
		GateList: func() []GateRef { return list }})
	if err != nil {
		t.Fatal(err)
	}
	b := body(t, p, "/bf/web/gacha/html/index.php")
	has(t, b, "Choose a gate", `href="?gate=77"`, "Rare Summon", `href="?gate=78"`, "Honor Summon")
	hasNot(t, b, "Ticket Gate", "gate=79", "Closed Gate", "gate=80")
	if n := strings.Count(b, `href="?gate=`); n != 2 {
		t.Errorf("gates listed: %d", n)
	}
	// Named (gachaInfo of the client, or our parameter): its page, as before.
	info := crypto.EncryptECB(gachaInfoKey, []byte("79@1@1800000000"))
	for _, q := range []string{"gate=79", "gachaInfo=" + url.QueryEscape(info)} {
		has(t, body(t, p, "/bf/web/gacha/html/index.php?"+q), "<title>Ticket Gate</title>", "Rates by rarity", "Lucius")
	}
	// All hidden: the page says so, without a link.
	for i := range list {
		list[i].Hidden = true
	}
	b = body(t, p, "/bf/web/gacha/html/index.php")
	has(t, b, "No gate is open right now.")
	hasNot(t, b, "gate=7", "Rare Summon")
}

// The pages of the batch serve only GET and HEAD, under both forms of the path.
func TestMethodsAndForms(t *testing.T) {
	p := fullPages(t)
	for _, path := range []string{"contact", "frontier_hunter/html/index.php", "friend.php", "slots/html/index.php", "gacha/html/index.php",
		"notice/indexCtrl.php", "info/html/credit.html", "terms.htm"} {
		one, two := body(t, p, "/bf/web/"+path), body(t, p, "//bf/web/"+path)
		if one != two {
			t.Errorf("%s: / and // forms differ", path)
		}
		if w := get(p, http.MethodPost, "/bf/web/"+path); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: POST %d", path, w.Code)
		}
		if w := get(p, http.MethodHead, "//bf/web/"+path); w.Code != 200 || w.Body.Len() != 0 {
			t.Errorf("%s: HEAD %d %d", path, w.Code, w.Body.Len())
		}
	}
}
