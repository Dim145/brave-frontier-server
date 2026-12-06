package events

// Remainder of batch 128 C (review 127, 3-7): the login calendar's Honor was credited
// with no cap (friend_points + n), whereas all the other Honor credits stop at
// gme.KMaxHonorPoints without lowering a balance already above it.

import (
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
)

func TestLoginCampaignHonorCap(t *testing.T) {
	useCache(t, cache.New())
	d := newTestDB(t)
	row := &LoginCampaignDayRow{Day: 2, Rewards: []LoginCampaignPrizeRow{{Kind: "honor", Name: "H", Count: 500_000}}}
	for _, c := range []struct {
		user         string
		before, want int64
	}{
		{"low", 50, 500_050},
		{"near", 800_000, int64(gme.KMaxHonorPoints)},
		{"above", 1_200_000, 1_200_000}, // above the cap (admin): unchanged
	} {
		id := insertUser(t, d, c.user)
		exec(t, d, "UPDATE user_info SET friend_points = $1 WHERE id = $2;", c.before, c.user)
		if err := grantLoginCampaignDay(ctx, d, id, row); err != nil {
			t.Fatal(err)
		}
		if got := queryInt(t, d, "SELECT friend_points FROM user_info WHERE id = $1;", c.user); got != c.want {
			t.Errorf("%s: Honor %d -> %d, expected %d", c.user, c.before, got, c.want)
		}
	}
}
