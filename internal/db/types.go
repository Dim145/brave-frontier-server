package db

// Port of gimuserver/db/Types.h: cells (Lookup, LookupIn, Data) and
// InterfaceResult, used by DatabaseInterface and PacketInterfaceFor.

// Key is a column name.
type Key = string

// Keys are column names.
type Keys = []Key

// Value is a value to bind. In C++, a std::variant of int32_t, int64_t,
// uint32_t, uint64_t, std::string and bool; here any type accepted by Exec
// (same conversion). nil stands for std::monostate: no value.
type Value = any

// Values are values.
type Values = []Value

// Use is the role of a cell in the built query.
type Use int

const (
	UseLookup   Use = iota // predicate WHERE name = $n
	UseData                // column read, assigned or inserted
	UseLookupIn            // predicate WHERE name IN ($n, …), values in List
)

// Cell is a named column, its value and its role.
type Cell struct {
	Use   Use
	Name  Key
	Value Value  // nil: without a value (std::monostate)
	List  Values // only for UseLookupIn
}

// Cells are cells.
type Cells = []Cell

// Lookup is the predicate WHERE name = value.
func Lookup(name Key, value Value) Cell {
	return Cell{Use: UseLookup, Name: name, Value: value}
}

// LookupIn is the predicate WHERE name IN (…), one bound value per element. An
// empty list is rejected by DatabaseInterface (ErrEmptyInList).
func LookupIn[T any](name Key, values ...T) Cell {
	list := make(Values, len(values))
	for i, v := range values {
		list[i] = v
	}
	return Cell{Use: UseLookupIn, Name: name, List: list}
}

// Data is a data column. With a value, it is assigned or inserted
// (Data(name, value)); without a value, it is only read (Data(name)),
// like the two C++ overloads.
func Data(name Key, value ...Value) Cell {
	switch len(value) {
	case 0:
		return Cell{Use: UseData, Name: name}
	case 1:
		return Cell{Use: UseData, Name: name, Value: value[0]}
	}
	panic("db.Data: at most one value")
}

// InterfaceResult is the result of DatabaseInterface and PacketInterfaceFor.
// Affected counts the rows returned (read, insert) or modified.
type InterfaceResult[T any] struct {
	Data     T
	Affected int64 // size_t in C++
}

// NonEmpty is nonEmpty(): the data if at least one row is affected,
// otherwise ErrNoRows (std::runtime_error "Database operation affected no rows").
func (r InterfaceResult[T]) NonEmpty() (T, error) {
	if r.Affected == 0 {
		var zero T
		return zero, ErrNoRows
	}
	return r.Data, nil
}

// Front is InterfaceResult<Result>::front<F>(key), the column key of the
// first row, after NonEmpty. An impossible conversion panics, as
// as<F>() throws.
func Front[F FieldType](r InterfaceResult[Result], key Key) (F, error) {
	rows, err := r.NonEmpty()
	if err != nil {
		var zero F
		return zero, err
	}
	return As[F](rows.Front().Field(key)), nil
}
