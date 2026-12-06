package config

// Json::Value (jsoncpp 1.9) reduced to what the C++ server reads in config.json: operator[],
// get(key, default), isMember, as*(), iteration. Impossible conversions return the error
// jsoncpp would throw (Json::LogicError), and the text is read the way drogon reads it
// (default CharReaderBuilder: comments and trailing commas allowed, repeated key: the last
// one wins).

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ValueType is Json::ValueType.
type ValueType int

const (
	NullValue ValueType = iota
	IntValue
	UintValue
	RealValue
	StringValue
	BooleanValue
	ArrayValue
	ObjectValue
)

// Value is a Json::Value. The zero value is null (nullSingleton).
type Value struct {
	kind ValueType
	i    int64
	u    uint64
	f    float64
	s    string
	b    bool
	arr  []Value
	obj  map[string]Value
	keys []string // sorted keys (std::map<CZString, Value>)
}

// LogicError is Json::LogicError (JSON_FAIL_MESSAGE).
type LogicError struct{ Msg string }

func (e *LogicError) Error() string { return e.Msg }

func logicError(msg string) error { return &LogicError{Msg: msg} }

// Constructors, for the defaults of Get and the tests.

// Null returns Json::Value().
func Null() Value { return Value{} }

// Int returns Json::Value(Int64).
func Int(v int64) Value { return Value{kind: IntValue, i: v} }

// Uint returns Json::Value(UInt64).
func Uint(v uint64) Value { return Value{kind: UintValue, u: v} }

// Real returns Json::Value(double).
func Real(v float64) Value { return Value{kind: RealValue, f: v} }

// String returns Json::Value(const char*).
func String(v string) Value { return Value{kind: StringValue, s: v} }

// Bool returns Json::Value(bool).
func Bool(v bool) Value { return Value{kind: BooleanValue, b: v} }

// Type is Value::type().
func (v Value) Type() ValueType { return v.kind }

// IsNull, IsObject, IsArray, IsString: the jsoncpp predicates.
func (v Value) IsNull() bool   { return v.kind == NullValue }
func (v Value) IsObject() bool { return v.kind == ObjectValue }
func (v Value) IsArray() bool  { return v.kind == ArrayValue }
func (v Value) IsString() bool { return v.kind == StringValue }

// Size is Value::size(): elements of an array, members of an object, 0 otherwise.
func (v Value) Size() int {
	switch v.kind {
	case ArrayValue:
		return len(v.arr)
	case ObjectValue:
		return len(v.keys)
	}
	return 0
}

// find is Value::find: null or object only.
func (v Value) find(key string) (Value, bool, error) {
	switch v.kind {
	case NullValue:
		return Value{}, false, nil
	case ObjectValue:
		m, ok := v.obj[key]
		return m, ok, nil
	}
	return Value{}, false, logicError("in Json::Value::find(begin, end): requires objectValue or nullValue")
}

// Index is operator[](key) const: the member, or the null value if it is missing.
// On a value that is neither null nor an object, jsoncpp throws an error.
func (v Value) Index(key string) (Value, error) {
	if v.kind != NullValue && v.kind != ObjectValue {
		return Value{}, logicError("in Json::Value::operator[](char const*)const: requires objectValue")
	}
	m, _, _ := v.find(key)
	return m, nil
}

// Member is Index without error: the null value when v is not an object.
func (v Value) Member(key string) Value {
	m, _ := v.Index(key)
	return m
}

// Get is get(key, default): the member if it exists (even null), otherwise the default.
func (v Value) Get(key string, def Value) (Value, error) {
	m, ok, err := v.find(key)
	if err != nil {
		return Value{}, err
	}
	if !ok {
		return def, nil
	}
	return m, nil
}

// IsMember is isMember(key).
func (v Value) IsMember(key string) (bool, error) {
	_, ok, err := v.find(key)
	return ok, err
}

