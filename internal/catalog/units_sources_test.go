package catalog

import (
	"slices"
	"testing"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/packets"
)

// unitSources is testSources with an open fixed gate (2000), a rotating gate that is
// featured only one week in two (11300), and an event likewise.
func unitSources() (Sources, int64) {
	week := gme.GameWeekAt(monday.Unix())
	src := testSources()
	src.Units = append(src.Units,
		packets.UnitMst{ID: 30017, UnitName: "Lance", Rarity: 3, Element: 3, Cost: 4, MaxHp: 2500, MaxAtk: 900, MaxDef: 9999, MaxRec: 700},
		packets.UnitMst{ID: 40017, UnitName: "Eze", Rarity: 8, Element: 4, Cost: 45, MaxHp: 7600, MaxAtk: 3000, MaxDef: 2300, MaxRec: 2100})
	src.Gates = append(src.Gates, GateSource{Info: packets.GachaInfoMst{ID: 2000, Name: "Rare Summon", Gems: 5},
		Record: packets.GachaRecord{ID: 2000, Pool: []packets.GachaPull{{UnitID: 30017, Weight: 3, Name: "Lance"}, {UnitID: 20017, Weight: 1, Name: "Sélena"}}}})
	src.Gates[2].Record.Pool = []packets.GachaPull{{UnitID: 40017, Weight: 1, Name: "Eze"}} // 11300, in rotation
	src.Tiles = append(src.Tiles, packets.GachaCategory{ID: 3, DispOrder: 3, GachaIDList: "2000"})
	src.Live.FeaturedGates = func(w int64) []uint32 {
		if (w-week)%2 == 0 {
			return []uint32{16920}
		}
		return []uint32{11300}
	}
	src.Live.FeaturedEvent = func(w int64) (int, bool) { return int(((w-week)%2 + 2) % 2), true }
	src.Live.Schedules = func() []forge.ScheduleRule { return nil }
	return src, week
}

func unitTablesForTest() UnitTables {
	return UnitTables{
		Units: []packets.UnitMst{
			{ID: 10017, LeaderSkillID: 100, SkillID: 200, ExtraSkillID: 0},
			{ID: 860217, LeaderSkillID: 101, SkillID: 201, ExtraSkillID: 202, UltimateSkillID: 203, ExtraPassiveSkillID: 300},
			{ID: 424242, LeaderSkillID: 999}, // unknown to the catalog
		},
		Skills: []packets.SkillMst{{ID: 200, SkillName: "Flare Ride", Description: "5 combo Fire attack"},
			{ID: 201, SkillName: "Ragna Break", Description: "15 combo"}, {ID: 202, SkillName: "Helios Vanguard", Description: "20 combo"},
			{ID: 203, SkillName: "Ardent Flare Ride", Description: "26 combo"}, {ID: 204, SkillName: "Never named"}},
		Leaders:  []packets.LeaderSkillMst{{LeaderSkillID: 100, Name: "Fire Spirit's Power", Description: "25% boost"}, {LeaderSkillID: 101, Name: "Eidolon"}},
		Extras:   []packets.ExtraPassiveSkillMst{{ID: 300, SkillName: "Heartfelt Flame", Description: "30% boost"}},
		Evos:     []packets.UnitEvoMst{{UnitID: 10017, EvoUnitID: 860217}, {UnitID: 860217, EvoUnitID: 860217}, {UnitID: 1, EvoUnitID: 2}},
		Comments: []packets.UnitCommentMst{{UnitID: 860217, Description: "A swordsman."}},
		Offers: []events.ExchangeOffer{
			{ID: "48-6-10017", TokenID: 48, Name: "Vargas", Price: 2000, Limit: 1, RewardType: 6, TargetID: 10017, Quantity: 1},
			{ID: "48-4-20000", TokenID: 48, Name: "Cure", Price: 25, Limit: 5, RewardType: 4, TargetID: 20000, Quantity: 1},
			{ID: "50-6-50605", TokenID: 50, Name: "Lucius", Price: 1500, Limit: 2, RewardType: 6, TargetID: 50605, Quantity: 1, ExtraSkill: 7},
		},
	}
}

