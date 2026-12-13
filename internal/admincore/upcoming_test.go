package admincore

import (
	"context"
	"testing"
	"time"
)

// TestUpcomingCampaigns: the campaigns of the dashboard's "Coming up" block are the scheduled
// ones due by the bound and the failed ones, by date.
func TestUpcomingCampaigns(t *testing.T) {
	_, d := newService(t)
	const now, day = int64(1_800_000_000), int64(86400)
	s := New(Options{DB: d, Now: func() time.Time { return time.Unix(now, 0) }, Log: quiet})
	ctx := context.Background()
	in := func(title string, at int64, repeat string) CampaignInput {
		return CampaignInput{Title: title, Rewards: gems(1), Target: CampaignTarget{All: true}, ScheduledAt: at, Repeat: repeat}
	}
	soon := draft(t, s, in("Soon", now+2*day, CampaignWeekly))
	late := draft(t, s, in("Late", now+30*day, ""))
	failed := draft(t, s, in("Failed", now+day, ""))
	draft(t, s, in("Draft", now+day, ""))
	for _, c := range []Campaign{soon, late} {
		if _, err := s.ScheduleCampaign(ctx, admin, c.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, d, "UPDATE admin_gift_campaigns SET state = 'failed' WHERE id = $1;", failed.ID)
	list, err := s.UpcomingCampaigns(ctx, now+14*day)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != failed.ID || list[1].ID != soon.ID || list[1].Repeat != CampaignWeekly {
		t.Fatalf("upcoming campaigns: %+v", list)
	}
	if list, _ := s.UpcomingCampaigns(ctx, now+31*day); len(list) != 3 || list[2].ID != late.ID {
		t.Fatalf("upcoming campaigns over a month: %+v", list)
	}
}

// TestLoginCalendarDone counts the players at the last day of the login calendar or past it.
func TestLoginCalendarDone(t *testing.T) {
	s, d := newService(t)
	for _, row := range []struct {
		id  string
		day int32
	}{{"u1", 4}, {"u2", 7}, {"u3", 9}} {
		exec(t, d, "INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ($1, $2, '');", row.id, row.day)
	}
	for last, want := range map[int32]int64{7: 2, 4: 3, 10: 0} {
		if n, err := s.LoginCalendarDone(context.Background(), last); err != nil || n != want {
			t.Errorf("last day %d: %d players, %v; want %d", last, n, err, want)
		}
	}
}
