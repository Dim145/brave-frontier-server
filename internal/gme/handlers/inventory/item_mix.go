package inventory

// Port of gme/handlers/ItemMix.cpp: ItemMix (4P5GELTF), crafting at the town facility (items
// and spheres). The body is a single parameter, JTf2jY5o[0].4HqhTf3a = "<recipeId>:<count>,…"
// (ReceipeMst ids); the handler consumes ReceipeMst.materials and karma and credits the
// result. The readers of the list and of the materials are in internal/gme/inventory
// (ItemMixOrders), shared with raids.
//
// Faithful to the C++: the C++ std::maps are read with operator[], which CREATES the entry at
// zero; these null entries (materials of a recipe not crafted in the end, recipe capped at
// zero) go into the write queries as in C++ (touch).

import (
	"context"
	"math"
	"slices"
	"strings"

	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("ItemMix", ItemMix) }

// touch is a read of std::map::operator[]: the entry is created at zero if it is missing.
func touch[V int32 | int64](m *util.SortedMap[int32, V], k int32) V {
	v, ok := m.Get(k)
	if !ok {
		m.Set(k, 0)
	}
	return v
}

// ItemMix is HANDLEF(ItemMix).
func ItemMix(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ItemMix: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.ItemMixReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("ItemMix: parse error: " + err.Error())
		return handlers.Error("Invalid synthesis request"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	orders, ok := ginventory.ParseMixOrders(req.Mix.RecipeCsv)
	if !ok {
		return handlers.Error("Invalid synthesis recipe/count list"), nil
	}

	// The connection is reserved before reading the stock: effects and counters are
	// committed together.
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		// Only the recipes that the facility levels have unlocked.
		var permitted util.SortedSet[int32]
		cleared, err := clearedMissionSet(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		recipesPermitted, err := gme.Town.PermittedRecipes(ctx, tx, identity, cleared)
		if err != nil {
			return nil, err
		}
		for _, entry := range recipesPermitted {
			permitted.Insert(int32(entry.RecipeID))
		}

		// The stock of everything an ordered recipe could consume.
		var held util.SortedMap[int32, int64]
		rows, err := tx.Exec(ctx,
			"SELECT item_id, item_num FROM user_items WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows.Rows() {
			held.Set(row.Int32("item_id"), row.Int64("item_num"))
		}

		// SINGLE-CRAFT RECIPES (required_material_amount, the cap: -1 unlimited). What
		// counts as already done: the larger of the recipe's counter and the copies held,
		// in stock or equipped (#166).
		var craftsDone util.SortedMap[int32, int64]
		rows, err = tx.Exec(ctx,
			"SELECT recipe_id, craft_count FROM user_recipe_crafts WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows.Rows() {
			craftsDone.Set(row.Int32("recipe_id"), row.Int64("craft_count"))
		}
		var equipped util.SortedMap[int32, int64]
		rows, err = tx.Exec(ctx,
			"SELECT item, COUNT(*) AS n FROM ("+
				" SELECT eqip_item_id AS item FROM user_units WHERE user_id = $1 AND eqip_item_id > 0"+
				" UNION ALL"+
				" SELECT eqip_item_id2 AS item FROM user_units WHERE user_id = $1 AND eqip_item_id2 > 0"+
				") GROUP BY item;",
			identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows.Rows() {
			equipped.Set(row.Int32("item"), row.Int64("n"))
		}

		karmaRows, err := tx.Exec(ctx,
			"SELECT karma FROM user_info WHERE id = $1;", identity.UserID)
		if err != nil {
			return nil, err
		}
		if karmaRows.Len() == 0 {
			logWarn("ItemMix: no user_info row for " + identity.UserID)
			return result(handlers.Success("{}"))
		}
		karmaHeld := karmaRows.At(0).Int64("karma")

		recipes := theCache().InitializeResp().Receipe

		var consumed, produced util.SortedMap[int32, int64] // item_id -> total
		var crafted util.SortedMap[int32, int32]            // recipe_id -> crafts
		karmaSpent := int64(0)

		for _, order := range orders {
			i := slices.IndexFunc(recipes, func(r packets.ReceipeMst) bool { return int32(r.ID) == order.RecipeID })
			if i < 0 {
				logWarn("ItemMix: unknown recipe " + itoa(order.RecipeID))
				continue
			}
			recipe := &recipes[i]

			if !permitted.Contains(order.RecipeID) {
				logWarn("ItemMix: recipe " + itoa(order.RecipeID) + " is not unlocked for this user; skipping")
				continue
			}

			// materials: "<itemId>:<count>,…" per craft.
			cost, ok := ginventory.ParseMixMaterials(recipe.Materials)
			if !ok {
				return nil, runtimeError("Malformed synthesis material")
			}

			recipeKarma := int32(recipe.Karma)
			itemCount := int32(recipe.ItemCount)
			itemID := int32(recipe.ItemID)
			if recipeKarma < 0 || itemCount <= 0 {
				return nil, runtimeError("Invalid synthesis recipe cost or output")
			}
			count := int64(order.Count)
			if recipeKarma > 0 {
				count = min(count, (karmaHeld-karmaSpent)/int64(recipeKarma))
			}
			for matID, qty := range cost.All() {
				count = min(count, (touch(&held, matID)-touch(&consumed, matID))/qty)
			}
			if capAmount := int32(recipe.RequiredMaterialAmount); capAmount > 0 {
				capV := int64(capAmount)
				copies := touch(&held, itemID) + touch(&equipped, itemID) + touch(&produced, itemID)
				made := max(touch(&craftsDone, order.RecipeID)+int64(touch(&crafted, order.RecipeID)),
					copies/max(int64(itemCount), 1))
				allowed := max(capV-made, 0)
				if count > allowed {
					logWarn("ItemMix: " + identity.UserID + " asked for recipe " + itoa(order.RecipeID) +
						" x" + itoa(order.Count) + " but it is capped at " + itoa(capV) + " and " + itoa(made) +
						" already made or held; crafting " + itoa(allowed))
					count = allowed
				}
			}
			if count <= 0 {
				continue
			}
			output := count * int64(itemCount)
			if touch(&held, itemID)+touch(&produced, itemID)+output > math.MaxInt32 {
				return nil, runtimeError("Synthesis output stack overflow")
			}
			for matID, qty := range cost.All() {
				consumed.Set(matID, touch(&consumed, matID)+qty*count)
			}
			karmaSpent += int64(recipeKarma) * count
			produced.Set(itemID, touch(&produced, itemID)+output)
			crafted.Set(order.RecipeID, touch(&crafted, order.RecipeID)+int32(count))
		}

		if crafted.Empty() {
			return result(handlers.Success("{}"))
		}

		// One grouped query per effect; the CASE folds the decrements per item.
		if !consumed.Empty() {
			var cases, ids strings.Builder
			for matID, qty := range consumed.All() {
				cases.WriteString(" WHEN " + itoa(matID) + " THEN " + itoa(qty))
				if ids.Len() > 0 {
					ids.WriteByte(',')
				}
				ids.WriteString(itoa(matID))
			}
			if _, err := tx.Exec(ctx,
				"UPDATE user_items SET item_num = MAX(0, item_num - (CASE item_id"+cases.String()+
					" ELSE 0 END)) WHERE user_id='"+identity.UserID+
					"' AND item_id IN ("+ids.String()+");"); err != nil {
				return nil, err
			}

			// An exhausted stack is deleted rather than left at zero.
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_items WHERE user_id = $1 AND item_num <= 0;",
				identity.UserID); err != nil {
				return nil, err
			}
		}

		{
			sql := "INSERT INTO user_items (user_id, item_id, item_num) VALUES "
			first := true
			for itemID, qty := range produced.All() {
				if !first {
					sql += ","
				}
				first = false
				sql += "('" + identity.UserID + "'," + itoa(itemID) + "," + itoa(qty) + ")"
			}
			sql += " ON CONFLICT(user_id, item_id) DO UPDATE SET" +
				" item_num = item_num + excluded.item_num;"
			if _, err := tx.Exec(ctx, sql); err != nil {
				return nil, err
			}
		}

		if karmaSpent > 0 {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET karma = MAX(0, karma - $1) WHERE id = $2;",
				karmaSpent, identity.UserID); err != nil {
				return nil, err
			}
		}

		// PermitRecipe.craft_count follows the client's count.
		{
			sql := "INSERT INTO user_recipe_crafts (user_id, recipe_id, craft_count) VALUES "
			first := true
			for recipeID, count := range crafted.All() {
				if !first {
					sql += ","
				}
				first = false
				sql += "('" + identity.UserID + "'," + itoa(recipeID) + "," + itoa(count) + ")"
			}
			sql += " ON CONFLICT(user_id, recipe_id) DO UPDATE SET" +
				" craft_count = craft_count + excluded.craft_count;"
			if _, err := tx.Exec(ctx, sql); err != nil {
				return nil, err
			}
		}

		for recipeID, count := range crafted.All() {
			logInfo("ItemMix: crafted recipe " + itoa(recipeID) + " x" + itoa(count))
		}

		// DAILY TASK "CM": counted in crafted ITEMS.
		made := int32(0)
		for _, count := range crafted.All() {
			made += count
		}
		if err := gevents.AdvanceDailyTask(ctx, tx, identity, "CM", made, nil); err != nil {
			return nil, err
		}

		// Trophies 100250 (crafts), 100260 (materials), 100270 (spheres created).
		crafts, materials, spheres := int64(0), int64(0), int64(0)
		for _, count := range crafted.All() {
			crafts += int64(count)
		}
		for _, qty := range consumed.All() {
			materials += qty
		}
		itemMst := theCache().ItemMst()
		for itemID, qty := range produced.All() {
			for _, m := range itemMst {
				if int32(m.ID) == itemID {
					if int32(m.SphereType) != 0 {
						spheres += qty
					}
					break
				}
			}
		}
		if err := gme.BumpArchiveCounters(ctx, tx, identity, []gme.CounterDelta{
			{Column: "item_mix_cnt", Delta: crafts},
			{Column: "item_mix_elem_cnt", Delta: materials},
			{Column: "sphere_mix_cnt", Delta: spheres},
		}, true); err != nil {
			return nil, err
		}

		return result(handlers.Success("{}"))
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return *early, nil
}
