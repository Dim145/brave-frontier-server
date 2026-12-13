package events

// Port of gme/handlers/AchievementAction.cpp: the Merit Points loop and the two buttons of an
// achievement's page.
//
//	AchievementRewardReceive  uq69mTtR   claim a finished achievement (Receive All: a list)
//	AchievementTrade          m9LiF6P2   buy at the Merit shop
//	AchievementAccept         dx5qvm7L   Start / Give Up (daily challenges)
//
// Reward type 15 of the shop is the ALTERNATE ARTWORK of a unit: a bit on the dictionary
// row (user_unit_alt_art).

import (
	"context"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("AchievementRewardReceive", AchievementRewardReceive)
	handlers.Register("AchievementTrade", AchievementTrade)
	handlers.Register("AchievementAccept", AchievementAccept)
}

// tradeReward is struct TradeReward, the "<type>:<id>:<count>:…" reward of an offer; the
// sixth field of a unit is the skill an Elgif carries.
type tradeReward struct {
	typ        int32
	target     string
	count      int32
	extraSkill int32
}

// parseReward is parseReward(packed).
func parseReward(packed string) tradeReward {
	reward := tradeReward{count: 1}
	for start, field := 0, 0; start <= len(packed) && field < 6; field++ {
		end := strings.IndexByte(packed[start:], ':')
		part := packed[start:]
		if end >= 0 {
			end += start
			part = packed[start:end]
		}
		switch field {
		case 0:
			if v, err := util.Stoi(part); err == nil {
				reward.typ = v
			}
		case 1:
			reward.target = part
		case 2:
			if v, err := util.Stoi(part); err == nil {
				reward.count = max(v, 1)
			}
		case 5:
			if v, err := util.Stoi(part); err == nil {
				reward.extraSkill = max(v, 0)
			}
		}
		if end < 0 {
			break
		}
		start = end + 1
	}
	return reward
}

// subjectIDList is a list of ids separated by ",", each piece trimmed, empty ones removed.
func subjectIDList(packed string) []string {
	var ids []string
	for at := 0; at <= len(packed); {
		comma := strings.IndexByte(packed[at:], ',')
		piece := packed[at:]
		if comma >= 0 {
			piece = packed[at : at+comma]
		}
		for piece != "" && util.IsSpace(piece[0]) {
			piece = piece[1:]
		}
		for piece != "" && util.IsSpace(piece[len(piece)-1]) {
			piece = piece[:len(piece)-1]
		}
		if piece != "" {
			ids = append(ids, piece)
		}
		if comma < 0 {
			break
		}
		at += comma + 1
	}
	return ids
}

// kMaxLoggedList is the length of an id list copied into the log.
const kMaxLoggedList = 256

// shortList is a request id list for the log, cut at kMaxLoggedList bytes with its original
// length (review 127, 3-2: the list can be 1 MiB).
func shortList(packed string) string {
	if len(packed) <= kMaxLoggedList {
		return packed
	}
	n := kMaxLoggedList
	for n > 0 && !utf8.RuneStart(packed[n]) {
		n--
	}
	return packed[:n] + "…(" + strconv.Itoa(len(packed)) + " bytes)"
}

// subjectIDNumber is an id as the MST writes it, 0 when it is not a number.
func subjectIDNumber(id string) int32 {
	v, err := util.Stoi(id)
	if err != nil {
		return 0
	}
	return v
}

// acceptOutcome is one Accept log line per outcome.
func acceptOutcome(result ev.ChallengeAcceptResult) string {
	switch result {
	case ev.ChallengeStarted:
		return "started"
	case ev.ChallengeGaveUp:
		return "given up"
	case ev.ChallengeNotOffered:
		return "refused, not in the open window"
	case ev.ChallengeAlreadyHeld:
		return "refused, already held"
	case ev.ChallengeCapReached:
		return "refused, the accept cap is reached"
	case ev.ChallengeNotGivenUp:
		return "refused, not in progress"
	}
	return "?"
}

