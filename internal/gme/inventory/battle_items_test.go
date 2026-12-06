package inventory

import (
	"slices"
	"testing"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func TestParseUseItemLog(t *testing.T) {
	used, err := ParseUseItemLog("")
	if err != nil || !used.Empty() {
		t.Fatalf("empty: %v %v", used, err)
	}

	used, err = ParseUseItemLog("20000:2,20100:3,20000:1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(used.Keys(), []int32{20000, 20100}) || used.At(20000) != 3 || used.At(20100) != 3 {
		t.Fatalf("sum per item: %v", used.Keys())
	}

	for log, want := range map[string]string{
		"20000": "Invalid use-item log entry: 20000",
		"1:2:3": "Invalid use-item log entry: 1:2:3",
		",5:1":  "Invalid use-item log entry: ",
		// ISO C++: the right operand of "used[id] += count" is evaluated first.
		"x:y":  "Invalid use-item log number: y",
		"x:1":  "Invalid use-item log number: x",
		"5:0":  "Invalid use-item log number: 0",
		"5:-1": "Invalid use-item log number: -1",
		"+5:1": "Invalid use-item log number: +5",
		"5: 1": "Invalid use-item log number:  1",
		"5:1,": "Trailing use-item log delimiter",
	} {
		if _, err := ParseUseItemLog(log); exceptionWhat(err) != want {
			t.Errorf("%q: %v, expected %q", log, err, want)
		}
	}
}

func TestMissionUsesOwnedLoadout(t *testing.T) {
	c := newCache(t)
	var byDungeon util.SortedMap[int32, []int32]
	byDungeon.Set(1, []int32{100, 101})
	byDungeon.Set(3, []int32{300})
	byDungeon.Set(6, []int32{600})
	byDungeon.Set(7, []int32{700})
	byDungeon.Set(8, []int32{800}) // dungeon missing from DungeonMst
	setCacheField(t, c, "missionsByDungeon", byDungeon)
	setCacheField(t, c, "dungeonMst", []packets.DungeonMst{
		{DungeonID: 1, DungeonType: 1}, {DungeonID: 3, DungeonType: 3},
		{DungeonID: 6, DungeonType: 6}, {DungeonID: 7, DungeonType: 2},
	})
	for mission, want := range map[int32]bool{101: false, 300: false, 600: false, 700: true, 800: true, 999: true} {
		if got := MissionUsesOwnedLoadout(mission); got != want {
			t.Errorf("mission %d: %v, expected %v", mission, got, want)
		}
	}
}

func TestConsumeLoadoutItems(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	for _, slot := range [][3]int32{{0, 20000, 3}, {1, 20000, 2}, {2, 20100, 1}, {3, 20000, 0}} {
		exec(t, d, "INSERT INTO user_equip_items (user_id, disp_order, item_id, item_num) VALUES ($1, $2, $3, $4);",
			id.UserID, slot[0], slot[1], slot[2])
	}
	logs := captureLogs(t)

	var used util.SortedMap[int32, int64]
	used.Set(20000, 4)
	used.Set(20100, 5)
	used.Set(30000, 1)
	taken, err := ConsumeLoadoutItems(ctx, d, id, &used)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(taken.Keys(), []int32{20000, 20100}) || taken.At(20000) != 4 || taken.At(20100) != 1 {
		t.Fatalf("taken: %v", taken.Keys())
	}
	// Slots in order, never below zero; empty ones kept.
	bar, err := LoadEquipBar(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	want := []packets.UserEquipItemInfo{
		{ItemID: 20000, DispOrder: 0, ItemNum: 0}, {ItemID: 20000, DispOrder: 1, ItemNum: 1},
		{ItemID: 20100, DispOrder: 2, ItemNum: 0}, {ItemID: 20000, DispOrder: 3, ItemNum: 0},
	}
	if !slices.Equal(bar, want) {
		t.Fatalf("bar: %+v", bar)
	}
	if !hasLog(logs, "Battle items: u1 reported using 5 of item 20100 but the owned bar held only 1; the rest is not charged to the warehouse") ||
		!hasLog(logs, "reported using 1 of item 30000 but the owned bar held only 0") {
		t.Fatalf("log: %q", logs.Messages())
	}
}

func TestExpBooster(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "itemMst", []packets.ItemMst{
		{ID: 120000, SkillType: "79", PassiveSkillInfo: "50"},
		{ID: 120001, SkillType: "79", PassiveSkillInfo: "100"},
		{ID: 120002, SkillType: "79", PassiveSkillInfo: "50,30"}, // duration: not a quest booster
		{ID: 20000, SkillType: "2", PassiveSkillInfo: "100"},
	})
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	for _, slot := range [][3]int32{{0, 120000, 1}, {1, 120002, 1}, {2, 120001, 0}, {3, 20000, 5}} {
		exec(t, d, "INSERT INTO user_equip_bonus_items (user_id, disp_order, item_id, item_num) VALUES ($1, $2, $3, $4);",
			id.UserID, slot[0], slot[1], slot[2])
	}

	best, err := FindExpBooster(ctx, d, id)
	if err != nil || best == nil || *best != (ExpBooster{DispOrder: 0, ItemID: 120000, Percent: 50}) {
		t.Fatalf("booster: %+v %v", best, err)
	}
	exec(t, d, "INSERT INTO user_equip_bonus_items (user_id, disp_order, item_id, item_num) VALUES ($1, 4, 120001, 1);", id.UserID)
	best, _ = FindExpBooster(ctx, d, id)
	if best == nil || best.ItemID != 120001 || best.Percent != 100 {
		t.Fatalf("the strongest: %+v", best)
	}
	for range 2 { // the second spend does not go below zero
		if err := SpendExpBooster(ctx, d, id, *best); err != nil {
			t.Fatal(err)
		}
	}
	if n := scalar(t, d, "SELECT item_num FROM user_equip_bonus_items WHERE user_id = $1 AND disp_order = 4;", id.UserID); n != 0 {
		t.Fatalf("spending: %d", n)
	}

	bar, err := LoadBonusBar(ctx, d, id)
	if err != nil || len(bar) != 5 || bar[2] != (packets.UserEquipBoostItemInfo{ItemID: 120001, DispOrder: 2, ItemNum: 0}) {
		t.Fatalf("bonus bar: %+v %v", bar, err)
	}

	body := "{}"
	AppendBonusBar(&body, bar[:1])
	if body != `{"nAligJSQ":[{"kixHbe54":"120000","XuJL4pc5":"0","wgV86x1q":"1"}]}` {
		t.Fatalf("graft into {}: %s", body)
	}
	body = `{"a":1}`
	AppendBonusBar(&body, bar[:2])
	if body != `{"a":1,"nAligJSQ":[{"kixHbe54":"120000","XuJL4pc5":"0","wgV86x1q":"1"},{"kixHbe54":"120002","XuJL4pc5":"1","wgV86x1q":"1"}]}` {
		t.Fatalf("graft: %s", body)
	}
	logs := captureLogs(t)
	body = "[1]"
	AppendBonusBar(&body, bar[:1])
	empty := `{"a":1}`
	AppendBonusBar(&empty, nil)
	if body != "[1]" || empty != `{"a":1}` || !hasLog(logs, "appendBonusBar: reply left without the bonus bar") {
		t.Fatalf("rejection: %s %s %q", body, empty, logs.Messages())
	}
}
