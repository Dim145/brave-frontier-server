package webpublic

import (
	"net/http"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// Batch AA1: the alternate artwork of a unit: a third view on its page, how to unlock it,
// its images under /img/unit/, the list's filter.
func TestUnitAltArt(t *testing.T) {
	f := newFixture(t, "en", nil)
	src := f.sources()
	for i := range src.Units {
		switch src.Units[i].ID {
		case 860217:
			src.Units[i].ExtHomeImgPos = "0:0"
		case 10017:
			src.Units[i].ExtDetailImgPos = "1:1" // files missing: no view, nothing sells it
		}
	}
	src.Trades = []packets.AchievementTradeMst{{ID: 99700099, Name: "Alternate Art: Vargas", Price: 10000,
		RewardInfo: "15:860217:1:0:0", StartDate: "2020-01-01 00:00:00", EndDate: "2037-12-31 23:59:59"}}
	src.Achievements = []packets.AchievementSubjectMst{{ID: 99900011, Name: "Cleared in 30 Turns", RewardInfo: "15:860217:1:0:0"}}
	snap := catalog.Build(src)
	f.site.cfg.Catalog = func() *catalog.Snapshot { return snap }
	f.image("unit/img/unit_ills_full_860217_2.png", pngHeader(600, 500))
	f.image("unit/img/unit_ills_thum_860217_2.png", pngHeader(102, 102))

	body := f.body("/units/860217", 200)
	wants(t, "unit page", body, `<div class="unit-visual">`, `<fieldset class="view-switch">`,
		`<input type="radio" name="unit-view" id="unit-view-alt" value="alt"><span>Alternate art</span>`,
		`<img class="unit-art unit-art-alt" src="/img/unit/860217-full-alt.png" alt="Vargas, Fire God, alternate artwork" width="600" height="500" loading="lazy" decoding="async">`,
		`<h3 class="source-kind">`, "Alternate artwork</h3>", `<img class="thumb" src="/img/unit/860217-alt.png"`,
		`<span class="source-name">Merit Shop</span>`, `<span class="source-chance">10,000 Merit points</span>`,
		`<span class="source-name">Cleared in 30 Turns</span>`, `<span class="source-chance">achievement</span>`,
		"Unlocks it for this form; the battle sprite stays the same")
	refuses(t, "unit page", body, "views-3", `id="unit-view-battle"`)

	body = f.body("/units/10017", 200)
	refuses(t, "unit without the files", body, "unit-view-alt", "unit-art-alt")
	wants(t, "unit without the files", body, "This unit has an alternate artwork, but nothing sells or awards it at the moment.")
	refuses(t, "unit without an alternate artwork", f.body("/units/30017", 200), "Alternate artwork", "unit-view-alt")

	wants(t, "unit page (fr)", f.body("/units/860217?lang=fr", 200), "<span>Art alternatif</span>",
		`<span class="source-name">Boutique Merit</span>`, i18n.Num(10000).In("fr")+" points Merit")

	for target, code := range map[string]int{"/img/unit/860217-full-alt.png": 200, "/img/unit/860217-alt.png": 200,
		"/img/unit/10017-full-alt.png": 404, "/img/unit/30017-alt.png": 404} {
		if w := f.get(target); w.Code != code || (code == http.StatusOK && w.Header().Get("Content-Type") != "image/png") {
			t.Errorf("%s: %d %s, want %d", target, w.Code, w.Header().Get("Content-Type"), code)
		}
	}

	list := f.body("/units?alt=1", 200)
	wants(t, "list filtered", list, `name="alt" value="1" checked`, "With an alternate artwork", `<a href="/units/860217">Vargas, Fire God</a>`,
		`<a href="/units/10017">Vargas</a>`)
	refuses(t, "list filtered", list, `<a href="/units/30017">`)
}
