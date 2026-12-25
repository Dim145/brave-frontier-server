package webgame

// Batch B4 of multilanguage (X14): the in-game pages follow the language of the player that
// the server kept; a language without texts, or unknown, gives English; an editable text
// written only in English stays visible.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"bfserver/internal/web"
)

// langPages returns the in-game pages, the language taken from the Friend ID as cmd/bfserver
// does.
func langPages(t *testing.T, langs map[string]string) *Pages {
	t.Helper()
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	news := func(uint64, string) (string, string, []Post) {
		return "Server news", "Nothing new.", []Post{{ID: 1, Title: "Maintenance", Date: "2026-11-13", Body: "Soon."}}
	}
	p, err := New(Config{Engine: eng, Log: quiet, News: news, Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Texts: testTexts, Language: func(r *http.Request) string { return langs[r.URL.Query().Get("friendId")] }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPagesFollowPlayerLanguage(t *testing.T) {
	p := langPages(t, map[string]string{"111": "fr", "222": "es", "333": "en"})

	// French player: the i18n catalog in French, the French editable text.
	b := body(t, p, "/bf/web/notice/indexCtrl.php?friendId=111&os=2")
	has(t, b, `<html lang="fr"`, "Nouveautés", "Fermer", "Maintenance")
	hasNot(t, b, "Server news", "What's new")
	b = body(t, p, "/bf/web/terms.htm?friendId=111")
	has(t, b, `<html lang="fr"`, "Règles de la maison", "aimables")
	// A text without a French version: English (the site, the credits).
	b = body(t, p, "/bf/web/info/html/credit.html?friendId=111")
	has(t, b, `<html lang="fr"`, "Crédits", "the community")

	// Player in Spanish (no page text), English player, unknown player, without a Friend ID:
	// English, and the title from posts.json.
	for _, target := range []string{"/bf/web/notice/indexCtrl.php?friendId=222", "/bf/web/notice/indexCtrl.php?friendId=333",
		"/bf/web/notice/indexCtrl.php?friendId=999", "/bf/web/notice/indexCtrl.php"} {
		b := body(t, p, target)
		has(t, b, `<html lang="en"`, "Server news", "Close", "Maintenance")
		hasNot(t, b, "Nouveautés", "Fermer")
	}
	b = body(t, p, "/bf/web/terms.htm?friendId=333")
	has(t, b, "House rules")
}

// Without a language source (preview of the admin, old configuration): English, as before
// batch B4.
func TestPagesWithoutLanguageSource(t *testing.T) {
	p := fullPages(t)
	b := body(t, p, "/bf/web/terms.htm?friendId=111")
	has(t, b, `<html lang="en"`, "House rules")
	hasNot(t, b, "Règles de la maison")
}

// w11Pages returns all the sources of the pages of batch W11, the language taken from the
// Friend ID (friendId, friend_id, player_id, as cmd/bfserver) or, for tests, from ?lang=;
// hunter, slots, gate: replace the test sources (nil: those of pages_test.go).
func w11Pages(t *testing.T, langs map[string]string, hunter HunterFunc, slots SlotsFunc, gate GateFunc, list GateListFunc) *Pages {
	t.Helper()
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	if hunter == nil {
		hunter = testHunter
	}
	if slots == nil {
		slots = testSlots
	}
	if gate == nil {
		gate = testGate
	}
	if list == nil {
		list = testGateList
	}
	p, err := New(Config{Engine: eng, Log: quiet, Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Texts: testTexts, Hunter: hunter, Slots: slots, Gate: gate, GateList: list,
		Language: func(r *http.Request) string {
			q := r.URL.Query()
			for _, k := range []string{"friendId", "friend_id", "player_id"} {
				if v := q.Get(k); v != "" {
					return langs[v]
				}
			}
			return q.Get("lang")
		}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// esc returns a text as html/template writes it.
func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "'", "&#39;", `"`, "&#34;", "<", "&lt;", ">", "&gt;", "+", "&#43;").Replace(s)
}

// nb is the narrow no-break space of numbers and percentages in French.
const nb = " "

// The pages of batch W11 in French: the texts of the catalog (batch 102), the numbers, dates
// and ranks in the French style; none of the English texts they hard-coded.
func TestW11PagesInFrench(t *testing.T) {
	p := w11Pages(t, map[string]string{"111": "fr", "333": "en"}, nil, nil, nil, nil)

	// Contact (player_id: the Support of the title screen).
	b := body(t, p, "/bf/web/contact?contact_id=&model=Pixel%207&handle_name=Ada&player_id=111")
	has(t, b, `<html lang="fr"`, "Rejoindre notre Discord", `<h2 id="ident-title">Vos informations</h2>`, "<dt>ID d&#39;ami</dt><dd><strong>111</strong></dd>",
		"<dt>Nom</dt><dd>Ada</dd>", "<dt>Appareil</dt><dd>Pixel 7</dd>",
		esc("Donnez ces informations à l'équipe : elles nous aident à retrouver votre compte. Elles ne s'affichent qu'ici ; rien n'est envoyé."),
		esc("Code source de ce serveur"), "Fermer")
	hasNot(t, b, "Join our Discord", "Your details", "Friend ID", "<dt>Name", "<dt>Device", "Give these to the team", "Source code of this server")

	// Referral: without a Friend ID (the text that asks for it), then with one.
	b = body(t, p, "/bf/web/friend.php?lang=fr")
	has(t, b, esc("Ouvrez cette page depuis le jeu pour voir ici votre ID d'ami. Vous pouvez aussi le trouver dans Social › Ajout d'ami."))
	hasNot(t, b, "Open this page from the game")
	has(t, body(t, p, "/bf/web/friend.php?friend_id=111"), `<html lang="fr"`, "Votre Friend ID")

	// Terms: the AGPL notice of the C++ server, its link on "ici"; the project name stays.
	b = body(t, p, "/bf/web/terms.htm?friendId=111")
	has(t, b, `<p>Vous pouvez consulter une copie de la licence <a href="https://www.gnu.org/licenses/agpl-3.0.html">ici</a>.</p>`,
		"<h2>Brave Frontier Offline Mod</h2>")
	hasNot(t, b, "You can view a copy", ">here<")

	// Frontier Hunter, ranking: title, tabs, week, ranges, ranks, MVP prizes, footer.
	b = body(t, p, "/bf/web/frontier_hunter/html/index.php?friendId=111&frohunId=97&frohunInfo=1")
	has(t, b, "<title>Récompenses</title>", `aria-current="page">Classement</a>`, ">Points</a>", ">Rang de chasseur</a>",
		esc("Semaine d'étude ")+"<strong>11 janv. – 17 janv.</strong>"+esc(" (heure du serveur). Récupérez ses récompenses dans le hall dès le ")+
			"<strong>18 janv.</strong> à 00:00, heure du serveur.",
		`<h2 id="rank-title">Classement hebdomadaire</h2>`, `<th scope="col">Place</th><th scope="col">Récompenses</th>`,
		`<th scope="row">1er</th>`, `<th scope="row">1 – 100</th>`, `<th scope="row">101 – 500</th>`, "Rang de chasseur &#43;8",
		esc("Chaque ligne qui comprend votre place vous est versée : les récompenses se cumulent."),
		"<h3>Places chanceuses</h3>", "111, 222, 3"+nb+"333", `<h2 id="mvp-title">Prix du meilleur joueur</h2>`,
		"Meilleure partie sur Entrance &lt;1&gt;, 1er", esc("Le plus d'étincelles cette semaine"),
		`<p class="game-foot-id">ID d&#39;ami <strong>111</strong></p>`, "Hunter Token", "Heaven&#39;s Edge")
	hasNot(t, b, "Reward List", ">Ranking<", "Survey week", "Jan 11", "Weekly ranking", "<th scope=\"col\">Rewards", "1st", "Hunter Rank",
		"Every line that contains", "Lucky places", "MVP awards", "Best run on", "Most sparks", "Friend ID <strong>")
	// Points: scores, quest without a name, currencies.
	b = body(t, p, "/bf/web/frontier_hunter/html/index.php?friendId=111&frohunId=97&frohunInfo=2")
	has(t, b, esc("Chaque récompense est versée une fois par semaine, quand votre meilleur score sur la quête atteint son seuil."),
		"<h2>Quête 2</h2>", `<th scope="col">Score</th><th scope="col">Récompense</th>`, "10"+nb+"000", "1"+nb+"000"+nb+"000 Zel", "1 gemme", "Burst Frog")
	hasNot(t, b, "Paid once a week", "Quest 2", "1 Gem", "10,000", ">Reward<")
	// Hunter Rank ladder.
	b = body(t, p, "/bf/web/frontier_hunter/html/index.php?friendId=111&frohunId=97&frohunInfo=3")
	has(t, b, `<h2 id="hr-title">Récompenses de rang de chasseur</h2>`,
		esc("Votre rang de chasseur monte avec le classement hebdomadaire. Chaque rang atteint verse sa récompense, une seule fois."),
		`<th scope="col">Rang</th><th scope="col">Récompense</th>`, "Medulla Gem")
	hasNot(t, b, "Hunter Rank rewards", "Your Hunter Rank rises", ">Rank<")

	// Brave Slots: prize table, tiers, chances in French percent.
	b = body(t, p, "/bf/web/slots/html/index.php?friendId=111")
	has(t, b, "<dt>Un tour</dt><dd>3 médailles de bravoure</dd>", "<dt>Chaque jour</dt><dd>120 médailles dans votre Coffre</dd>",
		"<dt>Première visite</dt><dd>100 médailles pour commencer</dd>", "<span>Gros lot</span>", "<span>Rare</span>", "<span>Commun</span>",
		`<th scope="col">Lot</th><th scope="col" class="num">Chance</th>`, "1,0"+nb+"%", "75,0"+nb+"%",
		esc("Les chances indiquées valent pour un tour."), "Jewel God", `ID d&#39;ami <strong>111</strong>`)
	hasNot(t, b, "One spin", "Brave Medals", "Every day", "gift box", "First visit", "medals to start", "Jackpot", "Common", ">Prize<",
		"Chances are for one spin", "1.0%")

	// Contents of a gate: details, then the list; "2 unités", rates in the French style.
	b = body(t, p, "/bf/web/gacha/html/index.php?friendId=111&gate=77")
	has(t, b, "<title>Rare &lt;Summon&gt;</title>", `<h2 id="rates-title">Taux par rareté</h2>`, "12,5"+nb+"%", "87,5"+nb+"%",
		`<span class="gate-count">2 unités</span>`, esc("Chance de chaque unité pour une invocation."), "Vargas")
	hasNot(t, b, "Rates by rarity", " units<", "Chance of each unit", "12.5%")
	b = body(t, p, "/bf/web/gacha/html/index.php?friendId=111")
	has(t, b, "<title>Liste des unités</title>", esc("Choisissez un portail pour voir ses unités et leurs taux."), "40 unités", "Honor Summon")
	hasNot(t, b, "Unit Lineup", "Choose a gate", "40 units")
}

// The messages of the pages without content, in French.
func TestW11PagesInFrenchEmpty(t *testing.T) {
	empty := func(eventID int32, now time.Time) (Hunter, bool) { return Hunter{EventID: 13}, true }
	none := func() (Slots, bool) { return Slots{}, false }
	noGate := func(int32) (Gate, bool) { return Gate{}, false }
	p := w11Pages(t, map[string]string{"111": "fr"}, empty, none, noGate, func() []GateRef { return nil })
	b := body(t, p, "/bf/web/frontier_hunter/html/index.php?friendId=111&frohunId=13")
	has(t, b, "Aucune récompense de classement pour cet événement.")
	hasNot(t, b, "No ranking reward")
	b = body(t, p, "/bf/web/frontier_hunter/html/index.php?friendId=111&frohunId=13&frohunInfo=2")
	has(t, b, "Aucune récompense de points pour cet événement.")
	hasNot(t, b, "No point reward")
	b = body(t, p, "/bf/web/slots/html/index.php?friendId=111")
	has(t, b, esc("La liste des lots n'est pas disponible pour le moment."))
	hasNot(t, b, "The prize list")
	b = body(t, p, "/bf/web/gacha/html/index.php?friendId=111")
	has(t, b, esc("Aucun portail n'est ouvert en ce moment."))
	hasNot(t, b, "No gate is open")

	// Without any source: the pages say so.
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	bare, err := New(Config{Engine: eng, Log: quiet, Language: func(*http.Request) string { return "fr" }})
	if err != nil {
		t.Fatal(err)
	}
	has(t, body(t, bare, "/bf/web/frontier_hunter/html/index.php"), "Aucun événement Frontier Hunter en ce moment.")
	has(t, body(t, bare, "/bf/web/gacha/html/index.php"), esc("La liste des unités n'est pas disponible pour le moment."))
	hasNot(t, body(t, bare, "/bf/web/gacha/html/index.php"), "The unit lineup")
}

// The texts the code composes: rewards, ranks ("1er", then "2e", "21e"), MVP boards, dates.
func TestW11CodeTextsInFrench(t *testing.T) {
	for _, c := range []struct {
		r            Reward
		en, fr       string
		qtyEn, qtyFr string
	}{
		{r: Reward{Type: 10, Count: 2}, en: "Hunter Rank +2", fr: "Rang de chasseur +2"},
		{r: Reward{Type: 3, Count: 1500000}, en: "1,500,000 Zel", fr: "1" + nb + "500" + nb + "000 Zel"},
		{r: Reward{Type: 8, Count: 1}, en: "1 Gem", fr: "1 gemme"},
		{r: Reward{Type: 8, Count: 2500}, en: "2,500 Gems", fr: "2" + nb + "500 gemmes"},
		{r: Reward{Type: 11, Count: 100}, en: "100 Karma", fr: "100 Karma"},
		{r: Reward{Type: 4, Count: 3}, en: "Reward", fr: "Récompense", qtyEn: "×3", qtyFr: "×3"},
		{r: Reward{Type: 4, Name: "Hunter Token", Count: 1200}, en: "Hunter Token", fr: "Hunter Token", qtyEn: "×1,200", qtyFr: "×1" + nb + "200"},
	} {
		if got := rewardOf("en", c.r); got.Name != c.en || got.Qty != c.qtyEn {
			t.Errorf("English %+v: %+v", c.r, got)
		}
		if got := rewardOf("fr", c.r); got.Name != c.fr || got.Qty != c.qtyFr {
			t.Errorf("French %+v: %+v", c.r, got)
		}
	}
	for n, want := range map[int32][2]string{1: {"1st", "1er"}, 2: {"2nd", "2e"}, 3: {"3rd", "3e"}, 4: {"4th", "4e"}, 11: {"11th", "11e"},
		12: {"12th", "12e"}, 13: {"13th", "13e"}, 21: {"21st", "21e"}, 22: {"22nd", "22e"}, 23: {"23rd", "23e"}, 101: {"101st", "101e"},
		111: {"111th", "111e"}, 1001: {"1,001st", "1" + nb + "001e"}} {
		if en, fr := ordinal("en", n), ordinal("fr", n); en != want[0] || fr != want[1] {
			t.Errorf("rank %d: %q %q", n, en, fr)
		}
	}
	if en, fr := places("en", 20001, 0), places("fr", 2, 5); en != "20,001 and below" || fr != "2 – 5" {
		t.Errorf("ranges: %q %q", en, fr)
	}
	for board, want := range map[int32][2]string{
		101: {"Best run on Alpha", "Meilleure partie sur Alpha"},
		201: {"Most sparks this week", "Le plus d'étincelles cette semaine"},
		202: {"Most overkills this week", "Le plus de massacres cette semaine"},
		203: {"Most multi-kills this week", "Le plus d'éliminations multiples cette semaine"},
		204: {"Most Brave Burst kills this week", "Le plus d'éliminations par Brave Burst cette semaine"},
		205: {"Most one-turn clears this week", "Le plus de victoires en un tour cette semaine"},
		206: {"Most runs this week", "Le plus de parties cette semaine"},
		207: {"Most assists this week", "Le plus d'assistances cette semaine"},
		300: {"Weekly board", "Classement de la semaine"},
	} {
		if en, fr := boardFor("en", board, "Alpha"), boardFor("fr", board, "Alpha"); en != want[0] || fr != want[1] {
			t.Errorf("board %d: %q %q", board, en, fr)
		}
	}
	if en, fr := boardFor("en", 150, ""), boardFor("fr", 150, ""); en != "Best run on a quest" || fr != "Meilleure partie sur une quête" {
		t.Errorf("board without a quest: %q %q", en, fr)
	}
	// 30 November 2026, 1 March 2027 (UTC).
	for u, want := range map[int64][2]string{1_795_996_800: {"Nov 30", "30 nov."}, 1_803_859_200: {"Mar 01", "01 mars"}} {
		if en, fr := shortDay("en", u), shortDay("fr", u); en != want[0] || fr != want[1] {
			t.Errorf("date %d: %q %q", u, en, fr)
		}
	}
}

// A player whose language is English sees exactly the page from before batch B4: the one
// served without a language source, byte for byte, page by page; a few texts in place.
func TestW11PagesEnglishUnchanged(t *testing.T) {
	en := w11Pages(t, map[string]string{"333": "en", "444": "es"}, nil, nil, nil, nil)
	none := fullPages(t)
	for _, target := range []string{
		"/bf/web/contact?contact_id=&model=Pixel%207&handle_name=Ada&player_id=333", "/bf/web/friend.php?friend_id=333",
		"/bf/web/terms.htm?friendId=333", "/bf/web/info/html/credit.html?friendId=333",
		"/bf/web/frontier_hunter/html/index.php?friendId=333&frohunId=97&frohunInfo=1",
		"/bf/web/frontier_hunter/html/index.php?friendId=333&frohunId=97&frohunInfo=2",
		"/bf/web/frontier_hunter/html/index.php?friendId=333&frohunId=97&frohunInfo=3",
		"/bf/web/slots/html/index.php?friendId=333", "/bf/web/gacha/html/index.php?friendId=333&gate=77", "/bf/web/gacha/html/index.php?friendId=333",
	} {
		if got, want := body(t, en, target), body(t, none, target); got != want {
			t.Errorf("%s: the English page changed", target)
		}
		// A language without texts (Spanish): English too.
		es := strings.ReplaceAll(target, "=333", "=444")
		if got, want := body(t, en, es), body(t, none, es); got != want {
			t.Errorf("%s: the Spanish page is not the English one", es)
		}
	}
	// The texts split around their values and the license link, byte for byte as before.
	has(t, body(t, en, "/bf/web/frontier_hunter/html/index.php?friendId=333&frohunId=97"),
		`<span>Survey week <strong>Jan 11 – Jan 17</strong> (server time). Claim its rewards at the lobby from <strong>Jan 18</strong>, 00:00 server time.</span></p>`,
		`<nav aria-label="Reward lists">`, `<p class="game-foot-id">Friend ID <strong>333</strong></p>`,
		`<p><a href="https://example.org/src">Source code of this server</a></p>`)
	has(t, body(t, en, "/bf/web/terms.htm"),
		`<p>You can view a copy of the license <a href="https://www.gnu.org/licenses/agpl-3.0.html">here</a>.</p>`)
	has(t, body(t, en, "/bf/web/slots/html/index.php?friendId=333"), "<dt>One spin</dt><dd>3 Brave Medals</dd>", "1.0%")
	has(t, body(t, en, "/bf/web/gacha/html/index.php?friendId=333&gate=77"), `<span class="gate-count">2 units</span>`, "12.5%")
}