// Elems returns what `for (const auto& x : v)` iterates over: the elements of an array, the
// values of an object (key order), nothing otherwise.
func (v Value) Elems() []Value {
	switch v.kind {
	case ArrayValue:
		return v.arr
	case ObjectValue:
		out := make([]Value, len(v.keys))
		for i, k := range v.keys {
			out[i] = v.obj[k]
		}
		return out
	}
	return nil
}

// Keys returns getMemberNames() (key order).
func (v Value) Keys() []string {
	if v.kind != ObjectValue {
		return nil
	}
	return slices.Clone(v.keys)
}

// AsString is asString().
func (v Value) AsString() (string, error) {
	switch v.kind {
	case NullValue:
		return "", nil
	case StringValue:
		return v.s, nil
	case BooleanValue:
		if v.b {
			return "true", nil
		}
		return "false", nil
	case IntValue:
		return strconv.FormatInt(v.i, 10), nil
	case UintValue:
		return strconv.FormatUint(v.u, 10), nil
	case RealValue:
		return realToString(v.f), nil
	}
	return "", logicError("Type is not convertible to string")
}

// realToString is jsoncpp's valueToString(double): 17 significant digits (%.17g), ".0" added
// to a whole number.
func realToString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "null"
	case math.IsInf(f, 1):
		return "1e+9999"
	case math.IsInf(f, -1):
		return "-1e+9999"
	}
	s := strconv.FormatFloat(f, 'g', 17, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

// AsBool is asBool().
func (v Value) AsBool() (bool, error) {
	switch v.kind {
	case BooleanValue:
		return v.b, nil
	case NullValue:
		return false, nil
	case IntValue:
		return v.i != 0, nil
	case UintValue:
		return v.u != 0, nil
	case RealValue:
		return v.f != 0 && !math.IsNaN(v.f), nil
	}
	return false, logicError("Value is not convertible to bool.")
}

// AsInt is asInt() (Int: 32 bits).
func (v Value) AsInt() (int32, error) {
	switch v.kind {
	case IntValue:
		if v.i < math.MinInt32 || v.i > math.MaxInt32 {
			return 0, logicError("LargestInt out of Int range")
		}
		return int32(v.i), nil
	case UintValue:
		if v.u > math.MaxInt32 {
			return 0, logicError("LargestUInt out of Int range")
		}
		return int32(v.u), nil
	case RealValue:
		if !(v.f >= math.MinInt32 && v.f <= math.MaxInt32) {
			return 0, logicError("double out of Int range")
		}
		return int32(v.f), nil
	case NullValue:
		return 0, nil
	case BooleanValue:
		if v.b {
			return 1, nil
		}
		return 0, nil
	}
	return 0, logicError("Value is not convertible to Int.")
}

// AsUInt is asUInt() (UInt: 32 bits).
func (v Value) AsUInt() (uint32, error) {
	switch v.kind {
	case IntValue:
		if v.i < 0 || v.i > math.MaxUint32 {
			return 0, logicError("LargestInt out of UInt range")
		}
		return uint32(v.i), nil
	case UintValue:
		if v.u > math.MaxUint32 {
			return 0, logicError("LargestUInt out of UInt range")
		}
		return uint32(v.u), nil
	case RealValue:
		if !(v.f >= 0 && v.f <= math.MaxUint32) {
			return 0, logicError("double out of UInt range")
		}
		return uint32(v.f), nil
	case NullValue:
		return 0, nil
	case BooleanValue:
		if v.b {
			return 1, nil
		}
		return 0, nil
	}
	return 0, logicError("Value is not convertible to UInt.")
}

// AsCString is asCString(): a string only.
func (v Value) AsCString() (string, error) {
	if v.kind != StringValue {
		return "", logicError("in Json::Value::asCString(): requires stringValue")
	}
	return v.s, nil
}

// ---------------------------------------------------------------------------
// Reading (Json::CharReaderBuilder, default settings)

// ParseError is a syntax error of the configuration file.
type ParseError struct {
	Line, Col int
	Msg       string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("* Line %d, Column %d\n  %s", e.Line, e.Col, e.Msg)
}

// Parse reads a JSON text the way drogon reads config.json (jsoncpp, default settings of
// CharReaderBuilder): // and /* */ comments, trailing commas, UTF-8 BOM skipped, any root,
// text after the root ignored.
func Parse(data []byte) (Value, error) {
	p := &parser{data: data}
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		p.pos = 3
	}
	v, err := p.value(0)
	if err != nil {
		return Value{}, err
	}
	return v, nil
}

