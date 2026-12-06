package social

import (
	"context"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
)

// Guild raid "Rankings & Results" (batch R8): results of the guild's matches, and summaries
// of a round or of a battle, drawn from the battle log. The ranking itself (GuildRanking,
// 2b9D01b4) and its seasons are served by guild.go. Client analysis: shared notes,
// raids-guilde-r8-spec.md § 1.

// guildRaidResultHandlers are the results requests, GuildUnimplemented in the C++ table.
var guildRaidResultHandlers = map[string]handlers.Func{
	"W1Daxfnz": GuildRaidRankingResult,  // GuildRaidRankingResultRequest (YcDPfGlN: dk39bDa1 past season)
	"Xfpo7jE2": GuildRaidRoundSummary,   // GuildRaidRoundSummaryRequest (TMLTZ4tk : dk39bDa1, sD73jd20, 81tacsfJ)
	"aXPZmq9h": GuildRaidBattleSummary,  // GuildRaidBattleSummaryRequest (b56mrqM9 : dk39bDa1, sD73jd20, 8VYd6xSX)
	"fd54Sey":  GuildRaidQuestObjective, // GuildRaidQuestObjectiveRequest (the objectives)
	"dsRW32K":  GuildQuestClaim,         // GuildQuestClaimRequest (vx432dSQ: Kd87d5gW, 1ZF3zLrC 1, 2 or 3 all)
}

// Name of the phantom opponent in the results (batch R9 for a real opponent).
const ghostGuildName = "Phantom Guild"

// GuildRaidRankingResult is GuildRaidRankingResultRequest (W1Daxfnz), the "Results" tab: one
// battle per guild room and per match (YcDPfGlN), and for each round of these battles its
// rank (mUS1176P; the client reads the row of each round without a check: they go together).
func GuildRaidRankingResult(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidRankingResult", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readGroup("GuildRaidRankingResult", body, "YcDPfGlN")
		season := rc.round.SeasonID
		if req.fields["dk39bDa1"] != "" {
			season = req.int32("dk39bDa1")
		}
		results, err := guildraid.GuildRoomResults(ctx, tx, rc.guild.GuildID, season, rc.identity.UserID)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		seasons, err := guildraid.LoadSeasons(ctx, tx)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		var s guildraid.Season
		for _, x := range seasons {
			if x.ID == season {
				s = x
			}
		}
		now := gme.UnixNow()
		battles, ranks := []map[string]string{}, []map[string]string{}
		seenRound := map[int32]bool{}
		for _, r := range results {
			// The room's opponent in this match: a room of another guild, or the phantom.
			rival, err := guildraid.FindRival(ctx, tx, rc.c, rc.guild.GuildID,
				guildraid.MatchKey{Season: season, Round: r.Round, Match: r.Match}, &guildraid.Room{ID: r.RoomID}, s.GhostOnly)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			rivalName, rivalArt, rivalRoom, rivalBCP := ghostGuildName, "", guildraid.GhostRoomID(r.RoomID), int64(0)
			if !rival.Ghost() {
				rivalName, rivalArt, rivalRoom = rival.GuildName, itoa(rival.GuildArtID), rival.Room.ID
				if rivalBCP, err = guildraid.RoomScore(ctx, tx, rival.Room.ID); err != nil {
					return handlers.HandleResult{}, false, err
				}
			}
			// Z630LOdW: the victory, that of the room in the lead during the match (otherwise the
			// screen draws "LOSE" against an opponent at 0 BCP).
			battles = append(battles, map[string]string{"dk39bDa1": itoa(season), "81tacsfJ": itoa(r.Round),
				"s385qzx9": itoa(r.Match), "8VYd6xSX": strconv.FormatInt(r.RoomID, 10), "sD73jd20": itoa(rc.guild.GuildID),
				"978aBi2C": itoa(r.Difficulty), "gE2NN2xi": strconv.FormatInt(r.BCP, 10), "uR6vbPRA": "0",
				"Z630LOdW": b01s(r.BCP > rivalBCP), "HCZs5dMf": strconv.FormatInt(rivalRoom, 10),
				"BsBkDpYK": rivalName, "aULFPSiQ": rivalArt, "qXCIfZIk": strconv.FormatInt(rivalBCP, 10), "phRQ6Koc": b01s(r.Joined)})
			if seenRound[r.Round] {
				continue
			}
			seenRound[r.Round] = true
			rank, bcp, err := guildraid.RoundRank(ctx, tx, rc.guild.GuildID, season, r.Round)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			ranks = append(ranks, map[string]string{"P_RANK": itoa(rank), "81tacsfJ": itoa(r.Round),
				"gE2NN2xi": strconv.FormatInt(bcp, 10), "Qwt2adc5": itoa(guildraid.RoundStatus(s, r.Round, now))})
		}
		out, err := encodeJSON(map[string]any{"YcDPfGlN": battles, "mUS1176P": ranks})
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		return handlers.Success(out), false, nil
	})
}

