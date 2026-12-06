package admincore

// Player activity: the last game request seen since startup (in-memory tracking in
// internal/gme, activity.go) and the last recorded guest login
// (gumi_live_users.last_login_at), for "online 2 min ago" and active players.

import (
	"context"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// OnlineWindow: a player whose last request is more recent than this is "online".
const OnlineWindow = 5 * time.Minute

// Activity is the known activity of a player.
type Activity struct {
	LastSeen    int64 // last game request seen since startup, 0 otherwise
	Requests    int64 // requests seen since startup
	LastLogin   int64 // last recorded guest login, 0 otherwise
	Online      bool  // a request less than OnlineWindow ago
	OpenMission int64 // open battle (user_info.open_mission_id), 0 if none
}

// Last returns the most recent known instant (request or login), 0 otherwise.
func (a Activity) Last() int64 { return max(a.LastSeen, a.LastLogin) }

// PlayerActivity returns a player's activity; ErrNoPlayer if the player does not exist.
func (s *Service) PlayerActivity(ctx context.Context, id string) (a Activity, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT COALESCE(g.last_login_at, 0) AS last_login, COALESCE(u.open_mission_id, 0) AS open_mission"+
			" FROM user_info u LEFT JOIN gumi_live_users g ON g.id = u.gumi_user_id WHERE u.id = $1;", id)
	if err != nil {
		return a, err
	}
	if rows.Empty() {
		return a, ErrNoPlayer
	}
	a.LastLogin = rows.At(0).Int64("last_login")
	a.OpenMission = rows.At(0).Int64("open_mission")
	if seen, ok := gme.LastActivity(id); ok {
		a.LastSeen, a.Requests = seen.Last, seen.Requests
		a.Online = s.now().Unix()-seen.Last < int64(OnlineWindow/time.Second)
	}
	return a, nil
}

// ActivePlayers returns the number of players active since since (Unix seconds): guest
// login recorded since, or game request seen since (since the process started).
func (s *Service) ActivePlayers(ctx context.Context, since int64) (n int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT u.id AS id FROM user_info u JOIN gumi_live_users g ON g.id = u.gumi_user_id"+
			" WHERE g.last_login_at >= $1;", since)
	if err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	for _, row := range rows.Rows() {
		seen[row.String("id")] = true
	}
	for _, a := range gme.RecentActivity(since, 0) {
		seen[a.UserID] = true
	}
	return int64(len(seen)), nil
}

// OnlinePlayers returns the players seen less than OnlineWindow ago, most recent first.
func (s *Service) OnlinePlayers(limit int) []gme.PlayerActivity {
	return gme.RecentActivity(s.now().Add(-OnlineWindow).Unix(), limit)
}