type parser struct {
	data []byte
	pos  int
}

const stackLimit = 1000

func (p *parser) errorf(format string, args ...any) error {
	line, col := 1, 1
	for i := 0; i < p.pos && i < len(p.data); i++ {
		if p.data[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return &ParseError{Line: line, Col: col, Msg: fmt.Sprintf(format, args...)}
}

// skip skips whitespace and comments.
func (p *parser) skip() error {
	for p.pos < len(p.data) {
		switch c := p.data[p.pos]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			p.pos++
		case c == '/' && p.pos+1 < len(p.data) && p.data[p.pos+1] == '/':
			for p.pos < len(p.data) && p.data[p.pos] != '\n' && p.data[p.pos] != '\r' {
				p.pos++
			}
		case c == '/' && p.pos+1 < len(p.data) && p.data[p.pos+1] == '*':
			end := strings.Index(string(p.data[p.pos+2:]), "*/")
			if end < 0 {
				return p.errorf("Missing '*/' to close comment")
			}
			p.pos += 2 + end + 2
		default:
			return nil
		}
	}
	return nil
}

func (p *parser) value(depth int) (Value, error) {
	if depth > stackLimit {
		return Value{}, p.errorf("Exceeded stackLimit in readValue().")
	}
	if err := p.skip(); err != nil {
		return Value{}, err
	}
	if p.pos >= len(p.data) {
		return Value{}, p.errorf("Syntax error: value, object or array expected.")
	}
	switch c := p.data[p.pos]; {
	case c == '{':
		return p.object(depth)
	case c == '[':
		return p.array(depth)
	case c == '"':
		s, err := p.str()
		if err != nil {
			return Value{}, err
		}
		return String(s), nil
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	case p.lit("true"):
		return Bool(true), nil
	case p.lit("false"):
		return Bool(false), nil
	case p.lit("null"):
		return Null(), nil
	}
	return Value{}, p.errorf("Syntax error: value, object or array expected.")
}

func (p *parser) lit(s string) bool {
	if strings.HasPrefix(string(p.data[p.pos:min(len(p.data), p.pos+len(s))]), s) {
		p.pos += len(s)
		return true
	}
	return false
}

func (p *parser) object(depth int) (Value, error) {
	p.pos++ // {
	v := Value{kind: ObjectValue, obj: map[string]Value{}}
	for {
		if err := p.skip(); err != nil {
			return Value{}, err
		}
		if p.pos < len(p.data) && p.data[p.pos] == '}' {
			p.pos++
			return v, nil
		}
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return Value{}, p.errorf("Missing '}' or object member name")
		}
		key, err := p.str()
		if err != nil {
			return Value{}, err
		}
		if err := p.skip(); err != nil {
			return Value{}, err
		}
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return Value{}, p.errorf("Missing ':' after object member name")
		}
		p.pos++
		m, err := p.value(depth + 1)
		if err != nil {
			return Value{}, err
		}
		if _, dup := v.obj[key]; !dup {
			i, _ := slices.BinarySearch(v.keys, key)
			v.keys = slices.Insert(v.keys, i, key)
		}
		v.obj[key] = m
		if err := p.skip(); err != nil {
			return Value{}, err
		}
		if p.pos >= len(p.data) {
			return Value{}, p.errorf("Missing ',' or '}' in object declaration")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return v, nil
		default:
			return Value{}, p.errorf("Missing ',' or '}' in object declaration")
		}
	}
}

