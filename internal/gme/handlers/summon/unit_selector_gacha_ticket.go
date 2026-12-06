package summon

// Port of gme/handlers/UnitSelectorGachaTicket.cpp: UnitSelectorGachaTicket (k57TdKDj),
// "use a selector ticket": the player picks a unit from a selector's pool, the server
// spends a ticket of that selector and gives the unit. The same handler serves the
// 50-gem unit pick and the level 999 race (gme/common/UnitPick), paid otherwise.
//
// The response takes GachaActionResp (unit, dictionary, ope_user_unit, team_info) and
// the selector inventory after the spending (CGHaOZda, replaced in full).

import (
	"context"
	"slices"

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
	handlers.Register("UnitSelectorGachaTicket", UnitSelectorGachaTicket)
}

// kMaxPickableUnitType is kMaxPickableUnitType, the highest type a pick can carry (the
// confirmation screen has only five buttons, Lord..Oracle; Rex comes only from a forged
// body).
const kMaxPickableUnitType uint32 = 5

// selectorGachaEffect is selectorGachaEffect(rarity), the animation effect drawn for a
// rarity (local copy of the one in Gacha.cpp, without a log); false without an effect.
func selectorGachaEffect(rarity uint32) (uint32, bool) { return gachaEffect(rarity) }

// selectorReqItem is SelectorReqItem, an element of CGHaOZda (strings: glz::meta written
// by hand in the C++).
type selectorReqItem struct {
	gachaID  string // 7Ffmi96v
	ticketID string // XIvaD6Jp, the selector's ticket
	unitID   string // pn16CNah
	unitType string // C5QbG2DM, the chosen UnitTypeMst
}

// selectorReq is SelectorReq.
type selectorReq struct {
	loginInfo packets.LoginInfoReq // IKqx1Cn9
	entries   []selectorReqItem    // CGHaOZda
}

// readSelectorReq is glz::read<glz::opts{ .error_on_unknown_keys = false }>(req, json)
// for the hand-written structure of the C++. IKqx1Cn9 (single_array<LoginInfoReq>) is
// read by internal/packets, through a generated packet that has only that member;
// CGHaOZda by the forge's glaze reader. The other keys are skipped.
func readSelectorReq(json string, req *selectorReq) error {
	var login packets.MysteryBoxListReq
	err := packets.Unmarshal([]byte(json), &login)
	req.loginInfo = login.LoginInfo
	if err != nil {
		return err
	}
	r := forge.NewGlzReader([]byte(json), packets.Options{})
	return r.Read(func(r *forge.GlzReader) {
		r.Object([]forge.GlzField{{Key: "CGHaOZda", Required: true, Read: func(r *forge.GlzReader) {
			r.Array(func(int) {
				var item selectorReqItem
				r.Object([]forge.GlzField{
					{Key: "7Ffmi96v", Required: true, Read: func(r *forge.GlzReader) { r.String(&item.gachaID) }},
					{Key: "XIvaD6Jp", Required: true, Read: func(r *forge.GlzReader) { r.String(&item.ticketID) }},
					{Key: "pn16CNah", Required: true, Read: func(r *forge.GlzReader) { r.String(&item.unitID) }},
					{Key: "C5QbG2DM", Required: true, Read: func(r *forge.GlzReader) { r.String(&item.unitType) }},
				})
				req.entries = append(req.entries, item)
			})
		}}})
	})
}

// grantPick is grantPick(transaction, identity, pickedUnit, unitType); it gives the
// chosen unit and builds the response of a pick: the unit, the full dictionary,
// team_info and the selector inventory. Shared by tickets and the 50-gem pick.
func grantPick(ctx context.Context, tx db.Database, identity gme.UserIdentity, pickedUnit, unitType uint32) (packets.GachaActionResp, error) {
	var resp packets.GachaActionResp
	unit, ok := gme.FromArchivedUnit(pickedUnit, unitType)
	if !ok {
		return resp, runtimeError("Unable to create selector unit from archive: " + utoa(pickedUnit))
	}

	addedRes, err := gme.AddUserUnit(ctx, tx, identity, unit, true)
	if err != nil {
		return resp, err
	}
	added, err := addedRes.NonEmpty()
	if err != nil {
		return resp, err
	}

	// The FULL dictionary, not only the chosen species.
	if resp.UnitDictionary, err = gme.LoadUnitDictionary(ctx, tx, identity); err != nil {
		return resp, err
	}

	var effectID uint32
	if unitRecord, ok := archive.UnitArchiverInstance().Lookup(pickedUnit); ok {
		effectID, _ = selectorGachaEffect(uint32(unitRecord.Rarity))
	}
	resp.OpeUserUnit = append(resp.OpeUserUnit, packets.OpeUserUnitInfo{
		UserUnitID:    added.UserUnitID,
		GachaEffectID: packets.U32Str(effectID),
	})
	resp.UnitInfo = append(resp.UnitInfo, added)

	if resp.TeamInfo, err = teamInfo(ctx, tx, identity); err != nil {
		return resp, err
	}

	// The inventory after the spending: the client never counts it down.
	tickets, err := gme.LoadSelectorTickets(ctx, tx, identity)
	if err != nil {
		return resp, err
	}
	resp.SelectorTicketInfo = &tickets
	return resp, nil
}

