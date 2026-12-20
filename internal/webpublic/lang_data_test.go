package webpublic

// Batch B4 of the multilingual work: the game data in the chosen language, taken from the
// column in use (server/client_texts.json taken by the forge), English as a per-key fallback;
// without the file, everything in English.

import (
	"testing"

	"bfserver/internal/forge"
)

func TestGameDataInChosenLanguage(t *testing.T) {
	fr := map[string]string{
		"MST_UNIT_860217_NAME":               "Vargas, dieu du feu",
		"MST_LEADERSKILLS_101_NAME":          "Eidolon (fr)",
		"MST_LEADERSKILLS_101_DESCRIPTION":   "+50 % de tout",
		"MST_SKILLS_201_NAME":                "Brise-Ragna",
		"MST_SKILLS_202_DESCRIPTION":         "Combo de 20",
		"MST_EXTRAPASSIVESKILL_300_NAME":     "Flamme sincère",
		"MST_UNIT_10017_NAME":                "Vargas (fr)",
		"MST_DUNGEONS_DUNGEON_1000_NAME":     "Prairie de l'aventurier",
		"MST_DUNGEONS_MISSION_1001_NAME":     "Le départ",
		"MST_UNITCOMMENT_860217_DESCRIPTION": "Un épéiste d'Agni.",
	}

	// Without the file: everything in English, even the French page.
	forge.ResetClientTextsForTest()
	f := newFixture(t, "en", nil)
	body := f.body("/units/860217?lang=fr", 200)
	wants(t, "fr unit page without column", body, "Vargas, Fire God", "Ragna Break", "Eidolon")
	refuses(t, "fr unit page without column", body, "Vargas, dieu du feu", "Brise-Ragna")
	// The English texts of a French page say their language (WCAG 3.1.2).
	wants(t, "fr unit page without column", body, `<blockquote class="lore-quote" lang="en">`, `<p class="skill-desc" lang="en">15 combo Fire attack</p>`)

	restore := forge.SetClientTextsMapForTest("fr", fr)
	t.Cleanup(restore)
	f = newFixture(t, "en", nil)

	// The unit page in French: name, skills (name and description, each with English as
	// fallback), description, evolution line, capture location.
	body = f.body("/units/860217?lang=fr", 200)
	wants(t, "fr unit page", body, "<h1", "Vargas, dieu du feu", "Eidolon (fr)", "50 % de tout", "Brise-Ragna", "15 combo Fire attack",
		"Helios Vanguard", "Combo de 20", "Flamme sincère", "Un épéiste d&#39;Agni.", "Vargas (fr)", "Le départ",
		"Prairie de l&#39;aventurier")
	refuses(t, "fr unit page", body, "Vargas, Fire God", "Ragna Break")
	// The fallback English description is marked, a translated one is not.
	wants(t, "fr unit page", body, `<p class="skill-desc" lang="en">15 combo Fire attack</p>`, `<p class="skill-desc">Combo de 20</p>`,
		`<blockquote class="lore-quote"><p>Un épéiste`)
	wants(t, "fr compare", f.body("/units/compare?id=860217&id=10017&lang=fr", 200), `<p class="skill-desc" lang="en">15 combo Fire attack</p>`)
	// The same unit page in English: nothing changes.
	body = f.body("/units/860217", 200)
	wants(t, "en unit page", body, "Vargas, Fire God", "Ragna Break", "Eidolon", "50% boost", "A swordsman of &lt;Agni&gt;.", "Leaving Home")
	refuses(t, "en unit page", body, "dieu du feu", "Brise-Ragna", "Le départ")
	refuses(t, "en unit page", body, `class="skill-desc" lang=`, `class="lore-quote" lang=`)

	// A unit without French: English, in a French page.
	body = f.body("/units/50605?lang=fr", 200)
	wants(t, "unit without French", body, "Lucius", "Le départ")

	// The list and a gate in French: the unit names translated, the others in English.
	body = f.body("/units?lang=fr", 200)
	wants(t, "fr list", body, "Vargas, dieu du feu", "Vargas (fr)", "Magress")
	body = f.body("/gates/16920?lang=fr", 200)
	wants(t, "fr gate", body, "Vargas, dieu du feu")
}
