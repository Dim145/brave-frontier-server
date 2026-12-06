package raid

// Port of gme/handlers/RaidCampItemsHandlers.cpp: rest at the camp, raid items and raid shop
// (round 2).
//
// TWO KINDS OF REQUESTS, TWO ERROR RULES. The camp and the shop are interactive: a rejection
// is a refuseToRetry. RaidItemEdit, RaidItemMix and RaidItemDelete go out QUEUED (StepScene
// flushes them on the next scene change): an error would land on a StepScene that knows
// nothing about raids. They never reject, change nothing when they do not apply, and always
// answer with the server's lists (the precedent of ItemEdit.cpp).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/inventory"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("RaidCampRestStart", RaidCampRestStart)
	handlers.Register("RaidCampRestGet", RaidCampRestGet)
	handlers.Register("RaidCampRestEnd", RaidCampRestEnd)
	handlers.Register("RaidItemEdit", RaidItemEdit)
	handlers.Register("RaidItemMix", RaidItemMix)
	handlers.Register("RaidItemDelete", RaidItemDelete)
	handlers.Register("RaidShopUse", RaidShopUse)
}

// Types of RaidShopUse (RaidSceneBase::shopConnect).
const (
	kShopAube  int64 = 100
	kShopLives int64 = 101
)

// Server prices in gems, which are authoritative whatever 03UGMHxF claims: 1 each.
const (
	kRaidAubeRefillGems  int32 = 1
	kRaidLivesRefillGems int32 = 1
)

// campCall is struct CampCall, the live state of the member in the request's run, or why the
// camp is closed to them.
type campCall struct {
	call    fieldCall
	member  *gmeraid.RunMember
	refusal string
}

// openCampCall is openCampCall(name, json).
func openCampCall(ctx context.Context, name, json string) (campCall, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return campCall{}, err
	}
	out := campCall{call: call}
	if call.run == nil {
		out.refusal = name + ": no live run"
		return out, nil
	}
	if out.member, err = gmeraid.LoadMember(ctx, theDb(), call.run.ID, call.identity.UserID); err != nil {
		return campCall{}, err
	}
	if out.member == nil || out.member.Ended {
		out.refusal = name + ": " + call.identity.UserID + " is not in run " + itoa(call.run.ID)
	}
	return out, nil
}

// campOneStepAhead is campOneStepAhead(run, userId, mapId, point), a camp one road step from
// point that the member can walk to now; point without one.
func campOneStepAhead(ctx context.Context, run gmeraid.RaidRun, userID string, mapID, point int32) (int32, error) {
	for _, row := range theCache().RaidPointMst() {
		// A plain road only: MoveTo would also spend an armed teleport.
		if int32(row.MapID) != mapID || int32(row.PointID) == point || !gmeraid.IsCampPoint(mapID, int32(row.PointID)) ||
			!gmeraid.HasRoute(run.MissionID, point, int32(row.PointID)) {
			continue
		}
		moved, err := gmeraid.MoveTo(ctx, theDb(), run, userID, int32(row.PointID))
		if err != nil {
			return 0, err
		}
		if moved {
			return int32(row.PointID), nil
		}
	}
	return point, nil
}

// questEnded is questEnded(why).
func questEnded(why string) handlers.HandleResult {
	return handlers.RefuseToRetry("This raid quest has ended.", why)
}

// itemsResp is itemsResp(database, userId, run, withSet), the bag and the set of a response
// to a queued item request (empty lists omitted: [] erases nothing).
func itemsResp(ctx context.Context, database db.Database, userID string, run *gmeraid.RaidRun, withSet bool) (packets.RaidItemsResp, error) {
	var resp packets.RaidItemsResp
	if withSet {
		slots, err := gmeraid.LoadSet(ctx, database, userID, gmeraid.KItemSetKind)
		if err != nil {
			return resp, err
		}
		if set := gmeraid.SetRows(slots); len(set) > 0 {
			resp.ItemSet = &set
		}
	}
	if run != nil {
		stacks, err := gmeraid.LoadBag(ctx, database, run.ID, userID)
		if err != nil {
			return resp, err
		}
		if bag := gmeraid.BagRows(userID, stacks); len(bag) > 0 {
			resp.Bag = &bag
		}
	}
	return resp, nil
}

// runTakesItems is runTakesItems(tx, call): does a run take item changes? Running, and the
// caller a member who has not left. Read through the transaction of the change.
func runTakesItems(ctx context.Context, tx db.Database, call *fieldCall) (bool, error) {
	if call.run == nil {
		return false, nil
	}
	result, err := tx.Exec(ctx, "SELECT result FROM raid_room_mission WHERE room_mission_id = $1;", call.run.ID)
	if err != nil {
		return false, err
	}
	if result.Empty() || result.At(0).Int32("result") != gmeraid.KRunRunning {
		return false, nil
	}
	member, err := gmeraid.LoadMember(ctx, tx, call.run.ID, call.identity.UserID)
	if err != nil {
		return false, err
	}
	return member != nil && !member.Ended, nil
}

