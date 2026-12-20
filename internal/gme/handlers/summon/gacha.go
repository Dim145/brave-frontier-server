package summon

// Port of gme/handlers/Gacha.cpp: GachaAction (F7JvPk5H, a summon) and GachaList
// (Uo86DcRh, the summon rail).

import (
	"context"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("GachaAction", GachaAction)
	handlers.Register("GachaList", GachaList)
}

// getGachaEffect is getGachaEffect(rarity), the animation effect of a summoned unit of
// this rarity, drawn by weight; false, with an error in the log, if there is none.
func getGachaEffect(rarity uint32) (uint32, bool) {
	id, ok := gachaEffect(rarity)
	if !ok {
		handlers.Logger().Error("Unable to find gacha effect for rarity " + utoa(rarity))
	}
	return id, ok
}

// clearedForGates returns the cleared set that the forge's banner locks read: every
// mission for a Sandbox account, the cleared missions if an unlock rule exists, nothing
// otherwise.
func clearedForGates(ctx context.Context, database db.Database, identity gme.UserIdentity,
	rules *forge.RulesSnapshot, sandboxed bool) (*util.SortedSet[int32], error) {
	cleared := &util.SortedSet[int32]{}
	if sandboxed {
		return gme.Sandbox.EveryMission(), nil
	}
	if rules.GateUnlocks() {
		done, err := gme.GetClearedMissions(ctx, database, identity)
		if err != nil {
			return nil, err
		}
		for _, mission := range done {
			cleared.Insert(int32(mission.MissionID))
		}
	}
	return cleared, nil
}