// redeemUnitPick is redeemUnitPick(offer, identity, pickedUnit, unitType), the 50-gem
// pick: ONCE PER ACCOUNT, and a resend is safe. The claim is the INSERT on the primary
// key of user_unit_pick; a pick that finds the row already there is either the same
// request resent (same unit, same type: the stored response, nothing debited twice),
// or a second pick, rejected.
func redeemUnitPick(ctx context.Context, offer gmesummon.UnitPickOffer, identity gme.UserIdentity, pickedUnit, unitType uint32) (handlers.HandleResult, error) {
	if !slices.Contains(offer.Pool, int32(pickedUnit)) {
		return handlers.Error("UnitSelectorGachaTicket: picked unit not in pool", utoa(pickedUnit)), nil
	}

	var buffer string
	var early *handlers.HandleResult
	err := tryTransaction(ctx, handlers.TheDb(), func(tx *db.Tx) error {
		claimed, err := tx.Exec(ctx,
			"INSERT INTO user_unit_pick (user_id, unit_id, unit_type, ticket_id, picked_at)"+
				" VALUES ($1, $2, $3, $4, $5) ON CONFLICT(user_id) DO NOTHING RETURNING user_id;",
			identity.UserID, pickedUnit, unitType, itoa(offer.TicketID), gme.UnixNow())
		if err != nil {
			return err
		}
		if claimed.Empty() {
			prior, err := tx.Exec(ctx,
				"SELECT unit_id, unit_type, reply_json FROM user_unit_pick WHERE user_id = $1;",
				identity.UserID)
			if err != nil {
				return err
			}
			_ = tx.Rollback()
			if !prior.Empty() &&
				prior.At(0).Uint32("unit_id") == pickedUnit &&
				prior.At(0).Uint32("unit_type") == unitType &&
				!prior.At(0).IsNull("reply_json") {
				handlers.Logger().Info("UnitSelectorGachaTicket: user " + identity.UserID +
					" resent their unit pick (" + utoa(pickedUnit) + "); stored reply, nothing charged")
				r := handlers.Success(prior.At(0).String("reply_json"))
				early = &r
				return nil
			}
			handlers.Logger().Warn("UnitSelectorGachaTicket: user " + identity.UserID +
				" already used the unit pick; second pick (" + utoa(pickedUnit) + ") refused")
			r := handlers.RefuseToHome("You have already used your Unit Pick. It is once per account.",
				"unit pick already used")
			early = &r
			return nil
		}

		paid, err := tx.Exec(ctx,
			"UPDATE user_info SET gems = gems - $1"+
				" WHERE id = $2 AND gumi_user_id = $3 AND gems >= $1 RETURNING gems;",
			gmesummon.KUnitPickPrice, identity.UserID, identity.GumiUserID)
		if err != nil {
			return err
		}
		if paid.Empty() {
			_ = tx.Rollback()
			handlers.Logger().Info("UnitSelectorGachaTicket: user " + identity.UserID +
				" has fewer than " + itoa(gmesummon.KUnitPickPrice) + " gems; unit pick refused")
			r := handlers.RefuseToHome("The Unit Pick costs "+itoa(gmesummon.KUnitPickPrice)+
				" gems. Nothing was spent; come back when you have them.",
				"not enough gems for the unit pick")
			early = &r
			return nil
		}

		resp, err := grantPick(ctx, tx, identity, pickedUnit, unitType)
		if err != nil {
			return err
		}
		if err := gmesummon.AddUnitPickTickets(ctx, tx, identity, resp.SelectorTicketInfo); err != nil {
			return err
		}

		buffer = string(packets.Marshal(&resp))
		_, err = tx.Exec(ctx,
			"UPDATE user_unit_pick SET user_unit_id = $1, reply_json = $2 WHERE user_id = $3;",
			uint32(resp.UnitInfo[0].UserUnitID), buffer, identity.UserID)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}

	handlers.Logger().Info("UnitSelectorGachaTicket: user " + identity.UserID + " used the unit pick (" +
		offer.Label + "): unit " + utoa(pickedUnit) + " (type " + utoa(unitType) + ") for " +
		itoa(gmesummon.KUnitPickPrice) + " gems")
	return handlers.Success(buffer), nil
}

// redeemRacePick is redeemRacePick(offer, identity, pickedUnit, unitType), the level 999
// race: free, once, and only for an account an operator has enrolled (a user_race_pick
// row without a pick). The claim is the UPDATE guarded by picked_at = 0; a resend of
// the same unit and the same type receives the stored response.
func redeemRacePick(ctx context.Context, offer gmesummon.UnitPickOffer, identity gme.UserIdentity, pickedUnit, unitType uint32) (handlers.HandleResult, error) {
	if !slices.Contains(offer.Pool, int32(pickedUnit)) {
		return handlers.Error("UnitSelectorGachaTicket: picked unit not in pool", utoa(pickedUnit)), nil
	}

	var buffer string
	var early *handlers.HandleResult
	err := tryTransaction(ctx, handlers.TheDb(), func(tx *db.Tx) error {
		claimed, err := tx.Exec(ctx,
			"UPDATE user_race_pick SET unit_id = $1, unit_type = $2, ticket_id = $3, picked_at = $4"+
				" WHERE user_id = $5 AND picked_at = 0 RETURNING user_id;",
			pickedUnit, unitType, itoa(offer.TicketID), gme.UnixNow(), identity.UserID)
		if err != nil {
			return err
		}
		if claimed.Empty() {
			prior, err := tx.Exec(ctx,
				"SELECT unit_id, unit_type, reply_json FROM user_race_pick WHERE user_id = $1;",
				identity.UserID)
			if err != nil {
				return err
			}
			_ = tx.Rollback()
			if prior.Empty() {
				handlers.Logger().Warn("UnitSelectorGachaTicket: user " + identity.UserID +
					" has no level 999 race pick; pick (" + utoa(pickedUnit) + ") refused")
				r := handlers.RefuseToHome("This pick is the reward for the first ten players to reach level 999.",
					"no race pick")
				early = &r
				return nil
			}
			if !prior.At(0).IsNull("unit_id") &&
				prior.At(0).Uint32("unit_id") == pickedUnit &&
				prior.At(0).Uint32("unit_type") == unitType &&
				!prior.At(0).IsNull("reply_json") {
				handlers.Logger().Info("UnitSelectorGachaTicket: user " + identity.UserID +
					" resent their race pick (" + utoa(pickedUnit) + "); stored reply")
				r := handlers.Success(prior.At(0).String("reply_json"))
				early = &r
				return nil
			}
			handlers.Logger().Warn("UnitSelectorGachaTicket: user " + identity.UserID +
				" already used the race pick; second pick (" + utoa(pickedUnit) + ") refused")
			r := handlers.RefuseToHome("You have already used your level 999 race pick.", "race pick already used")
			early = &r
			return nil
		}

		resp, err := grantPick(ctx, tx, identity, pickedUnit, unitType)
		if err != nil {
			return err
		}
		if err := gmesummon.AddUnitPickTickets(ctx, tx, identity, resp.SelectorTicketInfo); err != nil {
			return err
		}

		buffer = string(packets.Marshal(&resp))
		_, err = tx.Exec(ctx,
			"UPDATE user_race_pick SET user_unit_id = $1, reply_json = $2 WHERE user_id = $3;",
			uint32(resp.UnitInfo[0].UserUnitID), buffer, identity.UserID)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}

	handlers.Logger().Info("UnitSelectorGachaTicket: user " + identity.UserID + " used the level 999 race pick (" +
		offer.Label + "): unit " + utoa(pickedUnit) + " (type " + utoa(unitType) + ")")
	return handlers.Success(buffer), nil
}

// UnitSelectorGachaTicket is HANDLEF(UnitSelectorGachaTicket).
func UnitSelectorGachaTicket(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req selectorReq
	// Lenient read: the request also carries the login envelope and MSTs.
	if err := readSelectorReq(json, &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}
	if len(req.entries) == 0 {
		return handlers.Error("UnitSelectorGachaTicket: empty request"), nil
	}

	item := req.entries[0]
	ticketID64, err1 := util.Stoul(item.ticketID)
	gachaID64, err2 := util.Stoul(item.gachaID)
	pickedUnit64, err3 := util.Stoul(item.unitID)
	if err1 != nil || err2 != nil || err3 != nil {
		return handlers.Error("UnitSelectorGachaTicket: non-numeric ids"), nil
	}
	ticketID, gachaID, pickedUnit := uint32(ticketID64), uint32(gachaID64), uint32(pickedUnit64)

	// The chosen type (C5QbG2DM), if it is one of those on the confirmation screen;
	// otherwise a randomly drawn type rather than a rejection.
	var unitType uint32
	if v, err := util.Stoul(item.unitType); err == nil {
		unitType = uint32(v)
	}
	if unitType < 1 || unitType > kMaxPickableUnitType {
		handlers.Logger().Warn("UnitSelectorGachaTicket: no valid chosen type ('" + item.unitType +
			"'); rolling a random one")
		unitType = archive.UnitArchiverInstance().GetRandomType()
	}

	// The level 999 race: free, for the accounts an operator has enrolled.
	if offer := gmesummon.RacePickOffer(ticketID); offer != nil {
		identity, err := userIdentity(ctx, req.loginInfo)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		return redeemRacePick(ctx, *offer, identity, pickedUnit, unitType)
	}

	// The 50-gem pick has no stored tickets: it is paid in gems.
	if offer := gmesummon.GetUnitPickOffer(ticketID); offer != nil {
		identity, err := userIdentity(ctx, req.loginInfo)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		return redeemUnitPick(ctx, *offer, identity, pickedUnit, unitType)
	}

	// The selector, and the unit chosen from its pool. ⚠ THE ROTATION APPLIES HERE
	// TOO: the pool of the week's selector is not in the MST.
	selectors := util.DeepCopy(theCache().UnitSelectorGacha())
	gmesummon.ApplyWeeklySelector(selectors)
	at := slices.IndexFunc(selectors, func(s packets.UnitSelectorGachaMst) bool {
		return uint32(int32(s.SelectorID)) == ticketID
	})
	if at < 0 {
		return handlers.Error("UnitSelectorGachaTicket: unknown selector ticket", utoa(ticketID)), nil
	}
	sel := &selectors[at]
	if !slices.Contains(sel.UnitPool, int32(pickedUnit)) {
		return handlers.Error("UnitSelectorGachaTicket: picked unit not in pool", utoa(pickedUnit)), nil
	}
	if uint32(int32(sel.GachaID)) != gachaID {
		handlers.Logger().Warn("UnitSelectorGachaTicket: ticket " + utoa(ticketID) + " opens gate " +
			itoa(int32(sel.GachaID)) + " but the request names gate " + utoa(gachaID) + " — going by the ticket")
	}

	identity, err := userIdentity(ctx, req.loginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.GachaActionResp
	var ticketsLeft int32
	var refusal *handlers.HandleResult
	err = tryTransaction(ctx, handlers.TheDb(), func(tx *db.Tx) error {
		// A ticket of THIS selector, guarded by count >= 1: without a ticket, nothing
		// changes.
		spent, err := tx.Exec(ctx,
			"UPDATE user_selector_tickets SET count = count - 1"+
				" WHERE user_id = $1 AND ticket_id = $2 AND count >= 1 RETURNING count;",
			identity.UserID, utoa(ticketID))
		if err != nil {
			return err
		}
		if spent.Empty() {
			_ = tx.Rollback()
			handlers.Logger().Warn("UnitSelectorGachaTicket: user " + identity.UserID +
				" holds no '" + sel.Name + "' ticket (" + utoa(ticketID) + ") — pick refused")
			r := handlers.Error("UnitSelectorGachaTicket: no selector ticket", utoa(ticketID))
			refusal = &r
			return nil
		}
		ticketsLeft = spent.At(0).Int32("count")

		// The chosen unit, with the chosen type.
		if resp, err = grantPick(ctx, tx, identity, pickedUnit, unitType); err != nil {
			return err
		}
		// The tickets of the 50-gem pick go in the same list, replaced in full.
		return gmesummon.AddUnitPickTickets(ctx, tx, identity, resp.SelectorTicketInfo)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}

	buffer := string(packets.Marshal(&resp))
	handlers.Logger().Info("UnitSelectorGachaTicket: granted unit " + utoa(pickedUnit) + " (type " +
		utoa(unitType) + ") for a '" + sel.Name + "' ticket (" + utoa(ticketID) + "); " +
		itoa(ticketsLeft) + " left")
	return handlers.Success(buffer), nil
}
