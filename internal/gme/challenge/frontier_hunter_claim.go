package challenge

// Port of gme/common/FrontierHunterClaim.cpp: the Hunter Rank and the end-of-week claim
// (ChallengeRankReward).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// cardJSON is detail::cardJson(card, eventId), a receipt card.
func cardJSON(c card, eventID int32) string {
	row := "{"
	row += `"c5yZnpB4":` + str(int64(eventID))
	row += `,"NH65Wj0f":` + str(int64(c.infoType))
	row += `,"9w5e3ZJB":` + str(int64(c.rankType))
	row += `,"j28VNcUW":` + jsonText(c.missionID)
	row += `,"Sv80kL5r":` + str(int64(c.hrID))
	row += `,"30Kw4WBa":` + str(int64(c.typ))
	row += `,"TdDHf59J":` + str(int64(c.targetID))
	row += `,"wJsB35iH":` + str(int64(c.count))
	row += `,"37moriMq":"0"}`
	return row
}

// raiseHunterRank is detail::raiseHunterRank(database, identity, gain); it raises the stored
// Hunter Rank by gain (bounded to the top of the scale) and pays, at each level reached, its
// challenge_hr_mst reward into the Presents box. Returns the levels reached and their rewards,
// from lowest to highest.
func raiseHunterRank(ctx context.Context, database db.Database, identity gme.UserIdentity, gain int32) ([]card, error) {
	var steps []card
	if gain <= 0 {
		return steps, nil
	}
	data := eventData()
	before, err := Frohun.LoadHunterRank(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	after := min(before+gain, data.maxHr)
	for level := before + 1; level <= after; level++ {
		c := newCard()
		c.hrID = level
		if row, ok := data.ladder.Get(level); ok && row.typ != kRewardHunterRank {
			c.typ = row.typ
			c.targetID = row.targetID
			// The HR 240 row (Omni Frog) carries a count of 0: a reward of nothing would
			// not be one.
			c.count = max(row.count, 1)
			if err := gme.AddUserPresent(ctx, database, identity, c.typ, itoa(c.targetID), c.count, 0,
				"Frontier Hunter: Hunter Rank "+itoa(level)+" reward", 0); err != nil {
				return nil, err
			}
		}
		steps = append(steps, c)
	}
	if after != before {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET hunter_rank = $1 WHERE id = $2;", after, identity.UserID); err != nil {
			return nil, err
		}
		logInfo("FrontierHunter: " + identity.UserID + " Hunter Rank " + itoa(before) + " -> " + itoa(after))
	}
	return steps, nil
}

// headerJSON is detail::headerJson(database, identity), the kN2i7qds block with the Hunter Rank
// and the orbs, without touching the Frontier Gate score.
func headerJSON(ctx context.Context, database db.Database, identity gme.UserIdentity) (string, error) {
	hr, err := Frohun.LoadHunterRank(ctx, database, identity.UserID)
	if err != nil {
		return "", err
	}
	orbs, err := LoadHunterOrbRefresh(ctx, database, identity)
	if err != nil {
		return "", err
	}
	return `{"Sv80kL5r":` + str(int64(hr)) + `,"38sHatGk":` + str(int64(orbs.Aube)) +
		`,"6mh0jiKJ":"0","RHKA30s5":` + str(int64(orbs.AubeRestTimer)) + "}", nil
}

