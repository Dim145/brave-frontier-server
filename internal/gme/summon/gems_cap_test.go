package summon

import (
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// Intended deviation (E14): a mystery chest that gives only zel no longer lowers a gem
// balance above 9 999. The C++ server wrote "gems = MIN(gems + 0, 9999)".
func TestMysteryChestKeepsGemsAboveCap(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "u1", "g1", 1)
	prev := gChests
	gChests = []packets.MysteryChestDef{{Key: "zel-only", Rewards: []packets.MysteryChestReward{{PresentType: 3, TargetCnt: 500}}}}
	t.Cleanup(func() { gChests = prev })
	exec(t, d, "UPDATE user_info SET gems = 12000, zel = 100 WHERE id = 'u1';")
	exec(t, d, "INSERT INTO user_mystery_boxes (user_id, box_id, chest_key, expiry_ts) VALUES ('u1', 'b1', 'zel-only', $1);",
		gme.UnixNow()+3600)

	var rewards []packets.MysteryBoxRewardInfo
	var granted gme.GrantedRewards
	if ok, err := ClaimMysteryChest(ctx, d, id, "b1", &rewards, &granted); err != nil || !ok {
		t.Fatalf("ClaimMysteryChest = %v, %v", ok, err)
	}
	row := exec(t, d, "SELECT gems, zel FROM user_info WHERE id = 'u1';").At(0)
	if row.Int64("gems") != 12000 || row.Int64("zel") != 600 {
		t.Fatalf("gems %d (expected 12000, never lowered), zel %d", row.Int64("gems"), row.Int64("zel"))
	}
}