func TestUnitDetail(t *testing.T) {
	src, _ := unitSources()
	s := Build(src)
	SetUnitTables(unitTablesForTest)
	t.Cleanup(func() { SetUnitTables(nil) })

	d, ok := s.UnitDetail(860217)
	if !ok || d.Leader == nil || d.Leader.Name != "Eidolon" || d.Burst.Name != "Ragna Break" || d.Super.Name != "Helios Vanguard" ||
		d.Ultimate.Name != "Ardent Flare Ride" || d.Extra.Name != "Heartfelt Flame" || d.Lore != "A swordsman." {
		t.Fatalf("detail: %+v", d)
	}
	// The evolution line, from the first form to the last; a row that loops on itself is
	// ignored.
	if !slices.Equal(d.Chain, []int32{10017, 860217}) {
		t.Fatalf("line: %v", d.Chain)
	}
	d, _ = s.UnitDetail(10017)
	if d.Super != nil || d.Ultimate != nil || d.Extra != nil || d.Burst.Name != "Flare Ride" || !slices.Equal(d.Chain, []int32{10017, 860217}) {
		t.Fatalf("first form: %+v", d)
	}
	if d, ok := s.UnitDetail(20017); !ok || d.Leader != nil || len(d.Chain) != 1 {
		t.Fatalf("unit without a table: %+v", d)
	}
	if _, ok := s.UnitDetail(424242); ok {
		t.Fatal("unknown unit")
	}
	// The scale: the 99th percentile, not the outlying maximum (DEF 9,999 over 3 values: the
	// maximum here, for lack of sample size).
	if sc := s.StatScale(); sc.HP != 7600 || sc.ATK != 3000 || sc.REC != 2100 {
		t.Fatalf("scale: %+v", sc)
	}
	// Another snapshot rebuilds its index.
	s2 := Build(testSources())
	if _, ok := s2.UnitDetail(40017); ok {
		t.Fatal("index of another snapshot")
	}
}

func TestPercentile99(t *testing.T) {
	values := make([]int32, 0, 200)
	for i := int32(1); i <= 199; i++ {
		values = append(values, i)
	}
	values = append(values, 9999, 0, 0)
	if got := percentile99(values); got != 198 {
		t.Fatalf("99th percentile: %d", got)
	}
	if percentile99(nil) != 0 || percentile99([]int32{0}) != 0 || percentile99([]int32{7}) != 7 {
		t.Fatal("edge cases")
	}
}

// TestTutorialGateHidden checks that the tutorial gate is, for the site, neither on the
// rail, nor open, nor visible, as in the game after the tutorial (HideTutorialGacha removes
// its tile and its GachaInfo row); its units can no longer be summoned. With no tutorial
// gate declared, nothing changes.
func TestTutorialGateHidden(t *testing.T) {
	src, _ := unitSources()
	src.Tiles = append(src.Tiles, packets.GachaCategory{ID: 9, DispOrder: 9, GachaIDList: "1000,2000"})
	SetUnitTables(unitTablesForTest)
	t.Cleanup(func() { SetUnitTables(nil) })
	now := monday.Add(time.Hour)

	if st := Build(src).GateState(2000, now); !st.Open || !st.Visible() || st.Tutorial {
		t.Fatalf("no tutorial gate declared: %+v", st)
	}
	src.TutorialGate = 2000
	s := Build(src)
	st := s.GateState(2000, now)
	if !st.Tutorial || st.Open || st.Rail || st.Visible() {
		t.Fatalf("tutorial gate: %+v", st)
	}
	if st := s.GateState(1000, now); !st.Rail || st.Tutorial { // its tile neighbour stays
		t.Fatalf("neighbour: %+v", st)
	}
	for _, u := range s.UnitSources(30017, now) {
		if u.Kind == SourceKindGate && u.Gate == 2000 {
			t.Fatalf("hidden source: %+v", u)
		}
	}
	if a := s.Availability(now); a.Summon[30017] || a.Summon[20017] {
		t.Fatalf("units of the tutorial gate still summonable: %+v", a.Summon)
	}
}