// ClaimRankRewards is claimRankRewards(identity); it pays in one transaction all the rank
// rewards of the finished weeks the player has not claimed, and returns the whole
// ChallengeRankReward response.
func (frohunNS) ClaimRankRewards(ctx context.Context, identity gme.UserIdentity) (reply string, err error) {
	data := eventData()
	var cards []card
	var cardEvents []int32 // extension X30: the event of each card's week
	transaction, err := gme.NewTransaction(ctx, gme.TheDb())
	if err != nil {
		return "", err
	}
	defer transaction.Release()
	// catch (...) { transaction->rollback(); throw; }
	defer func() {
		if r := recover(); r != nil {
			_ = transaction.Rollback()
			panic(r)
		}
		if err != nil {
			_ = transaction.Rollback()
		}
	}()

	now := Frohun.CycleNow()
	weeks, err := transaction.Exec(ctx,
		"SELECT cycle, MAX(event_id) AS event_id, SUM(service) AS svc FROM user_frohun_scores s"+
			" WHERE s.user_id = $1 AND s.cycle < $2"+
			" AND NOT EXISTS (SELECT 1 FROM user_frohun_claims c WHERE c.user_id = s.user_id AND c.cycle = s.cycle)"+
			" GROUP BY cycle HAVING SUM(service) > 0 ORDER BY cycle LIMIT "+itoa(kMaxWeeksPerClaim)+";",
		identity.UserID, now)
	if err != nil {
		return "", err
	}

	for _, week := range weeks.Rows() {
		cycle := week.Int64("cycle")
		eventID := week.Int32("event_id")
		// Extension X30: with a rotation, each week is settled with its own event's tables.
		wdata := data
		if rotation, _, _ := theCache().HunterRotation(); len(rotation) > 0 && eventID > 0 {
			wdata = eventDataOf(eventID)
		}
		hrBefore, err := Frohun.LoadHunterRank(ctx, transaction, identity.UserID)
		if err != nil {
			return "", err
		}

		// The week's positions: the total, and every MVP board that has a reward row.
		// Only the tables of the current event are loaded; a week of an older event is
		// settled with them too.
		total, err := placing(ctx, transaction, identity.UserID, cycle, boardExpression(kRankTotal, "0"))
		if err != nil {
			return "", err
		}
		mvpPlaces := map[int32]placingResult{}
		mvpMission := map[int32]string{}
		for _, mvp := range wdata.mvpBoards {
			mvpMission[mvp.rankType] = mvp.missionID
			place, err := placing(ctx, transaction, identity.UserID, cycle, boardExpression(mvp.rankType, mvp.missionID))
			if err != nil {
				return "", err
			}
			mvpPlaces[mvp.rankType] = place
		}

		var hrGain int32
		var rewards []card
		for _, row := range wdata.rankRows {
			if row.rankMin <= 0 {
				continue // row 0-0 is Randall's line for the unranked
			}
			var place int32
			if row.rankType == kRankTotal {
				place = total.rank
			} else if p, ok := mvpPlaces[row.rankType]; ok {
				place = p.rank
			}
			if place <= 0 || place < row.rankMin || (row.rankMax != 0 && place > row.rankMax) {
				continue
			}
			if row.typ == kRewardHunterRank {
				hrGain += max(row.count, 0)
				continue
			}
			c := newCard()
			if row.rankType == kRankTotal {
				c.infoType = kCardRank
				c.hrID = FrohunBaseHunterRank // HR 1: a plain card, without a rank banner
			} else {
				c.infoType = kCardMvp
				c.rankType = row.rankType
				// ISO C++: mvpMission[row.rankType] (operator[]): "" for a board
				// absent from the event.
				c.missionID = mvpMission[row.rankType]
			}
			c.typ = row.typ
			c.targetID = row.targetID
			c.count = max(row.count, 1)
			description := "Frontier Hunter: ranking reward"
			if c.infoType == kCardMvp {
				description = "Frontier Hunter: MVP reward"
			}
			if err := gme.AddUserPresent(ctx, transaction, identity, c.typ, itoa(c.targetID), c.count, 0, description, 0); err != nil {
				return "", err
			}
			rewards = append(rewards, c)
		}

		steps, err := raiseHunterRank(ctx, transaction, identity, hrGain)
		if err != nil {
			return "", err
		}
		cards = append(cards, steps...)
		cards = append(cards, rewards...)
		for range len(steps) + len(rewards) {
			cardEvents = append(cardEvents, wdata.eventID)
		}
		hrAfter, err := Frohun.LoadHunterRank(ctx, transaction, identity.UserID)
		if err != nil {
			return "", err
		}

		if _, err := transaction.Exec(ctx,
			"INSERT INTO user_frohun_claims (user_id, cycle, event_id, final_rank, service, hr_before, hr_after, claimed_at)"+
				" VALUES ($1, $2, $3, $4, $5, $6, $7, $8);",
			identity.UserID, cycle, int64(eventID), int64(total.rank),
			week.Int64("svc"), int64(hrBefore), int64(hrAfter),
			int64(gme.GameClock.NowSeconds())); err != nil {
			return "", err
		}
		logInfo("FrontierHunter: " + identity.UserID + " claimed week " + itoa(cycle) + ": rank " +
			itoa(total.rank) + " of " + itoa(week.Int64("svc")) + " service, HR " + itoa(hrBefore) + " -> " +
			itoa(hrAfter) + ", " + itoa(len(rewards)) + " reward(s)")
	}

	lobby, err := Frohun.LoadLobbyState(ctx, transaction, identity.UserID)
	if err != nil {
		return "", err
	}
	out := "{"
	// Absent rather than empty when nothing is paid: an empty array would not clear
	// the cards of a previous claim (readParam clears on row 0).
	if len(cards) > 0 {
		out += `"p73SJiWv":[`
		for i, c := range cards {
			if i > 0 {
				out += ","
			}
			out += cardJSON(c, cardEvents[i])
		}
		out += "],"
	}
	out += `"s7A3bGLe":` + Frohun.UserInfoJSON(lobby, data.eventID)
	// The bests of the current week: the point rewards are weekly, and the list marks
	// them obtained from this cache.
	bests, err := Frohun.MissionBestJSON(ctx, transaction, identity.UserID, Frohun.CycleNow())
	if err != nil {
		return "", err
	}
	out += `,"cv9rC2KN":` + bests
	header, err := headerJSON(ctx, transaction, identity)
	if err != nil {
		return "", err
	}
	out += `,"kN2i7qds":` + header
	out += "}"
	return out, nil
}
