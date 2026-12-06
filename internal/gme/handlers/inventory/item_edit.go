package inventory

// Port of gme/handlers/ItemEdit.cpp: ItemEdit (ruoB7bD8), the battle item bar that the
// player sets on the items screen and in quest preparation, and that the client sends back
// after filling each slot (eqpItemFull).
//
// THE BAR IS NOT A VIEW OF THE ITEM STORAGE, IT IS A SEPARATE STORE: the server deduces the
// movement of the item storage from the difference between the bars (what they gain leaves
// the item storage, what they lose returns there). All or nothing: an unusable bar (unknown
// or non-carriable item, slot beyond getMaxEquipNum, repeated slot, more than the item
// storage holds) changes nothing. The response stays {}: any error would close the session.

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("ItemEdit", ItemEdit) }

// kMaxBarDispOrder, kMaxBarSlots are the positions of a bar (two series of 100) and the
// number of occupied positions it can hold; well beyond the game screen.
// Intended deviation (E22).
const (
	kMaxBarDispOrder = 200
	kMaxBarSlots     = 20
)

// itemEditValidateBar is validateBar(slots, bar), a validated bar; false (reason logged)
// if a slot is unusable.
func itemEditValidateBar(slots []ginventory.LoadoutSlot, bar string) ([]ginventory.LoadoutSlot, bool) {
	itemMst := theCache().ItemMst()
	var orders util.SortedSet[int32]
	out := []ginventory.LoadoutSlot{}
	for _, slot := range slots {
		if slot.ItemID == 0 {
			continue // an empty slot that the client still lists
		}
		// Intended deviation (E22): a position from 0 to 199 (the main bar from 0, the
		// second from 100) and at most kMaxBarSlots occupied positions. The C++ accepted
		// any position and any number of positions: a bar of 300 slots carried into
		// battle far more items than the screen allows.
		if slot.DispOrder < 0 || slot.DispOrder >= kMaxBarDispOrder || len(out) == kMaxBarSlots {
			logWarn("ItemEdit: " + bar + " slot " + itoa(slot.DispOrder) + " is out of the bar")
			return nil, false
		}
		if !orders.Insert(slot.DispOrder) {
			logWarn("ItemEdit: " + bar + " repeats slot " + itoa(slot.DispOrder))
			return nil, false
		}
		i := slices.IndexFunc(itemMst, func(row packets.ItemMst) bool { return int32(row.ID) == slot.ItemID })
		if i < 0 {
			logWarn("ItemEdit: " + bar + " names unknown item " + itoa(slot.ItemID))
			return nil, false
		}
		// ItemMst::getMaxEquipNum (t1i2vIbT): the cap per slot; 0 = item not carriable
		// (materials).
		maxEquipped := int32(itemMst[i].MaxEquipped)
		if maxEquipped <= 0 || slot.Count < 0 || slot.Count > maxEquipped {
			logWarn("ItemEdit: " + bar + " slot " + itoa(slot.DispOrder) + " holds " +
				itoa(slot.Count) + " of item " + itoa(slot.ItemID) + " (cap " + itoa(maxEquipped) + ")")
			return nil, false
		}
		out = append(out, slot)
	}
	return out, true
}

// itemEditAddTotals is addTotals(totals, slots).
func itemEditAddTotals(totals *util.SortedMap[int32, int64], slots []ginventory.LoadoutSlot) {
	for _, slot := range slots {
		cur, _ := totals.Get(slot.ItemID)
		totals.Set(slot.ItemID, cur+int64(slot.Count))
	}
}

