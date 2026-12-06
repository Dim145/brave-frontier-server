package gme

// Port of gme/common/RaidRequest.hpp (namespace gme::raid): a lenient reader of classic
// Raids request bodies. The body is read as a generic tree (glz::generic) and each key is
// taken as text, so that a missing or retyped group does not make the whole request fail.
//
// Generic reproduces glz::generic of glaze 6.5.1 (num_mode::f64) as glz::read_json fills
// it and glz::write_json writes it:
//   - reading: strict JSON (no comment, no trailing comma, no leading zero), numbers
//     as double (fast_float: round to nearest; overflow or underflow of a non-zero
//     mantissa = error), unescaped strings (raw control character, unknown escape or
//     lone surrogate = error), at most 256 nesting levels, text after the value ignored;
//   - a repeated key is read again INTO the existing value (std::map::operator[]): two
//     objects merge, an array reuses its elements, like glaze;
//   - writing: objects in key order (std::map, byte by byte), numbers in
//     glz::to_chars<double> format, strings escaped like to<JSON, std::string>.
// On any error, RaidRequest resets the root to null: glaze's error codes are therefore
// not reproduced.

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/util"
)

type genericKind uint8

const (
	genericNull genericKind = iota
	genericNumber
	genericString
	genericBool
	genericArray
	genericObject
)

// Generic is glz::generic, any JSON node.
type Generic struct {
	kind genericKind
	num  float64
	str  string
	b    bool
	arr  []*Generic
	obj  map[string]*Generic
	keys []string // keys of obj, sorted like std::map<std::string, …, std::less<>>
	// unsorted: a key that arrived out of order waits for sortedKeys to sort. Porting
	// bug fixed (P1): the sorted insertion of each key (slices.Insert) cost O(n) per
	// key, O(n²) per object, where std::map::operator[] costs O(log n); a 1 MiB body
	// with decreasing keys cost 1.7 s of CPU (50 ms here).
	unsorted bool
}

// sortedKeys returns the keys in std::map order, sorted only once when needed.
func (g *Generic) sortedKeys() []string {
	if g.unsorted {
		slices.Sort(g.keys)
		g.unsorted = false
	}
	return g.keys
}

// IsNull is is_null().
func (g *Generic) IsNull() bool { return g == nil || g.kind == genericNull }

// IsObject is is_object().
func (g *Generic) IsObject() bool { return g != nil && g.kind == genericObject }

// IsArray is is_array().
func (g *Generic) IsArray() bool { return g != nil && g.kind == genericArray }

// IsString is is_string().
func (g *Generic) IsString() bool { return g != nil && g.kind == genericString }

// IsNumber is is_number() (a double in num_mode::f64).
func (g *Generic) IsNumber() bool { return g != nil && g.kind == genericNumber }

// IsBool is holds<bool>().
func (g *Generic) IsBool() bool { return g != nil && g.kind == genericBool }

// Contains is contains(key), false for anything other than an object.
func (g *Generic) Contains(key string) bool {
	if !g.IsObject() {
		return false
	}
	_, ok := g.obj[key]
	return ok
}

// Get is the const [] operator, the element of a key. Like glaze: an object without the
// key throws std::runtime_error("Key not found."); another type, std::bad_variant_access.
func (g *Generic) Get(key string) *Generic {
	if !g.IsObject() {
		util.Throw("std::bad_variant_access", "std::get: wrong index for variant")
	}
	v, ok := g.obj[key]
	if !ok {
		util.Throw(util.RuntimeError, "Key not found.")
	}
	return v
}

// Str is get<std::string>() ("" for another type, where the C++ would throw).
func (g *Generic) Str() string {
	if !g.IsString() {
		return ""
	}
	return g.str
}

// Num is get<double>() (0 for another type).
func (g *Generic) Num() float64 {
	if !g.IsNumber() {
		return 0
	}
	return g.num
}

// Bool is get<bool>() (false for another type).
func (g *Generic) Bool() bool { return g.IsBool() && g.b }

// Elems is get_array(), the elements of an array (nil for another type).
func (g *Generic) Elems() []*Generic {
	if !g.IsArray() {
		return nil
	}
	return g.arr
}

// Keys returns the keys of an object, in std::map order.
func (g *Generic) Keys() []string {
	if !g.IsObject() {
		return nil
	}
	return g.sortedKeys()
}

