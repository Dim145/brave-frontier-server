package db

import (
	"context"
	"errors"
	"testing"
)

// The SQL built by DatabaseInterface is the C++ one, to the character.
func TestDatabaseInterface(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	mustExec(t, d, "CREATE TABLE t (user_id TEXT NOT NULL, item_id INTEGER NOT NULL, item_num INTEGER NOT NULL DEFAULT 1, flag INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (user_id, item_id));")
	var last string
	d.onExec = func(q string) { last = q }
	expect := func(want string) {
		t.Helper()
		if last != want {
			t.Errorf("SQL:\n  %s\nexpected:\n  %s", last, want)
		}
	}
	di := DatabaseInterface

	ins, err := di.Insert(ctx, d, "t", Data("user_id", "u1"), Data("item_id", 10), Data("item_num", uint32(3)), Lookup("ignored", 1))
	expect("INSERT OR IGNORE INTO t (user_id, item_id, item_num) VALUES ($1, $2, $3) RETURNING *;")
	if err != nil || ins.Affected != 1 || ins.Data.Front().Int32("item_num") != 3 || ins.Data.Front().Int32("flag") != 0 {
		t.Fatalf("Insert: %v %+v", err, ins)
	}
	// Row already there: ignored, nothing returned, affectedRows() = 0.
	ins, err = di.Insert(ctx, d, "t", Data("user_id", "u1"), Data("item_id", 10))
	if err != nil || ins.Affected != 0 || !ins.Data.Empty() {
		t.Errorf("ignored Insert: %v %+v", err, ins)
	}
	if _, err := ins.NonEmpty(); err != ErrNoRows || err.Error() != "Database operation affected no rows" {
		t.Errorf("NonEmpty: %v", err)
	}
	mustExec(t, d, "INSERT INTO t (user_id, item_id, item_num) VALUES ('u1', 11, 4), ('u2', 10, 9);")

	rd, err := di.Read(ctx, d, "t", Data("item_id"), Data("item_num"), Lookup("user_id", "u1"), LookupIn("item_id", 10, 11))
	expect("SELECT item_id, item_num FROM t WHERE user_id = $1 AND item_id IN ($2, $3);")
	if err != nil || rd.Affected != 2 {
		t.Fatalf("Read: %v %+v", err, rd)
	}
	if n, err := Front[uint32](rd, "item_num"); err != nil || n != 3 {
		t.Errorf("Front: %d %v", n, err)
	}
	ids := []int32{10}
	if _, err := di.Read(ctx, d, "t", Data("item_id"), LookupIn("item_id", ids...)); err != nil {
		t.Fatal(err)
	}
	expect("SELECT item_id FROM t WHERE item_id IN ($1);")
	if rd, _ := di.Read(ctx, d, "t", Data("user_id")); rd.Affected != 3 {
		t.Errorf("read of the whole table: %d", rd.Affected)
	}
	expect("SELECT user_id FROM t;")

	up, err := di.Update(ctx, d, "t", Data("item_num", 5), Data("flag", true), Lookup("user_id", "u1"), Lookup("item_id", 10))
	expect("UPDATE t SET item_num = $1, flag = $2 WHERE user_id = $3 AND item_id = $4;")
	if err != nil || up.Affected != 1 {
		t.Errorf("Update: %v %+v", err, up)
	}

	us, err := di.Upsert(ctx, d, "t", Cells{Data("user_id", "u1"), Data("item_id", 10), Data("item_num", 2), Data("flag", 0)},
		Keys{"user_id", "item_id"}, Keys{"item_num"})
	expect("INSERT INTO t (user_id, item_id, item_num, flag) VALUES ($1, $2, $3, $4) ON CONFLICT(user_id, item_id) DO UPDATE SET item_num = item_num + excluded.item_num, flag = excluded.flag;")
	if err != nil || us.Affected != 1 {
		t.Errorf("Upsert: %v %+v", err, us)
	}
	if n := mustExec(t, d, "SELECT item_num FROM t WHERE user_id = 'u1' AND item_id = 10;").Front().Int32("item_num"); n != 7 {
		t.Errorf("accumulated item_num = %d, expected 7", n)
	}
	if _, err := di.Upsert(ctx, d, "t", Cells{Data("user_id", "u1"), Data("item_id", 10)}, Keys{"user_id", "item_id"}, nil); err != nil {
		t.Fatal(err)
	}
	expect("INSERT INTO t (user_id, item_id) VALUES ($1, $2) ON CONFLICT(user_id, item_id) DO NOTHING;")

	rm, err := di.Remove(ctx, d, "t", Lookup("user_id", "u1"), LookupIn("item_id", 10, 11), Data("ignored", 1))
	expect("DELETE FROM t WHERE user_id = $1 AND item_id IN ($2, $3);")
	if err != nil || rm.Affected != 2 {
		t.Errorf("Remove: %v %+v", err, rm)
	}

	// Rejected calls, before any query.
	last = ""
	refused := []struct {
		name string
		call func() error
		want error
	}{
		{"no column", func() error { _, err := di.Read(ctx, d, "t", Lookup("user_id", "u2")); return err }, ErrInvalidCall},
		{"no table", func() error { _, err := di.Update(ctx, d, "", Data("flag", 1)); return err }, ErrInvalidCall},
		{"no database", func() error { _, err := di.Read(ctx, (*DB)(nil), "t", Data("flag")); return err }, ErrInvalidCall},
		{"remove without predicate", func() error { _, err := di.Remove(ctx, d, "t", Data("flag", 1)); return err }, ErrInvalidCall},
		{"empty IN", func() error { _, err := di.Read(ctx, d, "t", Data("flag"), LookupIn[int32]("item_id")); return err }, ErrEmptyInList},
		{"upsert without conflict", func() error { _, err := di.Upsert(ctx, d, "t", Cells{Data("flag", 1)}, nil, nil); return err }, ErrUpsertWithoutConflict},
	}
	for _, c := range refused {
		if err := c.call(); err != c.want {
			t.Errorf("%s: %v, expected %v", c.name, err, c.want)
		}
	}
	if last != "" {
		t.Errorf("statement run by a rejected call: %s", last)
	}
}

