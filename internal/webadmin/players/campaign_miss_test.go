package players

import (
	"strconv"
	"testing"

	"bfserver/internal/admincore"
	"bfserver/internal/db"
)

// TestCampaignNotForThem: a campaign for those who were away, or for new players, says why it
// left this one out.
func TestCampaignNotForThem(t *testing.T) {
	var core *admincore.Service
	e := newEnv(t, func(d *db.DB, cfg *Config) { withDiag(d, cfg); core = cfg.Service })
	now, admin := clock().Unix(), admincore.AdminActor(1, "admin", "")
	day := func(n int64) string { return strconv.FormatInt(now-n*86400, 10) }
	// P1: here for 100 days, seen yesterday; P2, not seen for 60 days, and P3, here for 2 days,
	// are those the campaigns serve.
	e.exec("INSERT INTO gumi_live_users (id, token_hash) VALUES ('G3', 'h');")
	e.exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('P3', 'G3', '', 'Cid', 1);")
	for id, at := range map[string][2]int64{"G1": {100, 1}, "G2": {100, 60}, "G3": {2, 1}} {
		e.exec("UPDATE gumi_live_users SET created_at = " + day(at[0]) + ", last_login_at = " + day(at[1]) + " WHERE id = '" + id + "';")
	}
	for _, c := range []struct {
		title string
		to    admincore.CampaignTarget
	}{{"Come back", admincore.CampaignTarget{InactiveDays: 30}}, {"Welcome", admincore.CampaignTarget{NewDays: 7}}} {
		camp, err := core.SaveCampaign(ctx, admin, 0, admincore.CampaignInput{Title: c.title, Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}}, Target: c.to})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = core.LaunchCampaign(ctx, admin, camp.ID, true); err != nil {
			t.Fatalf("%s: %v", c.title, err)
		}
	}
	_, body := e.owner().get("/players/P1?complaint=missing_gift")
	wantAll(t, "missed campaigns", body, "It is for players who had been away, and this one had played or joined too recently.",
		"It is for new players, and this one joined too long before.")
}
