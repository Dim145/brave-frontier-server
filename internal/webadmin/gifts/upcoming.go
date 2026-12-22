package gifts

import (
	"context"
	"fmt"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/webadmin"
)

// upcoming gives the campaigns of the dashboard's "Coming up" block (improvements study,
// 2026-12-12): those that go out in the days to come, and the failed ones, which wait for an
// admin.
func (m *module) upcoming(ctx context.Context, now time.Time) []webadmin.Upcoming {
	if m.core == nil {
		return nil
	}
	list, err := m.core.UpcomingCampaigns(ctx, now.Add(webadmin.UpcomingDays*24*time.Hour).Unix())
	if err != nil {
		m.log.Warn("gifts: campaigns of the dashboard", "err", err)
		return nil
	}
	var out []webadmin.Upcoming
	for _, c := range list {
		title := c.Title
		if title == "" {
			title = fmt.Sprintf("#%d", c.ID)
		}
		every, _, _ := admincore.SplitCampaignRepeat(c.Repeat)
		last := admincore.NextOccurrence(c.ScheduledAt, c.Repeat, c.ScheduledAt) == 0
		u := webadmin.Upcoming{At: c.ScheduledAt, Icon: "gift", Href: fmt.Sprintf("%s/campaigns/%d", section, c.ID)}
		switch {
		case c.State == admincore.CampaignFailed:
			u.At, u.Warn = 0, true
			u.Text = tr.M("Gift campaign \"%s\" failed: it waits for you, and a recurring series stops there.", title)
		case last: // sent once, or the last of its series
			u.Text = tr.M("Gift campaign \"%s\" goes out.", title)
		case every == admincore.CampaignDaily:
			u.Text = tr.M("Gift campaign \"%s\" goes out, then again every day.", title)
		case every == admincore.CampaignWeekly:
			u.Text = tr.M("Gift campaign \"%s\" goes out, then again every week.", title)
		default:
			u.Text = tr.M("Gift campaign \"%s\" goes out, then again every month.", title)
		}
		out = append(out, u)
	}
	return out
}
