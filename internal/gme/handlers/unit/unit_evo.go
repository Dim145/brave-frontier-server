package unit

// Port of gme/handlers/UnitEvo.cpp: UnitEvo (0gUSE84e), evolves a unit into its next form.
//
// THE RECIPE IS THE SERVER'S: the evolution is looked up in UnitEvoMst by (current form,
// target); the material units chosen are exactly these species, the recipe's items are in
// stock, the Zel and karma cover its price. Everything is validated in one transaction. An
// ITEM node (29MgiJIQ 2) carries an item storage index, never a unit id. Duplicate evolution
// (#157): a copy of the base itself, at the price set by the forge
// (forge.GetTuning().DupEvo*).
//
// This response does NOT fill ope_result (1ZbHB6Im): the evolution screen reads I82p0wCL.

import (
	"context"
	"math"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("UnitEvo", UnitEvo) }

// elementName is elementName(e), "fire" outside 1..6.
func elementName(e int32) string {
	switch e {
	case 2:
		return "water"
	case 3:
		return "earth"
	case 4:
		return "thunder"
	case 5:
		return "light"
	case 6:
		return "dark"
	}
	return "fire"
}

// evoRecipe is Recipe, a UnitEvoMst row and its nine slots split by kind (2 = item, other =
// unit).
type evoRecipe struct {
	row   *packets.UnitEvoMst
	units []int32 // std::multiset: sorted
	items util.SortedMap[int32, int32]
}

// findRecipe is findRecipe(from, to).
func findRecipe(from, to int32) (*evoRecipe, bool) {
	rows := theCache().UnitEvoMst()
	for i := range rows {
		row := &rows[i]
		if int32(row.UnitID) != from || int32(row.EvoUnitID) != to {
			continue
		}
		r := &evoRecipe{row: row}
		slots := [9][2]int32{
			{int32(row.Material1), int32(row.Material1Kind)}, {int32(row.Material2), int32(row.Material2Kind)},
			{int32(row.Material3), int32(row.Material3Kind)}, {int32(row.Material4), int32(row.Material4Kind)},
			{int32(row.Material5), int32(row.Material5Kind)}, {int32(row.Material6), int32(row.Material6Kind)},
			{int32(row.Material7), int32(row.Material7Kind)}, {int32(row.Material8), int32(row.Material8Kind)},
			{int32(row.Material9), int32(row.Material9Kind)},
		}
		for _, slot := range slots {
			id, kind := slot[0], slot[1]
			if id == 0 {
				continue
			}
			if kind == 2 {
				cur, _ := r.items.Get(id)
				r.items.Set(id, cur+1)
			} else {
				r.units = append(r.units, id)
			}
		}
		slices.Sort(r.units)
		return r, true
	}
	return nil, false
}

// fillEvoReply is fillEvoReply(database, identity, resp, fromMstId, toMstId, userUnitId,
// warehouseChanged), everything an evolution response carries once the unit is in its new
// form.
func fillEvoReply(ctx context.Context, database db.Database, identity gme.UserIdentity,
	resp *packets.UnitEvoResp, fromMstID, toMstID, userUnitID int32, warehouseChanged bool) error {
	resp.EvoResult = append(resp.EvoResult, packets.EvoResultEntry{
		EvolvedUnitID:    packets.I32Str(toMstID),    // pn16CNah: the form REACHED
		UserUnitID:       packets.I32Str(userUnitID), // edy7fq3L
		OrigMstID:        packets.I32Str(fromMstID),  // t9FEW2KC: animates the evolution
		UserUnitIDBefore: packets.I32Str(userUnitID), // u1ECvfg8: evolved in place
	})

	// FULL REPLACEMENT of the unit cache (4ceMWH6k), like UnitMix.
	roster, err := readRoster(ctx, database, identity.UserID)
	if err != nil {
		return err
	}
	resp.UnitRefresh = &roster

	if resp.TeamInfo, err = teamInfo(ctx, database, identity); err != nil {
		return err
	}

	// The items spent and the spheres returned need the full item storage.
	if warehouseChanged {
		warehouse, err := gme.LoadWarehouseSnapshot(ctx, database, identity)
		if err != nil {
			return err
		}
		resp.WarehouseInfo = &warehouse.Warehouse
		resp.ItemFavorite = &warehouse.Favorites
		resp.ItemDictionaryInfo = &warehouse.Dictionary
	}

	// The COMPLETE helper list (the evolved unit may be the player's own card).
	return helperLists(ctx, database, identity, &resp.HelperList, &resp.HelperFriends)
}

