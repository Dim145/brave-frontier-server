package events

import (
	"slices"
	"testing"

	"bfserver/internal/packets"
)

// Intended deviation (E40): an achievement reward gives a carried skill only to the Elgif,
// in the six-field form that the client reads. The C++ read the last field of any unit: the
// Level Up Campaign reward at level 5, "6:30022:1:1:2", gave Marksman Lario test skill 2
// (MST_EXTRAPASSIVESKILL_2_NAME on the fusion screen).
func TestGrantAchievementRewardElgifOnly(t *testing.T) {
	c := achievementCache(t)
	// Test skills 2 and 3 are ExtraPassiveSkillMst rows, as in the game.
	initResp(c).ExtraPassiveSkills = []packets.ExtraPassiveSkillMst{{ID: 2}, {ID: 3}, {ID: 1013400}}
	useCache(t, c)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")

	for _, packed := range []string{
		"6:30022:1:1:2",         // Level Up Campaign, level 5: Marksman Lario, no skill
		"6:60023:1:1:3",         // level 25: God Blade Mifune, no skill
		"6:30022:1:1:0:1013400", // six fields, but not the Elgif: nothing
		"6:50792:1:1:0:1013400", // the Elgif: its skill
		"6:50792:1:1:2",         // the Elgif in five fields: the client reads no skill there
	} {
		if !noErr(GrantAchievementReward(ctx, d, id, packed)) {
			t.Fatalf("%q: nothing added", packed)
		}
	}
	var list []string
	for _, r := range exec(t, d, "SELECT target_id, unit_extra_skill FROM user_presents ORDER BY present_id;").Rows() {
		list = append(list, r.String("target_id")+"/"+itoa(r.Int32("unit_extra_skill")))
	}
	if want := []string{"30022/0", "60023/0", "30022/0", "50792/1013400", "50792/0"}; !slices.Equal(list, want) {
		t.Fatalf("gifts: %v, expected %v", list, want)
	}
}
