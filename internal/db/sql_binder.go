package db

// Conversion of Go arguments as drogon::orm::internal::SqlBinder::operator<<
// does it for SQLite (SqlBinder.h, SqlBinder.cc). The format depends on the
// size of the C++ type (sizeof), then Sqlite3Connection reads the value as
// char, short, int32_t or int64_t:
//
//	bool, int8, uint8   -> sqlite3_bind_int   (char)
//	int16, uint16       -> sqlite3_bind_int   (short: uint16 reinterpreted)
//	int32, uint32       -> sqlite3_bind_int   (int32_t: uint32 reinterpreted)
//	int64, uint64, int  -> sqlite3_bind_int64 (uint64 reinterpreted)
//	float32, float64    -> sqlite3_bind_double
//	string              -> sqlite3_bind_text  (cut at the first NUL byte)
//	[]byte              -> sqlite3_bind_blob  (empty: NULL)
//	nil, nil pointer    -> sqlite3_bind_null  (std::nullptr_t, empty std::optional)
//
// Named types follow their underlying type; a non-nil pointer is
// bound as the pointed value (std::optional). Any other type is rejected:
// in C++ it would not compile.

import (
	"fmt"
	"reflect"
)

// bindValues converts the arguments of a query.
func bindValues(args []any) ([]param, error) {
	if len(args) == 0 {
		return nil, nil
	}
	params := make([]param, len(args))
	for i, a := range args {
		p, err := bindValue(a)
		if err != nil {
			return nil, fmt.Errorf("db: argument %d: %w", i+1, err)
		}
		params[i] = p
	}
	return params, nil
}

// bindValue converts one argument.
func bindValue(v any) (param, error) {
	switch x := v.(type) {
	case nil:
		return param{format: sqlite3TypeNull}, nil
	case bool:
		if x {
			return param{format: sqlite3TypeChar, i: 1}, nil
		}
		return param{format: sqlite3TypeChar}, nil
	case int8:
		return param{format: sqlite3TypeChar, i: int64(x)}, nil
	case uint8:
		// As in C++: read as char, signed on x86-64 and unsigned on arm64;
		// we keep the value, as on arm64 (no query binds a byte).
		return param{format: sqlite3TypeChar, i: int64(x)}, nil
	case int16:
		return param{format: sqlite3TypeShort, i: int64(x)}, nil
	case uint16:
		return param{format: sqlite3TypeShort, i: int64(int16(x))}, nil
	case int32:
		return param{format: sqlite3TypeInt, i: int64(x)}, nil
	case uint32:
		// As in C++: sqlite3_bind_int(*(int32_t*)); 4294967295 becomes -1.
		return param{format: sqlite3TypeInt, i: int64(int32(x))}, nil
	case int64:
		return param{format: sqlite3TypeInt64, i: x}, nil
	case uint64:
		return param{format: sqlite3TypeInt64, i: int64(x)}, nil
	case int:
		return param{format: sqlite3TypeInt64, i: int64(x)}, nil
	case uint:
		return param{format: sqlite3TypeInt64, i: int64(x)}, nil
	case float32:
		return param{format: sqlite3TypeDouble, f: float64(x)}, nil
	case float64:
		return param{format: sqlite3TypeDouble, f: x}, nil
	case string:
		return param{format: sqlite3TypeText, b: x}, nil
	case []byte:
		return param{format: sqlite3TypeBlob, b: string(x)}, nil
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer:
		if rv.IsNil() {
			return param{format: sqlite3TypeNull}, nil
		}
		return bindValue(rv.Elem().Interface())
	case reflect.Bool:
		return bindValue(rv.Bool())
	case reflect.Int8:
		return bindValue(int8(rv.Int()))
	case reflect.Int16:
		return bindValue(int16(rv.Int()))
	case reflect.Int32:
		return bindValue(int32(rv.Int()))
	case reflect.Int64, reflect.Int:
		return bindValue(rv.Int())
	case reflect.Uint8:
		return bindValue(uint8(rv.Uint()))
	case reflect.Uint16:
		return bindValue(uint16(rv.Uint()))
	case reflect.Uint32:
		return bindValue(uint32(rv.Uint()))
	case reflect.Uint64, reflect.Uint, reflect.Uintptr:
		return bindValue(rv.Uint())
	case reflect.Float32:
		return bindValue(float32(rv.Float()))
	case reflect.Float64:
		return bindValue(rv.Float())
	case reflect.String:
		return bindValue(rv.String())
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return bindValue(rv.Bytes())
		}
	}
	return param{}, fmt.Errorf("unsupported type: %T", v)
}
