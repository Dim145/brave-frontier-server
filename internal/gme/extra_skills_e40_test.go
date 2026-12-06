package gme

import (
	"slices"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// Intended deviation (E40): only the Elgif carries a skill. The C++ server read the last field
// of the parameter of every given unit: "6:30022:1:1:2" (Level Up Campaign, level 5) and
// "1:1" (Frontier Gate) gave test skills 2 and 1, with no text, which the client shows as a
// raw key on the fusion screen (MST_EXTRAPASSIVESKILL_2_NAME).
func TestElgifCarriedSkillE40(t *testing.T) {
	c := cache.New()
	c.InitializeResp().ExtraPassiveSkills = []packets.ExtraPassiveSkillMst{{ID: 1}, {ID: 2}, {ID: 1012700}}
	useCache(t, c)

	for _, tc := range []struct {
		unit, packed string
		want         int32
	}{
		{"30022", "6:30022:1:1:2", 0}, // Level Up Campaign, level 5
		{"750003", "1:1", 0},          // Frontier Gate
		{"50612", "1:01", 0},
		{"50792", "1:0:1012700", 1012700},
		{"50792", "6:50792:1:1:0:1012700", 1012700},
		{"50792", "1:0:999", 0}, // unknown skill
		{"50792x", "1:0:1012700", 0},
		{"", "1:0:1012700", 0},
	} {
		if got := ElgifRewardSkill(tc.unit, tc.packed); got != tc.want {
			t.Errorf("ElgifRewardSkill(%q, %q) = %d, want %d", tc.unit, tc.packed, got, tc.want)
		}
	}

	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	// A unit given with a skill (gift written before the fix) arrives without it;
	// the Elgif keeps its own.
	for _, u := range []packets.UserUnitInfo{
		{UnitID: 30022, UnitTypeID: 1, AddExtraPassiveSkillID: 2},
		{UnitID: packets.U32Str(KElgifUnitID), UnitTypeID: 1, AddExtraPassiveSkillID: 1012700},
	} {
		res, err := AddUserUnit(ctx, d, id, u, true)
		if err != nil {
			t.Fatal(err)
		}
		if uint32(u.UnitID) != uint32(KElgifUnitID) && res.Data.AddExtraPassiveSkillID != 0 {
			t.Errorf("returned packet for %d: carried skill %d", u.UnitID, res.Data.AddExtraPassiveSkillID)
		}
	}
	stored := func() []string {
		var out []string
		for _, r := range exec(t, d, "SELECT unit_id, add_extra_passive_skill_id FROM user_units WHERE user_id = 'U1' ORDER BY user_unit_id;").Rows() {
			out = append(out, r.String("unit_id")+"/"+itoa(r.Int32("add_extra_passive_skill_id")))
		}
		return out
	}
	if got, want := stored(), []string{"30022/0", "50792/1012700"}; !slices.Equal(got, want) {
		t.Fatalf("database: %v, want %v", got, want)
	}

	// A row written before the fix: read without its test skill, the database is not
	// rewritten.
	exec(t, d, "UPDATE user_units SET add_extra_passive_skill_id = 2 WHERE user_id = 'U1' AND unit_id = '30022';")
	units, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, d, "user_units", db.Lookup("user_id", "U1"))
	if err != nil || len(units.Data) != 2 {
		t.Fatalf("read: %+v, %v", units.Data, err)
	}
	for _, u := range units.Data {
		want := int32(0)
		if uint32(u.UnitID) == uint32(KElgifUnitID) {
			want = 1012700
		}
		if int32(u.AddExtraPassiveSkillID) != want {
			t.Errorf("read of %d: carried skill %d, want %d", u.UnitID, u.AddExtraPassiveSkillID, want)
		}
	}
	if got, want := stored(), []string{"30022/2", "50792/1012700"}; !slices.Equal(got, want) {
		t.Fatalf("database after read: %v, want %v", got, want)
	}
}
