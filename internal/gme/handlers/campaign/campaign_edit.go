package campaign

// Port of gme/handlers/CampaignEdit.cpp: the Grand Quest squad, item and suspend
// requests: CampaignDeckEdit (D74TYRf1), CampaignItemEdit (W2VU91I7), CampaignSave
// (Utzc3oj5), CampaignRestart (Ht2jeWV8).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("CampaignDeckEdit", CampaignDeckEdit)
	handlers.Register("CampaignItemEdit", CampaignItemEdit)
	handlers.Register("CampaignSave", CampaignSave)
	handlers.Register("CampaignRestart", CampaignRestart)
}

// itemKey returns the item id of an entry as itemTotals counts it (std::stoul,
// truncated to uint32); false for an unreadable id.
func itemKey(itemID string) (uint32, bool) {
	id, err := util.Stoul(itemID)
	if err != nil {
		return 0, false
	}
	return uint32(id), true
}

// itemTotals ports itemTotals(a, b): the total per item id across the lists (std::map,
// std::stoul; an unreadable id is skipped).
func itemTotals(a, b []packets.CampaignItemEntry) *util.SortedMap[uint32, int64] {
	totals := &util.SortedMap[uint32, int64]{}
	for _, list := range [][]packets.CampaignItemEntry{a, b} {
		for _, item := range list {
			key, ok := itemKey(item.ItemID)
			if !ok {
				continue
			}
			v, _ := totals.Get(key)
			totals.Set(key, v+int64(item.ItemNum))
		}
	}
	return totals
}

// trimLoadout removes excess copies of item id from the lists, in the given order and
// starting from the end of each; an emptied entry disappears. Intended deviation (E2).
func trimLoadout(id uint32, excess int64, lists ...*[]packets.CampaignItemEntry) {
	for _, list := range lists {
		items := *list
		for i := len(items) - 1; i >= 0 && excess > 0; i-- {
			if key, ok := itemKey(items[i].ItemID); !ok || key != id {
				continue
			}
			taken := min(int64(items[i].ItemNum), excess)
			items[i].ItemNum -= packets.I32Str(taken)
			excess -= taken
			if items[i].ItemNum <= 0 {
				items = append(items[:i], items[i+1:]...)
			}
		}
		*list = items
	}
}

// capToStored returns the equipped item list sent by CampaignSave and CampaignEnd,
// brought down, id by id, to what the stored list already holds.
//
// Intended deviation (E2): the C++ server stores the client's list as is; during a run
// it only goes down (items consumed), but an inflated list was then returned to item
// storage by CampaignItemEdit (AddUserItem): unlimited items.
func capToStored(stored string, eqp []packets.CampaignItemEntry) []packets.CampaignItemEntry {
	limits := itemTotals(gmemission.ParseCampaignItems(stored), nil)
	sent := itemTotals(eqp, nil)
	for id, total := range sent.All() {
		limit, _ := limits.Get(id)
		if total > limit {
			logWarn("Campaign: equipped list grows item " + itoa(id) + " from " + itoa(limit) +
				" to " + itoa(total) + " — kept at " + itoa(limit))
			trimLoadout(id, total-limit, &eqp)
		}
	}
	return eqp
}

