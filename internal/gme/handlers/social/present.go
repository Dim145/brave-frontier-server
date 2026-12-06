package social

// Port of gme/handlers/Present.cpp: the Presents box, the deferred half of rewards.
// What is not delivered right away waits in user_presents (gme::addUserPresent) and is
// paid when the player opens the box and claims.
//
//	PresentList    (nhjvB52R): the box (sEA41vFK);
//	PresentReceipt (bV5xa0ZW): {"o6uWU0Z7":[{"i1WQkh4G":<mode>,"S1B82FHK":"<id>"}]}.
//
// Faithful C++ port: inventory/doc.go (batch F) files Present.cpp with the item handlers,
// but the batch split gives it to batch L5 ("presents (Present)"): it is ported here.

import (
	"context"
	"errors"
	"slices"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/handlers/mission"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("PresentList", PresentList)
	handlers.Register("PresentReceipt", PresentReceipt)
}

// formatPresentDate is formatPresentDate(epochSeconds), the displayed form of a present
// date (localtime_r, "%Y-%m-%d %H:%M:%S"); empty for 0, so that an unclaimed present
// shows an empty receipt date rather than 1970.
func formatPresentDate(epochSeconds int64) string {
	if epochSeconds <= 0 {
		return ""
	}
	return time.Unix(epochSeconds, 0).In(gme.LocalZone()).Format("2006-01-02 15:04:05")
}

// kClaimedPresentWindowSeconds: a claimed present is sent only so that the client deletes
// its tile (list_op 3); those claimed longer ago are left out.
const kClaimedPresentWindowSeconds int64 = 3 * 24 * 60 * 60

// readPresents is readPresents(database, userId), a player's box, most recent first:
// every unclaimed present and those claimed recently.
func readPresents(ctx context.Context, database db.Database, userID string) ([]packets.UserPresentInfo, error) {
	now := gme.UnixNow()
	// Parameters in order of first appearance ($1, $2).
	rows, err := database.Exec(ctx,
		"SELECT present_id, present_type, target_id, target_cnt, target_param,"+
			" receipt_type, description, present_date, receipt_date, is_receipt"+
			" FROM user_presents WHERE user_id = $1"+
			" AND (is_receipt = 0 OR receipt_date >= $2)"+
			" ORDER BY present_date DESC, present_id DESC;",
		userID, now-kClaimedPresentWindowSeconds)
	if err != nil {
		return nil, err
	}

	presents := make([]packets.UserPresentInfo, 0, rows.Len())
	for _, row := range rows.Rows() {
		presentDate := row.Int64("present_date")
		receiptDate := row.Int64("receipt_date")
		isReceipt := row.Int32("is_receipt") != 0

		// The order of the reads follows the C++ designated initialization.
		var p packets.UserPresentInfo
		p.UserID = userID // required: without it, the client discards every row
		p.PresentID = itoa(row.Int64("present_id"))
		p.PresentType = packets.I32Str(row.Int32("present_type"))
		p.TargetID = row.String("target_id")
		p.TargetCnt = packets.I32Str(row.Int32("target_cnt"))
		p.TargetParam = row.String("target_param")
		p.ReceiptType = packets.I32Str(row.Int32("receipt_type"))
		p.PresentDate = packets.I32Str(int32(presentDate))
		p.PresentDateStr = formatPresentDate(presentDate)
		p.ReceiptDate = packets.I32Str(int32(receiptDate))
		p.ReceiptDateStr = formatPresentDate(receiptDate)
		p.Description = row.String("description")
		// The list operation: 1 adds or updates the tile, 3 deletes it.
		if isReceipt {
			p.ListOp = 3
		} else {
			p.ListOp = 1
		}
		p.IsReceipt = packets.BoolStr(isReceipt)
		presents = append(presents, p)
	}
	return presents, nil
}