// permittedRecipeIDs is permittedRecipeIds(database, identity), the caller's permitted
// recipes, as ItemMix derives them.
func permittedRecipeIDs(ctx context.Context, database db.Database, identity gme.UserIdentity) (*util.SortedSet[int32], error) {
	var cleared util.SortedSet[int32]
	done, err := gme.GetClearedMissions(ctx, database, identity)
	if err != nil {
		return nil, err
	}
	for _, mission := range done {
		cleared.Insert(int32(mission.MissionID))
	}
	recipes, err := gme.Town.PermittedRecipes(ctx, database, identity, cleared)
	if err != nil {
		return nil, err
	}
	permitted := &util.SortedSet[int32]{}
	for _, entry := range recipes {
		permitted.Insert(int32(entry.RecipeID))
	}
	return permitted, nil
}

// spendGems is spendGems(database, userId, price), takes price gems in one query; false when
// the player has too few.
func spendGems(ctx context.Context, database db.Database, userID string, price int32) (bool, error) {
	charged, err := database.Exec(ctx,
		"UPDATE user_info SET gems = gems - $1 WHERE id = $2 AND gems >= $3;", price, userID, price)
	if err != nil {
		return false, err
	}
	return charged.AffectedRows() > 0, nil
}

// refillAube is refillAube(identity), RaidShopUse 100: refill the raid orbs up to the cap.
// Already full: nothing taken.
func refillAube(ctx context.Context, identity gme.UserIdentity) (string, error) {
	// Read the orbs through the transaction of the charge: two taps in a row must not both pass
	// the "not full" test and pay twice.
	tx, err := gme.NewTransaction(ctx, theDb())
	if err != nil {
		return "", err
	}
	defer tx.Release()
	user, err := gmeraid.LoadRaidUser(ctx, tx, identity.UserID)
	if err != nil {
		return "", err
	}
	if user.Aube >= gmeraid.KAubeMax {
		_ = tx.Rollback()
		return "", nil
	}
	paid, err := spendGems(ctx, tx, identity.UserID, kRaidAubeRefillGems)
	if err != nil {
		return "", err
	}
	if !paid {
		_ = tx.Rollback()
		return "You do not have enough Gems.", nil
	}
	if _, err := tx.Exec(ctx,
		"UPDATE raid_user SET aube = $1, aube_ts = 0 WHERE user_id = $2;", gmeraid.KAubeMax, identity.UserID); err != nil {
		return "", err
	}
	if !gme.CommitTransaction(tx) {
		return "The purchase could not be completed. Please try again.", nil
	}
	logInfo("RaidShopUse: " + identity.UserID + " refilled raid orbs for " + itoa(kRaidAubeRefillGems) + " gem(s)")
	return "", nil
}

// refillLives is refillLives(call), RaidShopUse 101: refill the hearts of the live run.
// Already full: nothing taken.
func refillLives(ctx context.Context, call *fieldCall) (string, error) {
	if call.run == nil || call.run.Result != gmeraid.KRunRunning {
		return "This raid quest has ended.", nil
	}
	member, err := gmeraid.LoadMember(ctx, theDb(), call.run.ID, call.identity.UserID)
	if err != nil {
		return "", err
	}
	if member == nil || member.Ended {
		return "This raid quest has ended.", nil
	}
	tx, err := gme.NewTransaction(ctx, theDb())
	if err != nil {
		return "", err
	}
	defer tx.Release()
	// Claim first, in the transaction of the charge: only a request that really raises the
	// hearts pays. One life per purchase.
	refilled, err := tx.Exec(ctx,
		"UPDATE raid_mission_user SET player_rest = player_rest + 1 WHERE room_mission_id = $1 AND user_id = $2"+
			" AND player_rest < $3 AND ended = 0;",
		call.run.ID, call.identity.UserID, gmeraid.KHeartsMax)
	if err != nil {
		return "", err
	}
	if refilled.AffectedRows() == 0 {
		_ = tx.Rollback()
		return "", nil
	}
	paid, err := spendGems(ctx, tx, call.identity.UserID, kRaidLivesRefillGems)
	if err != nil {
		return "", err
	}
	if !paid {
		_ = tx.Rollback()
		return "You do not have enough Gems.", nil
	}
	if !gme.CommitTransaction(tx) {
		return "The purchase could not be completed. Please try again.", nil
	}
	logInfo("RaidShopUse: " + call.identity.UserID + " refilled hearts in run " + itoa(call.run.ID))
	return "", nil
}

