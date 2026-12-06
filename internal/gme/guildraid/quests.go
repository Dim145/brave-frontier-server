package guildraid

import (
	"context"

	"bfserver/internal/db"
)

// Guild raid objectives (batch R8, "Objective" screen): client analysis in the shared notes,
// raids-guilde-r8-spec.md § 2. The objectives come from the data (raid.quests); their
// progress is read from the battle log, the claims from guild_raid_quest_claims.

// States of an objective (Qwt2adc5): in progress, reached (to claim), claimed.
const (
	QuestOngoing  = 1
	QuestComplete = 2
	QuestClaimed  = 4
)

// Objective block keys.
const (
	GroupTeamQuests   = "ldHdS87"  // GuildRaidQuestInfoResponse (team)
	GroupUserQuests   = "Nds65hg"  // (player)
	GroupQuestBCP     = "M94dsd6H" // GuildRaidQuestBcpInfo (single object)
	GroupQuestMst     = "PjfsG32"  // GuildQuestMst
	GroupQuestReward  = "LH8Hss0"  // GuildRewardQuestMst
	questDetailField  = "ZgfdsOdW"
	questRewardGroupF = "h5530LO8"
)

// QuestState is an objective for a player.
type QuestState struct {
	Quest    Quest
	Progress int64
	State    int32
}

// questCounts returns battles won, outposts captured, bosses defeated and BCP, of a player
// during a round (non-empty userID) or of a room (roomID > 0).
func questCounts(ctx context.Context, d db.Database, guildID int32, k MatchKey, userID string, roomID int64) (map[string]int64, error) {
	// Queries written out in full (the PostgreSQL inventory does not read composed SQL).
	var rows db.Result
	var err error
	if roomID > 0 {
		rows, err = d.Exec(ctx, "SELECT COALESCE(SUM(CASE WHEN l.victory = 1 AND l.kind <> 'QUEST' THEN 1 ELSE 0 END), 0) AS victories,"+
			" COALESCE(SUM(CASE WHEN l.victory = 1 AND l.kind = 'OUTPOST' THEN 1 ELSE 0 END), 0) AS outposts,"+
			" COALESCE(SUM(CASE WHEN l.victory = 1 AND l.kind = 'BOSS' THEN 1 ELSE 0 END), 0) AS boss,"+
			" COALESCE(SUM(l.bcp), 0) AS bcp FROM guild_raid_battle_log l WHERE l.room_id = $1;", roomID)
	} else {
		rows, err = d.Exec(ctx, "SELECT COALESCE(SUM(CASE WHEN l.victory = 1 AND l.kind <> 'QUEST' THEN 1 ELSE 0 END), 0) AS victories,"+
			" COALESCE(SUM(CASE WHEN l.victory = 1 AND l.kind = 'OUTPOST' THEN 1 ELSE 0 END), 0) AS outposts,"+
			" COALESCE(SUM(CASE WHEN l.victory = 1 AND l.kind = 'BOSS' THEN 1 ELSE 0 END), 0) AS boss,"+
			" COALESCE(SUM(l.bcp), 0) AS bcp FROM guild_raid_battle_log l JOIN guild_raid_rooms r ON r.id = l.room_id"+
			" WHERE r.guild_id = $1 AND r.season_id = $2 AND r.round_id = $3 AND l.user_id = $4;", guildID, k.Season, k.Round, userID)
	}
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	if rows.Len() > 0 {
		r := rows.Front()
		for _, m := range []string{QuestVictories, QuestOutposts, QuestBoss, QuestBCP} {
			out[m] = r.Int64(m)
		}
	}
	return out, nil
}

// LoadQuests returns the objectives of the player (round) and of their room (match), with their
// progress and their state; roomID 0: no room, the team objectives stay at 0.
func LoadQuests(ctx context.Context, d db.Database, c *Content, guildID int32, k MatchKey, userID string, roomID int64) (user, team []QuestState, bcp int64, err error) {
	mine, err := questCounts(ctx, d, guildID, k, userID, 0)
	if err != nil {
		return nil, nil, 0, err
	}
	ours := map[string]int64{}
	if roomID > 0 {
		if ours, err = questCounts(ctx, d, guildID, k, "", roomID); err != nil {
			return nil, nil, 0, err
		}
	}
	claims, err := d.Exec(ctx, "SELECT quest_id FROM guild_raid_quest_claims WHERE season_id = $1 AND round_id = $2 AND user_id = $3;",
		k.Season, k.Round, userID)
	if err != nil {
		return nil, nil, 0, err
	}
	claimed := map[int32]bool{}
	for _, r := range claims.Rows() {
		claimed[r.Int32("quest_id")] = true
	}
	for _, q := range c.Raid.Quests {
		counts := mine
		if q.Team {
			counts = ours
		}
		st := QuestState{Quest: q, Progress: min(counts[q.Metric], q.Target), State: QuestOngoing}
		switch {
		case claimed[q.ID]:
			st.State = QuestClaimed
		case counts[q.Metric] >= q.Target:
			st.State = QuestComplete
		}
		if q.Team {
			team = append(team, st)
		} else {
			user = append(user, st)
		}
	}
	return user, team, mine[QuestBCP], nil
}

