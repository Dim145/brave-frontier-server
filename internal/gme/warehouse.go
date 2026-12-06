package gme

// Port of gme/common/Warehouse.cpp: the persistent rows of the item storage
// (user_warehouse_rows), reconciled with the aggregated quantities of user_items.

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// warehouseRow is struct Row of Warehouse.cpp.
type warehouseRow struct {
	id, item, count, favorite, order, unit, slot int64
}

// unitSlot is std::pair<int64_t,int64_t> (user_unit_id, slot), sorted like std::map.
type unitSlot struct{ unit, slot int64 }

func cmpUnitSlot(a, b unitSlot) int {
	if c := cmp.Compare(a.unit, b.unit); c != 0 {
		return c
	}
	return cmp.Compare(a.slot, b.slot)
}

// warehouseStock is struct Stock of reconcile.
type warehouseStock struct{ count, favorite, order int64 }

// maxStack is maxStack(item), ItemMst.max_stack (the first row of the id); UINT32_MAX when
// the item is missing or has no positive cap.
func maxStack(item int64) uint32 {
	for _, row := range theCache().ItemMst() {
		if int64(int32(row.ID)) == item {
			if row.MaxStack <= 0 {
				return math.MaxUint32
			}
			return uint32(int32(row.MaxStack))
		}
	}
	return math.MaxUint32
}

