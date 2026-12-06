package guildraid

import (
	"context"

	"bfserver/internal/db"
)

// DueReward is an end-of-round reward to deliver to a player.
type DueReward struct {
	Season, Round, Rank int32
	Reward              RoundReward
}

// DueRoundRewards returns the finished rounds (tally over) in which the player played for their
// guild (room or battle) and whose reward is not delivered yet.
func DueRoundRewards(ctx context.Context, d db.Database, c *Content, guildID int32, userID string, seasons []Season, now int64) ([]DueReward, error) {
	var out []DueReward
	for _, s := range seasons {
		ends := map[int32]int64{}
		for _, t := range s.Rounds {
			ends[t.Round] = max(ends[t.Round], t.ConsolidationEnd)
		}
		for round, end := range ends {
			if now < end {
				continue
			}
			played, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM guild_raid_rooms r WHERE r.guild_id = $1 AND r.season_id = $2 AND r.round_id = $3"+
				" AND (EXISTS (SELECT 1 FROM guild_raid_room_members m WHERE m.room_id = r.id AND m.user_id = $4)"+
				" OR EXISTS (SELECT 1 FROM guild_raid_battle_log l WHERE l.room_id = r.id AND l.user_id = $4));", guildID, s.ID, round, userID)
			if err != nil {
				return nil, err
			}
			if played.Len() == 0 || played.Front().Int64("n") == 0 {
				continue
			}
			done, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM guild_raid_round_rewards WHERE season_id = $1 AND round_id = $2 AND user_id = $3;",
				s.ID, round, userID)
			if err != nil {
				return nil, err
			}
			if done.Len() > 0 && done.Front().Int64("n") > 0 {
				continue
			}
			rank, _, err := RoundRank(ctx, d, guildID, s.ID, round)
			if err != nil {
				return nil, err
			}
			if r, ok := c.RewardFor(rank); ok {
				out = append(out, DueReward{Season: s.ID, Round: round, Rank: rank, Reward: r})
			}
		}
	}
	return out, nil
}

// MarkRoundReward records the delivery (once per player and per round).
func MarkRoundReward(ctx context.Context, d db.Database, r DueReward, userID string, now int64) error {
	_, err := d.Exec(ctx, "INSERT INTO guild_raid_round_rewards (season_id, round_id, user_id, guild_rank, delivered_at) VALUES ($1, $2, $3, $4, $5);",
		r.Season, r.Round, userID, r.Rank, now)
	return err
}

// HasRoundReward: did the player receive a reward during the season ("!" badge)?
func HasRoundReward(ctx context.Context, d db.Database, season int32, userID string) (bool, error) {
	r, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM guild_raid_round_rewards WHERE season_id = $1 AND user_id = $2;", season, userID)
	if err != nil || r.Len() == 0 {
		return false, err
	}
	return r.Front().Int64("n") > 0, nil
}