// JSON is glz::write_json(*g), the node rewritten as compact JSON.
func (g *Generic) JSON() string { return string(g.appendJSON(nil)) }

// child is the non-const operator[](key) of an object: the element, created as null if
// missing.
func (g *Generic) child(key string) *Generic {
	if v, ok := g.obj[key]; ok {
		return v
	}
	v := &Generic{}
	g.obj[key] = v
	// P1: append at the end, deferred sort (sortedKeys); a new key is always absent
	// from keys (obj knows it otherwise).
	if n := len(g.keys); n > 0 && g.keys[n-1] > key {
		g.unsorted = true
	}
	g.keys = append(g.keys, key)
	return v
}

// ---------------------------------------------------------------------------
// RaidRequest

// RaidRequest is gme::raid::RaidRequest.
type RaidRequest struct {
	root Generic
}

// NewRaidRequest is RaidRequest(json). Unreadable JSON leaves a null root.
func NewRaidRequest(json string) *RaidRequest {
	r := &RaidRequest{}
	p := genericParser{data: json}
	if !p.value(&r.root) {
		r.root = Generic{}
	}
	return r
}

// Rows is rows(group), every object node of a group, whether the client sent a list or a
// single object.
func (r *RaidRequest) Rows(group string) []*Generic {
	var out []*Generic
	if !r.root.IsObject() || !r.root.Contains(group) {
		return out
	}
	value := r.root.obj[group]
	switch {
	case value.IsArray():
		for _, row := range value.arr {
			if row.IsObject() {
				out = append(out, row)
			}
		}
	case value.IsObject():
		out = append(out, value)
	}
	return out
}

// Node is node(group), the first node of a group, nil if none.
func (r *RaidRequest) Node(group string) *Generic {
	all := r.Rows(group)
	if len(all) == 0 {
		return nil
	}
	return all[0]
}

// Text is text(group, key), a key of the first node of a group as text ("" if none).
func (r *RaidRequest) Text(group, key string) string {
	return RaidRequestTextOf(r.Node(group), key)
}

// Raw is raw(group), the raw JSON of a group to send back as is ("" if none).
func (r *RaidRequest) Raw(group string) string {
	if !r.root.IsObject() || !r.root.Contains(group) {
		return ""
	}
	return r.root.obj[group].JSON()
}

// RaidRequestTextOf is RaidRequest::textOf(row, key), a key as text: the string, or
// std::to_string(static_cast<int64_t>(number)); "" otherwise.
func RaidRequestTextOf(row *Generic, key string) string {
	if row == nil || !row.IsObject() || !row.Contains(key) {
		return ""
	}
	value := row.obj[key]
	switch {
	case value.IsString():
		return value.str
	case value.IsNumber():
		return strconv.FormatInt(doubleToInt64(value.num), 10)
	}
	return ""
}

// RaidRequestNumberOf is RaidRequest::numberOf(row, key, fallback = 0), a key as an
// integer (std::strtoll in base 10); fallback if it is missing or does not start with a
// number.
func RaidRequestNumberOf(row *Generic, key string, fallback int64) int64 {
	value := RaidRequestTextOf(row, key)
	if value == "" {
		return fallback
	}
	parsed, ok := strtoll10(value)
	if !ok {
		return fallback
	}
	return parsed
}

// doubleToInt64 is static_cast<int64_t>(double) as the oracle (aarch64, FCVTZS) computes
// it: truncation, saturation at the bounds, NaN gives 0.
func doubleToInt64(f float64) int64 {
	switch {
	case math.IsNaN(f):
		return 0
	case f >= 9223372036854775807:
		return math.MaxInt64
	case f <= -9223372036854775808:
		return math.MinInt64
	}
	return int64(f)
}

