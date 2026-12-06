package main

import (
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

// TestGameGateListHidden checks that the fallback list of the "gate content" page receives
// each gate that has a pool, marked hidden when the game hides it: off the rail and the
// rotation (opened by a ticket), or closed by a rules.json window.
func TestGameGateListHidden(t *testing.T) {
	pool := func(unit uint32) []packets.GachaPull {
		return []packets.GachaPull{{UnitID: packets.U32Int(unit), Weight: 1, Name: "x"}}
	}
	gate := func(id int32, name string, units []packets.GachaPull) catalog.GateSource {
		return catalog.GateSource{Info: packets.GachaInfoMst{ID: packets.I32Str(id), Name: name}, Record: packets.GachaRecord{ID: packets.U32Int(id), Pool: units}}
	}
	later := time.Now().Add(24 * time.Hour).Unix() // the window only opens tomorrow
	closed := forge.ScheduleRule{ID: "closed", Open: &later, Message: "Later", Targets: forge.Targets{Gates: []int32{2100}}}
	prev := catalog.Current()
	t.Cleanup(func() { catalog.Set(prev) })
	catalog.Set(catalog.Build(catalog.Sources{
		Gates: []catalog.GateSource{gate(2000, "Rare Summon", pool(1)), gate(2100, "Closed Summon", pool(2)),
			gate(3000, "Ticket Gate", pool(3)), gate(4000, "Empty Gate", nil)},
		Tiles: []packets.GachaCategory{{ID: 1, DispOrder: 1, GachaIDList: "2000,2100,4000"}},
		Live:  catalog.Live{Schedules: func() []forge.ScheduleRule { return []forge.ScheduleRule{closed} }},
	}))
	got := map[int32]bool{}
	for _, g := range gameGateList() {
		got[g.ID] = g.Hidden
	}
	want := map[int32]bool{2000: false, 2100: true, 3000: true} // 4000: without a pool, not in the list
	if len(got) != len(want) {
		t.Fatalf("gates: %v", got)
	}
	for id, hidden := range want {
		if h, ok := got[id]; !ok || h != hidden {
			t.Errorf("gate %d: hidden %v (present %v), want %v", id, h, ok, hidden)
		}
	}
}
