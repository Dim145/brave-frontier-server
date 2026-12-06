package inventory

// Port of gme/handlers/ShopUse.cpp: ShopUse (xe8tiSf4), the generic entry point "spend a
// currency on a shop action". The response refreshes team_info (fEi17cnx): for the client,
// it is the purchase. Types handled: 1/10 energy, 2/3 expand the unit/item boxes, 4 Arena
// orbs, 5 hunter orbs, 7 friend places, 8 Colosseum tickets, 9 reset of SP enhancements,
// 12 Avatar sex. The others are acknowledged without effect.

import (
	"context"
	"errors"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	gchallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ShopUse", ShopUse) }

const (
	kShopUseRestoreEnergy       int32 = 1
	kShopUseRepeatRestoreEnergy int32 = 10
	kShopUseExpandUnitBox       int32 = 2
	kShopUseExpandItemBox       int32 = 3
	kShopUseRestoreArenaOrbs    int32 = 4
	kShopUseRestoreHunterOrbs   int32 = 5
	kShopUseExpandFriends       int32 = 7
	kShopUseColosseumTickets    int32 = 8
	kShopUseResetFeSkills       int32 = 9
	kShopUseSummonerSex         int32 = 12

	// kBoxSlotsPerStep is the places sold per step (the 5.0f divisor of both scenes).
	kBoxSlotsPerStep int32 = 5
	// kSlotsPerGemStep is what a step really grants (owner's rule: 20).
	kSlotsPerGemStep int32 = 20
	// kFriendSlotsPerStep is 5 friend places per step.
	kFriendSlotsPerStep int32 = 5
)

// expandBox is expandBox(identity, units, slots, claimedCost): it buys slots unit or item
// places at the server's price; a rejection changes nothing.
func expandBox(ctx context.Context, identity gme.UserIdentity, units bool, slots, claimedCost int32) error {
	defines := theCache().InitializeResp().Defines
	pricePerStep, capV := int32(defines.ItemBoxExtCount), int32(defines.MaxWarehouseCount)
	column, base, box := "max_warehouse_count", int32(0), "item"
	if units {
		pricePerStep, capV = int32(defines.UnitBoxExtCount), int32(defines.MaxUnitCount)
		column, base, box = "max_unit_count", gme.KBaseUnitBoxSlots, "unit"
	}

	if slots <= 0 || slots%kBoxSlotsPerStep != 0 || pricePerStep <= 0 {
		logWarn("ShopUse: refusing a " + box + "-box expansion of " + itoa(slots) +
			" slot(s) — not a whole number of " + itoa(kBoxSlotsPerStep) + "-slot steps")
		return nil
	}

	steps := slots / kBoxSlotsPerStep
	price := int64(steps) * int64(pricePerStep)
	granted := steps * kSlotsPerGemStep
	if price != int64(claimedCost) {
		logWarn("ShopUse: client priced " + itoa(slots) + " " + box + " slot(s) at " +
			itoa(claimedCost) + " gem(s); charging the server's " + itoa(price))
	}

	d := handlers.TheDb()
	rows, err := d.Exec(ctx,
		"SELECT gems, "+column+" AS bought FROM user_info WHERE id = $1;",
		identity.UserID)
	if err != nil {
		return err
	}
	if rows.Empty() {
		return nil
	}

	gems := rows.At(0).Int64("gems")
	capacity := int64(base) + int64(rows.At(0).Int32("bought"))
	if capacity+int64(granted) > int64(capV) {
		logWarn("ShopUse: " + box + " box at " + itoa(capacity) + " cannot take " +
			itoa(granted) + " more (cap " + itoa(capV) + ")")
		return nil
	}
	if gems < price {
		logWarn("ShopUse: " + itoa(gems) + " gem(s) cannot buy " + itoa(slots) + " " +
			box + " slot(s) at " + itoa(price))
		return nil
	}

	// A query that rechecks the balance; $N in order of first appearance, hence the
	// price bound twice.
	result, err := d.Exec(ctx,
		"UPDATE user_info SET gems = gems - $1, "+column+" = "+column+" + $2"+
			" WHERE id = $3 AND gems >= $4 AND "+column+" <= $5;",
		price, granted, identity.UserID, price, int64(capV)-int64(base)-int64(granted))
	if err != nil {
		return err
	}
	if result.AffectedRows() == 0 {
		return nil
	}

	logInfo("ShopUse: " + box + " box " + itoa(capacity) + " -> " + itoa(capacity+int64(granted)) +
		" for " + itoa(price) + " gem(s)")
	return nil
}

// restoreEnergy is restoreEnergy(identity, claimedCost): it fills energy to the level's
// maximum (free since October 18: a price of 0 is valid). Rejected if energy is already full or
// gems are insufficient.
func restoreEnergy(ctx context.Context, identity gme.UserIdentity, claimedCost int32) error {
	price := int32(theCache().InitializeResp().Defines.ActionPointHealCount)
	d := handlers.TheDb()
	rows, err := d.Exec(ctx,
		"SELECT level, energy, energy_full_ts, gems FROM user_info WHERE id = $1;",
		identity.UserID)
	if err != nil {
		return err
	}
	if rows.Empty() || price < 0 {
		return nil
	}

	row := rows.At(0)
	level := row.Uint32("level")
	storedEnergy := row.Int64("energy")
	energyFullTs := row.Int64("energy_full_ts")
	gems := row.Int64("gems")
	mst, ok := gme.GetLevelMst(level)
	if !ok {
		return nil
	}
	maxEnergy := uint32(mst.Energy)

	energy := uint32(storedEnergy)
	gme.UserEnergy.Derive(level, uint64(energyFullTs), &energy)
	if energy >= maxEnergy {
		logWarn("ShopUse: energy " + utoa(energy) + "/" + utoa(maxEnergy) +
			" is already full — nothing to restore")
		return nil
	}
	if price != claimedCost {
		logWarn("ShopUse: client priced the energy refill at " + itoa(claimedCost) +
			" gem(s); charging the server's " + itoa(price))
	}
	if gems < int64(price) {
		logWarn("ShopUse: " + itoa(gems) + " gem(s) cannot buy an energy refill at " + itoa(price))
		return nil
	}

	result, err := d.Exec(ctx,
		"UPDATE user_info SET gems = gems - $1, energy = $2, energy_full_ts = 0"+
			" WHERE id = $3 AND gems >= $4 AND energy = $5 AND energy_full_ts = $6;",
		int64(price), int64(maxEnergy), identity.UserID,
		int64(price), storedEnergy, energyFullTs)
	if err != nil {
		return err
	}
	if result.AffectedRows() == 0 {
		logWarn("ShopUse: energy row changed under the refill — nothing charged")
		return nil
	}

	logInfo("ShopUse: energy " + utoa(energy) + " -> " + utoa(maxEnergy) +
		" for " + itoa(price) + " gem(s)")
	return nil
}

// restoreArenaOrbs is restoreArenaOrbs(identity, claimedCost): it fills the Arena Orbs
// (free since October 21).
func restoreArenaOrbs(ctx context.Context, identity gme.UserIdentity, claimedCost int32) error {
	price := int32(theCache().InitializeResp().Defines.FightPointHealCount)
	if price < 0 {
		return nil
	}
	if price != claimedCost {
		logWarn("ShopUse: client priced the Arena Orb restore at " + itoa(claimedCost) +
			" gem(s); charging the server's " + itoa(price))
	}

	d := handlers.TheDb()
	result, err := d.Exec(ctx,
		"UPDATE user_info SET gems = gems - $1, fight_point = max_fight_point"+
			" WHERE id = $2 AND gems >= $3 AND fight_point < max_fight_point;",
		int64(price), identity.UserID, int64(price))
	if err != nil {
		return err
	}
	if result.AffectedRows() == 0 {
		logWarn("ShopUse: Arena Orbs already full or " + itoa(price) +
			" gem(s) short — nothing charged")
		return nil
	}

	// The regeneration clock stops at the cap.
	if _, err := d.Exec(ctx,
		"UPDATE user_arena SET orb_ts = 0 WHERE user_id = $1;", identity.UserID); err != nil {
		return err
	}
	logInfo("ShopUse: Arena Orbs restored for " + itoa(price) + " gem(s)")
	return nil
}

// buyColosseumTickets is buyColosseumTickets(identity, tickets, claimedCost): Colosseum
// tickets at the server's price, never beyond the cap.
func buyColosseumTickets(ctx context.Context, identity gme.UserIdentity, tickets, claimedCost int32) error {
	defines := theCache().InitializeResp().Defines
	perGem := max(int32(1), int32(defines.ColosseumShopTicket))
	capV := int32(99)
	if int32(defines.MaxColosseumTicket) > 0 {
		capV = int32(defines.MaxColosseumTicket)
	}
	if tickets <= 0 || tickets%perGem != 0 {
		logWarn("ShopUse: refusing " + itoa(tickets) + " Colosseum ticket(s) — not a whole number of " +
			itoa(perGem) + "-ticket steps")
		return nil
	}
	price := int64(tickets / perGem)
	if price != int64(claimedCost) {
		logWarn("ShopUse: client priced " + itoa(tickets) + " Colosseum ticket(s) at " + itoa(claimedCost) +
			" gem(s); charging the server's " + itoa(price))
	}

	result, err := handlers.TheDb().Exec(ctx,
		"UPDATE user_info SET gems = gems - $1, colosseum_tickets = colosseum_tickets + $2"+
			" WHERE id = $3 AND gems >= $1 AND colosseum_tickets + $2 <= $4;",
		price, int64(tickets), identity.UserID, int64(capV))
	if err != nil {
		return err
	}
	if result.AffectedRows() == 0 {
		logWarn("ShopUse: " + itoa(tickets) + " Colosseum ticket(s) would pass " + itoa(capV) +
			" or " + itoa(price) + " gem(s) short — nothing charged")
		return nil
	}
	logInfo("ShopUse: " + itoa(tickets) + " Colosseum ticket(s) for " + itoa(price) + " gem(s)")
	return nil
}

// expandFriends is expandFriends(identity, slots, claimedCost): friend places, within the
// limit the level allows.
func expandFriends(ctx context.Context, identity gme.UserIdentity, slots, claimedCost int32) error {
	pricePerStep := int32(theCache().InitializeResp().Defines.FriendExtCount)
	if slots <= 0 || slots%kFriendSlotsPerStep != 0 || pricePerStep <= 0 {
		logWarn("ShopUse: refusing a friend expansion of " + itoa(slots) +
			" slot(s) — not a whole number of " + itoa(kFriendSlotsPerStep) + "-slot steps")
		return nil
	}

	price := int64(slots/kFriendSlotsPerStep) * int64(pricePerStep)
	if price != int64(claimedCost) {
		logWarn("ShopUse: client priced " + itoa(slots) + " friend slot(s) at " +
			itoa(claimedCost) + " gem(s); charging the server's " + itoa(price))
	}

	d := handlers.TheDb()
	rows, err := d.Exec(ctx,
		"SELECT level, gems, max_friend_count AS bought FROM user_info WHERE id = $1;",
		identity.UserID)
	if err != nil {
		return err
	}
	if rows.Empty() {
		return nil
	}

	mst, ok := gme.GetLevelMst(rows.At(0).Uint32("level"))
	if !ok {
		return nil
	}

	gems := rows.At(0).Int64("gems")
	bought := rows.At(0).Int32("bought")
	if int64(bought)+int64(slots) > int64(int32(mst.AddFriendCount)) {
		logWarn("ShopUse: " + itoa(bought) + " friend slot(s) bought; level " +
			itoa(int32(mst.Level)) + " allows " + itoa(int32(mst.AddFriendCount)) + " in all")
		return nil
	}
	if gems < price {
		logWarn("ShopUse: " + itoa(gems) + " gem(s) cannot buy " + itoa(slots) +
			" friend slot(s) at " + itoa(price))
		return nil
	}

	result, err := d.Exec(ctx,
		"UPDATE user_info SET gems = gems - $1, max_friend_count = max_friend_count + $2"+
			" WHERE id = $3 AND gems >= $4 AND max_friend_count = $5;",
		price, slots, identity.UserID, price, bought)
	if err != nil {
		return err
	}
	if result.AffectedRows() == 0 {
		logWarn("ShopUse: friend row changed under the purchase — nothing charged")
		return nil
	}

	logInfo("ShopUse: friend capacity " + itoa(int32(mst.FriendCount)+bought) + " -> " +
		itoa(int32(mst.FriendCount)+bought+slots) + " for " + itoa(price) + " gem(s)")
	return nil
}

// changeSummonerSex is changeSummonerSex(identity, nextSex): the Avatar's sex for one gem;
// an unchanged or unaffordable sex changes nothing, the response resyncs.
func changeSummonerSex(ctx context.Context, identity gme.UserIdentity, nextSex int32) (handlers.HandleResult, error) {
	const price int64 = 1
	if nextSex != 1 && nextSex != 2 {
		return handlers.Error("Invalid gender", itoa(nextSex)), nil
	}
	var body string
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchStd(func() error {
		current, err := tx.Exec(ctx,
			"SELECT sex FROM user_summoner WHERE user_id = $1;", identity.UserID)
		if err != nil {
			return err
		}
		currentSex := int32(1)
		if !current.Empty() {
			currentSex = current.At(0).Int32("sex")
		}
		if currentSex != nextSex {
			paid, err := tx.Exec(ctx,
				"UPDATE user_info SET gems = gems - $1 WHERE id = $2 AND gems >= $1 RETURNING gems;",
				price, identity.UserID)
			if err != nil {
				return err
			}
			if !paid.Empty() {
				if _, err := tx.Exec(ctx,
					"INSERT INTO user_summoner (user_id, sex) VALUES ($1, $2)"+
						" ON CONFLICT(user_id) DO UPDATE SET sex = excluded.sex;",
					identity.UserID, nextSex); err != nil {
					return err
				}
				logInfo("ShopUse: " + identity.UserID + " changed the Summoner to sex " +
					itoa(nextSex) + " for " + itoa(price) + " gem")
			}
		}
		var resp packets.ShopUseResp
		team, err := gme.GetTeamInfo(ctx, tx, identity)
		if err != nil {
			return err
		}
		if resp.TeamInfo, err = team.NonEmpty(); err != nil {
			return err
		}
		summoner, err := gme.LoadSummonerInfo(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.SummonerInfo = &[]packets.UserSummonerInfo{summoner}
		body = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		_ = tx.Rollback()
		return handlers.Error("Summoner gender change failed", what(err)), nil
	}
	return handlers.Success(body), nil
}

// restoreHunterOrbs is restoreHunterOrbs(identity): it fills the Hunter Orbs for one gem
// (price written offline, like the captured prompt).
func restoreHunterOrbs(ctx context.Context, identity gme.UserIdentity) (handlers.HandleResult, error) {
	const price int64 = 1
	var body string
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchStd(func() error {
		before, err := gchallenge.LoadHunterOrbRefresh(ctx, tx, identity)
		if err != nil {
			return err
		}
		if int32(before.Aube) < gchallenge.HunterOrbCap() {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET gems = gems - $1, hunter_orbs = $2, hunter_orb_rest_ts = 0"+
					" WHERE id = $3 AND gems >= $4;", price, gchallenge.HunterOrbCap(), identity.UserID, price); err != nil {
				return err
			}
		}
		var resp packets.ShopUseResp
		team, err := gme.GetTeamInfo(ctx, tx, identity)
		if err != nil {
			return err
		}
		if resp.TeamInfo, err = team.NonEmpty(); err != nil {
			return err
		}
		orbs, err := gchallenge.LoadHunterOrbRefresh(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.UserTeam = &orbs
		body = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		_ = tx.Rollback()
		return handlers.Error("Hunter Orb refill failed", what(err)), nil
	}
	return handlers.Success(body), nil
}

// resetFeSkills is resetFeSkills(identity, use), ShopUseType 9: it refunds all the SP spent
// on a unit, with no skill acquired, at the server's price, in a transaction committed
// before the response. A reset with nothing to undo, or that the balance does not cover,
// costs nothing and resyncs.
func resetFeSkills(ctx context.Context, identity gme.UserIdentity, use packets.ShopUseEntry) (handlers.HandleResult, error) {
	ownedID, ok := ginventory.FeSkillSetID(use.UserUnitID)
	if !ok || ownedID <= 0 {
		return handlers.RefuseToHome("Invalid enhancement reset.",
			"user unit id \""+use.UserUnitID+"\""), nil
	}

	// 0 since October 20: a free reset goes through the same transaction.
	price := int32(theCache().InitializeResp().Defines.ResetFeSkillDiaCount)
	if price < 0 {
		return handlers.RefuseToHome("Enhancement reset is unavailable.",
			"reset_fe_skill_dia_count "+itoa(price)), nil
	}
	if price != int32(use.Cost) {
		logWarn("ShopUse: client priced the enhancement reset at " + itoa(int32(use.Cost)) +
			" gem(s); charging the server's " + itoa(price))
	}

	var body, cleared string
	refunded := int64(0)
	reset := false
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	var early *handlers.HandleResult
	err = func() (err error) {
		// catch (...): any panic, C++ exception or not, becomes a rejection.
		defer func() {
			if r := recover(); r != nil {
				if e, ok := isCppException(r); ok {
					err = e
					return
				}
				err = errUnknownException
			}
		}()
		rows, err := tx.Exec(ctx,
			"SELECT unit_id, fe_sp, fe_used_sp, fe_max_sp, fe_skill_info FROM user_units"+
				" WHERE user_id = $1 AND user_unit_id = $2;", identity.UserID, ownedID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			_ = tx.Rollback()
			early = refusal(handlers.RefuseToHome("The selected unit is no longer available.",
				"user unit "+itoa(ownedID)+" not owned"))
			return nil
		}
		row := rows.At(0)

		// Only an Omni unit has an enhancements screen.
		species, haveSpecies := ginventory.FeSkillSetID(row.String("unit_id"))
		var unit *packets.UnitMst
		units := theCache().UnitMst()
		for i := range units {
			if haveSpecies && int64(int32(units[i].ID)) == species {
				unit = &units[i]
				break
			}
		}
		if unit == nil || int32(unit.Rarity) < 8 {
			_ = tx.Rollback()
			early = refusal(handlers.RefuseToHome("This unit has no enhancements to reset.",
				"species "+row.String("unit_id")))
			return nil
		}

		available := row.Int64("fe_sp")
		spent := row.Int64("fe_used_sp")
		limit := row.Int64("fe_max_sp")
		if available < 0 || spent < 0 || limit < 0 {
			_ = tx.Rollback()
			early = refusal(handlers.RefuseToHome("This unit's enhancement data is invalid.",
				"fe_sp/fe_used_sp/fe_max_sp "+itoa(available)+"/"+itoa(spent)+"/"+itoa(limit)))
			return nil
		}
		cleared = row.String("fe_skill_info")
		parsed := ginventory.FeSkillSetParse(cleared)
		empty := spent == 0 && parsed.Size() == 0

		balance, err := tx.Exec(ctx,
			"SELECT gems FROM user_info WHERE id = $1;", identity.UserID)
		if err != nil {
			return err
		}
		gems := int64(0)
		if !balance.Empty() {
			gems = balance.At(0).Int64("gems")
		}

		switch {
		case empty:
			logInfo("ShopUse: user unit " + itoa(ownedID) + " has no enhancements to reset; nothing charged")
		case gems < int64(price):
			logWarn("ShopUse: " + itoa(gems) + " gem(s) cannot pay the " + itoa(price) +
				"-gem enhancement reset of user unit " + itoa(ownedID) + "; nothing changed")
		default:
			// Guarded on the values read: a concurrent copy neither refunds nor pays
			// twice.
			paid, err := tx.Exec(ctx,
				"UPDATE user_info SET gems = gems - $1 WHERE id = $2 AND gems >= $3;",
				int64(price), identity.UserID, int64(price))
			if err != nil {
				return err
			}
			refundedRow, err := tx.Exec(ctx,
				"UPDATE user_units SET fe_sp = $1, fe_used_sp = 0, fe_skill_info = ''"+
					" WHERE user_id = $2 AND user_unit_id = $3 AND fe_sp = $4 AND fe_used_sp = $5;",
				available+spent, identity.UserID, ownedID, available, spent)
			if err != nil {
				return err
			}
			if paid.AffectedRows() != 1 || refundedRow.AffectedRows() != 1 {
				return runtimeError("ShopUse: unit or balance changed under the enhancement reset")
			}
			refunded = spent
			reset = true
		}

		var resp packets.ShopUseResp
		team, err := gme.GetTeamInfo(ctx, tx, identity)
		if err != nil {
			return err
		}
		if resp.TeamInfo, err = team.NonEmpty(); err != nil {
			return err
		}
		roster, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, tx, "user_units",
			db.Lookup("user_id", identity.UserID))
		if err != nil {
			return err
		}
		resp.UnitRefresh = &roster.Data
		body = string(packets.Marshal(&resp))
		return nil
	}()
	if err != nil {
		_ = tx.Rollback()
		if errors.Is(err, errUnknownException) {
			return handlers.RefuseToHome("Enhancement reset failed. Please try again.", "unknown exception"), nil
		}
		return handlers.RefuseToHome("Enhancement reset failed. Please try again.", what(err)), nil
	}
	if early != nil {
		return *early, nil
	}

	if !gme.CommitTransaction(tx) {
		return handlers.RefuseToHome("Enhancement reset could not be saved. Please reconnect.",
			"commit failed"), nil
	}

	if reset {
		logInfo("ShopUse: reset user unit " + itoa(ownedID) + " (\"" + cleared + "\"), " + itoa(refunded) +
			" SP back to available, for " + itoa(price) + " gem(s)")
	}
	return handlers.Success(body), nil
}

// errUnknownException is catch (...) of an exception that is not a std::exception.
var errUnknownException = errors.New("unknown exception")

// refusal returns an early HandleResult.
func refusal(r handlers.HandleResult) *handlers.HandleResult { return &r }

// ShopUse is HANDLEF(ShopUse).
func ShopUse(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ShopUse: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.ShopUseReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	useType := int32(req.ShopUse.ShopUseType)
	cost := int32(req.ShopUse.Cost)

	// try { switch … } catch (const drogon::orm::DrogonDbException&): a database error is
	// acknowledged with {} rather than a closed session. Types 5, 9 and 12 return their own
	// response (co_return inside the switch).
	var early *handlers.HandleResult
	err = func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				if e, ok := r.(*db.Error); ok {
					err = e
					return
				}
				panic(r)
			}
		}()
		switch useType {
		case kShopUseRestoreEnergy, kShopUseRepeatRestoreEnergy:
			return restoreEnergy(ctx, identity, cost)
		case kShopUseExpandUnitBox, kShopUseExpandItemBox:
			return expandBox(ctx, identity, useType == kShopUseExpandUnitBox, int32(req.ShopUse.ExtCnt), cost)
		case kShopUseRestoreArenaOrbs:
			return restoreArenaOrbs(ctx, identity, cost)
		case kShopUseRestoreHunterOrbs:
			res, err := restoreHunterOrbs(ctx, identity)
			early = &res
			return err
		case kShopUseExpandFriends:
			return expandFriends(ctx, identity, int32(req.ShopUse.ExtCnt), cost)
		case kShopUseColosseumTickets:
			return buyColosseumTickets(ctx, identity, int32(req.ShopUse.ExtCnt), cost)
		case kShopUseResetFeSkills:
			res, err := resetFeSkills(ctx, identity, req.ShopUse)
			early = &res
			return err
		case kShopUseSummonerSex:
			nextSex := int32(0)
			if req.ShopUse.NextSummonerSex != nil {
				nextSex = int32(*req.ShopUse.NextSummonerSex)
			}
			res, err := changeSummonerSex(ctx, identity, nextSex)
			early = &res
			return err
		}
		// Unknown action: acknowledged without touching the state (guessing which
		// currency to debit for an undecoded type is the mistake to avoid).
		logWarn("ShopUse: unhandled ShopUseType " + itoa(useType) +
			" (cost " + itoa(cost) + ") — acknowledged without effect; " +
			"decode the type before implementing it")
		res := handlers.Success("{}")
		early = &res
		return nil
	}()
	if err != nil {
		var dbErr *db.Error
		if errors.As(err, &dbErr) {
			logError("ShopUse: type " + itoa(useType) + " failed: " + dbErr.Msg)
			return handlers.Success("{}"), nil
		}
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}

	// Sent whether or not there was a purchase: a rejection puts the client's counters
	// back on the server's.
	var resp packets.ShopUseResp
	team, err := gme.GetTeamInfo(ctx, handlers.TheDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = team.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}
