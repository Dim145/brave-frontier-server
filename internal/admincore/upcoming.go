package admincore

import (
	"context"

	"bfserver/internal/db"
)

// UpcomingCampaigns returns the campaigns of the dashboard's "Coming up" block (improvements
// study, 2026-12-12): the scheduled ones that go out by until, and the failed ones, which wait
// for an admin (a recurring series stops there). Oldest date first, at most 20.
func (s *Service) UpcomingCampaigns(ctx context.Context, until int64) (out []Campaign, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns"+
		" WHERE (state = 'scheduled' AND scheduled_at <= $1) OR state = 'failed'"+
		" ORDER BY scheduled_at, id LIMIT 20;", until)
	if err != nil {
		return nil, err
	}
	out = []Campaign{}
	for _, row := range rows.Rows() {
		out = append(out, readCampaign(row))
	}
	return out, nil
}

// LoginCalendarDone counts the players whose login calendar has reached its last day
// (current_day at lastDay or past it): a calendar that does not start again gives them
// nothing more (internal/gme/events/login_campaign.go).
func (s *Service) LoginCalendarDone(ctx context.Context, lastDay int32) (n int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_login_campaign WHERE current_day >= $1;", lastDay)
	if err != nil {
		return 0, err
	}
	return rows.At(0).Int64("n"), nil
}