// UnitEvo is HANDLEF(UnitEvo).
func UnitEvo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("UnitEvo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.UnitEvoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("UnitEvo: bad request JSON: " + err.Error())
		return handlers.Error("Deserialization error"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	// The base and the MATERIAL units of both groups; item nodes are skipped.
	baseID := int32(0)
	var matIDs util.SortedSet[int32]
	for _, u := range req.Units {
		if u.Role == "1" {
			baseID = int32(u.UserUnitID)
		} else if u.UserUnitID != 0 {
			matIDs.Insert(int32(u.UserUnitID))
		}
	}
	for _, e := range req.ElemUnits {
		kind := int32(1)
		if e.MaterialKind != nil {
			kind = int32(*e.MaterialKind)
		}
		if kind == 2 {
			continue
		}
		if e.Role == "1" {
			baseID = int32(e.UserUnitID)
		} else if e.UserUnitID != 0 {
			matIDs.Insert(int32(e.UserUnitID))
		}
	}

	if baseID == 0 || len(req.Target) == 0 || matIDs.Contains(baseID) {
		logWarn("UnitEvo: missing base unit or target, or the base named as a material")
		return handlers.Error("UnitEvo: incomplete request"), nil
	}

	targetMstID := int32(req.Target[0].TargetMstID)
	targetMst := findUnitMst(targetMstID)
	if targetMst == nil {
		logWarn("UnitEvo: target MST id " + itoa(targetMstID) + " not found")
		return handlers.Error("UnitEvo: unknown target unit"), nil
	}

	var resp packets.UnitEvoResp
	var buffer string

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		baseRows, err := tx.Exec(ctx,
			"SELECT user_unit_id, unit_id, unit_lvl, add_hp, add_atk, add_def, add_rec,"+
				" ext_hp, ext_atk, ext_def, ext_rec, unit_type_id, bb_lvl, sbb_lvl,"+
				" eqip_item_id FROM user_units WHERE user_id=$1 AND user_unit_id=$2 LIMIT 1;",
			kUserID, baseID)
		if err != nil {
			return nil, err
		}
		if baseRows.Empty() {
			return nil, runtimeError("UnitEvo: base unit not found")
		}
		br := baseRows.At(0)
		origMstID := mstIDOf(br.String("unit_id"))

		// A RESENT EVOLUTION (#138): the base is already the target; the result of the
		// evolution already done is replayed, nothing is paid or counted.
		if origMstID == targetMstID {
			evoRows := theCache().UnitEvoMst()
			i := slices.IndexFunc(evoRows, func(row packets.UnitEvoMst) bool { return int32(row.EvoUnitID) == targetMstID })
			if i < 0 {
				return nil, runtimeError("UnitEvo: nothing evolves into " + itoa(targetMstID))
			}
			logInfo("UnitEvo: unit " + itoa(baseID) + " is already " + itoa(targetMstID) +
				"; replaying the result, nothing charged")
			if err := fillEvoReply(ctx, tx, identity, &resp, int32(evoRows[i].UnitID), targetMstID, baseID, true); err != nil {
				return nil, err
			}
			return result(handlers.Success(string(packets.Marshal(&resp))))
		}

		sourceMst := findUnitMst(origMstID)
		if sourceMst == nil || br.Int32("unit_lvl") < int32(sourceMst.MaxLv) {
			return nil, runtimeError("UnitEvo: base unit must be at maximum level")
		}

		recipe, ok := findRecipe(origMstID, targetMstID)
		if !ok {
			return nil, runtimeError("UnitEvo: " + itoa(origMstID) +
				" does not evolve into " + itoa(targetMstID))
		}

		// The chosen units must be exactly the recipe's species.
		var chosen []int32 // std::multiset
		matList := ""
		if !matIDs.Empty() {
			var ids db.Values
			for id := range matIDs.All() {
				ids = append(ids, int64(id))
				if matList != "" {
					matList += ","
				}
				matList += itoa(id)
			}
			read, err := db.DatabaseInterface.Read(ctx, tx, "user_units",
				db.Data("unit_id"),
				db.Data("favorite_flg"),
				db.Lookup("user_id", kUserID),
				db.LookupIn("user_unit_id", ids...))
			if err != nil {
				return nil, err
			}
			matRows := read.Data
			if matRows.Len() != matIDs.Len() {
				return nil, runtimeError("UnitEvo: a material unit is not owned")
			}
			for _, row := range matRows.Rows() {
				if row.Int32("favorite_flg") != 0 {
					return nil, runtimeError("UnitEvo: favorite material cannot be consumed")
				}
				chosen = append(chosen, mstIDOf(row.String("unit_id")))
			}
			slices.Sort(chosen)
		}

		// DUPLICATE EVOLUTION (#157): a copy of the base as the only material. The recipe
		// form goes first. The copy consumed is the LOWEST in level among the free ones
		// (not favorite, not in a squad, not bonded).
		tune := forge.GetTuning()
		duplicate := !slices.Equal(chosen, recipe.units) && tune.DupEvoEnabled &&
			matIDs.Len() == 1 && slices.Equal(chosen, []int32{origMstID})
		if !slices.Equal(chosen, recipe.units) && !duplicate {
			return nil, runtimeError("UnitEvo: materials do not match the recipe for " + itoa(origMstID))
		}
		if duplicate {
			copies, err := tx.Exec(ctx,
				"SELECT u.user_unit_id, u.unit_id FROM user_units u"+
					" WHERE u.user_id = $1 AND u.user_unit_id <> $2 AND u.favorite_flg = 0"+
					" AND NOT EXISTS (SELECT 1 FROM user_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
					" AND NOT EXISTS (SELECT 1 FROM user_trial_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
					" AND NOT EXISTS (SELECT 1 FROM user_campaign_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
					" AND NOT EXISTS (SELECT 1 FROM user_unit_dbb b WHERE b.user_id = $1"+
					"  AND (b.user_unit_id = u.user_unit_id OR b.bonded_user_unit_id = u.user_unit_id))"+
					" ORDER BY u.unit_lvl, u.user_unit_id;",
				kUserID, baseID)
			if err != nil {
				return nil, err
			}
			copyID := int64(0)
			for _, row := range copies.Rows() {
				if mstIDOf(row.String("unit_id")) == origMstID {
					copyID = row.Int64("user_unit_id")
					break
				}
			}
			if copyID == 0 {
				return nil, runtimeError("UnitEvo: no free duplicate (favourite, in a squad or in a bond)")
			}
			matList = itoa(copyID)
			logInfo("UnitEvo: duplicate evolution of " + itoa(baseID) + " with " + itoa(copyID) +
				" (client named " + itoa(matIDs.Values()[0]) + ")")
		}

		// Items and currencies, all checked before any write.
		var noItems util.SortedMap[int32, int32]
		items := &recipe.items
		if duplicate {
			items = &noItems
		}
		for itemID, count := range items.All() {
			stock, err := tx.Exec(ctx,
				"SELECT item_num FROM user_items WHERE user_id=$1 AND item_id=$2;", kUserID, itemID)
			if err != nil {
				return nil, err
			}
			if stock.Empty() || stock.At(0).Int64("item_num") < int64(count) {
				return nil, runtimeError("UnitEvo: not enough of item " + itoa(itemID))
			}
		}
		wallet, err := tx.Exec(ctx,
			"SELECT zel, karma FROM user_info WHERE id=$1;", kUserID)
		if err != nil {
			return nil, err
		}
		scaled := func(cost int64, pct float64) int64 {
			if !duplicate {
				return cost
			}
			return int64(math.Round(float64(float64(cost)*pct) / 100.0)) // std::llround
		}
		zelCost := scaled(int64(int32(recipe.row.Zel)), tune.DupEvoZelPct)
		karmaCost := scaled(int64(int32(recipe.row.Karma)), tune.DupEvoKarmaPct)
		if wallet.Empty() || wallet.At(0).Int64("zel") < zelCost ||
			wallet.At(0).Int64("karma") < karmaCost {
			return nil, runtimeError("UnitEvo: not enough zel/karma")
		}
		if !duplicate && len(req.ZelCostList) > 0 && int64(int32(req.ZelCostList[0].Cost)) != zelCost {
			logWarn("UnitEvo: client priced " + itoa(int32(req.ZelCostList[0].Cost)) +
				" zel, the recipe costs " + itoa(zelCost) + "; charging the recipe")
		}

		// THE BURSTS COME FROM THE NEW FORM, levels HALVED (rounded down); a BB never goes
		// below 1, an unlocked SBB stays >= 1, a locked SBB (0) stays locked.
		oldBbLvl := br.Int32("bb_lvl")
		oldSbbLvl := br.Int32("sbb_lvl")
		newBbLvl := int32(0)
		if int32(targetMst.SkillID) != 0 {
			newBbLvl = max(1, oldBbLvl/2)
		}
		newSbbLvl := int32(0)
		if oldSbbLvl > 0 && int32(targetMst.ExtraSkillID) != 0 {
			newSbbLvl = max(1, oldSbbLvl/2)
		}
		bbID := "0"
		if int32(targetMst.SkillID) != 0 {
			bbID = itoa(int32(targetMst.SkillID))
		}
		sbbID := "0"
		if int32(targetMst.ExtraSkillID) != 0 {
			sbbID = itoa(int32(targetMst.ExtraSkillID))
		}

		// The evolved row: level and EXP reset to zero, base stats, element, bursts and
		// leader skill of the new form. Kept: imps, type growth, limit-over, spheres,
		// sphere capacity, FE.
		if _, err := tx.Exec(ctx,
			"UPDATE user_units SET"+
				" unit_id=$1, unit_lvl=1, exp=0, total_exp=0,"+
				" base_hp=$2, base_atk=$3, base_def=$4, base_rec=$5,"+
				" bb_id=$6, bb_lvl=$7, sbb_id=$8, sbb_lvl=$9,"+
				" skill_id=$10, skill_lv=$7, extra_skill_id=$11, extra_skill_lv=$9,"+
				" leader_skill_id=$12, element=$13"+
				" WHERE user_unit_id=$14 AND user_id=$15;",
			itoa(targetMstID),
			int32(targetMst.MinHp), int32(targetMst.MinAtk), int32(targetMst.MinDef), int32(targetMst.MinRec),
			bbID, newBbLvl, sbbID, newSbbLvl,
			int32(targetMst.SkillID), int32(targetMst.ExtraSkillID),
			int32(targetMst.LeaderSkillID), elementName(int32(targetMst.Element)),
			baseID, kUserID); err != nil {
			return nil, err
		}

		// The alternative artwork belongs to the form: kept only if the player has the
		// new form's one.
		if _, err := tx.Exec(ctx,
			"UPDATE user_units SET unit_img_type = 0"+
				" WHERE user_id = $1 AND user_unit_id = $2 AND unit_img_type <> 0"+
				" AND NOT EXISTS (SELECT 1 FROM user_unit_alt_art a"+
				"  WHERE a.user_id = $1 AND a.unit_id = CAST(user_units.unit_id AS INTEGER));",
			kUserID, baseID); err != nil {
			return nil, err
		}

		// The new form enters the unit guide (#118), with its lower forms.
		if err := gme.RecordUnitDictionary(ctx, tx, kUserID, uint32(targetMstID)); err != nil {
			return nil, err
		}

		logInfo("UnitEvo: " + itoa(origMstID) + " -> " + itoa(targetMstID) +
			", bb " + itoa(oldBbLvl) + "->" + itoa(newBbLvl) + " (" + bbID + ")" +
			", sbb " + itoa(oldSbbLvl) + "->" + itoa(newSbbLvl) + " (" + sbbID + ")")

		// The materials' spheres return to item storage before the deletions.
		spheresReturned := uint32(0)
		if matList != "" {
			if spheresReturned, err = gme.ReturnEquippedSpheres(ctx, tx, identity, matList); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_units WHERE user_id=$1 AND user_unit_id IN ("+matList+");",
				kUserID); err != nil {
				return nil, err
			}
		}

		for itemID, count := range items.All() {
			// Stacks stay at zero, like any spending.
			if _, err := tx.Exec(ctx,
				"UPDATE user_items SET item_num = item_num - $1 WHERE user_id=$2 AND item_id=$3;",
				count, kUserID, itemID); err != nil {
				return nil, err
			}
		}

		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = zel - $1, karma = karma - $2 WHERE id=$3;",
			zelCost, karmaCost, kUserID); err != nil {
			return nil, err
		}

		// DAILY TASK "UU" ("Evolve any Units 3 Times").
		if err := gevents.AdvanceDailyTask(ctx, tx, identity, "UU", 1, nil); err != nil {
			return nil, err
		}

		if err := fillEvoReply(ctx, tx, identity, &resp, origMstID, targetMstID, baseID,
			spheresReturned > 0 || !items.Empty()); err != nil {
			return nil, err
		}

		buffer = string(packets.Marshal(&resp))

		// Journal: "Evolve 1 unit"; trophy 100240.
		if err := ginventory.AddJournalProgress(ctx, tx, identity, ginventory.KJournalTaskEvolution, 1); err != nil {
			return nil, err
		}
		return nil, gme.BumpArchiveCounters(ctx, tx, identity,
			[]gme.CounterDelta{{Column: "unit_evo_cnt", Delta: 1}}, false)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}

	return handlers.Success(buffer), nil
}