// GachaAction is HANDLEF(GachaAction), a summon on a gate of the rail.
func GachaAction(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GachaActionReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		fmte := err.Error()
		handlers.Logger().Debug("Gme GachaAction Error during JSON read: " + fmte)
		return handlers.Error("Deserialization error", fmte), nil
	}

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// What pays for the pull (324b023k): 0 the gate's currency, 1 the plain counter,
	// 2 the gate's own tickets.
	paymentCode := uint32(req.GachaActionInfo.UsingGachaTicket)
	if paymentCode > uint32(gmesummon.SummonPaymentGateTicket) {
		return handlers.Error("Invalid gacha request", "Unknown summon payment"), nil
	}
	payment := gmesummon.SummonPayment(paymentCode)
	usingTicket := payment != gmesummon.SummonPaymentCurrency

	// 0 counts as one pull (the tutorial sends the 0 where the counter was reset); beyond
	// what the client can send, rejected.
	count := max(uint32(req.GachaActionInfo.RequestCount), 1)
	maxCount := uint32(1)
	if theCache().Feature().MultiSummon {
		maxCount = gmesummon.KMaxSummonsPerRequest
	}
	if count > maxCount {
		return handlers.Error("Invalid gacha request", "Too many summons in one request"), nil
	}

	// The gate and its price.
	gachaID := uint32(req.GachaActionInfo.GachaID)
	gachaRecord, ok := archive.GachaArchiverInstance().Lookup(gachaID)
	if !ok {
		return handlers.Error("Invalid gacha", "Unknown summon gate"), nil
	}

	var mst packets.GachaInfoMst
	if !archive.GachaArchiverInstance().PopulatePacket(&gachaRecord, &mst) {
		return handlers.Error("Invalid gacha", "Missing in MST"), nil
	}

	// A SELECTOR gate is never paid: its button opens the unit selector
	// (UnitSelectorGachaTicket).
	for _, sel := range theCache().UnitSelectorGacha() {
		if uint32(int32(sel.GachaID)) == gachaID {
			handlers.Logger().Warn("GachaAction: gate " + utoa(gachaID) +
				" is a selector gate and cannot be pulled for currency; refused")
			return handlers.Error("Invalid gacha request",
				"This gate is redeemed with its selector ticket"), nil
		}
	}

	// Only a gate that the rail offers can be pulled (the whole rotation pool for a
	// Sandbox account).
	sandboxed, err := gme.Sandbox.IsOn(ctx, d, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !gmesummon.IsOnSummonRail(gachaID, sandboxed) {
		handlers.Logger().Warn("GachaAction: gate " + utoa(gachaID) + " is not on the summon rail; refused")
		// A featured gate of a rail loaded before Monday 08:00: the player goes back to
		// the home screen, which reloads the rail on the next visit.
		if gmesummon.IsRotatingGate(gachaID) {
			return handlers.RefuseToHome(
				"This banner has rotated out. Open Summon again to see this week's featured banners.",
				"Gate not featured this week"), nil
		}
		return handlers.Error("Invalid gacha request", "This gate is not open"), nil
	}

	// A banner that the forge rules close or lock.
	if forgeRules := forge.Rules(); forgeRules.HidesGates() {
		cleared, err := clearedForGates(ctx, d, identity, forgeRules, sandboxed)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if refused := forgeRules.GateRefusal(int32(gachaID), cleared, gme.UnixNow()); refused != nil {
			return handlers.RefuseToHome(refused.Message,
				"forge rule "+refused.Rule+": banner "+utoa(gachaID)+" refused"), nil
		}
	}

	// The tutorial gate is used only once, from tuto15.
	if gachaID == gmesummon.KTutorialGachaID {
		inTutorial, err := gmesummon.TutorialInProgress(ctx, d, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if !inTutorial {
			return handlers.Error("Invalid gacha request", "This gate is not open"), nil
		}
	}

	// The box is offered only on gem gates.
	if usingTicket && !gmesummon.SummonTicketsAccepted(gachaID, int32(mst.Type)) {
		return handlers.Error("Invalid gacha request",
			"Summon tickets cannot be used on this gate"), nil
	}

	// The client picks the kind of ticket by the gate, never by the player.
	gateHasTickets := len(gmesummon.SummonTicketTypesForGate(gachaID)) > 0
	if payment == gmesummon.SummonPaymentPlainTicket && gateHasTickets {
		return handlers.Error("Invalid gacha request",
			"This gate takes its own summon tickets"), nil
	}
	if payment == gmesummon.SummonPaymentGateTicket && !gateHasTickets {
		return handlers.Error("Invalid gacha request",
			"This gate has no summon tickets of its own"), nil
	}

	// In 64 bits: no count/price pair can wrap around to a small price.
	gemCost := int64(uint32(mst.Gems)) * int64(count)
	friendPointCost := int64(uint32(mst.FriendPoints)) * int64(count)

	// The friendly rejection, before the transaction; the debit checks again inside it.
	currency, err := db.DatabaseInterface.Read(ctx, d, "user_info",
		db.Data("gems"),
		db.Data("friend_points"),
		db.Data("summon_tickets"),
		db.Lookup("gumi_user_id", identity.GumiUserID),
		db.Lookup("id", identity.UserID))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	currentGems, err := db.Front[int32](currency, "gems")
	if err != nil {
		return handlers.HandleResult{}, err
	}
	currentFriendPoints, err := db.Front[int32](currency, "friend_points")
	if err != nil {
		return handlers.HandleResult{}, err
	}
	currentTickets, err := db.Front[int32](currency, "summon_tickets")
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The gate's own tickets are counted by type inside the transaction.
	if payment == gmesummon.SummonPaymentPlainTicket && currentTickets < int32(count) {
		return handlers.Error("Invalid gacha request", "Not enough summon tickets"), nil
	}
	if payment == gmesummon.SummonPaymentCurrency &&
		(gemCost > int64(currentGems) || friendPointCost > int64(currentFriendPoints)) {
		return handlers.Error("Invalid gacha request", "Not enough currency"), nil
	}

	summonedUnits := archive.GachaArchiverInstance().SummonFrom(&gachaRecord, count)
	if uint64(len(summonedUnits)) != uint64(count) {
		return handlers.Error("Invalid gacha", "Unable to summon from gate"), nil
	}

	// One transaction, so as never to leave an intermediate state.
	var resp packets.GachaActionResp
	resp.SignalKey = req.SignalKey
	var refusal *handlers.HandleResult
	err = tryTransaction(ctx, d, func(tx *db.Tx) error {
		// Debit what pays for the pull, and only that, relatively and guarded by the
		// required balance.
		paid := false
		switch payment {
		case gmesummon.SummonPaymentGateTicket:
			ok, err := gmesummon.SpendSummonTicketsV2(ctx, tx, identity, gachaID, count)
			if err != nil {
				return err
			}
			paid = ok
		case gmesummon.SummonPaymentPlainTicket:
			debited, err := tx.Exec(ctx,
				"UPDATE user_info SET summon_tickets = summon_tickets - $1"+
					" WHERE id = $2 AND gumi_user_id = $3 AND summon_tickets >= $1;",
				int64(count), identity.UserID, identity.GumiUserID)
			if err != nil {
				return err
			}
			paid = debited.AffectedRows() == 1
		default:
			debited, err := tx.Exec(ctx,
				"UPDATE user_info SET gems = gems - $1, friend_points = friend_points - $2"+
					" WHERE id = $3 AND gumi_user_id = $4 AND gems >= $1 AND friend_points >= $2;",
				gemCost, friendPointCost, identity.UserID, identity.GumiUserID)
			if err != nil {
				return err
			}
			paid = debited.AffectedRows() == 1
		}
		if !paid {
			_ = tx.Rollback()
			msg := "Not enough currency"
			if usingTicket {
				msg = "Not enough summon tickets"
			}
			r := handlers.Error("Invalid gacha request", msg)
			refusal = &r
			return nil
		}
		if payment == gmesummon.SummonPaymentGateTicket {
			tickets, err := gmesummon.LoadSummonTicketsV2(ctx, tx, identity)
			if err != nil {
				return err
			}
			resp.SummonTicketV2User = &tickets
		}

		// The summoned units, saved and put in the response.
		for _, unitID := range summonedUnits {
			unitRecord, ok := archive.UnitArchiverInstance().Lookup(unitID)
			if !ok {
				return runtimeError("Unable to find summoned unit archive record")
			}

			// The personality type follows the rates of F_UNIT_TYPE_MST.
			unit, ok := gme.FromArchivedUnit(unitID, archive.MissionArchiverInstance().RollUnitType())
			if !ok {
				return runtimeError("Unable to create summoned unit from archive")
			}

			addedRes, err := gme.AddUserUnit(ctx, tx, identity, unit, true)
			if err != nil {
				return err
			}
			added, err := addedRes.NonEmpty()
			if err != nil {
				return err
			}
			effectID, ok := getGachaEffect(uint32(unitRecord.Rarity))
			if !ok {
				return runtimeError("Unable to find gacha effect for summoned unit rarity")
			}

			resp.OpeUserUnit = append(resp.OpeUserUnit, packets.OpeUserUnitInfo{
				UserUnitID:    added.UserUnitID,
				GachaEffectID: packets.U32Str(effectID),
			})
			resp.UnitInfo = append(resp.UnitInfo, added)
		}

		// TROPHY 100100 (Honor spent); zero for a gem or ticket pull.
		honor := friendPointCost
		if usingTicket {
			honor = 0
		}
		if err := gme.BumpArchiveCounters(ctx, tx, identity,
			[]gme.CounterDelta{{Column: "friend_p_use", Delta: honor}}, false); err != nil {
			return err
		}

		// The FULL dictionary, not only the summoned species.
		dictionary, err := gme.LoadUnitDictionary(ctx, tx, identity)
		if err != nil {
			return err
		}
		resp.UnitDictionary = dictionary

		resp.TeamInfo, err = teamInfo(ctx, tx, identity)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}
	return handlers.SuccessPacket(&resp), nil
}

// GachaList is HANDLEF(GachaList), the summon rail: tiles (IBs49NiH), gates
// (1IR86sAv) and selector catalogue (JukkSeNA).
func GachaList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GachaListReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		fmte := err.Error()
		handlers.Logger().Debug("Gme GachaList Error during JSON read: " + fmte)
		return handlers.Error("Deserialization error", fmte), nil
	}

	// The tutorial gate (2000) is on the rail only during the tutorial.
	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	inTutorial, err := gmesummon.TutorialInProgress(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	tutorialDone := !inTutorial

	resp := util.DeepCopy(*theCache().GachaListRsp())
	resp.GachaInfo = archive.GachaArchiverInstance().PopulateAllPackets()
	resp.SignalKey = req.SignalKey

	// The week's featured banners, before the player's own tiles; the whole pool for a
	// Sandbox account.
	now := gme.UnixNow()
	sandboxed, err := gme.Sandbox.IsOn(ctx, d, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	gmesummon.ApplyWeeklyRail(&resp.GachaCategories, now, sandboxed)
	gmesummon.ApplyFeaturedNotes(resp.GachaInfo, now)

	// The selector catalogue, with the week's rotation (UserInfo does the same).
	resp.UnitSelectorGacha = util.DeepCopy(theCache().UnitSelectorGacha())
	gmesummon.ApplyWeeklySelector(resp.UnitSelectorGacha)

	// The tiles of the owned selectors, specific to the player.
	selectors, err := gmesummon.SelectorGachaCategories(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.GachaCategories = append(resp.GachaCategories, selectors...)
	// The 50-gem unit pick: its 24 gates and selectors, and its four tiles as long as
	// the account has not used it.
	if err := gmesummon.AddUnitPick(ctx, d, identity,
		&resp.GachaCategories, &resp.GachaInfo, &resp.UnitSelectorGacha); err != nil {
		return handlers.HandleResult{}, err
	}

	if tutorialDone {
		gmesummon.HideTutorialGacha(&resp.GachaCategories, &resp.GachaInfo)
		// Intended deviation (E43): the next week's featured tiles, closed until Monday;
		// the client downloads their image when leaving the screen (BF_GACHA_PRELOAD).
		gmesummon.AppendPreloadTiles(&resp.GachaCategories, now)
	}

	// The banners that the forge rules close or lock leave the rail (their GachaInfo
	// rows stay).
	if forgeRules := forge.Rules(); forgeRules.HidesGates() {
		cleared, err := clearedForGates(ctx, d, identity, forgeRules, sandboxed)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		hidden := forgeRules.HiddenGates(cleared, now)
		forge.FilterRail(&resp.GachaCategories, &hidden)
	}

	// Intended deviation (E60): the first tile the client shows gets the padded variant of
	// its image when the image lacks the transparent band drawn under the Back bar, and the
	// variants of the tiles that can become first are announced by tiles that never open
	// (BF_TILE_PAD). Not during the tutorial, which touches a tile at a fixed place.
	if tutorialDone {
		gmesummon.PadFirstTile(&resp.GachaCategories, now)
	}

	return handlers.SuccessPacket(&resp), nil
}
