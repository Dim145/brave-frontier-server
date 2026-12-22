package admincore

// Who cleared a mission (docs/web/missions.md), from user_campaign_missions. Read only.

import (
	"context"
	"strconv"

	"bfserver/internal/db"
)

// MissionClear is a player who cleared a mission.
type MissionClear struct {
	ID       string `json:"id"`
	Username string `json:"name"`
	Level    int64  `json:"level"`
	Count    int64  `json:"clears"`  // victories, replays included
	LastAt   int64  `json:"last_at"` // Unix seconds; 0: unknown
}

// MissionClears is who cleared a mission: the totals, and the most recent players.
type MissionClears struct {
	Players int64          `json:"players"`
	Clears  int64          `json:"clears"`
	Last    []MissionClear `json:"last"`
}

// MissionClears returns who cleared a mission, with its limit most recent players.
func (s *Service) MissionClears(ctx context.Context, mission int32, limit int) (out MissionClears, err error) {
	defer db.Recover(&err)
	id := strconv.Itoa(int(mission))
	sum, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n, COALESCE(SUM(clear_count), 0) AS clears FROM user_campaign_missions WHERE mission_id = $1 AND state = 2;", id)
	if err != nil {
		return out, err
	}
	out.Players, out.Clears, out.Last = sum.At(0).Int64("n"), sum.At(0).Int64("clears"), []MissionClear{}
	rows, err := s.db.Exec(ctx, "SELECT c.user_id, c.clear_count, c.last_cleared_at, u.username, u.level FROM user_campaign_missions c"+
		" JOIN user_info u ON u.id = c.user_id WHERE c.mission_id = $1 AND c.state = 2 ORDER BY c.last_cleared_at DESC, c.user_id LIMIT $2;", id, limit)
	if err != nil {
		return out, err
	}
	for _, r := range rows.Rows() {
		out.Last = append(out.Last, MissionClear{ID: r.String("user_id"), Username: r.String("username"), Level: r.Int64("level"),
			Count: r.Int64("clear_count"), LastAt: r.Int64("last_cleared_at")})
	}
	return out, nil
}
