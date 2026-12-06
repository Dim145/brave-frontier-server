package raid

import (
	"reflect"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// originTestRaids gives mission 2000 of testCache two origin route groups, and its boss 10
// (body 9001, side 9002) its origin stats and its loot.
func originTestRaids() *forge.Raids {
	enemy := func(id, unit, hp uint32, position string) forge.RaidMonster {
		return forge.RaidMonster{ID: id, Name: "Leshy", UnitID: unit, Position: position, Hp: hp, Atk: 1100, Def: 300,
			AiID: 20, ActMin: 2, ActMax: 2}
	}
	return &forge.Raids{
		Quests: []forge.RaidQuest{{MissionID: 2000, Name: "Fire Eater", RouteGroups: 2, Bosses: []int32{10}}},
		Routes: map[int32][]forge.RaidGroup{2000: {
			{Name: "group A", Monsters: []forge.RaidMonster{enemy(33901, 30052, 10500, "180:302"), enemy(30608, 30051, 7700, "120:248")}},
			{Name: "group B", Monsters: []forge.RaidMonster{enemy(31958, 30171, 9500, "180:302")}},
		}},
		Bosses: map[int32]map[uint32]forge.RaidMonster{10: {
			9001: {ID: 9001, Name: "Edelma", Element: 6, Hp: 2000000, Atk: 2500, Def: 700, AiID: 80000, ActMin: 3, ActMax: 5,
				Skills:  []packets.MonsterSkill{{SkillID: 2000, ShowName: true}},
				Resists: &packets.AilmentResists{Poison: 100, Weak: 20, Sick: 100, Injury: 100, Curse: 100, Paralysis: 100}},
			9002: {ID: 9002, Name: "Edelma - Arms", Element: 3, Hp: 1700000, Atk: 2600, Def: 50, AiID: 20, ActMin: 8, ActMax: 8},
		}},
		BossMission: map[int32]int32{10: 2000},
		Drops: map[int32]map[uint32]forge.RaidPartDrops{10: {
			9001: {Guaranteed: []forge.RaidDropLine{{ItemID: 20001, Count: 2}},
				Random: []forge.RaidRandomLine{{ItemID: 20000, Rate: 2500, Count: 1}, {ItemID: 20002, Rate: 5000, Count: 1}}},
			9002: {Guaranteed: []forge.RaidDropLine{{ItemID: 20001, Count: 3}},
				Random: []forge.RaidRandomLine{{ItemID: 20000, Rate: 10000, Count: 1}}},
		}},
	}
}

// TestOriginBattles (extension X8) checks that without raids.json, the design numbers; with
// it, a boss's parts and the route enemies carry the capture's stats.
func TestOriginBattles(t *testing.T) {
	testCache(t)
	t.Cleanup(forge.SetRaidsForTest(nil))
	// Without a file: today's path.
	if p := InitialBossParts(10, 1); len(p) != 2 || p[0].MaxHp != 40000 || p[1].MaxHp != 13333 {
		t.Fatalf("InitialBossParts without a file: %+v", p)
	}
	if originRoute(2000) != nil || originBoss(10) != nil || originDrops(10) != nil {
		t.Fatal("without a file: original raids")
	}
	rows := partsOf(10)
	plain := partMonster(rows[0], "Edelma", 2, 40000, originPart(originBoss(10), uint32(rows[0].MonsterID)))
	if plain.Atk != 600 || plain.Def != 160 || plain.AiID != 1 || plain.ActRate == nil || *plain.ActRate != 50 ||
		plain.Visuals.Element != 1 || plain.Skills != nil {
		t.Fatalf("part without a file: %+v", plain)
	}

	forge.SetRaidsForTest(originTestRaids())
	// Each part's HP are the capture's, whatever the raid class.
	parts := InitialBossParts(10, 7)
	want := []BossPart{{9001, true, 2000000, 2000000}, {9002, false, 1700000, 1700000}}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("InitialBossParts: %+v", parts)
	}
	// A boss the file does not describe keeps the code's numbers.
	if p := InitialBossParts(11, 2); len(p) != 0 {
		t.Fatalf("unknown boss: %+v", p)
	}
	body := partMonster(rows[0], "Edelma", 2, 1234, originPart(originBoss(10), uint32(rows[0].MonsterID)))
	if body.ID != 9001 || body.Name != "Edelma" || body.Hp != 1234 || body.Atk != 2500 || body.Def != 700 ||
		body.AiID != 80000 || body.ActMin != 3 || body.ActMax != 5 || body.ActRate != nil ||
		body.Visuals == nil || body.Visuals.Element != 6 || body.Visuals.ImgA != "a1" ||
		body.Skills == nil || len(*body.Skills) != 1 || (*body.Skills)[0].SkillID != 2000 ||
		body.AilmentResists == nil || body.AilmentResists.Weak != 20 || body.ZelMaxDrop != 0 {
		t.Fatalf("original body: %+v", body)
	}
	side := partMonster(rows[1], "Edelma", 2, 99, originPart(originBoss(10), uint32(rows[1].MonsterID)))
	if side.Name != "Edelma - Arms" || side.Atk != 2600 || side.Visuals.Element != 3 || side.Skills != nil || side.AilmentResists != nil {
		t.Fatalf("original side part: %+v", side)
	}

	// A route group: the capture's stats, with no scaling and no loot.
	groups := originRoute(2000)
	if len(groups) != 2 || originRoute(2001) != nil {
		t.Fatalf("route groups: %+v", groups)
	}
	stage := originRouteStage(groups[0])
	if stage.IsBoss || len(stage.BattleMonsters) != 2 {
		t.Fatalf("wave: %+v", stage)
	}
	m := stage.BattleMonsters[1]
	if m.ID != 30608 || m.UnitID != 30051 || m.Position != "120:248" || m.Hp != 7700 || m.Atk != 1100 || m.Def != 300 ||
		m.AiID != 20 || m.ActMin != 2 || m.ActMax != 2 || m.Wait != 5 || m.Visuals != nil || m.ZelDropCount != 0 ||
		m.AuthoredCapture == nil || !*m.AuthoredCapture {
		t.Fatalf("route enemy: %+v", m)
	}
}

