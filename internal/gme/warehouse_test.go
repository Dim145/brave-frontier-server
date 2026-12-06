package gme

import (
	"errors"
	"slices"
	"testing"

	"bfserver/internal/util"
)

func TestWarehouseReconcile(t *testing.T) {
	useCache(t, nil) // without ItemMst: no stack cap (UINT32_MAX)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)

	type row struct{ id, item, num, fav, unit, slot int64 }
	read := func() []row {
		var out []row
		for _, r := range exec(t, d, "SELECT instance_id, item_id, item_num, favorite_flg, equip_unit_id, equip_slot"+
			" FROM user_warehouse_rows WHERE user_id = 'U1' ORDER BY instance_id;").Rows() {
			out = append(out, row{r.Int64("instance_id"), r.Int64("item_id"), r.Int64("item_num"),
				r.Int64("favorite_flg"), r.Int64("equip_unit_id"), r.Int64("equip_slot")})
		}
		return out
	}
	frame := func(unit int64, col string) int64 {
		return exec(t, d, "SELECT "+col+" FROM user_units WHERE user_unit_id = $1;", unit).At(0).Int64(col)
	}

	// A stack of 3 without a row (locked, order 7); a sphere equipped by unit 42 (slot 1)
	// without a row; frame 2 of 42 says 5 (old save), that of 43 says -1.
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num, favorite_flg, disp_order) VALUES ('U1', 500, 3, 1, 7);")
	exec(t, d, "INSERT INTO user_units (user_unit_id, user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec,"+
		" eqip_item_id, eqip_item_frame_id, eqip_item_frame_id2) VALUES (42, 'U1', 10011, 1, 1, 1, 1, 1, 600, 0, 5),"+
		" (43, 'U1', 10011, 1, 1, 1, 1, 1, 0, 0, -1);")
	if err := SyncWarehouse(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	// The equipped copy gets its row first (quantity 0), then the stack is split.
	if got, want := read(), []row{{1, 600, 0, 0, 42, 1}, {2, 500, 3, 1, 0, 0}}; !slices.Equal(got, want) {
		t.Fatalf("rows = %+v, expected %+v", got, want)
	}
	if frame(42, "eqip_item_frame_id") != 1 || frame(42, "eqip_item_frame_id2") != 0 {
		t.Error("the frame of a filled slot names its row; an empty slot says 0")
	}
	if frame(43, "eqip_item_frame_id2") != -1 {
		t.Error("-1 (no second slot) must never be touched")
	}

	// The stock drops to 2 while the rows show 5: the newest unlocked row first, then the
	// locked one.
	exec(t, d, "INSERT INTO user_warehouse_rows (user_id, item_id, item_num) VALUES ('U1', 500, 2);") // id 3
	exec(t, d, "UPDATE user_items SET item_num = 2 WHERE item_id = 500;")
	if err := SyncWarehouse(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	if got, want := read(), []row{{1, 600, 0, 0, 42, 1}, {2, 500, 2, 1, 0, 0}, {3, 500, 0, 0, 0, 0}}; !slices.Equal(got, want) {
		t.Fatalf("after reduction = %+v, expected %+v", got, want)
	}

	// The sphere is returned before the unit is deleted: the equipped row goes back to 1.
	if n, err := ReturnEquippedSpheres(ctx, d, id, "42,,43"); err != nil || n != 1 {
		t.Fatalf("ReturnEquippedSpheres = %d, %v", n, err)
	}
	if got := read()[0]; got != (row{1, 600, 1, 0, 0, 0}) {
		t.Errorf("returned row = %+v", got)
	}
	if n := exec(t, d, "SELECT item_num FROM user_items WHERE item_id = 600;").At(0).Int64("item_num"); n != 1 {
		t.Errorf("user_items(600) = %d", n)
	}
	if _, err := ReturnEquippedSpheres(ctx, d, id, "x"); err == nil {
		t.Error("invalid list: std::stoull must throw")
	}
	exec(t, d, "DELETE FROM user_units WHERE user_unit_id = 42;")

	// The snapshot: live rows, warehouse_seen_id mark (the newest row of any kind), sorted
	// dictionary, locks.
	snap, err := LoadWarehouseSnapshot(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Warehouse) != 2 || snap.Warehouse[0].InstanceID != 1 || snap.Warehouse[1].ItemNum != 2 ||
		snap.Warehouse[1].DispOrder != 7 || len(snap.Favorites) != 1 || snap.Favorites[0].InstanceID != 2 ||
		len(snap.Dictionary) != 2 || snap.Dictionary[0].ItemID != 500 || snap.Dictionary[1].ItemID != 600 {
		t.Errorf("snapshot = %+v", snap)
	}
	if seen := exec(t, d, "SELECT warehouse_seen_id FROM user_info WHERE id = 'U1';").At(0).Int64("warehouse_seen_id"); seen != 3 {
		t.Errorf("warehouse_seen_id = %d", seen)
	}
	exec(t, d, "INSERT INTO user_warehouse_rows (user_id, item_id, item_num) VALUES ('U1', 500, 0), ('U1', 500, 4);")
	unseen, err := UnseenWarehouseRows(ctx, d, id, 500)
	if err != nil || len(unseen) != 2 || unseen[0].InstanceID != 4 || unseen[1].Count != 4 {
		t.Errorf("UnseenWarehouseRows = %+v, %v", unseen, err)
	}

	// A quantity outside the wire range rolls back and throws std::runtime_error.
	exec(t, d, "UPDATE user_items SET item_num = -1 WHERE item_id = 500;")
	err = SyncWarehouse(ctx, d, id)
	var ex *util.Exception
	if !errors.As(err, &ex) || ex.What != "Warehouse quantity outside wire range" {
		t.Errorf("negative quantity: %v", err)
	}
}

// Inside a received transaction, an error rolls back the caller's transaction.
func TestWarehouseJoinsCallerTransaction(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('U1', 500, -5);")
	tx, err := NewTransaction(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	exec(t, tx, "UPDATE user_info SET zel = 77 WHERE id = 'U1';")
	if err := SyncWarehouse(ctx, tx, id); err == nil {
		t.Fatal("expected error")
	}
	if !tx.Done() {
		t.Error("the caller's transaction must be rolled back")
	}
	if zel := exec(t, d, "SELECT zel FROM user_info WHERE id = 'U1';").At(0).Int64("zel"); zel != 0 {
		t.Errorf("zel = %d, the caller's write should have been rolled back", zel)
	}
}

func TestWarehouseMaxStack(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	// A capped item: the stack is split into rows of max_stack.
	var item int32
	var limit int32
	for _, m := range theCache().ItemMst() {
		if m.MaxStack > 1 && m.MaxStack < 1000 {
			item, limit = int32(m.ID), int32(m.MaxStack)
			break
		}
	}
	if item == 0 {
		t.Skip("no capped item")
	}
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('U1', $1, $2);", item, 2*limit+1)
	if err := SyncWarehouse(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	rows := exec(t, d, "SELECT item_num FROM user_warehouse_rows WHERE item_id = $1 ORDER BY instance_id;", item)
	if rows.Len() != 3 || rows.At(0).Int32("item_num") != limit || rows.At(2).Int32("item_num") != 1 {
		t.Errorf("splitting %d (cap %d): %d rows", 2*limit+1, limit, rows.Len())
	}
}

func TestWarehousePlaceholderItem(t *testing.T) {
	useOracle(t)
	// INT_MAX - 10100 designates item 10100; a real or unknown id designates nothing.
	if item, ok := WarehousePlaceholderItem(2147483647 - 10100); !ok || item != 10100 {
		t.Errorf("INT_MAX-10100 = %d, %v", item, ok)
	}
	for _, wire := range []uint32{0, 5, 2147483647, 2147483648, 4294967295} {
		if _, ok := WarehousePlaceholderItem(wire); ok {
			t.Errorf("%d: false expected", wire)
		}
	}
}
