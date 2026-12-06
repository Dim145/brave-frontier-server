package guildraid

import (
	"context"
	"sort"

	"bfserver/internal/db"
)

// Guild raid results (batch R8, "Rankings & Results"): taken from the battle log
// (guild_raid_battle_log) and from the rooms. Client analysis: shared notes,
// raids-guilde-r8-spec.md § 1.

// RoomResult is the result of a guild room in a match.
type RoomResult struct {
	Round, Match, Difficulty int32
	RoomID                   int64
	BCP                      int64
	Joined                   bool // the player was in the room
}

// Round statuses (Qwt2adc5 of mUS1176P).
const (
	RoundOngoing     = 1
	RoundCalculating = 2
	RoundOver        = 3
)

// GuildRoomResults returns the guild's rooms during a season, most recent round first, with
// their BCP and the player's participation.
func GuildRoomResults(ctx context.Context, d db.Database, guildID, seasonID int32, userID string) ([]RoomResult, error) {
	rows, err := d.Exec(ctx, "SELECT r.id, r.round_id, r.match_id, r.difficulty, COALESCE(SUM(l.bcp), 0) AS bcp"+
		" FROM guild_raid_rooms r LEFT JOIN guild_raid_battle_log l ON l.room_id = r.id"+
		" WHERE r.guild_id = $1 AND r.season_id = $2 GROUP BY r.id, r.round_id, r.match_id, r.difficulty"+
		" ORDER BY r.round_id DESC, r.match_id DESC, r.id;", guildID, seasonID)
	if err != nil {
		return nil, err
	}
	joined := map[int64]bool{}
	ms, err := d.Exec(ctx, "SELECT room_id FROM guild_raid_room_members WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	for _, m := range ms.Rows() {
		joined[m.Int64("room_id")] = true
	}
	lg, err := d.Exec(ctx, "SELECT DISTINCT room_id FROM guild_raid_battle_log WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	for _, m := range lg.Rows() {
		joined[m.Int64("room_id")] = true
	}
	var out []RoomResult
	for _, r := range rows.Rows() {
		id := r.Int64("id")
		out = append(out, RoomResult{Round: r.Int32("round_id"), Match: r.Int32("match_id"), Difficulty: r.Int32("difficulty"),
			RoomID: id, BCP: r.Int64("bcp"), Joined: joined[id]})
	}
	return out, nil
}

// RoundRank returns the guild's rank among the guilds of a round, by BCP (1 the best; 0
// without BCP).
func RoundRank(ctx context.Context, d db.Database, guildID, seasonID, round int32) (rank int32, bcp int64, err error) {
	rows, err := d.Exec(ctx, "SELECT r.guild_id, COALESCE(SUM(l.bcp), 0) AS bcp FROM guild_raid_rooms r"+
		" JOIN guild_raid_battle_log l ON l.room_id = r.id WHERE r.season_id = $1 AND r.round_id = $2 GROUP BY r.guild_id;",
		seasonID, round)
	if err != nil {
		return 0, 0, err
	}
	totals := map[int32]int64{}
	for _, r := range rows.Rows() {
		totals[r.Int32("guild_id")] = r.Int64("bcp")
	}
	bcp = totals[guildID]
	if bcp == 0 {
		return 0, 0, nil
	}
	rank = 1
	for g, n := range totals {
		if g != guildID && n > bcp {
			rank++
		}
	}
	return rank, bcp, nil
}

// RoundStatus: in progress until the end of the battle of the round's last match, in tally
// until the end of its tally, finished afterwards.
func RoundStatus(s Season, round int32, now int64) int32 {
	var battleEnd, consolidationEnd int64
	for _, t := range s.Rounds {
		if t.Round == round {
			battleEnd, consolidationEnd = max(battleEnd, t.BattleEnd), max(consolidationEnd, t.ConsolidationEnd)
		}
	}
	switch {
	case now < battleEnd:
		return RoundOngoing
	case now < consolidationEnd:
		return RoundCalculating
	}
	return RoundOver
}

// MemberScore holds a member's BCP (round or room).
type MemberScore struct {
	UserID     string
	BCP        int64
	Difficulty int32
}

// MemberScores returns the members of a guild round (round > 0) or of a room (roomID > 0),
// present in the rooms or in the log, from best to worst (on a tie, by id).
func MemberScores(ctx context.Context, d db.Database, guildID, seasonID, round int32, roomID int64) ([]MemberScore, error) {
	// Queries written out in full (the PostgreSQL inventory does not read composed SQL).
	membersQ := "SELECT m.user_id, r.difficulty FROM guild_raid_room_members m JOIN guild_raid_rooms r ON r.id = m.room_id" +
		" WHERE r.guild_id = $1 AND r.season_id = $2 AND r.round_id = $3;"
	logQ := "SELECT l.user_id, r.difficulty, SUM(l.bcp) AS bcp FROM guild_raid_battle_log l JOIN guild_raid_rooms r ON r.id = l.room_id" +
		" WHERE r.guild_id = $1 AND r.season_id = $2 AND r.round_id = $3 GROUP BY l.user_id, r.difficulty;"
	args := []any{guildID, seasonID, round}
	if roomID > 0 {
		membersQ = "SELECT m.user_id, r.difficulty FROM guild_raid_room_members m JOIN guild_raid_rooms r ON r.id = m.room_id" +
			" WHERE r.guild_id = $1 AND r.season_id = $2 AND r.id = $3;"
		logQ = "SELECT l.user_id, r.difficulty, SUM(l.bcp) AS bcp FROM guild_raid_battle_log l JOIN guild_raid_rooms r ON r.id = l.room_id" +
			" WHERE r.guild_id = $1 AND r.season_id = $2 AND r.id = $3 GROUP BY l.user_id, r.difficulty;"
		args = []any{guildID, seasonID, roomID}
	}
	scores := map[string]*MemberScore{}
	ms, err := d.Exec(ctx, membersQ, args...)
	if err != nil {
		return nil, err
	}
	for _, m := range ms.Rows() {
		scores[m.String("user_id")] = &MemberScore{UserID: m.String("user_id"), Difficulty: m.Int32("difficulty")}
	}
	ls, err := d.Exec(ctx, logQ, args...)
	if err != nil {
		return nil, err
	}
	for _, l := range ls.Rows() {
		u := l.String("user_id")
		if scores[u] == nil {
			scores[u] = &MemberScore{UserID: u, Difficulty: l.Int32("difficulty")}
		}
		scores[u].BCP += l.Int64("bcp")
	}
	out := make([]MemberScore, 0, len(scores))
	for _, s := range scores {
		out = append(out, *s)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].BCP != out[b].BCP {
			return out[a].BCP > out[b].BCP
		}
		return out[a].UserID < out[b].UserID
	})
	return out, nil
}

// SeasonGuildBCP returns the BCP of each guild during a season.
func SeasonGuildBCP(ctx context.Context, d db.Database, seasonID int32) (map[int32]int64, error) {
	rows, err := d.Exec(ctx, "SELECT r.guild_id, COALESCE(SUM(l.bcp), 0) AS bcp FROM guild_raid_rooms r"+
		" JOIN guild_raid_battle_log l ON l.room_id = r.id WHERE r.season_id = $1 GROUP BY r.guild_id;", seasonID)
	if err != nil {
		return nil, err
	}
	out := map[int32]int64{}
	for _, r := range rows.Rows() {
		out[r.Int32("guild_id")] = r.Int64("bcp")
	}
	return out, nil
}
