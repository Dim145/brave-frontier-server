package inventory

// Port of gme/common/AutoSell.hpp (namespace gme::autosell): AUTO-SELL (ticket #27). A player
// who turns it on has the cumbersome units that a stage drops sold at the end of the stage:
// normal units (UnitMst kind 0) of AutoSellMaxRarity stars or fewer. Each one is first
// created (addUserUnit registers it in the guide), then deleted for UnitMst.sell_price, as
// UnitSell does, with the same trophy and the same Journal credit. The switch is the serial
// code AUTOSELL (CampaignReceipt); user_info.auto_sell, 0 by default.
//
// The namespace becomes the AutoSell variable (methods) and prefixed constants.

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

const (
	// AutoSellSerialCode is kSerialCode.
	AutoSellSerialCode = "AUTOSELL"
	// AutoSellMaxRarity is kMaxRarity, 3 stars and fewer.
	AutoSellMaxRarity int32 = 3
	// AutoSellMaxZel is kMaxZel.
	AutoSellMaxZel int64 = 99_999_999
)

type autoSell struct{}

// AutoSell is the gme::autosell namespace.
var AutoSell autoSell

// UnitMstRow is unitMstRow(unitId), the unit's UnitMst row, or nil.
func (autoSell) UnitMstRow(unitID int32) *packets.UnitMst {
	units := theCache().UnitMst()
	i := slices.IndexFunc(units, func(u packets.UnitMst) bool { return int32(u.ID) == unitID })
	if i < 0 {
		return nil
	}
	return &units[i]
}

// Sells is sells(unitId), true if auto-sell takes this species: a normal unit of
// AutoSellMaxRarity stars or fewer.
func (a autoSell) Sells(unitID int32) bool {
	unit := a.UnitMstRow(unitID)
	return unit != nil && int32(unit.Kind) == 0 && int32(unit.Rarity) >= 1 && int32(unit.Rarity) <= AutoSellMaxRarity
}

// IsOn is isOn(database, userId), true if the player has turned auto-sell on.
func (autoSell) IsOn(ctx context.Context, database db.Database, userID string) (bool, error) {
	rows, err := database.Exec(ctx, "SELECT auto_sell FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return false, err
	}
	return !rows.Empty() && rows.At(0).Int32("auto_sell") != 0, nil
}

// Toggle, toggle(database, userId), flips the switch; returns the new state.
func (a autoSell) Toggle(ctx context.Context, database db.Database, userID string) (bool, error) {
	if _, err := database.Exec(ctx,
		"UPDATE user_info SET auto_sell = CASE auto_sell WHEN 0 THEN 1 ELSE 0 END WHERE id = $1;", userID); err != nil {
		return false, err
	}
	return a.IsOn(ctx, database, userID)
}

// SellDrops, sellDrops(database, identity, units, newFlags), sells the dropped units that
// auto-sell takes (already created by addUserUnit) and removes them from units and from the
// matching newFlags. database is MissionEnd's transaction. Returns the credited Zel (0
// without a sale).
func (a autoSell) SellDrops(ctx context.Context, database db.Database, identity gme.UserIdentity,
	units *[]packets.UserUnitInfo, newFlags *[]bool) (int64, error) {
	var kept []packets.UserUnitInfo
	var keptNew []bool
	zel := int64(0)
	sold := int32(0)
	for i := range *units {
		unitID := int32(uint32((*units)[i].UnitID))
		if !a.Sells(unitID) {
			kept = append(kept, (*units)[i])
			keptNew = append(keptNew, i < len(*newFlags) && (*newFlags)[i])
			continue
		}
		if _, err := database.Exec(ctx, "DELETE FROM user_units WHERE user_id = $1 AND user_unit_id = $2;",
			identity.UserID, int64(uint32((*units)[i].UserUnitID))); err != nil {
			return 0, err
		}
		zel += int64(int32(a.UnitMstRow(unitID).SellPrice))
		sold++
	}
	*units = kept
	*newFlags = keptNew
	if sold == 0 {
		return 0, nil
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)) WHERE id = $3;", zel, AutoSellMaxZel, identity.UserID); err != nil {
		return 0, err
	}
	if err := gme.BumpArchiveCounters(ctx, database, identity, []gme.CounterDelta{{Column: "zel_unit_sale", Delta: zel}}, false); err != nil {
		return 0, err
	}
	if err := AddJournalProgress(ctx, database, identity, KJournalTaskSellUnits, int32(zel)); err != nil {
		return 0, err
	}
	logInfo("AutoSell: " + identity.UserID + " sold " + itoa(sold) + " dropped unit(s) for " + itoa(zel) + " Zel")
	return zel, nil
}
