package unit

// Port of gme/handlers/UnitOmniEvo.cpp: UnitOmniEvo (4Dk4spf9 / 4s3lsODp), Omni+ Boost:
// raises an Omni unit from +N to +N+1 (up to +3).
//
//	"34d0Slkf": [{"s049sdck": "1"}]   recipe: 1 elemental, 2 duplicate
//	"8Z2NQrx1": one node per selection {inU8Q4gL id, mnZ5K4Ii role, 29MgiJIQ kind, …}:
//	            role 1 kind 1 the boosted unit, kind 3 the consumed duplicate, kinds 2 and 4
//	            items (item storage index: items are paid for by the recipe).
//
// THE RECIPE IS THE SERVER'S: (cost, omni_level + 1) chooses the rows of
// unit_evo_omni_type_mst (Zel/karma) and unit_evo_omni_recipe_mst (materials). Effects:
// omni_level + 1 and the SP step of the added level to fe_sp and fe_max_sp. The response
// has the shape of UnitEvo without an evolution result.
//
// ISO C++: OmniEvoBody is a hand-written glz::meta, read by the forge's glaze reader
// (unknown key ignored).

import (
	"context"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("UnitOmniEvo", UnitOmniEvo) }

// readOmniEvoBody is glz::read<kLoose>(OmniEvoBody{recipe}, json), the recipe_type values of
// group 34d0Slkf.
func readOmniEvoBody(json string) ([]string, error) {
	var recipe []string
	r := forge.NewGlzReader([]byte(json), packets.Options{})
	err := r.Read(func(g *forge.GlzReader) {
		g.Object([]forge.GlzField{{Key: "34d0Slkf", Required: true, Read: func(g *forge.GlzReader) {
			recipe = recipe[:0]
			g.Array(func(int) {
				var recipeType string
				g.Object([]forge.GlzField{{Key: "s049sdck", Required: true, Read: func(g *forge.GlzReader) {
					g.String(&recipeType)
				}}})
				recipe = append(recipe, recipeType)
			})
		}}})
	})
	return recipe, err
}

// omniPrice is OmniPrice.
type omniPrice struct {
	zel, karma int64
	items      util.SortedMap[int32, int32] // item id -> quantity
	duplicate  bool
	found      bool
}

// priceFor is priceFor(cost, level, type, element), the price (cost, level, recipe), or
// found false without that step. The shards row resolves to the base's element.
func priceFor(cost, level, typ, element int32) *omniPrice {
	price := &omniPrice{}
	c := theCache()
	for _, row := range c.UnitEvoOmniTypeMst() {
		if int32(row.Cost) == cost && int32(row.OmniLevel) == level && int32(row.EvoType) == typ {
			price.zel = int64(int32(row.Zel))
			price.karma = int64(int32(row.Karma))
			price.found = true
		}
	}
	for _, row := range c.UnitEvoOmniRecipeMst() {
		if int32(row.Cost) != cost || int32(row.OmniLevel) != level || int32(row.EvoType) != typ {
			continue
		}
		switch {
		case row.MaterialType == "DUPLICATE":
			price.duplicate = true
		case row.MaterialType == "ELE_SHARD":
			if element < 0 || int(element) >= len(row.MaterialID) {
				return &omniPrice{}
			}
			id := row.MaterialID[element]
			cur, _ := price.items.Get(id)
			price.items.Set(id, cur+int32(row.MaterialCount))
		case len(row.MaterialID) > 0:
			id := row.MaterialID[0]
			cur, _ := price.items.Get(id)
			price.items.Set(id, cur+int32(row.MaterialCount))
		}
	}
	return price
}

