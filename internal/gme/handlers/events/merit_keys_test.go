package events

// Intended deviation E51: the Merit Shop sells dungeon keys (reward type 9). The key goes
// to the Present Box, the offer restocks every week, and an unknown key is refused
// before anything is spent.

import (
	"testing"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/packets"
)

// meritKeyShop sets one key offer and the key table, and gives u1 10,000 Merit Points.
func meritKeyShop(t *testing.T, reward string) *db.DB {
	t.Helper()
	d, c := setup(t)
	setField(t, c, "achievementTradeMst", []packets.AchievementTradeMst{{
		ID: 80100392, Name: "Imp Key", Price: 4000, LimitCount: 18, RewardInfo: reward,
	}})
	setField(t, c, "initrsp", packets.InitializeResp{DungeonKeys: []packets.DungeonKeyMst{
		{ID: 3, Name: "Imp Key", PossessionLimit: 50},
	}})
	if _, err := d.Exec(ctx, "UPDATE user_info SET achieve_point = 10000 WHERE id = 'u1';"); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMeritShopDungeonKeyE51(t *testing.T) {
	d := meritKeyShop(t, "9:3:1:0")

	res, err := call(t, AchievementTrade, `,"rX74GNsm":[{"Mdgsh04u":"80100392","H6k1LIxC":"2"}]`)
	if err != nil || res.IsError() {
		t.Fatalf("trade: %+v %v", res, err)
	}
	if got := scalar(t, d, "SELECT achieve_point FROM user_info WHERE id = 'u1';"); got != 2000 {
		t.Fatalf("points left %d, want 2000", got)
	}
	// Two keys, in one present of type 9 for key 3.
	if got := scalar(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'u1' AND present_type = 9"+
		" AND target_id = '3' AND target_cnt = 2;"); got != 1 {
		t.Fatalf("%d key present(s), want 1", got)
	}
	// The purchase counts in this week's period: the offer restocks every week.
	if !ev.MeritShop.RestocksWeekly(&theCache().AchievementTradeMst()[0]) {
		t.Fatal("a key offer does not restock weekly")
	}
	week := ev.MeritShop.WeekAt(gme.UnixNow())
	if got := scalar(t, d, "SELECT period FROM user_achievement_trades WHERE user_id = 'u1' AND trade_id = '80100392';"); got != week {
		t.Fatalf("period %d, want week %d", got, week)
	}
}

func TestMeritShopUnknownKeyE51(t *testing.T) {
	d := meritKeyShop(t, "9:99:1:0")

	res, err := call(t, AchievementTrade, `,"rX74GNsm":[{"Mdgsh04u":"80100392","H6k1LIxC":"1"}]`)
	if err != nil || !res.IsError() {
		t.Fatalf("unknown key accepted: %+v %v", res, err)
	}
	if got := scalar(t, d, "SELECT achieve_point FROM user_info WHERE id = 'u1';"); got != 10000 {
		t.Fatalf("points spent: %d left", got)
	}
	if got := scalar(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'u1';"); got != 0 {
		t.Fatalf("%d present(s) queued", got)
	}
	if got := scalar(t, d, "SELECT COUNT(*) FROM user_achievement_trades WHERE user_id = 'u1';"); got != 0 {
		t.Fatalf("%d purchase row(s) kept", got)
	}
}