// TestRollPartDrops (extension X8) checks the guaranteed loot always; a rolled loot when the
// roll (1 to 10,000) does not exceed its rate, each on its own; over many rolls, the
// frequency follows the origin rate (fixed randomness).
func TestRollPartDrops(t *testing.T) {
	drops := originTestRaids().Drops[10][9001]
	fixed := func(values ...uint32) func() uint32 {
		i := 0
		return func() uint32 { v := values[i]; i++; return v }
	}
	for _, c := range []struct {
		rolls []uint32
		want  []forge.RaidDropLine
	}{
		{[]uint32{2501, 5001}, []forge.RaidDropLine{{ItemID: 20001, Count: 2}}},
		{[]uint32{2500, 5001}, []forge.RaidDropLine{{ItemID: 20001, Count: 2}, {ItemID: 20000, Count: 1}}},
		{[]uint32{10000, 5000}, []forge.RaidDropLine{{ItemID: 20001, Count: 2}, {ItemID: 20002, Count: 1}}},
		{[]uint32{1, 1}, []forge.RaidDropLine{{ItemID: 20001, Count: 2}, {ItemID: 20000, Count: 1}, {ItemID: 20002, Count: 1}}},
	} {
		if got := RollPartDrops(drops, fixed(c.rolls...)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("pulls %v: %+v, want %+v", c.rolls, got, c.want)
		}
	}
	if got := RollPartDrops(forge.RaidPartDrops{}, fixed()); len(got) != 0 {
		t.Errorf("part without loot: %+v", got)
	}

	// The origin rates, over 200,000 destroyed parts, with the server's generator at a
	// fixed seed: 25 % and 50 %, within half a point.
	util.SeedRandomEngine(20261112)
	const n = 200000
	counts := map[int32]int{}
	for i := 0; i < n; i++ {
		for _, line := range RollPartDrops(drops, originRoll) {
			counts[line.ItemID] += int(line.Count)
		}
	}
	if counts[20001] != 2*n {
		t.Errorf("guaranteed loot: %d out of %d parts", counts[20001], n)
	}
	for item, rate := range map[int32]float64{20000: 0.25, 20002: 0.50} {
		if got := float64(counts[item]) / n; got < rate-0.005 || got > rate+0.005 {
			t.Errorf("item %d: frequency %.4f, original rate %.2f", item, got, rate)
		}
	}
}

