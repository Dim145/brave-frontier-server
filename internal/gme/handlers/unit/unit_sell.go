package unit

// Port of gme/handlers/UnitSell.cpp: UnitSell (Ri3uTq9b), sells units for Zel (sum of the
// UnitMst.sell_price values, server price). A single transaction: return of the equipped
// spheres, deletion, credit, response and counters.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("UnitSell", UnitSell) }

// UnitSell is HANDLEF(UnitSell).
func UnitSell(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("UnitSell: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.UnitSellReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("UnitSell: bad request JSON: " + err.Error())
		return handlers.Error("Deserialization error"), nil
	}
	if len(req.Units) == 0 {
		logWarn("UnitSell: empty unit list")
		return handlers.Error("UnitSell: empty unit list"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	// The IN clause, from the ids read.
	idList := ""
	for i, u := range req.Units {
		if i > 0 {
			idList += ","
		}
		idList += itoa(int32(u.UserUnitID))
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	var buffer string
	if _, err := guard(tx, func() (*handlers.HandleResult, error) {
		// 1. The price of each unit, through the MST cache.
		unitRows, err := tx.Exec(ctx,
			"SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN ("+idList+");",
			kUserID)
		if err != nil {
			return nil, err
		}

		totalZel := int64(0)
		for _, row := range unitRows.Rows() {
			mstID := stripSuffix(row.String("unit_id"))
			mstIDInt, err := util.Stoi(mstID)
			if err != nil {
				return nil, err
			}
			if mst := findUnitMst(mstIDInt); mst != nil {
				totalZel += int64(int32(mst.SellPrice))
			}
		}

		logInfo("UnitSell: selling " + itoa(unitRows.Len()) + " units, total zel gain=" + itoa(totalZel))

		// 2. The equipped spheres return to item storage, then the units are deleted.
		spheresReturned, err := gme.ReturnEquippedSpheres(ctx, tx, identity, idList)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			"DELETE FROM user_units WHERE user_id=$1 AND user_unit_id IN ("+idList+");",
			kUserID); err != nil {
			return nil, err
		}

		// 3. The Zel. Intended deviation (review 127, 3-7): capped at 99,999,999 like ItemSell,
		// automatic selling and the other gains; the C++ wrote zel = zel + n.
		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)) WHERE id=$3;",
			totalZel, int64(99_999_999), kUserID); err != nil {
			return nil, err
		}

		var resp packets.UnitSellResp
		if resp.TeamInfo, err = teamInfo(ctx, tx, identity); err != nil {
			return nil, err
		}

		// The spheres returned need the full item storage.
		if spheresReturned > 0 {
			warehouse, err := gme.LoadWarehouseSnapshot(ctx, tx, identity)
			if err != nil {
				return nil, err
			}
			resp.WarehouseInfo = &warehouse.Warehouse
			resp.ItemFavorite = &warehouse.Favorites
			resp.ItemDictionaryInfo = &warehouse.Dictionary
		}

		buffer = string(packets.Marshal(&resp))

		// Journal: "sell for 2000 Zel" (the value counts); trophy 100050.
		if err := gme.BumpArchiveCounters(ctx, tx, identity,
			[]gme.CounterDelta{{Column: "zel_unit_sale", Delta: totalZel}}, false); err != nil {
			return nil, err
		}
		return nil, ginventory.AddJournalProgress(ctx, tx, identity, ginventory.KJournalTaskSellUnits, int32(totalZel))
	}); err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.Success(buffer), nil
}