// strtoll10 is std::strtoll(value.c_str(), &end, 10): the C string stops at the first
// NUL; leading whitespace, sign, digits; bounded to LLONG_MIN/LLONG_MAX; false if
// end == c_str() (no digit).
func strtoll10(s string) (int64, bool) {
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	i := 0
	for i < len(s) && util.IsSpace(s[i]) {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	start := i
	var u uint64
	over := false
	for i < len(s) && util.IsDigit(s[i]) {
		d := uint64(s[i] - '0')
		if !over && u > (math.MaxUint64-d)/10 {
			over = true
		} else if !over {
			u = u*10 + d
		}
		i++
	}
	if i == start {
		return 0, false
	}
	switch {
	case !neg && (over || u > math.MaxInt64):
		return math.MaxInt64, true
	case neg && (over || u > 1<<63):
		return math.MinInt64, true
	case neg:
		return -int64(u), true
	}
	return int64(u), true
}

// ---------------------------------------------------------------------------
// Reading (glz::read_json into a glz::generic).

// kMaxRecursiveDepth is glaze's max_recursive_depth_limit.
const kMaxRecursiveDepth = 256

type genericParser struct {
	data  string
	pos   int
	depth int
}

// cur returns the current byte; 0 at the end of the buffer (a NUL-terminated std::string,
// which glaze reads as an end).
func (p *genericParser) cur() byte {
	if p.pos < len(p.data) {
		return p.data[p.pos]
	}
	return 0
}

func (p *genericParser) skipWS() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

// value reads a value into v (auto-deduced variant): the alternative is kept if it is
// already the right one, replaced otherwise.
func (p *genericParser) value(v *Generic) bool {
	p.skipWS()
	switch c := p.cur(); c {
	case 0:
		return false
	case '{':
		if p.depth >= kMaxRecursiveDepth {
			return false
		}
		p.depth++
		p.pos++
		ok := p.object(v)
		p.depth--
		return ok
	case '[':
		if p.depth >= kMaxRecursiveDepth {
			return false
		}
		p.depth++
		p.pos++
		ok := p.array(v)
		p.depth--
		return ok
	case '"':
		s, ok := p.str()
		if !ok {
			return false
		}
		if v.kind != genericString {
			*v = Generic{kind: genericString}
		}
		v.str = s
		return true
	case 't', 'f':
		lit := "true"
		if c == 'f' {
			lit = "false"
		}
		if !strings.HasPrefix(p.data[p.pos:], lit) {
			return false
		}
		p.pos += len(lit)
		if v.kind != genericBool {
			*v = Generic{kind: genericBool}
		}
		v.b = c == 't'
		return true
	case 'n':
		if !strings.HasPrefix(p.data[p.pos:], "null") {
			return false
		}
		p.pos += 4
		*v = Generic{}
		return true
	default:
		f, ok := p.number()
		if !ok {
			return false
		}
		if v.kind != genericNumber {
			*v = Generic{kind: genericNumber}
		}
		v.num = f
		return true
	}
}

// object reads the members of an object, "{" already consumed.
func (p *genericParser) object(v *Generic) bool {
	if v.kind != genericObject {
		*v = Generic{kind: genericObject, obj: map[string]*Generic{}}
	}
	p.skipWS()
	if p.cur() == '}' {
		p.pos++
		return true
	}
	for {
		if p.cur() != '"' {
			return false
		}
		key, ok := p.str()
		if !ok {
			return false
		}
		p.skipWS()
		if p.cur() != ':' {
			return false
		}
		p.pos++
		if !p.value(v.child(key)) {
			return false
		}
		p.skipWS()
		switch p.cur() {
		case ',':
			p.pos++
			p.skipWS()
		case '}':
			p.pos++
			return true
		default:
			return false
		}
	}
}

// array reads the elements of an array, "[" already consumed: the existing elements are
// read again, the rest appended, the excess removed.
func (p *genericParser) array(v *Generic) bool {
	if v.kind != genericArray {
		*v = Generic{kind: genericArray}
	}
	p.skipWS()
	if p.cur() == ']' {
		p.pos++
		v.arr = v.arr[:0]
		return true
	}
	for i := 0; ; i++ {
		if i == len(v.arr) {
			v.arr = append(v.arr, &Generic{})
		}
		if !p.value(v.arr[i]) {
			return false
		}
		p.skipWS()
		switch p.cur() {
		case ',':
			p.pos++
			p.skipWS()
		case ']':
			p.pos++
			v.arr = v.arr[:i+1]
			return true
		default:
			return false
		}
	}
}

// str reads a string (from<JSON, std::string>), at the current opening quote.
func (p *genericParser) str() (string, bool) {
	p.pos++
	start := p.pos
	// The closing quote: the first one preceded by an even number of backslashes.
	end := -1
	for i := start; i < len(p.data); i++ {
		if p.data[i] != '"' {
			continue
		}
		bs := 0
		for j := i - 1; j >= start && p.data[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 0 {
			end = i
			break
		}
	}
	if end < 0 {
		return "", false
	}
	raw := p.data[start:end]
	p.pos = end + 1

	var out []byte
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < 0x20 {
			return "", false // raw control character
		}
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(raw) {
			return "", false
		}
		switch raw[i] {
		case '"', '\\', '/':
			out = append(out, raw[i])
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			cp, next, ok := unicodeEscape(raw, i+1)
			if !ok {
				return "", false
			}
			out = appendCodePoint(out, cp)
			i = next - 1
		default:
			return "", false
		}
	}
	return string(out), true
}

// unicodeEscape is handle_unicode_code_point, i follows "\u". A lone surrogate, or one
// followed by anything other than a low surrogate, is an error.
func unicodeEscape(raw string, i int) (uint32, int, bool) {
	high, ok := hex4(raw, i)
	if !ok {
		return 0, 0, false
	}
	i += 4
	if high&0xF800 != 0xD800 {
		return high, i, true
	}
	if high&0xFC00 != 0xD800 || i+6 > len(raw) || raw[i] != '\\' || raw[i+1] != 'u' {
		return 0, 0, false
	}
	low, ok := hex4(raw, i+2)
	if !ok || low&0xFC00 != 0xDC00 {
		return 0, 0, false
	}
	return (high&0x3FF)<<10 | (low & 0x3FF) + 0x10000, i + 6, true
}

func hex4(s string, i int) (uint32, bool) {
	if i+4 > len(s) {
		return 0, false
	}
	var v uint32
	for k := range 4 {
		c := s[i+k]
		var h uint32
		switch {
		case c >= '0' && c <= '9':
			h = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			h = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			h = uint32(c-'A') + 10
		default:
			return 0, false
		}
		v = v<<4 | h
	}
	return v, true
}

// appendCodePoint is code_point_to_utf8, without validation.
func appendCodePoint(b []byte, c uint32) []byte {
	switch {
	case c < 0x80:
		return append(b, byte(c))
	case c < 0x800:
		return append(b, 0xC0|byte(c>>6), 0x80|byte(c&0x3F))
	case c < 0x10000:
		return append(b, 0xE0|byte(c>>12), 0x80|byte(c>>6&0x3F), 0x80|byte(c&0x3F))
	}
	return append(b, 0xF0|byte(c>>18), 0x80|byte(c>>12&0x3F), 0x80|byte(c>>6&0x3F), 0x80|byte(c&0x3F))
}

// number reads a strict JSON number as a double (glz::from_chars / fast_float).
func (p *genericParser) number() (float64, bool) {
	at := func(i int) byte {
		if i < len(p.data) {
			return p.data[i]
		}
		return 0
	}
	start := p.pos
	i := start
	if at(i) == '-' {
		i++
	}
	startDigits := i
	for util.IsDigit(at(i)) {
		i++
	}
	nd := i - startDigits
	if nd == 0 || (at(startDigits) == '0' && nd > 1) {
		return 0, false
	}
	if at(i) == '.' {
		i++
		before := i
		for util.IsDigit(at(i)) {
			i++
		}
		if i == before {
			return 0, false
		}
	}
	mantEnd := i
	if c := at(i); c == 'e' || c == 'E' {
		loc := i
		i++
		if c := at(i); c == '-' || c == '+' {
			i++
		}
		if !util.IsDigit(at(i)) {
			i = loc
		} else {
			for util.IsDigit(at(i)) {
				i++
			}
		}
	}
	p.pos = i
	f, err := strconv.ParseFloat(p.data[start:i], 64)
	if err != nil {
		return 0, false // infinity
	}
	if f == 0 {
		for _, c := range []byte(p.data[startDigits:mantEnd]) {
			if c >= '1' && c <= '9' {
				return 0, false // underflow
			}
		}
	}
	return f, true
}

// ---------------------------------------------------------------------------
// Writing (glz::write_json of a glz::generic).

func (g *Generic) appendJSON(b []byte) []byte {
	if g == nil {
		return append(b, "null"...)
	}
	switch g.kind {
	case genericNumber:
		return appendGlazeDouble(b, g.num)
	case genericString:
		return appendGlazeString(b, g.str)
	case genericBool:
		if g.b {
			return append(b, "true"...)
		}
		return append(b, "false"...)
	case genericArray:
		b = append(b, '[')
		for i, e := range g.arr {
			if i > 0 {
				b = append(b, ',')
			}
			b = e.appendJSON(b)
		}
		return append(b, ']')
	case genericObject:
		b = append(b, '{')
		for i, k := range g.sortedKeys() {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendGlazeString(b, k)
			b = append(b, ':')
			b = g.obj[k].appendJSON(b)
		}
		return append(b, '}')
	}
	return append(b, "null"...)
}

// glazeEscape is glaze's char_escape_table.
var glazeEscape = func() (t [256][2]byte) {
	t['\b'] = [2]byte{'\\', 'b'}
	t['\t'] = [2]byte{'\\', 't'}
	t['\n'] = [2]byte{'\\', 'n'}
	t['\f'] = [2]byte{'\\', 'f'}
	t['\r'] = [2]byte{'\\', 'r'}
	t['"'] = [2]byte{'\\', '"'}
	t['\\'] = [2]byte{'\\', '\\'}
	return t
}()

// appendGlazeString is to<JSON, std::string> without escape_control_characters (the same
// as internal/packets): only ", \ and \b \f \n \r \t are escaped; any other control
// character is written as two NUL bytes in the 8-byte block loop, raw in the tail.
func appendGlazeString(b []byte, s string) []byte {
	needsEscape := func(c byte) bool { return c == '"' || c == '\\' || c < 0x20 }
	b = append(b, '"')
	i, n := 0, len(s)
	if n > 7 {
		for i < n-7 {
			j := -1
			for k := range 8 {
				if needsEscape(s[i+k]) {
					j = k
					break
				}
			}
			if j < 0 {
				b = append(b, s[i:i+8]...)
				i += 8
				continue
			}
			b = append(b, s[i:i+j]...)
			i += j
			e := glazeEscape[s[i]]
			b = append(b, e[0], e[1])
			i++
		}
	}
	for ; i < n; i++ {
		if e := glazeEscape[s[i]]; e[0] != 0 {
			b = append(b, e[0], e[1])
		} else {
			b = append(b, s[i])
		}
	}
	return append(b, '"')
}

// appendGlazeDouble is glz::to_chars(double) (dragonbox, minimal digits): fixed notation
// if -6 < decimal point position <= 21, without ".0" for an integer; otherwise
// "d.dddE±x" ("2E34" for a single digit); 0 and -0 give "0" and "-0", NaN and
// infinities "null".
func appendGlazeDouble(b []byte, x float64) []byte {
	if x == 0 {
		if math.Signbit(x) {
			b = append(b, '-')
		}
		return append(b, '0')
	}
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return append(b, "null"...)
	}
	if x < 0 {
		b = append(b, '-')
		x = -x
	}
	var tmp [32]byte
	s := strconv.AppendFloat(tmp[:0], x, 'e', -1, 64) // "d.ddde±XX", minimal digits
	ePos := strings.IndexByte(string(s), 'e')
	exp10, _ := strconv.Atoi(string(s[ePos+1:]))
	digits := []byte{s[0]}
	if ePos > 1 {
		digits = append(digits, s[2:ePos]...)
	}
	nd := len(digits)
	dot := exp10 + 1 // decimal point position relative to the first digit
	if -6 < dot && dot <= 21 {
		switch {
		case dot <= 0:
			b = append(b, '0', '.')
			for ; dot < 0; dot++ {
				b = append(b, '0')
			}
			return append(b, digits...)
		case nd <= dot:
			b = append(b, digits...)
			for ; nd < dot; nd++ {
				b = append(b, '0')
			}
			return b
		default:
			b = append(b, digits[:dot]...)
			b = append(b, '.')
			return append(b, digits[dot:]...)
		}
	}
	b = append(b, digits[0])
	if nd > 1 {
		b = append(b, '.')
		b = append(b, digits[1:]...)
	}
	b = append(b, 'E')
	if exp10 < 0 {
		b = append(b, '-')
		exp10 = -exp10
	}
	return strconv.AppendInt(b, int64(exp10), 10)
}