// TestPayOriginDrops (extension X8) checks that a won run pays the loot of the destroyed
// parts, one row per item; a part still standing pays nothing; without a file, the payment
// is the one from before.
func TestPayOriginDrops(t *testing.T) {
	testCache(t)
	t.Cleanup(forge.SetRaidsForTest(nil))
	d := newTestDB(t)
	freezeClock(t, testNow)
	prevRoll := originRoll
	t.Cleanup(func() { originRoll = prevRoll })

	type row struct {
		present int32
		target  string
		count   int32
		reward  int32
	}
	// One player per run: each has their own room alone.
	pay := func(user, parts string) []row {
		t.Helper()
		id := insertPlayer(t, d, user, 30)
		run := startTestRun(t, user)
		exec(t, d, "UPDATE raid_mission_boss SET parts_json = $1 WHERE room_mission_id = $2;", parts, run.ID)
		noErr(t, FinishRun(ctx, d, run, KRunWon))
		run.Result = KRunWon
		payout := must[RaidPayout](t)(PayRun(ctx, d, id, run))
		var got []row
		for _, r := range payout.Rewards {
			got = append(got, row{int32(r.PresentType), r.TargetID, int32(r.TargetCnt), int32(r.RewardType)})
		}
		return got
	}
	base := []row{{3, "", 8000, 1}, {11, "", 2000, 1}, {12, "1", 5, 1}}

	// Without a file: no part loot, no roll.
	originRoll = func() uint32 { t.Fatal("a pull without raids.json"); return 0 }
	if got := pay("a", "9001:40000:0:1,9002:13333:0:0"); !reflect.DeepEqual(got, base) {
		t.Fatalf("without a file:\n%+v\nwant\n%+v", got, base)
	}

	forge.SetRaidsForTest(originTestRaids())
	// Body destroyed, side standing: the body's guaranteed loot (2 × 20001), and the rolled
	// loot whose roll passes (20002: 5000 ≤ 5000); the other fails (2501 > 2500).
	rolls := []uint32{2501, 5000}
	originRoll = func() uint32 { v := rolls[0]; rolls = rolls[1:]; return v }
	want := append(append([]row{}, base...), row{4, "20001", 2, 2}, row{4, "20002", 1, 2})
	if got := pay("b", "9001:2000000:0:1,9002:1700000:5:0"); !reflect.DeepEqual(got, want) {
		t.Fatalf("body destroyed:\n%+v\nwant\n%+v", got, want)
	}
	if len(rolls) != 0 {
		t.Fatalf("remaining pulls: %v", rolls)
	}
	// Both parts destroyed: the guaranteed loot adds up (2 + 3 × 20001), 20000 comes from
	// both parts (1 + 1).
	rolls = []uint32{1, 9999, 10000}
	want = append(append([]row{}, base...), row{4, "20000", 2, 2}, row{4, "20001", 5, 2})
	if got := pay("c", "9001:2000000:0:1,9002:1700000:-4:0"); !reflect.DeepEqual(got, want) {
		t.Fatalf("two parts destroyed:\n%+v\nwant\n%+v", got, want)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE description = 'Raid Battle: boss part';"); n != 4 {
		t.Fatalf("%d part gifts", n)
	}
	if n := queryInt(t, d, "SELECT COALESCE(SUM(target_cnt), 0) FROM user_presents WHERE user_id = 'c' AND description = 'Raid Battle: boss part';"); n != 7 {
		t.Fatalf("%d part items for c", n)
	}
}