// claimRecord locks an achievement's lifetime reward and rejects an unfinished achievement.
// Guarded on reward_received = 0 (a replayed body pays once); completion is checked AFTER
// the lock, and a rejection undoes only this row. judge carries the request's counters
// (review 127, 3-3).
func claimRecord(ctx context.Context, tx db.Database, identity gme.UserIdentity, judge *ev.AchievementJudge, subject *packets.AchievementSubjectMst) (bool, error) {
	subjectID := itoa(int32(subject.ID))
	claimed, err := tx.Exec(ctx,
		"INSERT INTO user_achievement_subjects (user_id, subject_id, reward_received)"+
			" VALUES ($1, $2, 1)"+
			" ON CONFLICT(user_id, subject_id) DO UPDATE SET reward_received = 1"+
			" WHERE user_achievement_subjects.reward_received = 0"+
			" RETURNING subject_id;",
		identity.UserID, subjectID)
	if err != nil {
		return false, err
	}
	if claimed.Empty() {
		return false, nil // already claimed
	}

	complete, err := judge.Complete(ctx, tx, subject)
	if err != nil {
		return false, err
	}
	if !complete {
		if _, err := tx.Exec(ctx,
			"UPDATE user_achievement_subjects SET reward_received = 0"+
				" WHERE user_id = $1 AND subject_id = $2;",
			identity.UserID, subjectID); err != nil {
			return false, err
		}
		return false, nil
	}
	return true, nil
}

// AchievementRewardReceive implements HANDLEF(AchievementRewardReceive). Each id is claimed
// separately and a rejection is not fatal: Receive All sweeps what the screen shows.
// An empty sweep is a SUCCESS.
func AchievementRewardReceive(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.AchievementRewardReceiveReq
	_ = handlers.ReadRequest("AchievementRewardReceive", json, &req)
	if len(req.Nodes) == 0 {
		return handlers.Error("Invalid achievement request", "no achievement named"), nil
	}

	node := req.Nodes[0]
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// RECEIVE ALL SENDS A LIST ("25000,25010,26000…").
	wanted := subjectIDList(node.SubjectID)
	if len(wanted) == 0 {
		return handlers.Error("Invalid achievement request", "no achievement named"), nil
	}

	catalogue := theCache().AchievementSubjectMst()

	// Intended deviation (E4): each achievement is validated only once per request, and the list
	// is resolved BEFORE the transaction (catalogue index). The C++ validated every piece of
	// the list, duplicates included, inside the transaction: about twenty queries per piece
	// and a sweep of the catalogue, i.e. minutes of the single connection held for 1 MiB of
	// "1000,1000,…". The claims paid are the same (a duplicate already found the reward
	// taken).
	byID := make(map[string]*packets.AchievementSubjectMst, len(catalogue))
	for i := range catalogue {
		if id := itoa(int32(catalogue[i].ID)); byID[id] == nil {
			byID[id] = &catalogue[i] // the first one, like the C++ sweep
		}
	}
	var subjects []*packets.AchievementSubjectMst
	seen := make(map[*packets.AchievementSubjectMst]bool)
	unknown, firstUnknown := 0, ""
	for _, subjectID := range wanted {
		subject := byID[subjectID]
		switch {
		case subject == nil:
			if unknown == 0 {
				firstUnknown = subjectID
			}
			unknown++
		case !seen[subject]:
			seen[subject] = true
			subjects = append(subjects, subject)
		}
	}
	if unknown > 0 {
		// The first unknown id is cut like the list: a piece without a comma can be
		// the whole body, 1 MiB.
		handlers.Logger().Warn("AchievementRewardReceive: " + strconv.Itoa(unknown) +
			" unknown achievement(s), first " + shortList(firstUnknown))
	}

	var resp packets.AchievementRewardReceiveResp
	resp.SignalKey.Key = "5EdKHavF"
	var body string
	var paidCount, queuedPresents int32
	var paidPoints int64
	// The player's counters, read once for the whole list (review 127, 3-3).
	judge := ev.NewAchievementJudge(identity)
	_, err = inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		for _, subject := range subjects {

			// A DAILY CHALLENGE IS LOCKED PER ATTEMPT, not per id.
			if int32(subject.Category) == ev.ChallengeCategory {
				ok, err := ev.ClaimDailyChallenge(ctx, tx, identity, int32(subject.ID))
				if err != nil {
					return nil, err
				}
				if !ok {
					continue // not finished, or already paid
				}
			} else {
				ok, err := claimRecord(ctx, tx, identity, judge, subject)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
			}

			if subject.Point > 0 {
				if _, err := tx.Exec(ctx,
					"UPDATE user_info SET achieve_point = MIN(achieve_point + $1, 999999),"+
						" achieve_point_total = achieve_point_total + $1 WHERE id = $2;",
					int32(subject.Point), identity.UserID); err != nil {
					return nil, err
				}
				paidPoints += int64(subject.Point)
				judge.AddMeritPoints(int64(int32(subject.Point)))
			}

			// THE PACKED REWARD, which is not the points.
			queued, err := ev.GrantAchievementReward(ctx, tx, identity, subject.RewardInfo)
			if err != nil {
				return nil, err
			}
			if queued {
				queuedPresents++
			}
			paidCount++
		}

		var err error
		if resp.AchievementInfo, err = ev.LoadAchievementInfo(ctx, tx, identity); err != nil {
			return nil, err
		}
		if resp.Subjects, err = ev.LoadAchievementSubjects(ctx, tx, identity,
			int32(node.Category), int32(node.CondType)); err != nil {
			return nil, err
		}
		// The badges, recomputed on the state the transaction just wrote.
		if resp.Badge.BadgeData, err = ev.AchievementBadgeData(ctx, tx, identity); err != nil {
			return nil, err
		}
		// SERIALIZE BEFORE THE COMMIT.
		body = string(packets.Marshal(&resp))
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}

	handlers.Logger().Info("AchievementRewardReceive: " + identity.UserID + " claimed " +
		itoa(paidCount) + " of " + strconv.Itoa(len(wanted)) + " achievement(s) for " +
		itoa(paidPoints) + " merit point(s) and " + itoa(queuedPresents) +
		" present(s); balance " + itoa(int32(resp.AchievementInfo.ID)))

	return handlers.Success(body), nil
}