// reconcile is reconcile(database, identity). All callers hold a transaction. user_items
// is the aggregated quantity (equipped spheres excluded); the rows are its persistent
// presentation.
func reconcile(ctx context.Context, database db.Database, identity UserIdentity) error {
	stocks, err := database.Exec(ctx,
		"SELECT item_id,item_num,favorite_flg,disp_order FROM user_items WHERE user_id=$1;", identity.UserID)
	if err != nil {
		return err
	}
	// std::map<int64_t, Stock>: operator[] creates the entry, iteration follows the keys.
	totals := map[int64]*warehouseStock{}
	total := func(item int64) *warehouseStock {
		s, ok := totals[item]
		if !ok {
			s = &warehouseStock{}
			totals[item] = s
		}
		return s
	}
	for _, s := range stocks.Rows() {
		*total(s.Int64("item_id")) = warehouseStock{s.Int64("item_num"), s.Int64("favorite_flg"), s.Int64("disp_order")}
	}

	units, err := database.Exec(ctx,
		"SELECT user_unit_id,eqip_item_id,eqip_item_id2,eqip_item_frame_id,eqip_item_frame_id2"+
			" FROM user_units WHERE user_id=$1;", identity.UserID)
	if err != nil {
		return err
	}
	equipped := map[unitSlot]int64{}
	// What the frame of each slot says, and the row it must name.
	frames := map[unitSlot]int64{}
	wearing := map[unitSlot]int64{}
	for _, u := range units.Rows() {
		for slot := int64(1); slot <= 2; slot++ {
			where := unitSlot{u.Int64("user_unit_id"), slot}
			itemCol, frameCol := "eqip_item_id", "eqip_item_frame_id"
			if slot != 1 {
				itemCol, frameCol = "eqip_item_id2", "eqip_item_frame_id2"
			}
			item := u.Int64(itemCol)
			frames[where] = u.Int64(frameCol)
			if item > 0 {
				equipped[where] = item
			}
		}
	}

	rows := map[int64][]warehouseRow{}
	// LIVE ROWS ONLY (predicate of the partial index warehouse_live_rows).
	saved, err := database.Exec(ctx,
		"SELECT * FROM user_warehouse_rows WHERE user_id=$1 AND (item_num>0 OR equip_unit_id!=0)"+
			" ORDER BY instance_id;", identity.UserID)
	if err != nil {
		return err
	}
	for _, s := range saved.Rows() {
		r := warehouseRow{s.Int64("instance_id"), s.Int64("item_id"), s.Int64("item_num"),
			s.Int64("favorite_flg"), s.Int64("disp_order"),
			s.Int64("equip_unit_id"), s.Int64("equip_slot")}
		total(r.item) // try_emplace
		if r.unit != 0 {
			key := unitSlot{r.unit, r.slot}
			if it, ok := equipped[key]; ok && it == r.item {
				wearing[key] = r.id
				delete(equipped, key)
			} else {
				// An old per-kind operation returned or deleted the unit: the copy keeps its
				// identity and its lock.
				r.unit, r.slot = 0, 0
				if _, err := database.Exec(ctx,
					"UPDATE user_warehouse_rows SET equip_unit_id=0,equip_slot=0 WHERE instance_id=$1;", r.id); err != nil {
					return err
				}
			}
		}
		rows[r.item] = append(rows[r.item], r)
	}

	// Old saves keep equipped spheres only on the units: each one gets its row
	// with a zero quantity, without touching the stock.
	for _, where := range slices.SortedFunc(maps.Keys(equipped), cmpUnitSlot) {
		item := equipped[where]
		added, err := database.Exec(ctx,
			"INSERT INTO user_warehouse_rows(user_id,item_id,item_num,favorite_flg,equip_unit_id,equip_slot)"+
				" VALUES ($1,$2,0,$3,$4,$5) RETURNING instance_id;",
			identity.UserID, item, total(item).favorite, where.unit, where.slot)
		if err != nil {
			return err
		}
		wearing[where] = added.At(0).Int64("instance_id")
		rows[item] = append(rows[item], warehouseRow{added.At(0).Int64("instance_id"), item, 0,
			total(item).favorite, 0, where.unit, where.slot})
	}

	// THE FRAME OF AN EQUIPPED SLOT NAMES THE ROW OF ITS COPY, an empty slot says 0.
	// -1 (no second slot) is never touched.
	for _, where := range slices.SortedFunc(maps.Keys(frames), cmpUnitSlot) {
		frame := frames[where]
		if frame < 0 {
			continue
		}
		want := wearing[where] // 0 without an equipped copy
		if frame == want {
			continue
		}
		sql := "UPDATE user_units SET eqip_item_frame_id=$1 WHERE user_id=$2 AND user_unit_id=$3;"
		if where.slot != 1 {
			sql = "UPDATE user_units SET eqip_item_frame_id2=$1 WHERE user_id=$2 AND user_unit_id=$3;"
		}
		if _, err := database.Exec(ctx, sql, want, identity.UserID, where.unit); err != nil {
			return err
		}
	}

	for _, item := range slices.Sorted(maps.Keys(totals)) {
		stock := totals[item]
		if stock.count < 0 || stock.count > math.MaxUint32 {
			return runtimeError("Warehouse quantity outside wire range")
		}
		copies := rows[item]
		limit := int64(maxStack(item))
		have := int64(0)
		first := true
		importedLockedSplit := false
		for i := range copies {
			r := &copies[i]
			if r.unit != 0 {
				continue
			}
			if r.count > limit {
				importedLockedSplit = importedLockedSplit || r.favorite != 0
				r.count = limit
				if _, err := database.Exec(ctx,
					"UPDATE user_warehouse_rows SET item_num=$1 WHERE instance_id=$2;", r.count, r.id); err != nil {
					return err
				}
			}
			have += r.count
			first = false
		}
		switch {
		case have > stock.count:
			// Keep the locked rows and the oldest identities.
			ordered := slices.Clone(copies)
			util.Sort(ordered, func(a, b warehouseRow) bool {
				if a.favorite != b.favorite {
					return a.favorite < b.favorite
				}
				return a.id > b.id
			})
			for _, r := range ordered {
				if r.unit != 0 || have <= stock.count {
					continue
				}
				take := min(r.count, have-stock.count)
				if take == 0 {
					continue
				}
				if _, err := database.Exec(ctx,
					"UPDATE user_warehouse_rows SET item_num=item_num-$1 WHERE instance_id=$2;", take, r.id); err != nil {
					return err
				}
				have -= take
			}
		case have < stock.count:
			// Fill up started stacks; never recycle the id of a depleted sphere.
			for _, r := range copies {
				if r.unit != 0 || r.count <= 0 || r.count >= limit || have == stock.count {
					continue
				}
				add := min(limit-r.count, stock.count-have)
				if _, err := database.Exec(ctx,
					"UPDATE user_warehouse_rows SET item_num=item_num+$1 WHERE instance_id=$2;", add, r.id); err != nil {
					return err
				}
				have += add
			}
			for have < stock.count {
				add := min(limit, stock.count-have)
				// A lock imported on the whole kind covers the copies of its first split
				// only.
				favorite := int64(0)
				switch {
				case importedLockedSplit:
					favorite = 1
				case first:
					favorite = stock.favorite
				}
				if _, err := database.Exec(ctx,
					"INSERT INTO user_warehouse_rows(user_id,item_id,item_num,favorite_flg,disp_order)"+
						" VALUES ($1,$2,$3,$4,$5);", identity.UserID, item, add, favorite, stock.order); err != nil {
					return err
				}
				have += add
			}
		}
	}
	return nil
}