// ClaimQuests claims a reached objective (questID), or all of them (questID 0): the claim is
// recorded, the gems given, the BCP counted for the room (one QUEST row in the log). Returns the
// number of objectives claimed; 0 and non-empty why: the rejection.
func ClaimQuests(ctx context.Context, tx db.Database, c *Content, guildID int32, k MatchKey, userID string, room *Room, questID int32, now int64) (int, string, error) {
	var roomID int64
	if room != nil {
		roomID = room.ID
	}
	user, team, _, err := LoadQuests(ctx, tx, c, guildID, k, userID, roomID)
	if err != nil {
		return 0, "", err
	}
	n := 0
	for _, st := range append(user, team...) {
		if (questID != 0 && st.Quest.ID != questID) || st.State != QuestComplete {
			continue
		}
		if _, err := tx.Exec(ctx, "INSERT INTO guild_raid_quest_claims (season_id, round_id, user_id, quest_id, claimed_at) VALUES ($1, $2, $3, $4, $5);",
			k.Season, k.Round, userID, st.Quest.ID, now); err != nil {
			return 0, "", err
		}
		for _, r := range st.Quest.Rewards {
			switch r.Type {
			case QuestRewardGems:
				_, err = tx.Exec(ctx, "UPDATE user_info SET gems = gems + $1 WHERE id = $2;", r.Amount, userID)
			case QuestRewardBCP:
				if roomID > 0 {
					_, err = tx.Exec(ctx, "INSERT INTO guild_raid_battle_log (room_id, user_id, slot, map_point, kind, victory, boss_damage, bcp, created_at)"+
						" VALUES ($1, $2, -1, 0, 'QUEST', 0, 0, $3, $4);", roomID, userID, r.Amount, now)
				}
			}
			if err != nil {
				return 0, "", err
			}
		}
		n++
	}
	if n == 0 {
		return 0, "There is nothing to claim.", nil
	}
	return n, "", nil
}

// QuestGroups returns the blocks of the objectives screen: the two lists, the BCP and counters
// object (footer badges), and the tables of the objectives and of their rewards (the client
// reads the title of each objective sent without a check, GuildQuestMstList::
// getQuestByQuestDetailID).
func QuestGroups(c *Content, k MatchKey, guildID int32, userID string, roomID int64, user, team []QuestState, bcp int64) map[string]any {
	list := func(sts []QuestState) ([]row, int) {
		out, done := []row{}, 0
		for _, st := range sts {
			if st.State == QuestComplete {
				done++
			}
			out = append(out, row{"dk39bDa1": i32(k.Season), "81tacsfJ": i32(k.Round), "sD73jd20": i32(guildID),
				"Kd87d5gW": i32(st.Quest.ID), "8VYd6xSX": i64(roomID), "h7eY3sAK": userID, questDetailField: i32(st.Quest.ID),
				"gg69JHMH": i64(st.Progress), "Qwt2adc5": i32(st.State)})
		}
		return out, done
	}
	u, ud := list(user)
	t, td := list(team)
	out := QuestMstGroups(c)
	out[GroupUserQuests], out[GroupTeamQuests] = u, t
	out[GroupQuestBCP] = row{"gE2NN2xi": i64(bcp), "gf34dFR6": "0", "u283ba6D": i32(int32(ud)), "dak26bal": i32(int32(td))}
	return out
}

// QuestMstGroups returns the tables of the objectives and of their rewards (reward group =
// objective id).
func QuestMstGroups(c *Content) map[string]any {
	out := map[string]any{}
	if c == nil || len(c.Raid.Quests) == 0 {
		return out
	}
	var mst, rewards []row
	for _, q := range c.Raid.Quests {
		mst = append(mst, row{questDetailField: i32(q.ID), "yEi6I3nF": q.Title, "T430LOfd": q.Description,
			"gg69JHMH": i64(q.Target), questRewardGroupF: i32(q.ID)})
		for i, r := range q.Rewards {
			rewards = append(rewards, row{"IkmC8gG2": i32(r.Type), "N1b6SUW4": i32(q.ID*10 + int32(i) + 1),
				"Bt430g98": i64(r.Amount), "K8d0j78": "0", questRewardGroupF: i32(q.ID)})
		}
	}
	out[GroupQuestMst], out[GroupQuestReward] = mst, rewards
	return out
}
