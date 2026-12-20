package webpublic

import "testing"

// The headline rate of a gate card, a versus column and the gate hero: one rule everywhere,
// the fewest decimals (two at most) that keep the figure non-zero and close to the value.
func TestPctHeadRule(t *testing.T) {
	for _, tc := range []struct {
		v      float64
		en, fr string
	}{
		{100, "100%", "100" + nbsp + "%"},
		{0.998, "1%", "1" + nbsp + "%"},
		{1, "1%", "1" + nbsp + "%"},
		{4.7, "4.7%", "4,7" + nbsp + "%"},
		{4.72, "4.7%", "4,7" + nbsp + "%"},
		{12.34, "12.3%", "12,3" + nbsp + "%"},
		{0.05, "0.05%", "0,05" + nbsp + "%"},
		{0.123, "0.12%", "0,12" + nbsp + "%"},
		{0.004, "0.004%", "0,004" + nbsp + "%"},
		{33.333, "33.3%", "33,3" + nbsp + "%"},
	} {
		for lang, want := range map[string]string{"en": tc.en, "fr": tc.fr} {
			c := &pageCtx{lang: lang}
			if got := c.pctHead(tc.v); got != want {
				t.Errorf("pctHead(%v) [%s] = %q, want %q", tc.v, lang, got, want)
			}
		}
	}
}

// home.party set to nothing: the hero without a party (no plates, no Brave Burst), the
// route and the gates as usual.
func TestHomePartyEmpty(t *testing.T) {
	useCppZone(t)
	f := partyFixture(t, "860217 10017 20017")
	wants(t, "party", f.body("/", 200), "has-party")
	f.stored = []StoredText{{Key: keyParty, Lang: "en", Body: ""}}
	f.site.Invalidate()
	body := f.body("/", 200)
	refuses(t, "empty party", body, "has-party", `class="party"`, `role="radiogroup"`, `class="burst"`, "-battle.png")
	wants(t, "empty party", body, `<section class="battle under-header"`, `<h1 id="hero-title"`, `<ol class="route`, `class="versus`)
}

// Without any art in the inventory, /week and /gates keep their route, columns and doors in
// pure CSS: no art-* class on the root, no /static/art/ image.
func TestWeekGatesNoArt(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	week := f.body("/week", 200)
	wants(t, "week no art", week, `<ol class="route`, `route-lg`, `<li class="stop today" aria-current="date">`)
	gates := f.body("/gates", 200)
	wants(t, "gates no art", gates, `class="versus`, `gate-door stone-door`)
	for name, body := range map[string]string{"week": week, "gates": gates} {
		refuses(t, name+" no art", body, "art-stage", "art-circle", "art-door", "art-gem", "art-star", "/static/art/")
	}
}

// The hero title scales down for the longest word of the server name (public-home.css,
// .hero-title.fit-*), the name being an editable text of 40 characters at most.
func TestTitleFit(t *testing.T) {
	for name, want := range map[string]string{
		"":                             "",
		"Brave Frontier":               "",
		"Grand Gaia Reborn":            "",
		"Chroniques":                   "fit-l",  // 10
		"Brave Frontier Resurrection":  "fit-xl", // 11
		"Les Chroniques de Grand Gaia": "fit-l",
		"Résurrection":                 "fit-xl", // 12 characters, 13 bytes
		"Ressuscitation":               "fit-xxl",
		"Abcdefghijklmnopqrstuvwx":     "fit-xxl",
	} {
		if got := titleFit(name); got != want {
			t.Errorf("titleFit(%q) = %q, want %q", name, got, want)
		}
	}
	f := newFixture(t, "en", nil)
	f.stored = append(f.stored, StoredText{Key: "site.name", Lang: "en", Body: "Brave Frontier Resurrection"})
	f.site.Flush()
	wants(t, "long name", f.body("/", 200), `<h1 id="hero-title" class="hero-title gold-text fit-xl">Brave Frontier Resurrection</h1>`)
}

// The status link of the hero: its figures, then what the link opens, read after a dash
// (never " ,"); the separators are drawn in CSS.
func TestHomeStatusLinkName(t *testing.T) {
	for lang, want := range map[string]string{
		"en": `<span class="visually-hidden"> — Server status</span></a>`,
		"fr": `<span class="visually-hidden"> — État du serveur</span></a>`,
	} {
		body := newFixture(t, lang, nil).body("/", 200)
		wants(t, "status link "+lang, body, want)
		refuses(t, "status link "+lang, body, `">,Server status`, `">,État du serveur`)
	}
}

// What the headline rate of a card or a column is, written next to it.
func TestGateRateLabel(t *testing.T) {
	for lang, want := range map[string]string{"en": "per summon", "fr": "par invocation"} {
		f := newFixture(t, lang, nil)
		for _, p := range []string{"/", "/gates"} {
			wants(t, p+" "+lang, f.body(p, 200), `<span class="rate-per">`+want+`</span>`)
		}
	}
}