// PresentList is HANDLEF(PresentList) (nhjvB52R), the Presents box. Claimed rows go out
// with list_op 3, the others with list_op 1.
func PresentList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.PresentListReq
	_ = handlers.ReadRequest("PresentList", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.PresentListResp
	if resp.Presents, err = readPresents(ctx, handlers.TheDb(), identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	// Go extension (batch 104, X14): a present's message, written in English when stored, is
	// translated on display into the request's language; the database does not change, nor
	// does the English.
	for i := range resp.Presents {
		resp.Presents[i].Description = handlers.LocalizedText(ctx, resp.Presents[i].Description)
	}

	logInfo("PresentList: " + itoa(len(resp.Presents)) + " present(s) for " + identity.UserID)
	return handlers.SuccessPacket(&resp), nil
}

// kMaxSummonerSp is kMaxSummonerSp, DefineMst.max_summoner_sp.
const kMaxSummonerSp int32 = 99999

// kMaxSummonTickets is kMaxSummonTickets, the display cap of plain tickets.
const kMaxSummonTickets int32 = 99

// PresentReceipt is HANDLEF(PresentReceipt) (bV5xa0ZW); it claims a present (or all of
// them) and pays it. The choice on present_type is the one of CampaignReceipt; an unknown
// type is logged and the present stays UNCLAIMED.
func PresentReceipt(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.PresentReceiptReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logDebug("Gme PresentReceipt Error during JSON read: " + err.Error())
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.PresentReceiptResp
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	// { auto transaction = …; try { … } catch (...) { transaction->rollback(); throw; } }
	err = func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				_ = tx.Rollback()
				panic(r)
			}
			if err != nil {
				_ = tx.Rollback()
			}
			tx.Release()
		}()
		return presentReceipt(ctx, tx, identity, &req, &resp)
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// presentReceipt is the body of PresentReceipt's try, inside the transaction.
func presentReceipt(ctx context.Context, tx *db.Tx, identity gme.UserIdentity, req *packets.PresentReceiptReq, resp *packets.PresentReceiptResp) error {
	// "RECEIVE ALL" SENDS NO ID: mode 2 without an id means "all". i1WQkh4G is a MODE in
	// the request: it filters nothing.
	//
	// Intended deviation (E5): the list to claim keeps only the player's pending presents,
	// each once, read in one query. The C++ added ALL pending presents for each node
	// without an id (n nodes × k presents, one SELECT each in the transaction) and did one
	// SELECT per id sent: 1 MiB of nodes held the single connection for hours. What is
	// paid is the same (an id already claimed or belonging to another player paid nothing).
	all, err := tx.Exec(ctx,
		"SELECT present_id FROM user_presents"+
			" WHERE user_id = $1 AND is_receipt = 0 ORDER BY present_id;",
		identity.UserID)
	if err != nil {
		return err
	}
	pending := make(map[int64]bool, all.Len())
	for _, row := range all.Rows() {
		pending[row.Int64("present_id")] = true
	}
	var toClaim []int64
	queued := make(map[int64]bool)
	skipped := 0
	queue := func(id int64) {
		switch {
		case queued[id]:
		case !pending[id]:
			skipped++
		default:
			queued[id] = true
			toClaim = append(toClaim, id)
		}
	}
	receiveAll := false
	for _, node := range req.Nodes {
		if node.PresentID != "" {
			id, err := util.Stol(node.PresentID) // std::stoll
			if err != nil {
				logWarn("PresentReceipt: non-numeric present id " + node.PresentID)
			} else {
				queue(id)
			}
			continue
		}

		if receiveAll {
			continue
		}
		receiveAll = true
		for _, row := range all.Rows() {
			queue(row.Int64("present_id"))
		}
		logInfo("PresentReceipt: receive-all for " + identity.UserID +
			" — " + itoa(all.Len()) + " unclaimed present(s)")
	}
	if skipped > 0 {
		logInfo("PresentReceipt: " + itoa(skipped) + " present id(s) already claimed or not owned by " +
			identity.UserID)
	}

	// What the request paid: the response refreshes exactly the changed caches.
	var paid gme.GrantedRewards
	keysChanged := false
	summonerChanged := false
	armsChanged := false
	selectorsChanged := false
	summonTicketsChanged := false
	eventTokensChanged := false
	guildTokensChanged := false

	for _, presentID := range toClaim {
		// Limited to this player AND to unclaimed rows: a replayed claim finds nothing.
		rows, err := tx.Exec(ctx,
			"SELECT present_type, target_id, target_cnt, unit_extra_skill FROM user_presents"+
				" WHERE present_id = $1 AND user_id = $2 AND is_receipt = 0;",
			presentID, identity.UserID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			logInfo("PresentReceipt: present " + itoa(presentID) +
				" already claimed or not owned by " + identity.UserID)
			continue
		}

		presentType := rows.At(0).Int32("present_type")
		targetID := rows.At(0).String("target_id")
		targetCnt := rows.At(0).Int32("target_cnt")
		unitSkill := rows.At(0).Int32("unit_extra_skill")

		granted := false
		switch presentType {
		case 3, 8: // zel, gems
			// Capped like the other payments; a balance already above is never lowered.
			column := "gems"
			limit := int64(9999)
			if presentType == 3 {
				column = "zel"
				limit = 99999999
			}
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET "+column+" = MAX("+column+", MIN("+column+
					" + $1, $2)) WHERE gumi_user_id = $3 AND id = $4;",
				targetCnt, limit, identity.GumiUserID, identity.UserID); err != nil {
				return err
			}
			granted = true

		case 6: // unit
			v, err := util.Stoul(targetID)
			if err != nil {
				break
			}
			unitID := uint32(v)
			unit, ok := gme.FromArchivedUnit(unitID, archive.UnitArchiverInstance().GetRandomType())
			if !ok {
				logWarn("PresentReceipt: unit " + targetID + " has no archive record — present left unclaimed")
				break
			}
			// The skill an Elgif present carries (#38).
			unit.AddExtraPassiveSkillID = packets.I32Str(unitSkill)
			for i := int32(0); i < max(targetCnt, 1); i++ {
				res, err := gme.AddUserUnit(ctx, tx, identity, unit, true)
				if err != nil {
					return err
				}
				added, err := res.NonEmpty()
				if err != nil {
					return err
				}
				paid.UserUnitIDs = append(paid.UserUnitIDs, uint32(added.UserUnitID))
			}
			granted = true

		case 4, 5, 7: // item, material, sphere
			v, err := util.Stoul(targetID)
			if err != nil {
				break
			}
			res, err := gme.AddUserItem(ctx, tx, identity, uint32(v), uint32(max(targetCnt, 1)))
			if err != nil {
				return err
			}
			if _, err := res.NonEmpty(); err != nil {
				return err
			}
			paid.Items = true
			granted = true

		case 9: // dungeon key (DungeonKeyMst)
			if targetID == "" {
				break
			}
			keyID, err := util.Stoi(targetID)
			if err != nil {
				break
			}
			keyMst := theCache().DungeonKeyMst()
			k := slices.IndexFunc(keyMst, func(k packets.DungeonKeyMst) bool { return int32(k.ID) == keyID })
			if k < 0 {
				logWarn("PresentReceipt: dungeon key " + targetID + " is not in DungeonKeyMst — present left unclaimed")
				break
			}
			key := &keyMst[k]

			// MAX(possession, …): a present caps what it ADDS, without ever LOWERING a count
			// already above the cap.
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_dungeon_keys"+
					" (user_id, dungeon_key_id, possession, last_receipt_day, active_type)"+
					" VALUES ($1, $2, MIN($3, $4), 0, 0)"+
					" ON CONFLICT(user_id, dungeon_key_id) DO UPDATE SET"+
					" possession = MAX(possession, MIN(possession + $3, $4));",
				identity.UserID, keyID, max(targetCnt, 1), int32(key.PossessionLimit)); err != nil {
				return err
			}

			held, err := tx.Exec(ctx,
				"SELECT possession FROM user_dungeon_keys"+
					" WHERE user_id = $1 AND dungeon_key_id = $2;",
				identity.UserID, keyID)
			if err != nil {
				return err
			}
			holding := int32(0)
			if !held.Empty() {
				holding = held.At(0).Int32("possession")
			}
			logInfo("PresentReceipt: " + key.Name + " present of " + itoa(max(targetCnt, 1)) +
				" — now holding " + itoa(holding) + "/" + itoa(int32(key.PossessionLimit)))
			keysChanged = true
			granted = true

		case 11: // karma
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET karma = MAX(karma, MIN(karma + $1, $2))"+
					" WHERE gumi_user_id = $3 AND id = $4;",
				targetCnt, int64(99999999),
				identity.GumiUserID, identity.UserID); err != nil {
				return err
			}
			granted = true

		case 12: // medal: target_id is the MEDAL id
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_brave_medals (user_id, medal_id, possession)"+
					" VALUES ($1, $2, MIN($3, $4))"+
					" ON CONFLICT(user_id, medal_id) DO UPDATE SET"+
					" possession = MIN(possession + $3, $4);",
				identity.UserID, targetID, targetCnt, summon.KBraveSlotMedalCap); err != nil {
				return err
			}
			granted = true

		case 17: // Summoner SP, capped at DefineMst.max_summoner_sp
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_summoner (user_id, sp) VALUES ($1, MIN($2, $3))"+
					" ON CONFLICT(user_id) DO UPDATE SET sp = MIN(sp + $2, $3);",
				identity.UserID, max(targetCnt, 1), kMaxSummonerSp); err != nil {
				return err
			}
			held, err := tx.Exec(ctx,
				"SELECT sp FROM user_summoner WHERE user_id = $1;",
				identity.UserID)
			if err != nil {
				return err
			}
			holding := int32(0)
			if !held.Empty() {
				holding = held.At(0).Int32("sp")
			}
			logInfo("PresentReceipt: summoner SP present of " + itoa(max(targetCnt, 1)) +
				" — now holding " + itoa(holding) + "/" + itoa(kMaxSummonerSp))
			summonerChanged = true
			granted = true

		case 18: // Summoner weapon (SummonerArmMst), owned once
			if targetID == "" {
				break
			}
			armID, err := util.Stoi(targetID)
			if err != nil {
				break
			}
			known := slices.ContainsFunc(theCache().SummonerArmMst(), func(a packets.SummonerArmMst) bool {
				return int32(a.ID) == armID
			})
			if !known {
				logWarn("PresentReceipt: summoner arm " + targetID + " is not in SummonerArmMst — present left unclaimed")
				break
			}
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_summoner_arms (user_id, summoner_arm_id, exp, level)"+
					" VALUES ($1, $2, 0, 1)"+
					" ON CONFLICT(user_id, summoner_arm_id) DO NOTHING;",
				identity.UserID, targetID); err != nil {
				return err
			}
			armsChanged = true
			granted = true

		case 8000: // plain summon ticket (the team_info counter)
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET summon_tickets = MIN(summon_tickets + $1, $2)"+
					" WHERE id = $3;",
				max(targetCnt, 1), kMaxSummonTickets, identity.UserID); err != nil {
				return err
			}
			granted = true

		case 8001: // V2 summon ticket (inventory by type)
			catalog := theCache().UserInfoResp().SummonTicketV2
			known := slices.ContainsFunc(catalog, func(t packets.SummonTicketV2Mst) bool {
				return t.ID != nil && itoa(int32(*t.ID)) == targetID
			})
			if !known {
				logWarn("PresentReceipt: summon ticket " + targetID + " is not in SummonTicketV2Mst — present left unclaimed")
				break
			}
			if err := summon.GrantSummonTicketV2(ctx, tx, identity, targetID, targetCnt); err != nil {
				return err
			}
			summonTicketsChanged = true
			granted = true

		case 8002: // guild tokens (the player's wallet)
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET guild_tokens=guild_tokens+$1 WHERE id=$2;",
				targetCnt, identity.UserID); err != nil {
				return err
			}
			guildTokensChanged = true
			granted = true

		case 8004: // event token (the Frontier Gate "Rift Token" is id 8)
			if !gevents.IsKnownEventToken(targetID) {
				logWarn("PresentReceipt: event token " + targetID + " has no name in event_token_mst — present left unclaimed")
				break
			}
			if err := gevents.GrantEventToken(ctx, tx, identity, targetID, targetCnt); err != nil {
				return err
			}
			eventTokensChanged = true
			granted = true

		case 8005: // unit selector ticket (selector inventory)
			known := slices.ContainsFunc(theCache().UnitSelectorGacha(), func(s packets.UnitSelectorGachaMst) bool {
				return itoa(int32(s.SelectorID)) == targetID
			})
			if !known {
				logWarn("PresentReceipt: selector ticket " + targetID + " is not in UnitSelectorGachaMst — present left unclaimed")
				break
			}
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_selector_tickets (user_id, ticket_id, count) VALUES ($1, $2, $3)"+
					" ON CONFLICT(user_id, ticket_id) DO UPDATE SET count = count + $3;",
				identity.UserID, targetID, max(targetCnt, 1)); err != nil {
				return err
			}
			selectorsChanged = true
			granted = true

		default:
			logWarn("PresentReceipt: present_type " + itoa(presentType) +
				" (target " + targetID + " x" + itoa(targetCnt) +
				") not supported — present left unclaimed")
		}

		if !granted {
			continue
		}

		// Guarded by is_receipt = 0 (review DB-1): if another session claimed the present
		// since the SELECT above (PostgreSQL shared by two processes), nothing is marked and
		// the whole request is rolled back, payment included, instead of paying twice.
		now := gme.UnixNow()
		marked, err := tx.Exec(ctx,
			"UPDATE user_presents SET is_receipt = 1, receipt_date = $1"+
				" WHERE present_id = $2 AND user_id = $3 AND is_receipt = 0;",
			now, presentID, identity.UserID)
		if err != nil {
			return err
		}
		if marked.AffectedRows() != 1 {
			return errors.New("PresentReceipt: present " + itoa(presentID) + " claimed concurrently, request rolled back")
		}

		logInfo("PresentReceipt: claimed present " + itoa(presentID) +
			" (type " + itoa(presentType) + ", target " + targetID + " x" + itoa(targetCnt) + ")")
	}

	// Each client cache a payment changed, in full, from the UserInfo constructor
	// (PresentReceiptResp in present.kdl).
	if err := gme.EmitGrantedRewards(ctx, tx, identity, paid, resp); err != nil {
		return err
	}
	if keysChanged {
		keys, err := mission.DungeonKeyState(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.DungeonKeyInfo = &keys
	}
	if summonerChanged {
		summoner, err := gme.LoadSummonerInfo(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.SummonerInfo = &[]packets.UserSummonerInfo{summoner}
	}
	if armsChanged {
		arms, err := gme.LoadSummonerArms(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.SummonerArmInfo = &arms
	}
	if selectorsChanged {
		// Full replacement: without the unit pick tickets, it would disappear until the
		// next UserInfo.
		tickets, err := gme.LoadSelectorTickets(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.SelectorTicketInfo = &tickets
		if err := summon.AddUnitPickTickets(ctx, tx, identity, resp.SelectorTicketInfo); err != nil {
			return err
		}
	}
	if summonTicketsChanged {
		tickets, err := summon.LoadSummonTicketsV2(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.SummonTicketV2User = &tickets
	}
	if guildTokensChanged {
		members, err := gsocial.GuildRoster(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.GuildMembers = &members
	}
	if eventTokensChanged {
		tokens, err := gevents.LoadEventTokens(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.EventTokenInfo = &tokens
	}

	presents, err := readPresents(ctx, tx, identity.UserID)
	if err != nil {
		return err
	}
	resp.Presents = presents
	team, err := gme.GetTeamInfo(ctx, tx, identity)
	if err != nil {
		return err
	}
	if resp.TeamInfo, err = team.NonEmpty(); err != nil {
		return err
	}
	// Medals: a currency the banner strip does not carry.
	if resp.MedalInfo, err = summon.LoadBraveMedals(ctx, tx, identity); err != nil {
		return err
	}
	return nil
}