// RaidCampRestStart is HANDLEF(RaidCampRestStart) (I7nVUv0h), the Rest button of a camp
// point. The 81B4TvEK of the response must carry the caller's row.
func RaidCampRestStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	camp, err := openCampCall(ctx, "RaidCampRestStart", json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if camp.refusal != "" || camp.call.run.Result != gmeraid.KRunRunning {
		return questEnded("RaidCampRestStart: " + camp.refusal), nil
	}
	run := *camp.call.run
	userID := camp.call.identity.UserID
	mst := gmeraid.RunMission(run)
	point := camp.member.NowPoint
	// The Rest button appears as soon as the avatar arrives, before the poll that reports the
	// move (like Harvest): take a camp one step away as a pending move.
	if camp.member.BattleSerial == 0 && mst != nil && !gmeraid.IsCampPoint(int32(mst.MapID), point) {
		if point, err = campOneStepAhead(ctx, run, userID, int32(mst.MapID), point); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if camp.member.BattleSerial != 0 || mst == nil || !gmeraid.IsCampPoint(int32(mst.MapID), point) {
		return handlers.RefuseToRetry("You can only rest at a camp.",
			"RaidCampRestStart: "+userID+" is at point "+itoa(point)), nil
	}

	started, err := gmeraid.StartCamp(ctx, theDb(), run.ID, userID, gmeraid.NowSeconds())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if started {
		if err := gmeraid.BumpStat(ctx, theDb(), userID, gmeraid.StatCampRecover, 1); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	logInfo("RaidCampRestStart: " + userID + " rests at point " + itoa(camp.member.NowPoint) + " in run " + itoa(run.ID))
	return fieldReply(ctx, userID, run, false)
}

// RaidCampRestGet is HANDLEF(RaidCampRestGet) (diIe8ux7), the camp poll every 4 s. Heals
// lazily and answers with the whole field state. A finished run still answers normally: its
// Result plays the ending.
func RaidCampRestGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	camp, err := openCampCall(ctx, "RaidCampRestGet", json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if camp.refusal != "" {
		return questEnded("RaidCampRestGet: " + camp.refusal), nil
	}
	if camp.call.run.Result == gmeraid.KRunRunning {
		if err := gmeraid.RestAtCamp(ctx, theDb(), camp.call.run.ID, camp.call.identity.UserID, gmeraid.NowSeconds()); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	return fieldReply(ctx, camp.call.identity.UserID, *camp.call.run, false)
}

// RaidCampRestEnd is HANDLEF(RaidCampRestEnd) (f9Dh4djx), leaving the camp. MUST answer
// 81B4TvEK with MFz8YRS6 = 0 for the caller.
func RaidCampRestEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	camp, err := openCampCall(ctx, "RaidCampRestEnd", json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if camp.refusal != "" {
		return questEnded("RaidCampRestEnd: " + camp.refusal), nil
	}
	if err := gmeraid.EndCamp(ctx, theDb(), camp.call.run.ID, camp.call.identity.UserID, gmeraid.NowSeconds()); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidCampRestEnd: " + camp.call.identity.UserID + " left the camp in run " + itoa(camp.call.run.ID))
	return fieldReply(ctx, camp.call.identity.UserID, *camp.call.run, false)
}

// RaidItemEdit is HANDLEF(RaidItemEdit) (DZLI83hx, queued), the whole new raid set; on the
// field the set only swaps with the mission bag.
func RaidItemEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	err = func() error {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return err
		}
		defer tx.Release()
		live, err := runTakesItems(ctx, tx, &call)
		if err != nil {
			return err
		}
		why := "no live run"
		if live {
			oldSet, err := gmeraid.LoadSet(ctx, tx, userID, gmeraid.KItemSetKind)
			if err != nil {
				return err
			}
			bag, err := gmeraid.LoadBag(ctx, tx, call.run.ID, userID)
			if err != nil {
				return err
			}
			edit, reason, ok := gmeraid.ApplySetEdit(oldSet, gmeraid.ReadSetRows(call.req, "71U5wzhI"), bag)
			if ok {
				if err := gmeraid.StoreSet(ctx, tx, userID, gmeraid.KItemSetKind, edit.Set); err != nil {
					return err
				}
				if err := gmeraid.StoreBag(ctx, tx, call.run.ID, userID, edit.Bag); err != nil {
					return err
				}
				why = ""
			} else {
				why = reason
			}
		}
		if why == "" {
			if !gme.CommitTransaction(tx) {
				logError("RaidItemEdit: edit of " + userID + " did not commit")
			}
		} else {
			_ = tx.Rollback()
			logWarn("RaidItemEdit: " + userID + " edit not applied: " + why)
		}
		return nil
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := itemsResp(ctx, theDb(), userID, call.run, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidItemMix is HANDLEF(RaidItemMix) (K17JUYR2, queued), crafting with the materials of the
// bag: one product per craft, neither karma nor item storage.
func RaidItemMix(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	orders, ordersOK := inventory.ParseMixOrders(call.req.Text("JTf2jY5o", "4HqhTf3a"))
	err = func() error {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return err
		}
		defer tx.Release()
		live := false
		if ordersOK {
			if live, err = runTakesItems(ctx, tx, &call); err != nil {
				return err
			}
		}
		if live {
			permitted, err := permittedRecipeIDs(ctx, tx, call.identity)
			if err != nil {
				return err
			}
			bag, err := gmeraid.LoadBag(ctx, tx, call.run.ID, userID)
			if err != nil {
				return err
			}
			outcome := gmeraid.MixInBag(orders, permitted, bag)
			if err := gmeraid.StoreBag(ctx, tx, call.run.ID, userID, outcome.Bag); err != nil {
				return err
			}
			if outcome.Crafted > 0 {
				if err := gmeraid.BumpStat(ctx, tx, userID, gmeraid.StatItemMixCnt, int64(outcome.Crafted)); err != nil {
					return err
				}
			}
			if !gme.CommitTransaction(tx) {
				logError("RaidItemMix: mix of " + userID + " did not commit")
			}
			logInfo("RaidItemMix: " + userID + " crafted " + itoa(outcome.Crafted) + " in run " + itoa(call.run.ID))
		} else {
			_ = tx.Rollback()
			why := " (bad order list)"
			if ordersOK {
				why = " (no live run)"
			}
			logWarn("RaidItemMix: nothing mixed for " + userID + why)
		}
		return nil
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := itemsResp(ctx, theDb(), userID, call.run, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidItemDelete is HANDLEF(RaidItemDelete) (N43JmIf2), with no caller in this client;
// served anyway, never rejected.
func RaidItemDelete(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	node := call.req.Node("qa3iN58C")
	frameID := int32(gme.RaidRequestNumberOf(node, "n6E8iMf3", -1))
	count := int32(gme.RaidRequestNumberOf(node, "wgV86x1q", 0))
	err = func() error {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return err
		}
		defer tx.Release()
		live, err := runTakesItems(ctx, tx, &call)
		if err != nil {
			return err
		}
		if live {
			bag, err := gmeraid.LoadBag(ctx, tx, call.run.ID, userID)
			if err != nil {
				return err
			}
			if err := gmeraid.StoreBag(ctx, tx, call.run.ID, userID, gmeraid.BagDrop(bag, frameID, count)); err != nil {
				return err
			}
			if !gme.CommitTransaction(tx) {
				logError("RaidItemDelete: delete of " + userID + " did not commit")
			}
		} else {
			_ = tx.Rollback()
		}
		return nil
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := itemsResp(ctx, theDb(), userID, call.run, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidShopUse is HANDLEF(RaidShopUse) (4zJ0WmTX), gems for raid orbs (100, outside a room)
// or hearts (101, the game-over prompt).
func RaidShopUse(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	node := call.req.Node("32ibWjFG")
	kind := int64(int32(gme.RaidRequestNumberOf(node, "60IsqxDt", 0)))
	claimed := gme.RaidRequestNumberOf(node, "03UGMHxF", 0)

	refusal := ""
	switch kind {
	case kShopAube:
		refusal, err = refillAube(ctx, call.identity)
	case kShopLives:
		refusal, err = refillLives(ctx, &call)
	default:
		logWarn("RaidShopUse: " + userID + " sent unknown shop type " + itoa(kind) + "; nothing charged")
	}
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != "" {
		return handlers.RefuseToRetry(refusal, "RaidShopUse: type "+itoa(kind)+" for "+userID), nil
	}
	if (kind == kShopAube && claimed != int64(kRaidAubeRefillGems)) || (kind == kShopLives && claimed != int64(kRaidLivesRefillGems)) {
		logInfo("RaidShopUse: client showed " + itoa(claimed) + " gem(s) for type " + itoa(kind) + "; server price applies")
	}

	var resp packets.RaidShopUseResp
	team, err := gme.GetTeamInfo(ctx, theDb(), call.identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = team.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}
	if kind == kShopAube {
		// The reader of 1ry6BKoe resets every field to zero first: send the whole node.
		user, err := gmeraid.UserInfoResp(ctx, theDb(), userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.User = &[]packets.RaidUserInfo{user.User}
		resp.Permit = &user.Permit
		resp.Clear = &user.Clear
	} else if kind == kShopLives && call.run != nil {
		// REQUIRED: the initCheck of the rebuilt field rereads PlayerRest from 81B4TvEK.
		field, err := gmeraid.FieldResp(ctx, theDb(), userID, *call.run, false)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.MissionUsers = &field.MissionUsers
	}
	return reply(&resp, ""), nil
}