func TestGateStateAndSources(t *testing.T) {
	src, week := unitSources()
	s := Build(src)
	SetUnitTables(unitTablesForTest)
	t.Cleanup(func() { SetUnitTables(nil) })
	now := monday.Add(time.Hour)
	nextMonday := gme.GameWeekStart(week + 1)

	if st := s.GateState(16920, now); !st.Open || !st.Featured || !st.Rotating || st.Until != nextMonday || st.Next != 0 {
		t.Fatalf("featured gate: %+v", st)
	}
	if st := s.GateState(11300, now); st.Open || st.Featured || !st.Rotating || st.Next != nextMonday {
		t.Fatalf("in rotation, not featured: %+v", st)
	}
	if st := s.GateState(2000, now); !st.Open || st.Rotating || !st.Rail {
		t.Fatalf("fixed gate: %+v", st)
	}
	if st := s.GateState(1000, now); st.Open { // on the rail, but without a pool
		t.Fatalf("gate without a pool: %+v", st)
	}
	if st := s.GateState(99, now); st.Open || st.Rail {
		t.Fatalf("unknown gate: %+v", st)
	}

	// Vargas, Fire God: its featured gate, then its first form (gate and Bazaar).
	got := s.UnitSources(860217, now)
	if len(got) != 3 {
		t.Fatalf("sources: %+v", got)
	}
	if got[0].Kind != "gate" || got[0].Unit != 10017 || got[0].Gate != 16920 || got[0].Percent != 37.5 || !got[0].Now() {
		t.Errorf("best chance first: %+v", got[0])
	}
	if got[1].Kind != "gate" || got[1].Unit != 860217 || got[1].Percent != 12.5 {
		t.Errorf("the unit itself: %+v", got[1])
	}
	if got[2].Kind != "bazaar" || got[2].Unit != 10017 || got[2].Title != "Gods" || got[2].Price != 2000 || got[2].Limit != 1 || !got[2].Featured {
		t.Errorf("Bazaar: %+v", got[2])
	}
	// Outside its week: the gate and the event announce their return.
	later := time.Unix(nextMonday+3600, 0)
	got = s.UnitSources(10017, later)
	if len(got) != 2 || got[0].Now() || got[0].State.Next != gme.GameWeekStart(week+2) || got[1].Featured || got[1].Next != gme.GameWeekStart(week+2) {
		t.Fatalf("the next week: %+v", got)
	}
	if s.UnitSources(424242, now) != nil || len(s.UnitSources(50605, now)) != 1 {
		t.Fatal("unknown unit, or Bazaar of another event")
	}

	// The offers of a Bazaar, in file order.
	offers := s.BazaarOffers(48)
	if len(offers) != 2 || offers[0].Name != "Vargas" || offers[1].RewardType != 4 || len(s.BazaarOffers(7)) != 0 {
		t.Fatalf("offers: %+v", offers)
	}
	if o := s.BazaarOffers(50); len(o) != 1 || !o[0].Elgif {
		t.Fatalf("Elgif: %+v", o)
	}

	// A rules.json window closes a gate, and says when it reopens.
	closed := now.Add(-time.Hour).Unix()
	open := now.Add(48 * time.Hour).Unix()
	src.Live.Schedules = func() []forge.ScheduleRule {
		return []forge.ScheduleRule{{ID: "travaux", Open: &open, Message: "Closed for now.", Targets: forge.Targets{Gates: []int32{2000}}},
			{ID: "ailleurs", Close: &closed, Targets: forge.Targets{Gates: []int32{777}}}}
	}
	s = Build(src)
	if st := s.GateState(2000, now); st.Open || !st.Closed || st.Message != "Closed for now." || st.Reopens != open {
		t.Fatalf("closed window: %+v", st)
	}
	if a := s.Availability(now); a.Summon[30017] || !a.Summon[10017] || !a.Bazaar[10017] || a.Bazaar[50605] {
		t.Fatalf("availability: %+v", a)
	}
}

