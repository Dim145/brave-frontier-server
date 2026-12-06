package inventory

import (
	"slices"
	"testing"

	"bfserver/internal/packets"
)

func TestFeSkillSet(t *testing.T) {
	if s := FeSkillSetParse(""); len(s.Groups) != 0 {
		t.Fatalf("empty: %+v", s)
	}
	if s := FeSkillSetParse("0"); len(s.Groups) != 0 {
		t.Fatalf("\"0\": %+v", s)
	}

	// A group of fewer than two fields is skipped; "" and "0" are not skills.
	s := FeSkillSetParse("4@3500000:0::1000000005/x/10@1000000009/1@")
	want := []FeSkillGroup{
		{Category: "4", Skills: []string{"3500000", "1000000005"}},
		{Category: "10", Skills: []string{"1000000009"}},
		{Category: "1", Skills: []string{}},
	}
	if len(s.Groups) != len(want) {
		t.Fatalf("groups: %+v", s.Groups)
	}
	for i := range want {
		if s.Groups[i].Category != want[i].Category || !slices.Equal(s.Groups[i].Skills, want[i].Skills) {
			t.Fatalf("group %d: %+v", i, s.Groups[i])
		}
	}
	if !s.Has("1000000005") || s.Has("0") || s.Size() != 3 {
		t.Fatalf("has/size: %v %v %d", s.Has("1000000005"), s.Has("0"), s.Size())
	}

	// add: into its group, otherwise a new group at its place (unreadable category: INT64_MAX,
	// so at the end).
	s.Add("1", "740000")    // existing group "1" (empty)
	s.Add("2", "2220000")   // before the first group numbered > 2: "4", at the head
	s.Add("x", "9")         // unreadable (INT64_MAX): at the end
	s.Add("10", "11000001") // existing group
	// ISO C++: add does not re-sort the groups read; only a new group looks for its place.
	if got := s.Str(); got != "2@2220000/4@3500000:1000000005/10@1000000009:11000001/1@740000/x@9" {
		t.Fatalf("Str: %s", got)
	}

	for text, want := range map[string]int64{"0": 0, "12": 12, "-5": -5, "9223372036854775807": 1<<63 - 1} {
		if v, ok := FeSkillSetID(text); !ok || v != want {
			t.Errorf("id(%q) = %d %v", text, v, ok)
		}
	}
	for _, text := range []string{"", "+1", " 1", "1a", "9223372036854775808"} {
		if _, ok := FeSkillSetID(text); ok {
			t.Errorf("id(%q) should fail", text)
		}
	}
	if got := FeSkillSetSplit("a//b/", '/'); !slices.Equal(got, []string{"a", "", "b", ""}) {
		t.Fatalf("split: %q", got)
	}
}

func TestMixOrders(t *testing.T) {
	orders, ok := ParseMixOrders("1009:2,1036:1,1009:3")
	if !ok || !slices.Equal(orders, []MixOrder{{1009, 2}, {1036, 1}, {1009, 3}}) {
		t.Fatalf("orders: %v %v", orders, ok)
	}
	if orders, ok := ParseMixOrders("1009:2147483647"); !ok || orders[0].Count != 2147483647 {
		t.Fatalf("int32 cap: %v %v", orders, ok)
	}
	for _, csv := range []string{"", "1009", "1009:0", "0:1", "1009:2,", "1009:-1", "1009:+1",
		"1009:2:3", "1009:2147483647,1:1", "a:1"} {
		if _, ok := ParseMixOrders(csv); ok {
			t.Errorf("%q should be rejected", csv)
		}
	}

	cost, ok := ParseMixMaterials("10000:1,,10300:2,10000:3")
	if !ok || !slices.Equal(cost.Keys(), []int32{10000, 10300}) || cost.At(10000) != 4 || cost.At(10300) != 2 {
		t.Fatalf("materials: %v %v", cost.Keys(), ok)
	}
	if cost, ok := ParseMixMaterials(""); !ok || !cost.Empty() {
		t.Fatalf("empty materials: %v", ok)
	}
	for _, m := range []string{"10000", "10000:0", "a:1", "10000:1:2"} {
		if _, ok := ParseMixMaterials(m); ok {
			t.Errorf("%q should be malformed", m)
		}
	}
}

func TestOmniPlus(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "unitEvoOmniMst", []packets.UnitEvoOmniMst{
		{Cost: 54, OmniLevel: 1, StatAward: packets.I32ColonList{150, 60, 60, 60}, Unk1: 5},
		{Cost: 54, OmniLevel: 3, StatAward: packets.I32ColonList{900, 360, 360, 360, 7}, Unk1: 10},
		{Cost: 54, OmniLevel: 3, StatAward: packets.I32ColonList{1, 1, 1, 1}, Unk1: 99}, // second row ignored
		{Cost: 60, OmniLevel: 2, StatAward: packets.I32ColonList{450}, Unk1: 5},
	})
	cases := []struct {
		cost, level int32
		bonus       [4]int32
		sp          int32
	}{
		{54, 0, [4]int32{}, 0},
		{54, 1, [4]int32{150, 60, 60, 60}, 5},
		{54, 2, [4]int32{}, 0},
		{54, 3, [4]int32{900, 360, 360, 360}, 10},
		{60, 2, [4]int32{450, 0, 0, 0}, 5},
		{40, 1, [4]int32{}, 0},
	}
	for _, tc := range cases {
		if got := OmniImpBonus(tc.cost, tc.level); got != tc.bonus {
			t.Errorf("OmniImpBonus(%d, %d) = %v", tc.cost, tc.level, got)
		}
		if got := OmniSpStep(tc.cost, tc.level); got != tc.sp {
			t.Errorf("OmniSpStep(%d, %d) = %d", tc.cost, tc.level, got)
		}
	}
}

