package gifts

import (
	"context"
	"strings"
	"testing"

	"bfserver/internal/admincore"
)

// TestUpcomingCampaigns: the dashboard shows the scheduled campaigns of the next 14 days with
// their repetition, and the failed ones first.
func TestUpcomingCampaigns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := admincore.AdminActor(1, "admin", "127.0.0.1")
	at := testNow.Unix() + 2*86400
	save := func(title string, at int64, repeat string) admincore.Campaign {
		c, err := e.core.SaveCampaign(ctx, admin, 0, admincore.CampaignInput{Title: title, Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}},
			Target: admincore.CampaignTarget{All: true}, ScheduledAt: at, Repeat: repeat})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	weekly := save("Monday gems", at, admincore.CampaignWeekly)
	failed := save("Broken", at, "")
	if _, err := e.core.ScheduleCampaign(ctx, admin, weekly.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_gift_campaigns SET state = 'failed' WHERE id = $1;", failed.ID); err != nil {
		t.Fatal(err)
	}
	r := e.owner().get("/")
	broken := strings.Index(r.body, "Gift campaign &#34;Broken&#34; failed")
	monday := strings.Index(r.body, "Gift campaign &#34;Monday gems&#34; goes out, then again every week.")
	if r.code != 200 || broken < 0 || monday < broken {
		t.Fatalf("dashboard: %d, failed at %d, weekly at %d", r.code, broken, monday)
	}
}
