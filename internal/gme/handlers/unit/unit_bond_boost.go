package unit

// Port of gme/handlers/UnitBondBoost.cpp: UnitBondBoost (tr5rOwro / fus9A2ut), raises a Dual
// Brave Burst bond by one rank. THE PRICE COMES FROM THE RECIPE, NOT FROM THE REQUEST:
// DbbBondRecipeMst, by (element pair, target rank), says what the Zel, karma, units, items
// and shards cost; the client's list only chooses WHICH interchangeable items to spend.

import (
	"context"
	"strings"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("UnitBondBoost", UnitBondBoost) }

// bondMaterial is Material, a recipe line "<type>:<id>:<count>" read from the three
// colon-separated lists.
type bondMaterial struct {
	typ   string
	id    string
	count int32
}

// billOf is billOf(recipe), the recipe's bill, its three parallel lists stitched back
// together; the shortest one bounds the reading.
func billOf(recipe *packets.DbbBondRecipeMst) []bondMaterial {
	var bill []bondMaterial
	lines := min(len(recipe.MaterialType), len(recipe.MaterialID), len(recipe.MaterialCount))
	for i := 0; i < lines; i++ {
		if recipe.MaterialType[i] == "" {
			continue
		}
		bill = append(bill, bondMaterial{
			typ:   recipe.MaterialType[i],
			id:    utoa(recipe.MaterialID[i]),
			count: int32(recipe.MaterialCount[i]),
		})
	}
	return bill
}