func (p *parser) array(depth int) (Value, error) {
	p.pos++ // [
	v := Value{kind: ArrayValue}
	for {
		if err := p.skip(); err != nil {
			return Value{}, err
		}
		if p.pos < len(p.data) && p.data[p.pos] == ']' {
			p.pos++
			return v, nil
		}
		e, err := p.value(depth + 1)
		if err != nil {
			return Value{}, err
		}
		v.arr = append(v.arr, e)
		if err := p.skip(); err != nil {
			return Value{}, err
		}
		if p.pos >= len(p.data) {
			return Value{}, p.errorf("Missing ',' or ']' in array declaration")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return v, nil
		default:
			return Value{}, p.errorf("Missing ',' or ']' in array declaration")
		}
	}
}

func (p *parser) str() (string, error) {
	p.pos++ // "
	var b strings.Builder
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		p.pos++
		switch c {
		case '"':
			return b.String(), nil
		case '\\':
			if p.pos >= len(p.data) {
				return "", p.errorf("Empty escape sequence in string")
			}
			e := p.data[p.pos]
			p.pos++
			switch e {
			case '"', '\\', '/':
				b.WriteByte(e)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				r, err := p.unicode()
				if err != nil {
					return "", err
				}
				b.WriteRune(r)
			default:
				return "", p.errorf("Bad escape sequence in string")
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", p.errorf("Missing '\"' at the end of string")
}

func (p *parser) hex4() (rune, error) {
	if p.pos+4 > len(p.data) {
		return 0, p.errorf("Bad unicode escape sequence in string: four digits expected.")
	}
	n, err := strconv.ParseUint(string(p.data[p.pos:p.pos+4]), 16, 32)
	if err != nil {
		return 0, p.errorf("Bad unicode escape sequence in string: hexadecimal digit expected.")
	}
	p.pos += 4
	return rune(n), nil
}

func (p *parser) unicode() (rune, error) {
	r, err := p.hex4()
	if err != nil {
		return 0, err
	}
	if r >= 0xD800 && r <= 0xDBFF {
		if p.pos+2 > len(p.data) || p.data[p.pos] != '\\' || p.data[p.pos+1] != 'u' {
			return 0, p.errorf("additional six characters expected to parse unicode surrogate pair.")
		}
		p.pos += 2
		lo, err := p.hex4()
		if err != nil {
			return 0, err
		}
		if lo < 0xDC00 || lo > 0xDFFF {
			return 0, p.errorf("expecting another \\u token to begin the second half of a unicode surrogate pair")
		}
		r = 0x10000 + ((r & 0x3FF) << 10) + (lo & 0x3FF)
	}
	if !utf8.ValidRune(r) {
		return utf8.RuneError, nil
	}
	return r, nil
}

// number reads a number like OurReader::readNumber/decodeNumber: integer (Int if
// <= INT64_MAX, UInt beyond), double otherwise or on overflow.
func (p *parser) number() (Value, error) {
	start := p.pos
	if p.data[p.pos] == '-' {
		p.pos++
	}
	digits := func() {
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	digits()
	isDouble := false
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		isDouble = true
		p.pos++
		digits()
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		isDouble = true
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		digits()
	}
	tok := string(p.data[start:p.pos])
	if !isDouble {
		neg := strings.HasPrefix(tok, "-")
		mag, err := strconv.ParseUint(strings.TrimPrefix(tok, "-"), 10, 64)
		if err == nil {
			switch {
			case neg && mag <= 1<<63:
				return Int(-int64(mag)), nil
			case !neg && mag <= math.MaxInt64:
				return Int(int64(mag)), nil
			case !neg:
				return Uint(mag), nil
			}
		}
	}
	f, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
			return Value{}, p.errorf("'%s' is not a number.", tok)
		}
	}
	return Real(f), nil
}
