package admincore

import (
	"context"

	"bfserver/internal/db"
)

// LoginCalendarDays returns how many players are at each day of the login calendar (the last day
// they received), and how many have not received any: the review of the calendar
// (internal/diag, docs/web/events.md).
func (s *Service) LoginCalendarDays(ctx context.Context) (byDay map[int32]int64, notStarted int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT current_day AS day, COUNT(*) AS n FROM user_login_campaign GROUP BY current_day;")
	if err != nil {
		return nil, 0, err
	}
	byDay = map[int32]int64{}
	for _, r := range rows.Rows() {
		if day := int32(r.Int64("day")); day > 0 {
			byDay[day] += r.Int64("n")
		}
	}
	none, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_info WHERE id NOT IN (SELECT user_id FROM user_login_campaign WHERE current_day > 0);")
	if err != nil {
		return nil, 0, err
	}
	return byDay, none.At(0).Int64("n"), nil
}
