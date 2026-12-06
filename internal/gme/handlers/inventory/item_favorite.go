package inventory

// Port of gme/handlers/ItemFavorite.cpp: ItemFavorite, the COMPLETE set of item storage
// locks. The persistent rows keep an independent lock on each identical copy of a sphere.
// A copy that the client crafted itself carries the provisional id INT32_MAX - item_id:
// "provisional x k" locks the k copies that the client has not received yet. An entry that
// cannot be matched rejects the whole set, locks unchanged.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("ItemFavorite", ItemFavorite) }

// ItemFavorite is HANDLEF(ItemFavorite).
func ItemFavorite(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ItemFavoriteReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Success("{}"), nil
	}
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	var buffer string
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		if err := gme.SyncWarehouse(ctx, tx, identity); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			"UPDATE user_warehouse_rows SET favorite_flg=0 WHERE user_id=$1;", identity.UserID); err != nil {
			return nil, err
		}
		var resp packets.ItemFavoriteResp

		// item -> (wire id, number of client rows).
		type placeholderEntry struct {
			wire  uint32
			nodes int
		}
		var placeholders util.SortedMap[int64, placeholderEntry]
		for _, e := range req.Entries {
			if e.Favorite == 0 {
				continue
			}
			updated, err := tx.Exec(ctx,
				"UPDATE user_warehouse_rows SET favorite_flg=1 WHERE user_id=$1 AND instance_id=$2"+
					" AND (item_num>0 OR equip_unit_id!=0) RETURNING instance_id;", identity.UserID, uint32(e.InstanceID))
			if err != nil {
				return nil, err
			}
			if !updated.Empty() {
				resp.Entries = append(resp.Entries, packets.ItemFavorite{InstanceID: e.InstanceID, Favorite: 1})
				continue
			}
			if placeholder, ok := gme.WarehousePlaceholderItem(uint32(e.InstanceID)); ok {
				entry, _ := placeholders.Get(placeholder)
				entry.wire = uint32(e.InstanceID)
				entry.nodes++
				placeholders.Set(placeholder, entry)
				continue
			}
			_ = tx.Rollback()
			logWarn("ItemFavorite: unknown or exhausted row " + utoa(uint32(e.InstanceID)) + "; the set is refused unchanged")
			return result(handlers.Success("{}"))
		}
		for item, entry := range placeholders.All() {
			// As many unsent copies as provisional rows, oldest first, those in the item
			// storage before those equipped.
			wire, nodes := entry.wire, entry.nodes
			locked := 0
			unseen, err := gme.UnseenWarehouseRows(ctx, tx, identity, item)
			if err != nil {
				return nil, err
			}
			for _, equipped := range []bool{false, true} {
				for _, r := range unseen {
					if locked >= nodes {
						break
					}
					skip := r.Count <= 0 || r.EquipUnitID != 0
					if equipped {
						skip = r.EquipUnitID == 0
					}
					if skip {
						continue
					}
					if _, err := tx.Exec(ctx,
						"UPDATE user_warehouse_rows SET favorite_flg=1 WHERE instance_id=$1;", r.InstanceID); err != nil {
						return nil, err
					}
					locked++
				}
			}
			if locked == 0 {
				_ = tx.Rollback()
				logWarn("ItemFavorite: " + identity.UserID + " locked new copies of item " + itoa(item) +
					" but none exist that the client has not been sent; the set is refused unchanged")
				return result(handlers.Success("{}"))
			}
			if locked < nodes {
				logWarn("ItemFavorite: " + identity.UserID + " locked " + itoa(nodes) + " new copies of item " +
					itoa(item) + " but only " + itoa(locked) + " exist that the client has not been sent")
			}
			// The client's own id: its list is indexed by the ids it holds.
			for range locked {
				resp.Entries = append(resp.Entries, packets.ItemFavorite{InstanceID: packets.U32Str(wire), Favorite: 1})
			}
		}
		// The per-species flag, kept conservative for older readers.
		if _, err := tx.Exec(ctx,
			"UPDATE user_items SET favorite_flg=EXISTS(SELECT 1 FROM user_warehouse_rows w"+
				" WHERE w.user_id=user_items.user_id AND w.item_id=user_items.item_id"+
				" AND w.favorite_flg!=0 AND (w.item_num>0 OR w.equip_unit_id!=0)) WHERE user_id=$1;", identity.UserID); err != nil {
			return nil, err
		}
		buffer = string(packets.Marshal(&resp))
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}
	return handlers.Success(buffer), nil
}