// GuildRaidRoundSummary is GuildRaidRoundSummaryRequest (Xfpo7jE2), the detail of a round:
// its members by BCP (TMLTZ4tk) and the number of participants (1fFtoLva).
func GuildRaidRoundSummary(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidRoundSummary", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readGroup("GuildRaidRoundSummary", body, "TMLTZ4tk")
		out, err := summaryReply(ctx, tx, rc, req.int32("dk39bDa1"), req.int32("81tacsfJ"), 0, "TMLTZ4tk")
		return handlers.Success(out), false, err
	})
}

// GuildRaidBattleSummary is GuildRaidBattleSummaryRequest (aXPZmq9h), the detail of a battle
// (a room of a match): its members by BCP (b56mrqM9) and the number of participants (1fFtoLva).
func GuildRaidBattleSummary(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidBattleSummary", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readGroup("GuildRaidBattleSummary", body, "b56mrqM9")
		room, _ := strconv.ParseInt(req.fields["8VYd6xSX"], 10, 64)
		out, err := summaryReply(ctx, tx, rc, req.int32("dk39bDa1"), 0, max(room, 1), "b56mrqM9")
		return handlers.Success(out), false, err
	})
}

// summaryReply returns the ranked members (name, level, leader, BCP) of a round or of a room
// of the player's guild; the list can be empty.
func summaryReply(ctx context.Context, d db.Database, rc raidCtx, season, round int32, roomID int64, key string) (string, error) {
	if season == 0 {
		season = rc.round.SeasonID
	}
	scores, err := guildraid.MemberScores(ctx, d, rc.guild.GuildID, season, round, roomID)
	if err != nil {
		return "", err
	}
	rows := []map[string]string{}
	for i, s := range scores {
		card, err := memberCard(ctx, d, s.UserID)
		if err != nil {
			return "", err
		}
		level := "1"
		if r, err := d.Exec(ctx, "SELECT level FROM user_info WHERE id = $1;", s.UserID); err == nil && r.Len() > 0 {
			level = strconv.FormatInt(r.Front().Int64("level"), 10)
		}
		rows = append(rows, map[string]string{"P_RANK": strconv.Itoa(i + 1), "B5JQyV8j": card.Name, "s35idar9": card.Name,
			"C6W4Vpow": "2", "sD73jd20": itoa(rc.guild.GuildID), "h7eY3sAK": s.UserID, "osidufj5": level,
			"gE2NN2xi": strconv.FormatInt(s.BCP, 10), "4A6LzBxr": card.Unit["4A6LzBxr"], "pn16CNah": card.Unit["pn16CNah"],
			"2pAyFjmZ": "0", "978aBi2C": itoa(s.Difficulty)})
	}
	maxPlayers := rc.c.MaxPlayersInRoom()
	if roomID == 0 {
		maxPlayers *= rc.c.MaxRoomsInMatch()
	}
	return encodeJSON(map[string]any{key: rows, "1fFtoLva": map[string]string{"xvbaVDkL": itoa(maxPlayers),
		"ceak3Pxn": strconv.Itoa(len(rows))}})
}

func b01s(v bool) string {
	if v {
		return "1"
	}
	return "0"
}