// ItemEdit is HANDLEF(ItemEdit).
func ItemEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ItemEdit: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.ItemEditReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		// A failed read does not tell an empty bar from an unreadable bar.
		logWarn("ItemEdit: parse error, loadout not persisted: " + err.Error())
		return handlers.Success("{}"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var requestedEquip, requestedBonus []ginventory.LoadoutSlot
	for _, e := range req.EquipItems {
		requestedEquip = append(requestedEquip, ginventory.LoadoutSlot{
			DispOrder: int32(uint32(e.DispOrder)), ItemID: int32(uint32(e.ItemID)), Count: int32(uint32(e.ItemNum)),
		})
	}
	for _, e := range req.BonusItems {
		requestedBonus = append(requestedBonus, ginventory.LoadoutSlot{
			DispOrder: int32(e.DispOrder), ItemID: int32(e.ItemID), Count: int32(e.ItemNum),
		})
	}

	equip, equipOK := itemEditValidateBar(requestedEquip, "item bar")
	bonus, bonusOK := itemEditValidateBar(requestedBonus, "bonus bar")
	if !equipOK || !bonusOK {
		logWarn("ItemEdit: loadout for " + identity.UserID + " refused, nothing changed")
		return handlers.Success("{}"), nil
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		// What the bars hold now, per item, across both bars.
		var before util.SortedMap[int32, int64]
		for _, table := range []string{"user_equip_items", "user_equip_bonus_items"} {
			rows, err := tx.Exec(ctx,
				"SELECT item_id, item_num FROM "+table+" WHERE user_id = $1;",
				identity.UserID)
			if err != nil {
				return nil, err
			}
			for _, row := range rows.Rows() {
				id := row.Int32("item_id")
				cur, _ := before.Get(id)
				before.Set(id, cur+row.Int64("item_num"))
			}
		}

		var after util.SortedMap[int32, int64]
		itemEditAddTotals(&after, equip)
		itemEditAddTotals(&after, bonus)

		// A bar that grows takes from the item storage: everything is rejected if it does
		// not cover each increase.
		var delta util.SortedMap[int32, int64]
		for itemID, count := range after.All() {
			cur, _ := delta.Get(itemID)
			delta.Set(itemID, cur+count)
		}
		for itemID, count := range before.All() {
			cur, _ := delta.Get(itemID)
			delta.Set(itemID, cur-count)
		}

		for itemID, change := range delta.All() {
			if change <= 0 {
				continue
			}
			stock, err := tx.Exec(ctx,
				"SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;",
				identity.UserID, itemID)
			if err != nil {
				return nil, err
			}
			held := int64(0)
			if !stock.Empty() {
				held = stock.At(0).Int64("item_num")
			}
			if held < change {
				logWarn("ItemEdit: " + identity.UserID + " asked to carry " + itoa(change) +
					" more of item " + itoa(itemID) + " but storage holds " + itoa(held) +
					"; loadout refused, nothing changed")
				_ = tx.Rollback()
				return result(handlers.Success("{}"))
			}
		}

		for itemID, change := range delta.All() {
			if change > 0 {
				// The stack stays at zero: the client still references its instance.
				if _, err := tx.Exec(ctx,
					"UPDATE user_items SET item_num = item_num - $1"+
						" WHERE user_id = $2 AND item_id = $3;",
					change, identity.UserID, itemID); err != nil {
					return nil, err
				}
			} else if change < 0 {
				if _, err := gme.AddUserItem(ctx, tx, identity, uint32(itemID), uint32(-change)); err != nil {
					return nil, err
				}
			}
		}

		// Full replacement of both bars: the client always sends everything.
		if _, err := tx.Exec(ctx,
			"DELETE FROM user_equip_items WHERE user_id = $1;", identity.UserID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			"DELETE FROM user_equip_bonus_items WHERE user_id = $1;", identity.UserID); err != nil {
			return nil, err
		}
		for _, slot := range equip {
			if err := insertSlot(ctx, tx, "INSERT INTO user_equip_items (user_id, disp_order, item_id, item_num)"+
				" VALUES ($1, $2, $3, $4);", identity, slot); err != nil {
				return nil, err
			}
		}
		for _, slot := range bonus {
			if err := insertSlot(ctx, tx, "INSERT INTO user_equip_bonus_items (user_id, disp_order, item_id, item_num)"+
				" VALUES ($1, $2, $3, $4);", identity, slot); err != nil {
				return nil, err
			}
		}

		logInfo("ItemEdit: stored " + itoa(len(equip)) + " item slot(s) and " +
			itoa(len(bonus)) + " bonus slot(s) for " + identity.UserID)
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}
	return handlers.Success("{}"), nil
}

// insertSlot is the INSERT of one slot of a bar.
func insertSlot(ctx context.Context, tx db.Database, sql string, identity gme.UserIdentity, slot ginventory.LoadoutSlot) error {
	_, err := tx.Exec(ctx, sql, identity.UserID, slot.DispOrder, slot.ItemID, slot.Count)
	return err
}
