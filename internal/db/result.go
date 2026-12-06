package db

// Results: drogon::orm::Result, Row and Field (Result.cc, Row.cc,
// Field.h/.cc, Sqlite3ResultImpl.cc). Each value is kept as text,
// as drogon receives it from stmtStep:
//
//	INTEGER -> std::to_string(int64)   "42", "-1"
//	REAL    -> std::to_string(double)  "1.500000" (six decimals)
//	TEXT    -> the text                 BLOB -> the bytes
//	NULL    -> absent
//
// The getters convert this text like as<T>():
//
//	String  as<std::string>  the text; NULL gives ""
//	Int32   as<int32_t>      std::stoi       ; NULL gives 0
//	Int64   as<int64_t>      std::stol       ; NULL gives 0
//	Uint32  as<uint32_t>     (unsigned) std::stoul
//	Uint64  as<uint64_t>     std::stoul (also as<size_t>)
//	Float64 as<double>       std::stod       ; Float32: std::stof
//	Bool    as<bool>         true if the text is one byte, "1" or "t"
//
// Examples, as in C++: as<int32_t> on a REAL 3.7 gives 3 ("3.700000");
// as<bool> on an INTEGER 2 gives false; as<std::string> on a REAL 0.1
// gives "0.100000"; as<uint32_t> on "-1" gives 4294967295.

// value is a read value (std::shared_ptr<std::string>, null for NULL).
type value struct {
	s    string
	null bool
}

// resultImpl is Sqlite3ResultImpl.
type resultImpl struct {
	rows         [][]value
	columnNames  []string       // in lower case
	columnIndex  map[string]int // columnNamesMap_: for equal names, the first column
	affectedRows int64
	insertID     int64
}

// Result is drogon::orm::Result. The zero value is an empty result.
type Result struct {
	impl *resultImpl
}

// Len is size(), the number of rows.
func (r Result) Len() int {
	if r.impl == nil {
		return 0
	}
	return len(r.impl.rows)
}

// Empty is empty().
func (r Result) Empty() bool { return r.Len() == 0 }

// AffectedRows is affectedRows(), that is sqlite3_changes() after a query
// that writes (0 after a read).
//
// As in C++: sqlite3_changes() counts the last INSERT, UPDATE or DELETE
// query of the connection: after a CREATE or an ALTER, it returns the count
// of the previous write.
func (r Result) AffectedRows() int64 {
	if r.impl == nil {
		return 0
	}
	return r.impl.affectedRows
}

// InsertID is insertId(), that is sqlite3_last_insert_rowid() after a query
// that writes (0 after a read).
//
// As in C++: after an ignored INSERT OR IGNORE or an UPDATE, it is the rowid
// of the last successful INSERT of the connection, whatever the table.
func (r Result) InsertID() int64 {
	if r.impl == nil {
		return 0
	}
	return r.impl.insertID
}

// Columns is columns(). As in C++: 0 when the result has no row.
func (r Result) Columns() int {
	if r.Len() == 0 {
		return 0
	}
	return len(r.impl.rows[0])
}

// ColumnName is columnName(i), in lower case.
func (r Result) ColumnName(i int) string { return r.impl.columnNames[i] }

// At is result[i]. Panics out of bounds (undefined behaviour in C++).
func (r Result) At(i int) Row {
	if i < 0 || i >= r.Len() {
		panic(&Error{Kind: KindRangeError, Msg: "Result index is out of range"})
	}
	return Row{res: r.impl, i: i}
}

// Front is front(), the first row.
func (r Result) Front() Row { return r.At(0) }

// Back is back(), the last row.
func (r Result) Back() Row { return r.At(r.Len() - 1) }

// Rows returns the rows, for "for (const auto& row : result)".
func (r Result) Rows() []Row {
	rows := make([]Row, r.Len())
	for i := range rows {
		rows[i] = Row{res: r.impl, i: i}
	}
	return rows
}

// Row is drogon::orm::Row, a row of a Result.
type Row struct {
	res *resultImpl
	i   int
}

// Len is size(), the number of columns.
func (r Row) Len() int { return len(r.res.rows[r.i]) }

// At is row[i], the column at index i. Panics out of bounds.
func (r Row) At(col int) Field {
	if col < 0 || col >= r.Len() {
		panic(&Error{Kind: KindRangeError, Msg: "Row index is out of range"})
	}
	return Field{res: r.res, row: r.i, col: col}
}

// Field is row["name"]. The name is compared in lower case; an unknown name
// panics with RangeError "there is no column named …".
func (r Row) Field(name string) Field {
	col, ok := r.res.columnIndex[asciiLower(name)]
	if !ok {
		panic(&Error{Kind: KindRangeError, Msg: "there is no column named " + name})
	}
	return Field{res: r.res, row: r.i, col: col}
}

