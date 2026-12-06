package gme

// Common.hpp functions that read the MST tables: on the oracle's cache.

import (
	"slices"
	"testing"

	"bfserver/internal/packets"
)

func TestEvaluateFunctionReleases(t *testing.T) {
	useOracle(t)
	rules := theCache().FunctionReleaseMst()
	if len(rules) == 0 {
		t.Skip("no F_FUNCTION_RELEASE_MST")
	}
	// Feature 9 unlocks with mission 10864 ("2:10864"); "4:4" stays locked.
	none := EvaluateFunctionReleases(nil)
	opened := EvaluateFunctionReleases([]packets.UserClearMissionInfo{{MissionID: 10864}})
	if len(none) != len(rules) || len(opened) != len(rules) {
		t.Fatal("one line per function")
	}
	for i, rule := range rules {
		want := rule.Condition == "2:10864"
		if bool(opened[i].Released) != want || bool(none[i].Released) || bool(opened[i].NewFlg) {
			t.Errorf("function %d (%q): %v", rule.FunctionID, rule.Condition, opened[i].Released)
		}
	}
}

func TestUnitMstHelpers(t *testing.T) {
	useOracle(t)
	units := theCache().UnitMst()
	// A unit with several levels: min..max curve, bounds included.
	var mst packets.UnitMst
	for _, u := range units {
		if u.MaxLv > 10 && u.MaxHp > u.MinHp {
			mst = u
			break
		}
	}
	unit := packets.UserUnitInfo{UnitID: packets.U32Str(uint32(int32(mst.ID)))}
	ScaleUnitBaseStats(&unit, 1)
	if int32(unit.BaseHp) != int32(mst.MinHp) {
		t.Error("level 1: min")
	}
	ScaleUnitBaseStats(&unit, int(mst.MaxLv)+5)
	if int32(unit.BaseAtk) != int32(mst.MaxAtk) {
		t.Error("beyond the max: max")
	}
	mid := int(mst.MaxLv) / 2
	ScaleUnitBaseStats(&unit, mid)
	want := int32(mst.MinHp) + int32(float64(int32(mst.MaxHp)-int32(mst.MinHp))*float64(mid-1)/float64(int32(mst.MaxLv)-1))
	if int32(unit.BaseHp) != want {
		t.Errorf("level %d: %d, expected %d", mid, unit.BaseHp, want)
	}
	missing := packets.UserUnitInfo{UnitID: 999999999, BaseHp: 7}
	ScaleUnitBaseStats(&missing, 50)
	if missing.BaseHp != 7 {
		t.Error("without MST row: unchanged")
	}

	// The materials and their granted slots.
	materials := MaterialUnitIDs()
	var material, ordinary int32
	for _, u := range units {
		kind := int32(u.Kind)
		switch {
		case material == 0 && kind == 1:
			material = int32(u.ID)
		case ordinary == 0 && kind == 0:
			ordinary = int32(u.ID)
		}
	}
	if !materials.Contains(material) || materials.Contains(ordinary) {
		t.Errorf("material %d / ordinary %d", material, ordinary)
	}
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 9)
	for _, unitID := range []int32{material, material, ordinary} {
		exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec) VALUES ('U1', $1, 1, 1, 1, 1, 1);", unitID)
	}
	if n, err := FreeMaterialSlots(ctx, d, "U1"); err != nil || n != 2 {
		t.Errorf("FreeMaterialSlots = %d, %v", n, err)
	}
	team, err := GetTeamInfo(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	if team.Data.AddUnitCount != 402 || team.Data.WantGift != "100,200,300" || team.Data.MaxActionPoint != 18 ||
		len(team.Data.ReinforcementDeck) != 3 || team.Data.AddFriendCount != 0 {
		t.Errorf("team_info = %+v", team.Data)
	}

	// A form and its lower forms: the form first (the first evolution row).
	if evos := theCache().UnitEvoMst(); len(evos) > 0 {
		evo := evos[0]
		top := uint32(int32(evo.EvoUnitID))
		line := UnitFormWithLowerForms(top)
		if line[0] != top || !slices.Contains(line, uint32(int32(evo.UnitID))) {
			t.Errorf("evolution line of %d = %v", top, line)
		}
		if err := RecordUnitDictionary(ctx, d, "U1", top); err != nil {
			t.Fatal(err)
		}
		if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_unit_dictionary WHERE user_id = 'U1';").At(0).Int32("n"); int(n) != len(line) {
			t.Errorf("%d species registered for %d forms", n, len(line))
		}
	}
}

func TestSelectorTicketsAndSummoner(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	selectors := theCache().UnitSelectorGacha()
	if len(selectors) == 0 {
		t.Skip("no selector")
	}
	first := itoa(int32(selectors[0].SelectorID))
	exec(t, d, "INSERT INTO user_selector_tickets (user_id, ticket_id, count) VALUES ('U1', $1, 3), ('U1', 'other', 9);", first)
	tickets, err := LoadSelectorTickets(ctx, d, id)
	if err != nil || len(tickets) == 0 || tickets[0].TicketID != first || tickets[0].Count != 3 {
		t.Fatalf("tickets = %+v, %v", tickets, err)
	}
	seen := map[string]bool{}
	for _, ticket := range tickets {
		if seen[ticket.TicketID] || ticket.TicketID == "other" {
			t.Errorf("ticket %s", ticket.TicketID)
		}
		seen[ticket.TicketID] = true
	}
	exec(t, d, "INSERT INTO user_summoner (user_id, level) VALUES ('U1', 2);")
	s, err := LoadSummonerInfo(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range theCache().SummonerLevelMst() {
		if l.Lv == 2 && (s.Hp != l.BaseHp || s.Atk != l.BaseAtk || s.Def != l.BaseDef || s.Hel != l.BaseRec) {
			t.Errorf("stats of level 2 = %+v", s)
		}
	}
}
