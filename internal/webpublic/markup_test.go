package webpublic

import (
	"net/http"
	"strings"
	"testing"
)

// The public redesign: what the other pages add to their markup (the element frame of the
// cards and of the comparison, the tier in the comparison banners, the mission sheet, the phone
// labels of the calendar, the ways back of the error page, the rule of the free pages).
func TestPageMarkup(t *testing.T) {
	f, _ := powerFixture(t, writePower(t, powerJSON), "", "")
	wants(t, "cards", f.body("/units", 200), `<li class="unit-card tint-thunder edge-omni">`, `<span class="unit-card-art"><img class="thumb"`)
	wants(t, "compare", f.body("/units/compare?id=860217&id=10017", 200), `<th scope="col" class="tint-fire">`,
		`<span class="compare-tags"><span class="tier-mark"><span class="visually-hidden">Tier </span>A</span>`)

	g := newFixture(t, "en", nil)
	wants(t, "mission", g.body("/missions/1001", 200), `<dl class="mission-sheet">`, `<p class="mission-place">`)
	wants(t, "calendar", g.body("/calendar", 200), `<table class="table table-airy calendar" role="table">`,
		`<span class="calendar-label" aria-hidden="true">Featured gates</span>`, `<td role="cell" class="calendar-cell-event">`)
	wants(t, "free page", g.body("/p/guide", 200), `<hr class="rule free-rule">`)
	for _, lang := range []string{"", "?lang=fr"} {
		body := g.body("/gates/999"+lang, http.StatusNotFound)
		wants(t, "not found"+lang, body, `<div class="sealed-door" aria-hidden="true">`, `<nav class="notice-ways"`)
		if lang == "" {
			wants(t, "not found", body, `aria-label="Ways back"`, `<a class="btn btn-ghost" href="/units">`, `<a class="btn btn-ghost" href="/gates">`)
		} else {
			wants(t, "not found (fr)", body, `aria-label="Pour repartir"`, `<a class="btn btn-ghost" href="/units?lang=fr">`, `<a class="btn btn-ghost" href="/gates?lang=fr">`)
		}
	}
}

// Game text the catalogue has in English only is marked lang="en" in a French page (daily
// tasks, gate caption notes), and not in an English one.
func TestUntranslatedGameTextLang(t *testing.T) {
	f := newFixture(t, "en", nil)
	wants(t, "week fr", f.body("/week?lang=fr", 200), `<p class="task-name" lang="en">Quest Explorer</p><p class="task-desc" lang="en">Complete 3 Missions</p>`)
	wants(t, "gate fr", f.body("/gates/16920?lang=fr", 200), `<p class="gate-note" lang="en">Rates up for heroes!</p>`)
	for _, p := range []string{"/week", "/gates/16920"} {
		if body := f.body(p, 200); strings.Contains(body, `class="task-desc" lang=`) || strings.Contains(body, `class="gate-note" lang=`) {
			t.Errorf("%s: lang marked in an English page", p)
		}
	}
}

// The header's logo link gives a long server name in full in its title (the name can end in
// an ellipsis there); a short one has none.
func TestLogoTitle(t *testing.T) {
	f := newFixture(t, "en", nil)
	if body := f.body("/units", 200); strings.Contains(body, `<a class="site-logo" href="/" title=`) {
		t.Error("short default name: title")
	}
	long := "Grand Gaia Revival of the Ancient Summoners"
	f.stored = append(f.stored, StoredText{Key: "site.name", Lang: "en", Body: long})
	f.site.Flush()
	body := f.body("/units", 200)
	if i := strings.Index(body, `<a class="site-logo"`); i < 0 || !strings.Contains(body[i:i+200], `title="`+long+`">`) {
		t.Errorf("long name: %.200s", body[max(i, 0):])
	}
}
