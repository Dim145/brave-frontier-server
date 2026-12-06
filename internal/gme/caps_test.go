package gme

import (
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
)

// Review 127, finding 3-7 (test ported from l127_c_gifts_test.go): ClaimGifts credited
// zel, Honor and karma without a cap ("zel = zel + $1"), whereas PresentReceipt, ItemSell,
// the automatic sale and MissionEnd cap zel and karma at 99 999 999, and
// CreditHelperLender caps Honor at KMaxHonorPoints. Before: 100 000 199 zel and
// 1 000 009 Honor.
func TestClaimGiftsCaps(t *testing.T) {
	c := cache.New()
	useCache(t, c)
	c.UserInfoResp().Gift = []packets.GiftItemMst{
		{ID: 100, Type: 1, Possession: 300}, // zel
		{ID: 200, Type: 2, Possession: 10},  // Honor
		{ID: 400, Type: 4, Possession: 50},  // karma
	}
	d := newTestDB(t)
	b := insertUser(t, d, "B", "GB", 1)
	exec(t, d, "UPDATE user_info SET zel = 99999899, friend_points = 999999, karma = 120000000 WHERE id = 'B';")
	ids := ""
	for _, giftID := range []int{100, 200, 400} {
		if ids != "" {
			ids += ","
		}
		ids += itoa(exec(t, d, "INSERT INTO user_gifts (user_id, from_user_id, gift_id, day, received)"+
			" VALUES ('B', 'X', $1, '2026-11-08', 0) RETURNING id;", giftID).At(0).Int64("id"))
	}
	if paid, err := ClaimGifts(ctx, d, b, ids); err != nil || paid != 3 {
		t.Fatalf("ClaimGifts = %d, %v", paid, err)
	}
	row := exec(t, d, "SELECT zel, friend_points, karma FROM user_info WHERE id = 'B';").At(0)
	zel, honor, karma := row.Int64("zel"), row.Int64("friend_points"), row.Int64("karma")
	if zel != 99999999 || honor != int64(KMaxHonorPoints) || karma != 120000000 {
		t.Fatalf("after ClaimGifts: zel %d (cap 99,999,999), Honor %d (cap %d), karma %d (above the cap, does not decrease: 120,000,000)",
			zel, honor, KMaxHonorPoints, karma)
	}
}
