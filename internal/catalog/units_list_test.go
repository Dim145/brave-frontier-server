package catalog

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// facetSnapshot is unitSources with types and genders, and a community unit
// (40017; 999999, unknown to the catalog, is ignored).
//
//	40017 Eze      Omni, thunder, female, community, 15,000 total
//	860217 Vargas, Fire God  7★, fire, male, SBB, UBB, ES, final form
//	50605 Lucius   6★, light, no gender
//	10017 Vargas   5★, fire, male, evolves into 860217, 7,700 total
//	20017 Sélena   5★, water, female, other material (kind 10002)
//	30017 Lance    3★, earth, no gender, fusion material (kind 1), 14,099 total
func facetSnapshot(t *testing.T) *Snapshot {
	t.Helper()
	src, _ := unitSources()
	for i := range src.Units {
		switch src.Units[i].ID {
		case 30017:
			src.Units[i].Kind = 1
		case 40017:
			src.Units[i].Sex = 2
		case 10017, 860217:
			src.Units[i].Sex = 1
		case 20017:
			src.Units[i].Kind, src.Units[i].Sex = 10002, 2
		}
	}
	s := Build(src)
	SetUnitTables(func() UnitTables {
		tb := unitTablesForTest()
		tb.Community = []int32{40017, 999999}
		return tb
	})
	t.Cleanup(func() { SetUnitTables(nil); SetTexts(nil) })
	return s
}

// testRating is a made-up rating: Eze S 90, Vargas, Fire God A 71, Vargas C 22; the others
// without a rating.
func testRating(id int32) (int, int, bool) {
	switch id {
	case 40017:
		return 90, 0, true
	case 860217:
		return 71, 1, true
	case 10017:
		return 22, 2, true
	}
	return 0, 0, false
}