// UnitOmniEvo is HANDLEF(UnitOmniEvo).
func UnitOmniEvo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("UnitOmniEvo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.UnitEvoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("UnitOmniEvo: bad request JSON: " + err.Error())
		return handlers.Error("Deserialization error"), nil
	}
	recipeTypes, err := readOmniEvoBody(json)
	if err != nil || len(recipeTypes) == 0 {
		logWarn("UnitOmniEvo: no recipe type in the request")
		return handlers.RefuseToHome("Omni+ Boost could not be completed. Nothing was spent.",
			"UnitOmniEvo: incomplete request"), nil
	}

	recipeType := int32(0)
	if v, err := util.Stoi(recipeTypes[0]); err == nil {
		recipeType = v
	}

	baseID, dupID := int32(0), int32(0)
	for _, e := range req.ElemUnits {
		kind := int32(0)
		if e.MaterialKind != nil {
			kind = int32(*e.MaterialKind)
		}
		if e.Role == "1" && kind == 1 {
			baseID = int32(e.UserUnitID)
		} else if kind == 3 {
			dupID = int32(e.UserUnitID)
		}
	}
	if baseID == 0 || (recipeType != 1 && recipeType != 2) || (dupID != 0 && dupID == baseID) {
		logWarn("UnitOmniEvo: missing base unit, bad recipe type " + itoa(recipeType) +
			" or the base named as its own duplicate")
		return handlers.RefuseToHome("Omni+ Boost could not be completed. Nothing was spent.",
			"UnitOmniEvo: incomplete request"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	var resp packets.UnitEvoResp
	var buffer string

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchStd(func() error {
		baseRows, err := tx.Exec(ctx,
			"SELECT unit_id, omni_level, sbb_lvl FROM user_units"+
				" WHERE user_id=$1 AND user_unit_id=$2 LIMIT 1;",
			kUserID, baseID)
		if err != nil {
			return err
		}
		if baseRows.Empty() {
			return runtimeError("UnitOmniEvo: base unit not found")
		}
		mstID := mstIDOf(baseRows.At(0).String("unit_id"))
		fromLevel := baseRows.At(0).Int32("omni_level")
		toLevel := fromLevel + 1
		if toLevel > ginventory.KOmniPlusMaxLevel {
			return runtimeError("UnitOmniEvo: unit is already +" + itoa(fromLevel))
		}
		// The client only offers Omni+ to an Omni unit with SBB 10.
		if baseRows.At(0).Int32("sbb_lvl") != 10 {
			return runtimeError("UnitOmniEvo: the unit's SBB is not at level 10")
		}

		mst := findUnitMst(mstID)
		if mst == nil || int32(mst.Rarity) != 8 {
			return runtimeError("UnitOmniEvo: unit " + itoa(mstID) + " is not an Omni unit")
		}

		// The element comes from UnitMst (1 Fire .. 6 Dark): user_units.element is empty
		// almost everywhere.
		cost := int32(mst.Cost)
		price := priceFor(cost, toLevel, recipeType, int32(mst.Element)-1)
		if !price.found {
			return runtimeError("UnitOmniEvo: no +" + itoa(toLevel) +
				" recipe for cost " + itoa(cost))
		}
		if price.duplicate != (dupID != 0) {
			return runtimeError("UnitOmniEvo: duplicate missing or not wanted")
		}

		if dupID != 0 {
			dupRows, err := tx.Exec(ctx,
				"SELECT unit_id, favorite_flg FROM user_units"+
					" WHERE user_id=$1 AND user_unit_id=$2 LIMIT 1;",
				kUserID, dupID)
			if err != nil {
				return err
			}
			if dupRows.Empty() {
				return runtimeError("UnitOmniEvo: duplicate not owned")
			}
			if mstIDOf(dupRows.At(0).String("unit_id")) != mstID {
				return runtimeError("UnitOmniEvo: duplicate is a different unit")
			}
			if dupRows.At(0).Int32("favorite_flg") != 0 {
				return runtimeError("UnitOmniEvo: favorite duplicate cannot be consumed")
			}
		}

		for itemID, count := range price.items.All() {
			stock, err := tx.Exec(ctx,
				"SELECT item_num FROM user_items WHERE user_id=$1 AND item_id=$2;", kUserID, itemID)
			if err != nil {
				return err
			}
			if stock.Empty() || stock.At(0).Int64("item_num") < int64(count) {
				return runtimeError("UnitOmniEvo: not enough of item " + itoa(itemID))
			}
		}
		wallet, err := tx.Exec(ctx,
			"SELECT zel, karma FROM user_info WHERE id=$1;", kUserID)
		if err != nil {
			return err
		}
		if wallet.Empty() || wallet.At(0).Int64("zel") < price.zel ||
			wallet.At(0).Int64("karma") < price.karma {
			return runtimeError("UnitOmniEvo: not enough zel/karma")
		}

		sp := ginventory.OmniSpStep(cost, toLevel)
		if _, err := tx.Exec(ctx,
			"UPDATE user_units SET omni_level=$1, fe_sp = fe_sp + $2, fe_max_sp = fe_max_sp + $2"+
				" WHERE user_id=$3 AND user_unit_id=$4;",
			toLevel, sp, kUserID, baseID); err != nil {
			return err
		}

		spheresReturned := uint32(0)
		if dupID != 0 {
			dupList := itoa(dupID)
			if spheresReturned, err = gme.ReturnEquippedSpheres(ctx, tx, identity, dupList); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_units WHERE user_id=$1 AND user_unit_id=$2;", kUserID, dupID); err != nil {
				return err
			}
		}
		for itemID, count := range price.items.All() {
			if _, err := tx.Exec(ctx,
				"UPDATE user_items SET item_num = item_num - $1 WHERE user_id=$2 AND item_id=$3;",
				count, kUserID, itemID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = zel - $1, karma = karma - $2 WHERE id=$3;",
			price.zel, price.karma, kUserID); err != nil {
			return err
		}

		logInfo("UnitOmniEvo: unit " + itoa(baseID) + " (" + itoa(mstID) + ", cost " + itoa(cost) +
			") +" + itoa(fromLevel) + " -> +" + itoa(toLevel) + ", recipe " + itoa(recipeType) +
			", " + itoa(price.zel) + " zel, " + itoa(price.karma) + " karma, +" + itoa(sp) + " SP")

		roster, err := readRoster(ctx, tx, kUserID)
		if err != nil {
			return err
		}
		resp.UnitRefresh = &roster
		if resp.TeamInfo, err = teamInfo(ctx, tx, identity); err != nil {
			return err
		}
		if spheresReturned > 0 || !price.items.Empty() {
			warehouse, err := gme.LoadWarehouseSnapshot(ctx, tx, identity)
			if err != nil {
				return err
			}
			resp.WarehouseInfo = &warehouse.Warehouse
			resp.ItemFavorite = &warehouse.Favorites
			resp.ItemDictionaryInfo = &warehouse.Dictionary
		}
		// The boosted unit may be a favorite own card.
		if err := helperLists(ctx, tx, identity, &resp.HelperList, &resp.HelperFriends); err != nil {
			return err
		}

		buffer = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		_ = tx.Rollback()
		logWarn(what(err))
		return handlers.RefuseToHome("Omni+ Boost could not be completed. Nothing was spent.", what(err)), nil
	}

	return handlers.Success(buffer), nil
}