// Identical to the C++: a cell without a value makes binding fail, but the query
// is still sent with the parameters already bound (destructor of the SqlBinder).
func TestDatabaseInterfaceValueLessCell(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	mustExec(t, d, "CREATE TABLE t (k TEXT, a INTEGER, b INTEGER);")
	mustExec(t, d, "INSERT INTO t VALUES ('x', 1, 1);")
	var ran []string
	d.onExec = func(q string) { ran = append(ran, q) }
	// SET a = 9, b = NULL (not bound) WHERE k = NULL (not bound): no row.
	_, err := DatabaseInterface.Update(ctx, d, "t", Data("a", 9), Data("b"), Lookup("k", "x"))
	if err != ErrValueLessCell {
		t.Fatalf("error: %v", err)
	}
	if len(ran) != 1 || ran[0] != "UPDATE t SET a = $1, b = $2 WHERE k = $3;" {
		t.Errorf("statement run: %v", ran)
	}
	// In a transaction, the partial query that fails rolls it back.
	mustExec(t, d, "CREATE TABLE n (k TEXT NOT NULL, v INTEGER NOT NULL);")
	mustExec(t, d, "INSERT INTO n VALUES ('x', 1);")
	tx, _ := d.Begin(ctx)
	defer tx.Release()
	// UPDATE n SET k = $1, v = $2; with v not bound: NOT NULL rejected.
	if _, err := DatabaseInterface.Update(ctx, tx, "n", Data("k", "y"), Data("v")); err != ErrValueLessCell {
		t.Fatalf("error: %v", err)
	}
	if !tx.Done() {
		t.Error("the transaction should have been rolled back")
	}
	var e *Error
	if _, err := tx.Exec(ctx, "SELECT 1;"); !errors.As(err, &e) || e.Kind != KindTransactionRollback {
		t.Errorf("next query: %v", err)
	}
}