// CampaignDeckEdit ports HANDLEF(CampaignDeckEdit) and saves the Grand Quest squads;
// it is the first request of a run that names the mission: the run opens here too.
func CampaignDeckEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignDeckEdit: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignDeckEditReq
	_ = handlers.ReadRequest("CampaignDeckEdit", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	err = inTransaction(ctx, func(transaction *db.Tx) error {
		// The client's cutscene progress (createDungeonEventUserInfoTag).
		if err := gme.StoreClientScenarioMarkers(ctx, transaction, identity,
			req.LoginInfo.SpecialScenarioInfo, scenarioInfo(&req.LoginInfo)); err != nil {
			return err
		}

		if len(req.Mission) > 0 {
			if err := gmemission.OpenCampaignRun(ctx, transaction, identity, req.Mission[0].MissionID); err != nil {
				return err
			}
		}

		// Only the player's units (or an empty / guest slot, unit 0).
		owned := &util.SortedSet[string]{}
		rows, err := transaction.Exec(ctx,
			"SELECT user_unit_id FROM user_units WHERE user_id = $1;", identity.UserID)
		if err != nil {
			return err
		}
		for _, row := range rows.Rows() {
			owned.Insert(row.String("user_unit_id"))
		}

		if _, err := transaction.Exec(ctx,
			"DELETE FROM user_campaign_decks WHERE user_id = $1;", identity.UserID); err != nil {
			return err
		}

		stored := 0
		for _, member := range req.Decks {
			unitID := member.UserUnitID
			if unitID == "" {
				unitID = "0"
			}
			if unitID != "0" && !owned.Contains(unitID) {
				logWarn("CampaignDeckEdit: unit " + unitID + " is not owned — slot dropped")
				continue
			}
			unit, err := util.Stol(unitID) // std::stoll
			if err != nil {
				continue
			}
			if _, err := transaction.Exec(ctx,
				"INSERT INTO user_campaign_decks (user_id, deck_num, member_type, user_unit_id, disporder)"+
					" VALUES ($1, $2, $3, $4, $5)"+
					" ON CONFLICT(user_id, deck_num, disporder) DO UPDATE SET"+
					" member_type = excluded.member_type, user_unit_id = excluded.user_unit_id;",
				identity.UserID, int32(member.DeckNum), int32(member.MemberType), unit, int32(member.DispOrder)); err != nil {
				return err
			}
			stored++
		}

		logInfo("CampaignDeckEdit: stored " + itoa(stored) + " party member(s)")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.Success("{}"), nil
}

// CampaignItemEdit ports HANDLEF(CampaignItemEdit), the Grand Quest item list.
// The client has already moved the items: the server mirrors the difference (what a
// list gains leaves user_items, what it loses goes back to it). No item storage in
// the response.
func CampaignItemEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignItemEdit: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignItemEditReq
	_ = handlers.ReadRequest("CampaignItemEdit", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	eqp := gmemission.ToCampaignItems(req.EqpItems)
	rsv := gmemission.ToCampaignItems(req.RsvItems)

	err = inTransaction(ctx, func(transaction *db.Tx) error {
		if err := gmemission.EnsureCampaignState(ctx, transaction, identity); err != nil {
			return err
		}
		state, err := transaction.Exec(ctx,
			"SELECT eqp_items, rsv_items FROM user_campaign_state WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}

		before := itemTotals(gmemission.ParseCampaignItems(state.At(0).String("eqp_items")),
			gmemission.ParseCampaignItems(state.At(0).String("rsv_items")))
		after := itemTotals(eqp, rsv)

		ids := &util.SortedSet[uint32]{}
		for id := range before.All() {
			ids.Insert(id)
		}
		for id := range after.All() {
			ids.Insert(id)
		}

		for _, id := range ids.Values() {
			a, _ := after.Get(id)
			b, _ := before.Get(id)
			delta := a - b
			if delta > 0 {
				// Stacks stay at 0 rather than being deleted (stable instance ids).
				held, err := transaction.Exec(ctx,
					"SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;",
					identity.UserID, int64(id))
				if err != nil {
					return err
				}
				have := int64(0)
				if !held.Empty() {
					have = held.At(0).Int64("item_num")
				}
				if have < delta {
					// Intended deviation (E2): the list only keeps what item storage gave.
					// The C++ server took what was there but saved the whole list: the
					// next request, with the list emptied, returned everything (AddUserItem),
					// so any item in any quantity.
					logWarn("CampaignItemEdit: loadout takes " + itoa(delta) + "x item " + itoa(id) +
						" but the warehouse holds " + itoa(have) + " — loadout trimmed to what is there")
					trimLoadout(id, delta-have, &rsv, &eqp)
					delta = have
				}
				if delta <= 0 {
					continue
				}
				if _, err := transaction.Exec(ctx,
					"UPDATE user_items SET item_num = MAX(0, item_num - $1) WHERE user_id = $2 AND item_id = $3;",
					delta, identity.UserID, int64(id)); err != nil {
					return err
				}
			} else if delta < 0 {
				if _, err := gme.AddUserItem(ctx, transaction, identity, id, uint32(-delta)); err != nil {
					return err
				}
			}
		}

		if _, err := transaction.Exec(ctx,
			"UPDATE user_campaign_state SET eqp_items = $1, rsv_items = $2 WHERE user_id = $3;",
			gmemission.CampaignItemsJSON(eqp), gmemission.CampaignItemsJSON(rsv), identity.UserID); err != nil {
			return err
		}

		logInfo("CampaignItemEdit: loadout " + itoa(len(eqp)) + " equipped + " +
			itoa(len(rsv)) + " reserve slot(s)")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.Success("{}"), nil
}

// CampaignSave ports HANDLEF(CampaignSave), the suspend prompt: the mission and the
// item list as it is, and the squad's position.
func CampaignSave(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignSave: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignSaveReq
	_ = handlers.ReadRequest("CampaignSave", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	if len(req.Mission) > 0 {
		if err := gmemission.OpenCampaignRun(ctx, theDb(), identity, req.Mission[0].MissionID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	// Intended deviation (E2): the equipped list does not grow (capToStored), read and
	// written in a transaction so that a simultaneous CampaignItemEdit does not interleave.
	if err := inTransaction(ctx, func(transaction *db.Tx) error {
		if err := gmemission.EnsureCampaignState(ctx, transaction, identity); err != nil {
			return err
		}
		stored, err := transaction.Exec(ctx,
			"SELECT eqp_items FROM user_campaign_state WHERE user_id = $1;", identity.UserID)
		if err != nil {
			return err
		}
		eqp := capToStored(stored.At(0).String("eqp_items"), gmemission.ToCampaignItems(req.EqpItems))
		_, err = transaction.Exec(ctx,
			"UPDATE user_campaign_state SET eqp_items = $1 WHERE user_id = $2;",
			gmemission.CampaignItemsJSON(eqp), identity.UserID)
		return err
	}); err != nil {
		return handlers.HandleResult{}, err
	}

	// Where the squad stands, so that the run resumes on the same cell.
	if req.DeckPos != nil {
		if err := gmemission.StoreCampaignDeckPos(ctx, theDb(), identity, *req.DeckPos); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	spot := "no reported spot"
	if req.DeckPos != nil && len(*req.DeckPos) > 0 {
		spot = "spot " + itoa(int32((*req.DeckPos)[0].NowPointNum))
	}
	logInfo("CampaignSave: run suspended at " + spot)
	return handlers.Success("{}"), nil
}

// CampaignRestart ports HANDLEF(CampaignRestart), the resume path: the client
// rebuilds the run from its own data, nothing to send back.
func CampaignRestart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignRestart: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignRestartReq
	_ = handlers.ReadRequest("CampaignRestart", json, &req)

	if _, err := userIdentity(ctx, req.LoginInfo); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success("{}"), nil
}
