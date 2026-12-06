package catalog

// Multilingual batch B4: the game data in a language, English as fallback key by key;
// without a column in service, all in English.

import (
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

func TestNamesInLanguage(t *testing.T) {
	s := Build(testSources())
	SetUnitTables(func() UnitTables {
		return UnitTables{Units: []packets.UnitMst{{ID: 10017, LeaderSkillID: 7, SkillID: 70, ExtraSkillID: 71}},
			Leaders: []packets.LeaderSkillMst{{LeaderSkillID: 7, Name: "Blazing Will", Description: "20% boost to Atk"}},
			Skills: []packets.SkillMst{{ID: 70, SkillName: "Flame Rush", Description: "Fire attack on all foes"},
				{ID: 71, SkillName: "Ember Fury", Description: "Powerful Fire attack"}},
			Comments: []packets.UnitCommentMst{{UnitID: 10017, Description: "A hero of Agni."}}}
	})
	t.Cleanup(func() { SetUnitTables(nil) })
	fr := map[string]string{
		"MST_UNIT_10017_NAME":            "Vargas (fr)",
		"MST_LEADERSKILLS_7_NAME":        "Volonté ardente",
		"MST_SKILLS_70_DESCRIPTION":      "Attaque de Feu sur tous les ennemis",
		"MST_DUNGEONS_DUNGEON_1000_NAME": "Prairie de l'aventurier",
		"MST_DUNGEONS_MISSION_1001_NAME": "Le départ",
	}

	check := func(t *testing.T, n Names, translated bool) {
		t.Helper()
		want := func(fr, en string) string {
			if translated {
				return fr
			}
			return en
		}
		if got := n.UnitName(10017); got != want("Vargas (fr)", "Vargas") {
			t.Errorf("unit: %q", got)
		}
		// A unit without text: English, in both cases; an unknown one: "#<id>".
		if got := n.UnitName(20017); got != "Sélena" {
			t.Errorf("unit without text: %q", got)
		}
		if got := n.UnitName(424242); got != "#424242" {
			t.Errorf("unknown unit: %q", got)
		}
		d, _ := s.UnitDetail(10017)
		d = n.Detail(10017, d)
		if d.Leader == nil || d.Leader.Name != want("Volonté ardente", "Blazing Will") || d.Leader.Desc != "20% boost to Atk" {
			t.Errorf("leader skill: %+v", d.Leader)
		}
		// The name and the description each fall back to English.
		if d.Burst == nil || d.Burst.Name != "Flame Rush" || d.Burst.Desc != want("Attaque de Feu sur tous les ennemis", "Fire attack on all foes") {
			t.Errorf("BB: %+v", d.Burst)
		}
		if d.Super == nil || d.Super.Name != "Ember Fury" {
			t.Errorf("SBB: %+v", d.Super)
		}
		if d.Lore != "A hero of Agni." {
			t.Errorf("lore: %q", d.Lore)
		}
		if got := n.Place(1001, "Mistral · Adventurer's Prairie"); got != want("Mistral · Prairie de l'aventurier", "Mistral · Adventurer's Prairie") {
			t.Errorf("place: %q", got)
		}
		if got := n.Mission(1001, "Leaving Home"); got != want("Le départ", "Leaving Home") {
			t.Errorf("mission: %q", got)
		}
		if got := n.Offer(BazaarOffer{Name: "Vargas", RewardType: 6, Target: 10017}); got != want("Vargas (fr)", "Vargas") {
			t.Errorf("offer of a unit: %q", got)
		}
		if got := n.Offer(BazaarOffer{Name: "Gem", RewardType: 1, Target: 10017}); got != "Gem" {
			t.Errorf("offer of an item: %q", got)
		}
	}

	// With no file taken: all in English, in French as in English.
	forge.ResetClientTextsForTest()
	check(t, s.In("fr"), false)
	check(t, s.In("en"), false)
	if s.In("fr").Translated() {
		t.Error("without a file, French is announced")
	}

	// The French column in service (forge): French, English as fallback.
	restore := forge.SetClientTextsMapForTest("fr", fr)
	t.Cleanup(restore)
	check(t, s.In("fr"), true)
	check(t, s.In("en"), false)
	check(t, s.In(""), false)
	check(t, s.In("es"), false) // a language without a column: English
	if !s.In("fr").Translated() {
		t.Error("the French column is not seen")
	}

	// A source set by SetTexts (tests) takes precedence over the forge.
	SetTexts(func(string) map[string]string { return nil })
	t.Cleanup(func() { SetTexts(nil) })
	check(t, s.In("fr"), false)
}