// AchievementTrade implements HANDLEF(AchievementTrade). AN UNREADABLE BODY IS REJECTED
// WHOLE; the quantity is the one of the shop slider, against limit_count (S8rdp9zk), the
// rest of the stock being held by the INSERT.
func AchievementTrade(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.AchievementTradeReq
	if err := handlers.ReadRequest("AchievementTrade", json, &req); err != nil {
		return handlers.RefuseToHome("The exchange request could not be read.", "parse error"), nil
	}
	// The screen sends exactly one offer per request.
	if len(req.Nodes) != 1 {
		return handlers.RefuseToHome("Invalid exchange request.",
			strconv.Itoa(len(req.Nodes))+" offers named"), nil
	}

	node := req.Nodes[0]
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	shop := theCache().AchievementTradeMst()
	var offer *packets.AchievementTradeMst
	for i := range shop {
		if itoa(int32(shop[i].ID)) == node.TradeID {
			offer = &shop[i]
			break
		}
	}
	if offer == nil {
		return handlers.RefuseToHome("That exchange is no longer available.", "unknown offer "+node.TradeID), nil
	}

	if node.Count <= 0 || offer.Price <= 0 || offer.LimitCount <= 0 || int32(node.Count) > int32(offer.LimitCount) {
		return handlers.RefuseToHome("Invalid quantity for this exchange.",
			"quantity "+itoa(int32(node.Count))+" of offer "+node.TradeID+
				" (limit "+itoa(int32(offer.LimitCount))+")"), nil
	}
	count := int32(node.Count)

	reward := parseReward(offer.RewardInfo)
	cost := int64(offer.Price) * int64(count)
	grantCount := int64(reward.count) * int64(count)
	if reward.count <= 0 || grantCount > math.MaxInt32 {
		return handlers.RefuseToHome("That exchange cannot be completed.",
			"reward count "+itoa(reward.count)+" x "+itoa(count)), nil
	}

	var resp packets.AchievementTradeResp
	resp.SignalKey.Key = "5EdKHavF"
	refusal, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		// The purchase limit, held by the very query that records the purchase; the row
		// of a past week of a weekly offer starts over from this purchase.
		period := ev.MeritShop.PeriodOf(offer, gme.UnixNow())
		bought, err := tx.Exec(ctx,
			"INSERT INTO user_achievement_trades (user_id, trade_id, count, period)"+
				" VALUES ($1, $2, $3, $4)"+
				" ON CONFLICT(user_id, trade_id) DO UPDATE SET"+
				" count = CASE WHEN period = $4 THEN count + $3 ELSE $3 END,"+
				" period = $4"+
				" WHERE CASE WHEN user_achievement_trades.period = $4"+
				" THEN user_achievement_trades.count ELSE 0 END + $3 <= $5"+
				" RETURNING count;",
			identity.UserID, node.TradeID, count, period, int32(offer.LimitCount))
		if err != nil {
			return nil, err
		}
		if bought.Empty() {
			_ = tx.Rollback()
			return refuse(handlers.RefuseToHome("This exchange is sold out.", "purchase limit reached"))
		}

		// The points, debited only if there are enough.
		paid, err := tx.Exec(ctx,
			"UPDATE user_info SET achieve_point = achieve_point - $1"+
				" WHERE id = $2 AND achieve_point >= $1 RETURNING achieve_point;",
			cost, identity.UserID)
		if err != nil {
			return nil, err
		}
		if paid.Empty() {
			_ = tx.Rollback()
			handlers.Logger().Warn("AchievementTrade: " + identity.UserID + " cannot afford offer " +
				node.TradeID + " (" + itoa(cost) + " points)")
			return refuse(handlers.RefuseToHome("Not enough Merit Points.", "not enough merit points"))
		}

		// The goods, in the vocabulary of gifts.
		switch reward.typ {
		case 3, 8, 11: // zel, gems, karma
			column := "karma"
			switch reward.typ {
			case 3:
				column = "zel"
			case 8:
				column = "gems"
			}
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET "+column+" = "+column+" + $1 WHERE id = $2;",
				grantCount, identity.UserID); err != nil {
				return nil, err
			}
			res, err := gme.GetTeamInfo(ctx, tx, identity)
			if err != nil {
				return nil, err
			}
			team, err := res.NonEmpty()
			if err != nil {
				return nil, err
			}
			resp.TeamInfo = &team
		case 6: // unit
			unitID, err := util.Stoul(reward.target)
			if err != nil {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome("That exchange cannot be completed.", "bad unit id"))
			}
			unit, ok := gme.FromArchivedUnit(uint32(unitID), archive.UnitArchiverInstance().GetRandomType())
			if !ok {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome("That exchange cannot be completed.", "unit has no archive record"))
			}
			if reward.extraSkill > 0 {
				unit.AddExtraPassiveSkillID = packets.I32Str(reward.extraSkill)
			}
			granted := []packets.UserUnitInfo{}
			for i := int64(0); i < grantCount; i++ {
				res, err := gme.AddUserUnit(ctx, tx, identity, unit, true)
				if err != nil {
					return nil, err
				}
				added, err := res.NonEmpty()
				if err != nil {
					return nil, err
				}
				granted = append(granted, added)
			}
			resp.UnitInfo = &granted
			dictionary, err := gme.LoadUnitDictionary(ctx, tx, identity)
			if err != nil {
				return nil, err
			}
			resp.UnitDictionary = &dictionary
		case 4, 5, 7: // item, material, sphere
			itemID, err := util.Stoul(reward.target)
			if err != nil {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome("That exchange cannot be completed.", "bad item id"))
			}
			res, err := gme.AddUserItem(ctx, tx, identity, uint32(itemID), uint32(grantCount))
			if err != nil {
				return nil, err
			}
			if _, err := res.NonEmpty(); err != nil {
				return nil, err
			}
			snapshot, err := gme.LoadWarehouseSnapshot(ctx, tx, identity)
			if err != nil {
				return nil, err
			}
			resp.WarehouseInfo = &snapshot.Warehouse
			resp.ItemFavorite = &snapshot.Favorites
			resp.ItemDictionaryInfo = &snapshot.Dictionary
		case 15: // alternate artwork
			unitID, err := util.Stoul(reward.target)
			if err != nil {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome("That exchange cannot be completed.", "bad unit id"))
			}
			// The unlock applies to the SPECIES and has no count.
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES ($1, $2)"+
					" ON CONFLICT(user_id, unit_id) DO NOTHING;",
				identity.UserID, uint32(unitID)); err != nil {
				return nil, err
			}
			// The dictionary carries the flag, and it is a full replacement.
			dictionary, err := gme.LoadUnitDictionary(ctx, tx, identity)
			if err != nil {
				return nil, err
			}
			resp.UnitDictionary = &dictionary
		case 9: // dungeon key (intended deviation E51)
			// The C++ server cannot pay a key here, so it left the three key offers of the
			// original shop out. The key goes to the Present Box, which already pays type 9
			// (PresentReceipt) and sends the client its new key counts; this response has no
			// key block for the client to read.
			keyID, err := util.Stoi(reward.target)
			if err != nil {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome("That exchange cannot be completed.", "bad dungeon key id"))
			}
			known := false
			for _, key := range theCache().DungeonKeyMst() {
				if int32(key.ID) == keyID {
					known = true
					break
				}
			}
			if !known {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome("That exchange cannot be completed.",
					"dungeon key "+reward.target+" is not in dungeon_key_mst"))
			}
			if err := gme.AddUserPresent(ctx, tx, identity, 9, itoa(keyID), int32(grantCount), 0,
				"Merit Shop: "+offer.Name, 0); err != nil {
				return nil, err
			}
		default:
			_ = tx.Rollback()
			handlers.Logger().Warn("AchievementTrade: offer " + node.TradeID + " pays reward type " +
				itoa(reward.typ) + ", which this server cannot grant")
			return refuse(handlers.RefuseToHome("That exchange cannot be completed.", "unsupported reward"))
		}

		if resp.AchievementInfo, err = ev.LoadAchievementInfo(ctx, tx, identity); err != nil {
			return nil, err
		}
		if resp.Trades, err = ev.LoadAchievementTrades(ctx, tx, identity); err != nil {
			return nil, err
		}
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}

	handlers.Logger().Info("AchievementTrade: " + identity.UserID + " bought \"" + offer.Name +
		"\" (offer " + node.TradeID + ") x" + itoa(count) + " for " + itoa(cost) +
		" merit point(s); balance " + itoa(int32(resp.AchievementInfo.ID)))

	return handlers.SuccessPacket(&resp), nil
}

