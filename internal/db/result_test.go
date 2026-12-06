package db

import (
	"errors"
	"testing"
)

// as<T>() on the values SQLite returns, as drogon keeps them as
// text.
func TestFieldConversions(t *testing.T) {
	d := openTest(t)
	mustExec(t, d, "CREATE TABLE v (k TEXT PRIMARY KEY, x);")
	mustExec(t, d, `INSERT INTO v VALUES
		('i42', 42), ('i1', 1), ('i0', 0), ('i2', 2), ('ineg', -1), ('ibig', 5000000000),
		('r15', 1.5), ('r37', 3.7), ('rlong', 0.1234567), ('r1', 1.0), ('rhuge', 1e20), ('rneg', -0.5),
		('t12abc', '12abc'), ('tabc', 'abc'), ('tt', 't'), ('ttrue', 'true'), ('tsp', '  7'), ('tempty', ''),
		('tneg', '-1'), ('blob', x'00ff'), ('null', NULL);`)
	get := func(k string) Field {
		return mustExec(t, d, "SELECT x AS X FROM v WHERE k = $1;", k).Front().Field("x")
	}

	strings := map[string]string{
		"i42": "42", "ineg": "-1", "r15": "1.500000", "rlong": "0.123457", "r1": "1.000000",
		"rhuge": "100000000000000000000.000000", "rneg": "-0.500000", "blob": "\x00\xff", "null": "",
	}
	for k, want := range strings {
		if got := get(k).String(); got != want {
			t.Errorf("as<std::string>(%s) = %q, expected %q", k, got, want)
		}
	}

	int32s := map[string]int32{"i42": 42, "r37": 3, "rneg": 0, "t12abc": 12, "tsp": 7, "tneg": -1, "null": 0}
	for k, want := range int32s {
		if got := get(k).Int32(); got != want {
			t.Errorf("as<int32_t>(%s) = %d, expected %d", k, got, want)
		}
	}
	if got := get("ibig").Int64(); got != 5000000000 {
		t.Errorf("as<int64_t>(ibig) = %d", got)
	}
	uint32s := map[string]uint32{"ineg": 4294967295, "ibig": 705032704, "tneg": 4294967295, "i42": 42}
	for k, want := range uint32s {
		if got := get(k).Uint32(); got != want {
			t.Errorf("as<uint32_t>(%s) = %d, expected %d", k, got, want)
		}
	}
	if got := get("ineg").Uint64(); got != 18446744073709551615 {
		t.Errorf("as<uint64_t>(ineg) = %d", got)
	}
	floats := map[string]float64{"r15": 1.5, "rlong": 0.123457, "i42": 42, "t12abc": 12, "null": 0}
	for k, want := range floats {
		if got := get(k).Float64(); got != want {
			t.Errorf("as<double>(%s) = %v, expected %v", k, got, want)
		}
	}
	bools := map[string]bool{"i1": true, "i0": false, "i2": false, "ineg": false, "r1": false, "tt": true, "ttrue": false, "null": false}
	for k, want := range bools {
		if got := get(k).Bool(); got != want {
			t.Errorf("as<bool>(%s) = %v, expected %v", k, got, want)
		}
	}
	if !get("null").IsNull() || get("i0").IsNull() {
		t.Error("isNull")
	}

	// Exceptions: std::invalid_argument / std::out_of_range.
	throws := []struct {
		k        string
		read     func(Field)
		fn       string
		outRange bool
	}{
		{"tabc", func(f Field) { f.Int32() }, "stoi", false},
		{"tempty", func(f Field) { f.Int64() }, "stol", false},
		{"blob", func(f Field) { f.Uint32() }, "stoul", false},
		{"ibig", func(f Field) { f.Int32() }, "stoi", true},
		{"rhuge", func(f Field) { f.Int64() }, "stol", true},
		{"tabc", func(f Field) { f.Float64() }, "stod", false},
	}
	for _, c := range throws {
		err := func() (err error) {
			defer Recover(&err)
			c.read(get(c.k))
			return nil
		}()
		var ce *ConvError
		if !errors.As(err, &ce) || ce.Func != c.fn || ce.OutOfRange != c.outRange || ce.Error() != c.fn || ce.Column != "x" {
			t.Errorf("%s/%s: %#v", c.k, c.fn, err)
		}
	}
}

func TestColumnNames(t *testing.T) {
	d := openTest(t)
	res := mustExec(t, d, "SELECT 1 AS Foo, 2 AS a, 3 AS A, 4 AS b;")
	row := res.Front()
	if res.ColumnName(0) != "foo" || row.At(0).Name() != "foo" {
		t.Errorf("lower-case name: %q", res.ColumnName(0))
	}
	if row.Int32("FOO") != 1 || row.Int32("foo") != 1 {
		t.Error("case-insensitive lookup")
	}
	// For equal names, the first column wins (columnNamesMap_.insert).
	if row.Int32("a") != 2 {
		t.Errorf("duplicate column: %d", row.Int32("a"))
	}
	if row.Len() != 4 || res.Columns() != 4 || row.At(3).Int32() != 4 {
		t.Error("access by index")
	}
	err := func() (err error) {
		defer Recover(&err)
		row.Int32("zz")
		return nil
	}()
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindRangeError || e.Error() != "there is no column named zz" {
		t.Errorf("unknown column: %v", err)
	}
	if empty := mustExec(t, d, "SELECT 1 AS x WHERE 0;"); empty.Columns() != 0 || !empty.Empty() {
		t.Error("columns() of an empty result")
	}
}

func TestAs(t *testing.T) {
	d := openTest(t)
	row := mustExec(t, d, "SELECT 7 AS n, 'x' AS s, 1 AS b;").Front()
	if As[int32](row.Field("n")) != 7 || As[uint64](row.Field("n")) != 7 || As[string](row.Field("s")) != "x" || !As[bool](row.Field("b")) {
		t.Error("As")
	}
}
