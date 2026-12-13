package events

import (
	"context"
	"time"

	"bfserver/internal/gme/events"
	"bfserver/internal/webadmin"
)

// upcomingLogin gives the login calendar's line of the dashboard's "Coming up" block
// (improvements study, 2026-12-12): the players a calendar that does not start again has
// nothing more for.
func (m *module) upcomingLogin(ctx context.Context, _ time.Time) []webadmin.Upcoming {
	if m.s == nil || m.core == nil {
		return nil
	}
	cal, err := m.s.LoginCalendar()
	if err != nil || len(cal.Days) == 0 || (cal.Repeat != "" && cal.Repeat != events.RepeatStop) {
		return nil
	}
	n, err := m.core.LoginCalendarDone(ctx, cal.Days[len(cal.Days)-1].Day)
	if err != nil {
		m.log.Warn("login calendar: players at the last day", "err", err)
		return nil
	}
	if n == 0 {
		return nil
	}
	return []webadmin.Upcoming{{Icon: "calendar-check", Warn: true, Href: "/login-calendar",
		Text: tr.M("%d player(s) reached the last day of the login calendar: it gives them nothing more. Make it start again, or write a new one.", n)}}
}