// IsNull is row[name].isNull().
func (r Row) IsNull(name string) bool { return r.Field(name).IsNull() }

// String is row[name].as<std::string>().
func (r Row) String(name string) string { return r.Field(name).String() }

// Int32 is row[name].as<int32_t>().
func (r Row) Int32(name string) int32 { return r.Field(name).Int32() }

// Int64 is row[name].as<int64_t>().
func (r Row) Int64(name string) int64 { return r.Field(name).Int64() }

// Uint32 is row[name].as<uint32_t>().
func (r Row) Uint32(name string) uint32 { return r.Field(name).Uint32() }

// Uint64 is row[name].as<uint64_t>() or as<size_t>().
func (r Row) Uint64(name string) uint64 { return r.Field(name).Uint64() }

// Float64 is row[name].as<double>().
func (r Row) Float64(name string) float64 { return r.Field(name).Float64() }

// Float32 is row[name].as<float>().
func (r Row) Float32(name string) float32 { return r.Field(name).Float32() }

// Bool is row[name].as<bool>().
func (r Row) Bool(name string) bool { return r.Field(name).Bool() }

// Field is drogon::orm::Field, a value of a row.
type Field struct {
	res      *resultImpl
	row, col int
}

func (f Field) v() value { return f.res.rows[f.row][f.col] }

// Name is name(), the name of the column in lower case.
func (f Field) Name() string { return f.res.columnNames[f.col] }

// IsNull is isNull().
func (f Field) IsNull() bool { return f.v().null }

// Length is length(), the length of the text (0 for NULL).
func (f Field) Length() int { return len(f.v().s) }

// String is as<std::string>(), the text as is; NULL gives "".
func (f Field) String() string { return f.v().s }

// Int32 is as<int32_t>() (and as<int>()), that is std::stoi. Panics with
// *ConvError if the text does not start with a number or is out of int32 range.
func (f Field) Int32() int32 {
	v := f.v()
	if v.null {
		return 0
	}
	n, err := stoi(v.s)
	f.check(err)
	return n
}

// Int64 is as<int64_t>(), that is std::stol.
func (f Field) Int64() int64 {
	v := f.v()
	if v.null {
		return 0
	}
	n, err := stol(v.s)
	f.check(err)
	return n
}

// Uint32 is as<uint32_t>(), that is static_cast<unsigned int>(std::stoul): the
// values beyond 2^32-1 are truncated, "-1" gives 4294967295.
func (f Field) Uint32() uint32 {
	v := f.v()
	if v.null {
		return 0
	}
	n, err := stoul(v.s)
	f.check(err)
	return uint32(n)
}

// Uint64 is as<uint64_t>() and as<size_t>(), that is std::stoul.
func (f Field) Uint64() uint64 {
	v := f.v()
	if v.null {
		return 0
	}
	n, err := stoul(v.s)
	f.check(err)
	return n
}

// Float64 is as<double>(), that is std::stod.
func (f Field) Float64() float64 {
	v := f.v()
	if v.null {
		return 0
	}
	n, err := stod(v.s)
	f.check(err)
	return n
}

// Float32 is as<float>(), that is std::stof.
func (f Field) Float32() float32 {
	v := f.v()
	if v.null {
		return 0
	}
	n, err := stof(v.s)
	f.check(err)
	return n
}

// Bool is as<bool>(): true only for a one-byte text, "1" or "t".
// As in C++: an INTEGER 2 or -1, a REAL 1.0 ("1.000000") and "true"
// give false.
func (f Field) Bool() bool {
	s := f.v().s
	return len(s) == 1 && (s[0] == 't' || s[0] == '1')
}

func (f Field) check(err error) {
	if err != nil {
		ce := err.(*ConvError)
		ce.Column = f.Name()
		panic(ce)
	}
}

// FieldType lists the types that As and Front can read.
type FieldType interface {
	int32 | int64 | uint32 | uint64 | float32 | float64 | string | bool
}

// As is field.as<T>() for T chosen by the calling code.
func As[T FieldType](f Field) T {
	var out any
	switch any(*new(T)).(type) {
	case int32:
		out = f.Int32()
	case int64:
		out = f.Int64()
	case uint32:
		out = f.Uint32()
	case uint64:
		out = f.Uint64()
	case float32:
		out = f.Float32()
	case float64:
		out = f.Float64()
	case string:
		out = f.String()
	case bool:
		out = f.Bool()
	}
	return out.(T)
}