func TestFacetUnits(t *testing.T) {
	s := facetSnapshot(t)
	now := monday.Add(time.Hour)
	ids := func(f UnitFilter) []int32 {
		t.Helper()
		var out []int32
		for _, u := range s.ListUnits(f, now) {
			out = append(out, u.ID)
		}
		return out
	}
	for _, c := range []struct {
		what string
		f    UnitFilter
		want []int32
	}{
		{"default", UnitFilter{}, []int32{40017, 860217, 50605, 10017, 20017, 30017}},
		{"battle units", UnitFilter{Kinds: []string{KindBattle}}, []int32{40017, 860217, 50605, 10017}},
		{"materials", UnitFilter{Kinds: []string{KindFusion, KindOther}}, []int32{20017, 30017}},
		{"evolution: none", UnitFilter{Kinds: []string{KindEvolution}}, nil},
		{"femmes", UnitFilter{Genders: []string{GenderFemale}}, []int32{40017, 20017}},
		{"hommes", UnitFilter{Genders: []string{GenderMale}}, []int32{860217, 10017}},
		{"no gender", UnitFilter{Genders: []string{GenderOther}}, []int32{50605, 30017}},
		{"community", UnitFilter{Origins: []string{OriginCommunity}}, []int32{40017}},
		{"original game", UnitFilter{Origins: []string{OriginGame}}, []int32{860217, 50605, 10017, 20017, 30017}},
		{"SBB", UnitFilter{Kits: []string{KitSBB}}, []int32{860217}},
		{"SBB, UBB and ES", UnitFilter{Kits: []string{KitSBB, KitUBB, KitES}}, []int32{860217}},
		{"final forms", UnitFilter{Final: true}, []int32{40017, 860217, 50605, 20017, 30017}},
		{"tier A", UnitFilter{Rating: testRating, Tiers: []int{1}}, []int32{860217}},
		{"tiers S and C", UnitFilter{Rating: testRating, Tiers: []int{0, 2}}, []int32{40017, 10017}},
		{"rating from 50 to 100", UnitFilter{Rating: testRating, Power: &PowerRange{Min: 50, Max: 100}}, []int32{40017, 860217}},
		{"rating from 0 to 30", UnitFilter{Rating: testRating, Power: &PowerRange{Min: 0, Max: 30}}, []int32{10017}},
		{"no rating: tier and bounds ignored", UnitFilter{Tiers: []int{1}, Power: &PowerRange{Min: 99, Max: 100}}, []int32{40017, 860217, 50605, 10017, 20017, 30017}},
		{"rating descending, units without a rating last", UnitFilter{Rating: testRating, Sort: SortPower}, []int32{40017, 860217, 10017, 50605, 20017, 30017}},
		{"rating ascending, units without a rating last", UnitFilter{Rating: testRating, Sort: SortPower, Order: OrderAsc}, []int32{10017, 860217, 40017, 50605, 20017, 30017}},
		{"sort by rating without a rating: the rarity", UnitFilter{Sort: SortPower}, []int32{40017, 860217, 50605, 10017, 20017, 30017}},
		{"nom", UnitFilter{Sort: SortName}, []int32{40017, 30017, 50605, 20017, 10017, 860217}},
		{"name, reversed", UnitFilter{Sort: SortName, Order: OrderDesc}, []int32{860217, 10017, 20017, 50605, 30017, 40017}},
		{"number", UnitFilter{Sort: SortID}, []int32{10017, 20017, 30017, 40017, 50605, 860217}},
		{"number, reversed", UnitFilter{Sort: SortID, Order: OrderDesc}, []int32{860217, 50605, 40017, 30017, 20017, 10017}},
		{"total", UnitFilter{Sort: SortTotal}, []int32{40017, 30017, 10017, 860217, 50605, 20017}},
		{"rarity ascending", UnitFilter{Order: OrderAsc}, []int32{30017, 10017, 20017, 50605, 860217, 40017}},
		{"DEF croissante", UnitFilter{Sort: SortDEF, Order: OrderAsc}, []int32{860217, 50605, 20017, 10017, 40017, 30017}},
	} {
		if got := ids(c.f); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
	// Obtainable now: the union of the four ways.
	a := s.Availability(now)
	var anyWay []int32
	for _, u := range s.ListUnits(UnitFilter{}, now) {
		if a.Summon[u.ID] || a.Bazaar[u.ID] || a.Capture[u.ID] || a.Reward[u.ID] {
			anyWay = append(anyWay, u.ID)
		}
	}
	if got := ids(UnitFilter{Source: SourceNow}); len(anyWay) == 0 || !slices.Equal(got, anyWay) {
		t.Errorf("obtainable now: %v, want %v", got, anyWay)
	}
	// A gate's pool: the units its pool names.
	var inGate []int32
	for _, u := range s.ListUnits(UnitFilter{}, now) {
		if slices.Contains(u.Gates, 16920) {
			inGate = append(inGate, u.ID)
		}
	}
	if got := ids(UnitFilter{Gate: 16920}); len(inGate) == 0 || !slices.Equal(got, inGate) {
		t.Errorf("gate 16920: %v, want %v", got, inGate)
	}
	if got := ids(UnitFilter{Gate: 424242}); len(got) != 0 {
		t.Errorf("unknown gate: %v", got)
	}
	if !s.UnitFinal(860217) || s.UnitFinal(10017) || !s.UnitCommunity(40017) || s.UnitCommunity(10017) {
		t.Errorf("final form, community")
	}
	if sbb, ubb, es := s.UnitHas(860217); !sbb || !ubb || !es {
		t.Errorf("skills of 860217: %v %v %v", sbb, ubb, es)
	}
	if sbb, ubb, es := s.UnitHas(10017); sbb || ubb || es {
		t.Errorf("skills of 10017: %v %v %v", sbb, ubb, es)
	}
}

// The counts: each facet counts the units that pass all the other filters.
func TestFacetCounts(t *testing.T) {
	s := facetSnapshot(t)
	now := monday.Add(time.Hour)
	res := s.FacetUnits(UnitFilter{Elements: []string{"fire"}, Rating: testRating, Tiers: []int{1}}, now)
	if len(res.Units) != 1 || res.Units[0].ID != 860217 {
		t.Fatalf("fire and tier A: %v", res.Units)
	}
	c := res.Counts
	// The element counts without the element filter (but with tier A).
	if !maps.Equal(c.Element, map[string]int{"fire": 1}) {
		t.Errorf("elements: %v", c.Element)
	}
	// The tier counts without the tier filter (but with fire): Vargas, Fire God A, Vargas C.
	if !maps.Equal(c.Tier, map[int]int{1: 1, 2: 1}) {
		t.Errorf("tiers: %v", c.Tier)
	}
	if !maps.Equal(c.Rarity, map[int32]int{7: 1}) || !maps.Equal(c.Kind, map[string]int{KindBattle: 1}) ||
		!maps.Equal(c.Gender, map[string]int{GenderMale: 1}) || !maps.Equal(c.Origin, map[string]int{OriginGame: 1}) {
		t.Errorf("rarity %v, kind %v, gender %v, origin %v", c.Rarity, c.Kind, c.Gender, c.Origin)
	}
	if !maps.Equal(c.Kit, map[string]int{KitSBB: 1, KitUBB: 1, KitES: 1}) || c.Final != 1 || c.Source[SourceAny] != 1 {
		t.Errorf("skills %v, final forms %d, sources %v", c.Kit, c.Final, c.Source)
	}

	// No filter: each option counts all its units.
	c = s.FacetUnits(UnitFilter{}, now).Counts
	if !maps.Equal(c.Element, map[string]int{"fire": 2, "water": 1, "earth": 1, "thunder": 1, "light": 1}) || c.Source[SourceAny] != 6 ||
		c.Final != 5 || c.Gender[GenderFemale] != 2 || c.Kind[KindBattle] != 4 || c.Origin[OriginCommunity] != 1 || len(c.Tier) != 0 {
		t.Errorf("no filter: %+v", c)
	}
	// One requested skill: the others count among the units that have it.
	c = s.FacetUnits(UnitFilter{Kits: []string{KitUBB}}, now).Counts
	if c.Kit[KitSBB] != 1 || c.Kit[KitUBB] != 1 {
		t.Errorf("skills with UBB: %v", c.Kit)
	}
}

// Search and sort by name follow the page's language, with English as fallback.
func TestFacetUnitsInLanguage(t *testing.T) {
	s := facetSnapshot(t)
	SetTexts(func(lang string) map[string]string {
		if lang == "fr" {
			return map[string]string{"MST_UNIT_30017_NAME": "Zacharie la Lance"}
		}
		return nil
	})
	now := monday.Add(time.Hour)
	ids := func(f UnitFilter) []int32 {
		var out []int32
		for _, u := range s.ListUnits(f, now) {
			out = append(out, u.ID)
		}
		return out
	}
	fr := s.In("fr")
	if got := ids(UnitFilter{Query: "zacharie", Names: fr}); !slices.Equal(got, []int32{30017}) {
		t.Errorf("French name: %v", got)
	}
	if got := ids(UnitFilter{Query: "zacharie"}); len(got) != 0 {
		t.Errorf("French name in English: %v", got)
	}
	if got := ids(UnitFilter{Query: "lance", Names: fr}); !slices.Equal(got, []int32{30017}) {
		t.Errorf("English name in French: %v", got)
	}
	if got := ids(UnitFilter{Sort: SortName, Names: fr}); !slices.Equal(got, []int32{40017, 50605, 20017, 10017, 860217, 30017}) {
		t.Errorf("sort by name in French: %v", got)
	}
}
