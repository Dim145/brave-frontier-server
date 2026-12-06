package inventory

// Port of gme/handlers/ItemSell.cpp: ItemSell, selling items by exact rows of the persistent
// item storage; the empty response is the client's contract. Stock, Zel and counters are
// committed together.

import (
	"context"
	"slices"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("ItemSell", ItemSell) }

// ItemSell is HANDLEF(ItemSell).
func ItemSell(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ItemSellReq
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
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		if err := gme.SyncWarehouse(ctx, tx, identity); err != nil {
			return nil, err
		}
		// Increasing ids: real rows are settled before any provisional row
		// (INT_MAX - itemId).
		var counts util.SortedMap[uint32, uint64]
		for _, e := range req.Entries {
			cur, _ := counts.Get(uint32(e.InstanceID))
			counts.Set(uint32(e.InstanceID), cur+uint64(uint32(e.ItemNum)))
		}
		credit := int64(0)
		for id, count := range counts.All() {
			refuse := func(why string) {
				_ = tx.Rollback()
				logWarn("ItemSell: " + why + " row " + utoa(id))
			}
			// The (row, quantity) pairs this entry sells from.
			var takes [][2]int64
			item := int64(0)
			rows, err := tx.Exec(ctx,
				"SELECT item_id,item_num,favorite_flg,equip_unit_id FROM user_warehouse_rows"+
					" WHERE user_id=$1 AND instance_id=$2;", identity.UserID, id)
			if err != nil {
				return nil, err
			}
			if !rows.Empty() {
				row := rows.At(0)
				if count == 0 || count > uint64(row.Int64("item_num")) ||
					row.Int32("favorite_flg") != 0 || row.Int64("equip_unit_id") != 0 {
					refuse("invalid, locked or unavailable")
					return result(handlers.Success("{}"))
				}
				item = row.Int64("item_id")
				takes = append(takes, [2]int64{int64(id), int64(count)})
			} else if placeholder, ok := gme.WarehousePlaceholderItem(id); ok && count > 0 {
				// A copy that the client added itself: sold among the rows it has not
				// received, never a locked or equipped one.
				item = placeholder
				left := int64(count)
				unseen, err := gme.UnseenWarehouseRows(ctx, tx, identity, item)
				if err != nil {
					return nil, err
				}
				for _, r := range unseen {
					if r.Favorite || r.EquipUnitID != 0 || r.Count <= 0 {
						continue
					}
					take := min(left, r.Count)
					takes = append(takes, [2]int64{r.InstanceID, take})
					left -= take
					if left == 0 {
						break
					}
				}
				if left != 0 {
					refuse("placeholder has no unsent copies for")
					return result(handlers.Success("{}"))
				}
			} else {
				refuse("invalid, locked or unavailable")
				return result(handlers.Success("{}"))
			}
			mst := theCache().ItemMst()
			i := slices.IndexFunc(mst, func(r packets.ItemMst) bool { return int64(int32(r.ID)) == item })
			if i < 0 || int32(mst[i].SellPrice) < 0 {
				return nil, runtimeError("ItemSell: invalid item master")
			}
			quantity := int64(count)
			spent, err := tx.Exec(ctx,
				"UPDATE user_items SET item_num=item_num-$1 WHERE user_id=$2 AND item_id=$3"+
					" AND item_num >= $1 RETURNING item_num;", quantity, identity.UserID, item)
			if err != nil {
				return nil, err
			}
			if spent.Empty() {
				return nil, runtimeError("ItemSell: stock mismatch")
			}
			for _, take := range takes {
				if _, err := tx.Exec(ctx,
					"UPDATE user_warehouse_rows SET item_num=item_num-$1 WHERE instance_id=$2;", take[1], take[0]); err != nil {
					return nil, err
				}
			}
			credit += quantity * int64(int32(mst[i].SellPrice))
		}
		if credit > 0 {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET zel=MAX(zel,MIN(zel+$1,99999999)) WHERE id=$2;", credit, identity.UserID); err != nil {
				return nil, err
			}
			if err := gme.BumpArchiveCounters(ctx, tx, identity,
				[]gme.CounterDelta{{Column: "zel_item_sale", Delta: credit}}, false); err != nil {
				return nil, err
			}
		}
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