// AchievementAccept implements HANDLEF(AchievementAccept), Start (mnZ5K4Ii = 1) or Give Up
// (2). Only daily challenges (category 2) store anything; START ALL SENDS A LIST, started
// in order (the limit stops the tail). The response carries the list.
func AchievementAccept(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.AchievementAcceptReq
	_ = handlers.ReadRequest("AchievementAccept", json, &req)
	if len(req.Nodes) == 0 {
		return handlers.Error("Invalid achievement request", "no achievement named"), nil
	}

	node := req.Nodes[0]
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.AchievementAcceptResp
	resp.SignalKey.Key = "5EdKHavF"

	// Review 127 (3-2): the list is sorted BEFORE the transaction, duplicates removed. Only a
	// daily challenge id (Challenge.IsChallengeID, 35 ids) can be started or given up: for any
	// other id, AcceptDailyChallenge returns "NotOffered" without writing anything, and
	// category 2 passed it all of them. They are only counted. The log is built in linear
	// time: "outcome +=" copied the whole string at each id (quadratic cost, single
	// connection held for nearly a minute for 1 MiB of ids), whereas the C++ appends in place.
	var ids []int32
	seen := map[int32]bool{}
	ignored := 0
	for _, id := range subjectIDList(node.SubjectID) {
		subjectID := subjectIDNumber(id)
		if !ev.Challenge.IsChallengeID(int64(subjectID)) {
			ignored++
			continue
		}
		if seen[subjectID] {
			continue
		}
		seen[subjectID] = true
		ids = append(ids, subjectID)
	}

	var outcome strings.Builder
	var body string
	// ONE TRANSACTION, so that the limit holds against two simultaneous Accepts.
	_, err = inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		for _, id := range ids {
			result, err := ev.AcceptDailyChallenge(ctx, tx, identity, id, int32(node.AcceptFlag))
			if err != nil {
				return nil, err
			}
			if outcome.Len() > 0 {
				outcome.WriteString(", ")
			}
			outcome.WriteString(itoa(id) + " " + acceptOutcome(result))
		}

		var err error
		if resp.AchievementInfo, err = ev.LoadAchievementInfo(ctx, tx, identity); err != nil {
			return nil, err
		}
		if resp.Subjects, err = ev.LoadAchievementSubjects(ctx, tx, identity,
			int32(node.Category), int32(node.CondType)); err != nil {
			return nil, err
		}
		body = string(packets.Marshal(&resp))
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if outcome.Len() == 0 {
		outcome.WriteString("nothing stored (progress here is unconditional)")
	}
	if ignored > 0 {
		outcome.WriteString(", " + strconv.Itoa(ignored) + " id(s) outside the daily challenges ignored")
	}

	verb := " started "
	if node.AcceptFlag == 2 {
		verb = " gave up "
	}
	handlers.Logger().Info("AchievementAccept: " + identity.UserID + verb + shortList(node.SubjectID) +
		" (category " + itoa(int32(node.Category)) + "); " + outcome.String() + ", " +
		strconv.Itoa(len(resp.Subjects)) + " row(s) re-sent")

	return handlers.Success(body), nil
}
