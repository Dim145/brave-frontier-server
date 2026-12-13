package events

import (
	"slices"
	"testing"
)

// Intended deviation (E58): an achievement that pays an alternate artwork ("15:<unit>:1:0:0",
// achievement 99900011 "Strategy Zone Battle No. X2") unlocks it at once, as the Merit Shop
// does; the Presents box has no type 15. The C++ logged "unhandled reward type 15" and paid
// nothing.
func TestGrantAchievementRewardAltArt(t *testing.T) {
	useCache(t, achievementCache(t))
	d := newTestDB(t)
	id := insertUser(t, d, "u1")

	for _, packed := range []string{"15:850328:1:0:0", "15:850328:1:0:0", "15:x:1", "15:0:1:0:0", "15:830518:1:0:0"} {
		if noErr(GrantAchievementReward(ctx, d, id, packed)) {
			t.Errorf("%q: reported as a present", packed)
		}
	}
	var got []int32
	for _, r := range exec(t, d, "SELECT unit_id FROM user_unit_alt_art WHERE user_id = 'u1' ORDER BY unit_id;").Rows() {
		got = append(got, r.Int32("unit_id"))
	}
	if want := []int32{830518, 850328}; !slices.Equal(got, want) {
		t.Fatalf("unlocked: %v, expected %v (once each, bad targets ignored)", got, want)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_presents;").Rows()[0].Int64("n"); n != 0 {
		t.Fatalf("%d present(s) queued", n)
	}
}
