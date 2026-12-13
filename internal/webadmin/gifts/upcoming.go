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
		u := webadmin.Upcoming{At: c.ScheduledAt, Icon: "gift", Href: fmt.Sprintf("%s/campaigns/%d", section, c.ID)}
		switch {
		case c.State == admincore.CampaignFailed:
			u.At, u.Warn = 0, true
			u.Text = tr.M("Gift campaign \"%s\" failed: it waits for you, and a recurring series stops there.", title)
		case c.Repeat == admincore.CampaignWeekly:
			u.Text = tr.M("Gift campaign \"%s\" goes out, then again every week.", title)
		case c.Repeat == admincore.CampaignMonthly:
			u.Text = tr.M("Gift campaign \"%s\" goes out, then again every month.", title)
		default:
			u.Text = tr.M("Gift campaign \"%s\" goes out.", title)
		}
		out = append(out, u)
	}
	return out
}
