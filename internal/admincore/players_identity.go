package admincore

// What the identity card of a player shows besides the sheet: when they joined and how
// regularly they log in. Nothing here writes.

import (
	"context"
	"time"

	"bfserver/internal/db"
)

// Logins is a player's login record.
type Logins struct {
	Registered int64 // creation of their device row (gumi_live_users.created_at), 0 if unknown
	Total      int64 // days with a login
	// Streak: consecutive days, today or yesterday included; 0 when it is broken (the game
	// itself only resets it at the next login).
	Streak int64
}

// PlayerLogins returns a player's login record; ErrNoPlayer if they do not exist.
func (s *Service) PlayerLogins(ctx context.Context, id string) (l Logins, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COALESCE(g.created_at, 0) AS created, COALESCE(a.login_cnt, 0) AS total,"+
		" COALESCE(a.serial_login_day, 0) AS streak, COALESCE(a.last_login_day, 0) AS last_day"+
		" FROM user_info u LEFT JOIN gumi_live_users g ON g.id = u.gumi_user_id"+
		" LEFT JOIN user_team_archive a ON a.user_id = u.id WHERE u.id = $1;", id)
	if err != nil {
		return l, err
	}
	if rows.Empty() {
		return l, ErrNoPlayer
	}
	r := rows.At(0)
	l = Logins{Registered: r.Int64("created"), Total: r.Int64("total")}
	// The day number of gme.TouchLoginStreak: local midnight / 86400.
	now := s.now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).Unix() / 86400
	if today-r.Int64("last_day") <= 1 {
		l.Streak = r.Int64("streak")
	}
	return l, nil
}