func TestDbbHelpers(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "dbbMst", []packets.DbbMst{
		{ID: 190501, UnitID1: 810338, UnitID2: 810318},
		{ID: 190503, UnitID1: 830598, UnitID2: 830528},
	})

	var tier int32
	for species, want := range map[string][2]int32{
		"87102601": {1, 1}, "87602603": {6, 3}, "87302602_1": {3, 2},
		"87102604": {0, 0}, "87102501": {0, 0}, "87702601": {0, 0}, "x": {0, 0}, "": {0, 0},
	} {
		tier = 0
		if got := DbbGolemElement(species, &tier); got != want[0] || tier != want[1] {
			t.Errorf("golem %q: element %d tier %d", species, got, tier)
		}
	}
	if DbbGolemElement("87402601", nil) != 4 {
		t.Error("nil tier")
	}

	if DbbIDForPair("810318", "810338") != "190501" || DbbIDForPair("810338", "810318") != "190501" ||
		DbbIDForPair("810338", "830528") != "" {
		t.Error("DbbIDForPair")
	}
	if DbbElementPair(1, 1) != 11 || DbbElementPair(6, 1) != 16 || DbbElementPair(0, 3) != 0 || DbbElementPair(2, 7) != 0 {
		t.Error("DbbElementPair")
	}

	// Rarity 8, SBB 10, max level (if known), and a partner in the catalog.
	if !DbbEligible("810338", 8, 10, 150, 150) || !DbbEligible("830528", 8, 10, 1, 0) {
		t.Error("DbbEligible: eligible")
	}
	for _, args := range [][4]int32{{7, 10, 150, 150}, {8, 9, 150, 150}, {8, 10, 149, 150}} {
		if DbbEligible("810338", args[0], args[1], args[2], args[3]) {
			t.Errorf("DbbEligible %v", args)
		}
	}
	if DbbEligible("10011", 8, 10, 150, 150) {
		t.Error("DbbEligible: without a partner")
	}

	// The unit archive does not have the species (empty archive): the stored column.
	if DbbElementOf("810338", "thunder") != 4 || DbbElementOf("x", "dark") != 6 || DbbElementOf("1", "") != 0 {
		t.Error("DbbElementOf")
	}
}

func TestFillDbb(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	a := insertUnit(t, d, "u1", 810338, 150, "dbb_unlocked=1")
	b := insertUnit(t, d, "u1", 810318, 150, "dbb_unlocked=1")
	open := insertUnit(t, d, "u1", 830598, 150, "dbb_unlocked=1")
	insertUnit(t, d, "u1", 10011, 1, "")
	exec(t, d, "INSERT INTO user_unit_dbb (user_id, user_unit_id, bonded_user_unit_id, dbb_id, bond_level)"+
		" VALUES ('u1', $1, $2, '190501', 3);", a, b)

	var info []packets.UserUnitDbbInfo
	var levels []packets.UserUnitDbbLevelInfo
	if err := FillDbb(ctx, d, id, &info, &levels, []int32{int32(b), 777}); err != nil {
		t.Fatal(err)
	}
	wantInfo := []packets.UserUnitDbbInfo{
		{UserUnitID: packets.I32Str(a), BondedUserUnitID: itoa(b)},
		{UserUnitID: packets.I32Str(b), BondedUserUnitID: itoa(a)},
		{UserUnitID: packets.I32Str(open)},
		{UserUnitID: 777},
	}
	if !slices.Equal(info, wantInfo) {
		t.Fatalf("dbb_info: %+v", info)
	}
	if !slices.Equal(levels, []packets.UserUnitDbbLevelInfo{{UserID: "u1", DbbID: "190501", MainUnitID: "810338", BondLevel: 3}}) {
		t.Fatalf("dbb_level_info: %+v", levels)
	}

	// The std::optional blocks are engaged even when empty.
	var resp packets.DbbBondResp
	if err := FillDbbOptional(ctx, d, insertUser(t, d, "u2"), &resp.DbbInfo, &resp.DbbLevelInfo, nil); err != nil {
		t.Fatal(err)
	}
	if got := string(packets.Marshal(&resp)); got != `{"6FrKacq7":[{"Kn51uR4Y":""}],"sxorQ3Mb":[],"tR4katob":[]}` {
		t.Fatalf("response: %s", got)
	}
}