func TestListUnits(t *testing.T) {
	src, _ := unitSources()
	s := Build(src)
	SetUnitTables(unitTablesForTest)
	t.Cleanup(func() { SetUnitTables(nil) })
	now := monday.Add(time.Hour)
	ids := func(f UnitFilter) []int32 {
		var out []int32
		for _, u := range s.ListUnits(f, now) {
			out = append(out, u.ID)
		}
		return out
	}
	// Default: descending rarity, then element, then id.
	if got := ids(UnitFilter{}); !slices.Equal(got, []int32{40017, 860217, 50605, 10017, 20017, 30017}) {
		t.Fatalf("default: %v", got)
	}
	if got := ids(UnitFilter{Elements: []string{"fire"}}); !slices.Equal(got, []int32{860217, 10017}) {
		t.Fatalf("element: %v", got)
	}
	if got := ids(UnitFilter{Rarities: []int32{8, 6}}); !slices.Equal(got, []int32{40017, 50605}) {
		t.Fatalf("rarity: %v", got)
	}
	if got := ids(UnitFilter{Source: SourceSummon}); !slices.Equal(got, []int32{860217, 10017, 20017, 30017}) {
		t.Fatalf("summonable: %v", got)
	}
	if got := ids(UnitFilter{Source: SourceBazaar}); !slices.Equal(got, []int32{10017}) {
		t.Fatalf("Bazaar: %v", got)
	}
	if got := ids(UnitFilter{Sort: SortName}); !slices.Equal(got, []int32{40017, 30017, 50605, 20017, 10017, 860217}) {
		t.Fatalf("name: %v", got)
	}
	if got := ids(UnitFilter{Sort: SortDEF}); got[0] != 30017 {
		t.Fatalf("DEF: %v", got)
	}
	// A search: best match first, the filters on top.
	if got := ids(UnitFilter{Query: "vargas"}); !slices.Equal(got, []int32{10017, 860217}) {
		t.Fatalf("search: %v", got)
	}
	if got := ids(UnitFilter{Query: "vargas", Rarities: []int32{7}}); !slices.Equal(got, []int32{860217}) {
		t.Fatalf("search and filter: %v", got)
	}
	if got := ids(UnitFilter{Query: "nowhere"}); len(got) != 0 {
		t.Fatalf("no result: %v", got)
	}
}

// TestPermanentBazaarSource checks that a unit offer of the permanent Bazaar (token
// outside the event pool) is an always-available source, with its token, price and limit;
// an item offer or an Elgif is not one (batch obtention-2026-11-13).
func TestPermanentBazaarSource(t *testing.T) {
	src, _ := unitSources()
	s := Build(src)
	SetUnitTables(func() UnitTables {
		u := unitTablesForTest()
		u.Permanent = []events.ExchangeOffer{
			{ID: "8-6-20017", TokenID: 8, Name: "Selena", Price: 600, Limit: 1, RewardType: 6, TargetID: 20017, Quantity: 1},
			{ID: "8-4-20017", TokenID: 8, Name: "Cure", Price: 5, Limit: 9, RewardType: 4, TargetID: 20017, Quantity: 1},
			{ID: "8-6-20017-1", TokenID: 8, Name: "Elgif", Price: 5, Limit: 1, RewardType: 6, TargetID: 20017, Quantity: 1, ExtraSkill: 7},
		}
		return u
	})
	t.Cleanup(func() { SetUnitTables(nil) })
	now := monday.Add(time.Hour)
	var bazaar []UnitSource
	for _, u := range s.UnitSources(20017, now) {
		if u.Kind == SourceKindBazaar {
			bazaar = append(bazaar, u)
		}
	}
	if len(bazaar) != 1 || !bazaar[0].Permanent || !bazaar[0].Now() || bazaar[0].Token != 8 || bazaar[0].Price != 600 ||
		bazaar[0].Limit != 1 || bazaar[0].Title != s.TokenName(8) || bazaar[0].Featured {
		t.Fatalf("permanent Bazaar: %+v", bazaar)
	}
	// Without a permanent offer, nothing more than before.
	SetUnitTables(unitTablesForTest)
	s = Build(src)
	for _, u := range s.UnitSources(20017, now) {
		if u.Permanent {
			t.Fatalf("permanent source without an offer: %+v", u)
		}
	}
}
