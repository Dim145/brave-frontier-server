package challenges

import (
	"testing"

	"bfserver/internal/forge"
)

// TestRaidPageOrigin (extension X8) checks that the raids page says what is served. Without
// server/raids.json taken at startup, the code's values everywhere; with it, the banner of
// the original raids and, mission by mission, the original capture or the code's values.
func TestRaidPageOrigin(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	t.Cleanup(forge.SetRaidsForTest(nil))

	r := b.get("/challenges/raids")
	checkPage(t, "raids without a file", r, 200, "Battles served", "file was taken at startup", "server/raids.json",
		"route: code values", `href="/import"`)
	absent(t, "raids without a file", r, "original capture", "Original raids served", "original drops (")

	// A file taken: mission 2000 has an original route group, the others nothing.
	forge.SetRaidsForTest(&forge.Raids{
		Quests: []forge.RaidQuest{{MissionID: 2000, Name: "Fire Eater", RouteGroups: 1}},
		Routes: map[int32][]forge.RaidGroup{2000: {{Name: "group", Monsters: []forge.RaidMonster{
			{ID: 33901, Name: "Leshy", UnitID: 30052, Position: "180:302", Hp: 10500, Atk: 1100, Def: 300, AiID: 20, ActMin: 2, ActMax: 2}}}}},
		Bosses:      map[int32]map[uint32]forge.RaidMonster{},
		BossMission: map[int32]int32{},
		Drops:       map[int32]map[uint32]forge.RaidPartDrops{},
	})
	r = b.get("/challenges/raids")
	checkPage(t, "original raids", r, 200, "Original raids served", `href="/overlay/file/server/raids.json"`,
		"1 mission(s) get something from it", "route: <strong>original capture</strong> (1 group(s))",
		"route: code values")
	absent(t, "original raids", r, "file was taken at startup")

	// The file removed at the next startup: the code's values again.
	forge.SetRaidsForTest(nil)
	r = b.get("/challenges/raids")
	checkPage(t, "raids, file removed", r, 200, "file was taken at startup", "route: code values")
	absent(t, "raids, file removed", r, "original capture")
}