// withTransaction is the pattern of Warehouse.cpp, "dynamic_pointer_cast<Transaction>
// (database), otherwise gme::newTransaction", then try { fn } catch (...) { rollback();
// throw; }. A transaction opened here is committed at the end (destruction of the
// shared_ptr); a received transaction is left to its owner.
func withTransaction(ctx context.Context, database db.Database, fn func(tx *db.Tx) error) (err error) {
	tx, isTx := database.(*db.Tx)
	if !isTx {
		if tx, err = NewTransaction(ctx, database); err != nil {
			return err
		}
		defer tx.Release()
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()
	if err = fn(tx); err != nil {
		_ = tx.Rollback()
	}
	return err
}

// SyncWarehouse is syncWarehouse(database, identity), to call with the current
// transaction during inventory changes.
func SyncWarehouse(ctx context.Context, database db.Database, identity UserIdentity) error {
	return withTransaction(ctx, database, func(tx *db.Tx) error {
		return reconcile(ctx, tx, identity)
	})
}

// ReleaseWarehouseSphere is releaseWarehouseSphere(database, identity, unitId, slot); the
// copy equipped in this slot returns to the item storage (quantity 1).
func ReleaseWarehouseSphere(ctx context.Context, database db.Database, identity UserIdentity, unitID uint32, slot int32) error {
	_, err := database.Exec(ctx,
		"UPDATE user_warehouse_rows SET item_num=1,equip_unit_id=0,equip_slot=0"+
			" WHERE user_id=$1 AND equip_unit_id=$2 AND equip_slot=$3;", identity.UserID, unitID, slot)
	return err
}

// WarehousePlaceholderItem is warehousePlaceholderItem(wireId), the item that a temporary
// id of the client designates (INT_MAX - itemId); false otherwise.
func WarehousePlaceholderItem(wireID uint32) (int64, bool) {
	if wireID == 0 || wireID > uint32(math.MaxInt32) {
		return 0, false
	}
	item := int64(math.MaxInt32) - int64(wireID)
	if item <= 0 {
		return 0, false
	}
	for _, row := range theCache().ItemMst() {
		if int64(int32(row.ID)) == item {
			return item, true
		}
	}
	return 0, false
}

// UnseenWarehouseRows is unseenWarehouseRows(database, identity, itemId), the rows of a
// kind created since the last list sent (user_info.warehouse_seen_id), from oldest to
// newest.
func UnseenWarehouseRows(ctx context.Context, database db.Database, identity UserIdentity, itemID int64) ([]UnseenWarehouseRow, error) {
	rows, err := database.Exec(ctx,
		"SELECT instance_id,item_num,favorite_flg,equip_unit_id FROM user_warehouse_rows"+
			" WHERE user_id=$1 AND item_id=$2 AND instance_id >"+
			" (SELECT COALESCE(MAX(warehouse_seen_id),0) FROM user_info WHERE id=$1)"+
			" ORDER BY instance_id;", identity.UserID, itemID)
	if err != nil {
		return nil, err
	}
	result := make([]UnseenWarehouseRow, 0, rows.Len())
	for _, r := range rows.Rows() {
		result = append(result, UnseenWarehouseRow{
			InstanceID:  r.Int64("instance_id"),
			Count:       r.Int64("item_num"),
			Favorite:    r.Int64("favorite_flg") != 0,
			EquipUnitID: r.Int64("equip_unit_id"),
		})
	}
	return result, nil
}

// LoadWarehouseSnapshot is loadWarehouseSnapshot(database, identity); it reconciles then
// reads the item storage (live rows), advances user_info.warehouse_seen_id to the newest
// row and returns the item dictionary (every item ever owned, sorted).
func LoadWarehouseSnapshot(ctx context.Context, database db.Database, identity UserIdentity) (WarehouseSnapshot, error) {
	var result WarehouseSnapshot
	err := withTransaction(ctx, database, func(tx *db.Tx) error {
		if err := reconcile(ctx, tx, identity); err != nil {
			return err
		}
		rows, err := tx.Exec(ctx,
			"SELECT * FROM user_warehouse_rows WHERE user_id=$1 AND (item_num>0 OR equip_unit_id!=0)"+
				" ORDER BY instance_id;", identity.UserID)
		if err != nil {
			return err
		}
		// The mark: the newest row of any kind.
		newest, err := tx.Exec(ctx,
			"SELECT MAX(instance_id) AS newest FROM user_warehouse_rows WHERE user_id=$1;", identity.UserID)
		if err != nil {
			return err
		}
		if !newest.Empty() && !newest.At(0).IsNull("newest") {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET warehouse_seen_id=MAX(COALESCE(warehouse_seen_id,0),$1) WHERE id=$2;",
				newest.At(0).Int64("newest"), identity.UserID); err != nil {
				return err
			}
		}
		// Every item ever owned, spent copies included (std::set<uint32_t>).
		var dictionary util.SortedSet[uint32]
		held, err := tx.Exec(ctx,
			"SELECT DISTINCT item_id FROM user_warehouse_rows WHERE user_id=$1;", identity.UserID)
		if err != nil {
			return err
		}
		for _, r := range held.Rows() {
			dictionary.Insert(r.Uint32("item_id"))
		}
		for _, r := range rows.Rows() {
			item := r.Uint32("item_id")
			var row packets.UserWarehouseInfo
			row.InstanceID = packets.U32Str(r.Uint32("instance_id"))
			// AN EQUIPPED COPY GOES OUT AT 1 (stored at 0: user_items excludes it).
			row.ItemID = packets.U32Str(item)
			if r.Int64("equip_unit_id") != 0 {
				row.ItemNum = 1
			} else {
				row.ItemNum = packets.U32Str(r.Uint32("item_num"))
			}
			row.DispOrder = packets.I32Str(int32(r.Uint32("disp_order")))
			result.Warehouse = append(result.Warehouse, row)
			if r.Int32("favorite_flg") != 0 {
				result.Favorites = append(result.Favorites, packets.ItemFavorite{InstanceID: row.InstanceID, Favorite: 1})
			}
		}
		for _, item := range dictionary.Values() {
			result.Dictionary = append(result.Dictionary, packets.UserItemDictionaryInfo{ItemID: packets.U32Str(item)})
		}
		return nil
	})
	if err != nil {
		return WarehouseSnapshot{}, err
	}
	return result, nil
}