// UnitBondBoost is HANDLEF(UnitBondBoost).
func UnitBondBoost(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UnitBondBoostReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("UnitBondBoost: parse error: " + err.Error())
	}
	if len(req.Target) == 0 {
		return handlers.Error("Invalid boost request", "no pairing named"), nil
	}

	dbbID := req.Target[0].DbbID
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.UnitBondBoostResp
	resp.SignalKey.Key = "5EdKHavF"
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		refuse := func(ex string) (*handlers.HandleResult, error) {
			_ = tx.Rollback()
			return result(handlers.Error("Invalid boost request", ex))
		}

		// The bond and its two units: their elements choose the recipe.
		held, err := tx.Exec(ctx,
			"SELECT d.user_unit_id, d.bonded_user_unit_id, d.bond_level,"+
				"       a.unit_id AS species_a, b.unit_id AS species_b,"+
				"       a.element AS element_a, b.element AS element_b"+
				" FROM user_unit_dbb d"+
				" JOIN user_units a ON a.user_unit_id = d.user_unit_id"+
				" JOIN user_units b ON b.user_unit_id = d.bonded_user_unit_id"+
				" WHERE d.user_id = $1 AND d.dbb_id = $2;",
			identity.UserID, dbbID)
		if err != nil {
			return nil, err
		}
		if held.Empty() {
			return refuse("that pairing is not bonded")
		}

		level := held.At(0).Int32("bond_level")
		if level >= ginventory.KDbbMaxBondLevel {
			return refuse("that bond is already at its maximum")
		}
		want := level + 1

		pair := ginventory.DbbElementPair(
			ginventory.DbbElementOf(held.At(0).String("species_a"), held.At(0).String("element_a")),
			ginventory.DbbElementOf(held.At(0).String("species_b"), held.At(0).String("element_b")))
		if pair == 0 {
			_ = tx.Rollback()
			logWarn("UnitBondBoost: DBB " + dbbID + " joins elements this server cannot name")
			return result(handlers.Error("Invalid boost request", "unknown element pair"))
		}

		recipes := theCache().DbbBondRecipeMst()
		var recipe *packets.DbbBondRecipeMst
		for i := range recipes {
			if int32(recipes[i].ElementPair) == pair && int32(recipes[i].Lv) == want {
				recipe = &recipes[i]
				break
			}
		}
		if recipe == nil {
			_ = tx.Rollback()
			logWarn("UnitBondBoost: no recipe for element pair " + itoa(pair) + " rank " + itoa(want))
			return result(handlers.Error("Invalid boost request", "no recipe for that rank"))
		}

		// What the player offers: kinds 1 and 2 name user_unit_ids, 3 and 4 item_ids.
		var offeredUnits []int32
		var offeredItems util.SortedMap[string, int32]
		if req.Materials != nil {
			for _, material := range *req.Materials {
				count := max(int32(material.Count), 1)
				kind := int32(material.Kind)
				if kind == 1 || kind == 2 {
					if id, err := util.Stoi(material.TargetID); err == nil {
						offeredUnits = append(offeredUnits, id)
					}
				} else {
					cur, _ := offeredItems.Get(material.TargetID)
					offeredItems.Set(material.TargetID, cur+count)
				}
			}
		}

		// Units are consumed BY SPECIES: a bonded, favorite or foreign unit pays nothing.
		var unitsBySpecies util.SortedMap[string, []int32]
		if len(offeredUnits) > 0 {
			var list strings.Builder
			for _, id := range offeredUnits {
				if list.Len() > 0 {
					list.WriteByte(',')
				}
				list.WriteString(itoa(id))
			}
			rows, err := tx.Exec(ctx,
				"SELECT user_unit_id, unit_id FROM user_units"+
					" WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN ("+list.String()+")"+
					" AND user_unit_id NOT IN (SELECT user_unit_id FROM user_unit_dbb WHERE user_id = $1)"+
					" AND user_unit_id NOT IN (SELECT bonded_user_unit_id FROM user_unit_dbb WHERE user_id = $1);",
				identity.UserID)
			if err != nil {
				return nil, err
			}
			for _, row := range rows.Rows() {
				species := row.String("unit_id")
				pool, _ := unitsBySpecies.Get(species)
				unitsBySpecies.Set(species, append(pool, row.Int32("user_unit_id")))
			}
		}

		var spendUnits []int32
		for _, material := range billOf(recipe) {
			if material.typ == "UNIT" {
				pool, _ := unitsBySpecies.Get(material.id) // operator[]: the empty entry exists
				if int32(len(pool)) < material.count {
					_ = tx.Rollback()
					logWarn("UnitBondBoost: " + identity.UserID + " offered " +
						itoa(len(pool)) + " of unit " + material.id + ", recipe wants " +
						itoa(material.count))
					return result(handlers.Error("Invalid boost request", "not enough materials"))
				}
				spendUnits = append(spendUnits, pool[:material.count]...)
				unitsBySpecies.Set(material.id, pool[material.count:])
			} else {
				// ITEM and ELE_SHARD are both item_mst ids.
				spent, err := tx.Exec(ctx,
					"UPDATE user_items SET item_num = item_num - $1"+
						" WHERE user_id = $2 AND item_id = $3 AND item_num >= $1"+
						" RETURNING item_num;",
					material.count, identity.UserID, material.id)
				if err != nil {
					return nil, err
				}
				if spent.Empty() {
					_ = tx.Rollback()
					logWarn("UnitBondBoost: " + identity.UserID + " lacks " +
						itoa(material.count) + " of item " + material.id)
					return result(handlers.Error("Invalid boost request", "not enough materials"))
				}
				if !offeredItems.Contains(material.id) {
					logInfo("UnitBondBoost: the client did not list item " + material.id +
						", but the recipe requires it; charged from the recipe")
				}
			}
		}

		// The Zel and karma, guarded in the query that spends them.
		paid, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = zel - $1, karma = karma - $2"+
				" WHERE id = $3 AND zel >= $1 AND karma >= $2 RETURNING zel;",
			int32(recipe.Zel), int32(recipe.Karma), identity.UserID)
		if err != nil {
			return nil, err
		}
		if paid.Empty() {
			_ = tx.Rollback()
			logWarn("UnitBondBoost: " + identity.UserID + " cannot afford rank " + itoa(want) +
				" (" + itoa(int32(recipe.Zel)) + " zel, " + itoa(int32(recipe.Karma)) + " karma)")
			return result(handlers.Error("Invalid boost request", "not enough zel or karma"))
		}

		if len(spendUnits) > 0 {
			var list strings.Builder
			for _, id := range spendUnits {
				if list.Len() > 0 {
					list.WriteByte(',')
				}
				list.WriteString(itoa(id))
			}
			// Spheres first, like UnitSell and UnitMix.
			if _, err := gme.ReturnEquippedSpheres(ctx, tx, identity, list.String()); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_units WHERE user_id = $1 AND user_unit_id IN ("+list.String()+");",
				identity.UserID); err != nil {
				return nil, err
			}
		}

		if _, err := tx.Exec(ctx,
			"UPDATE user_unit_dbb SET bond_level = $1 WHERE user_id = $2 AND dbb_id = $3;",
			want, identity.UserID, dbbID); err != nil {
			return nil, err
		}

		// Everything the payment emptied; the roster is a full REPLACEMENT.
		if err := ginventory.FillDbbOptional(ctx, tx, identity, &resp.DbbInfo, &resp.DbbLevelInfo, nil); err != nil {
			return nil, err
		}
		team, err := teamInfo(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		resp.TeamInfo = &team
		roster, err := readRoster(ctx, tx, identity.UserID)
		if err != nil {
			return nil, err
		}
		resp.UnitInfo = &roster
		snapshot, err := gme.LoadWarehouseSnapshot(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		resp.WarehouseInfo = &snapshot.Warehouse
		resp.ItemFavorite = &snapshot.Favorites
		resp.ItemDictionaryInfo = &snapshot.Dictionary

		logInfo("UnitBondBoost: " + identity.UserID + " raised DBB " + dbbID +
			" to rank " + itoa(want) + " for " + itoa(int32(recipe.Zel)) + " zel, " + itoa(int32(recipe.Karma)) +
			" karma and " + itoa(len(spendUnits)) + " unit(s)")
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}

	return handlers.SuccessPacket(&resp), nil
}
