// Package packets holds the game packets generated from the KDL schemas of joppe2001
// (*_gen.go files, see cmd/genpackets) and the hand-written shared code (this file):
// scalar types and JSON reading/writing identical to glaze 6.5.1 as the C++ server uses
// it (packets/all.hpp, archive/archive.hpp).
//
// Writing: Marshal reproduces glz::write_json (default options: empty std::optional
// members omitted, compact JSON, glaze escaping).
// Reading: Unmarshal reproduces glz::read<glz::opts{.error_on_unknown_keys = false}>
// (the form of almost every handler); UnmarshalStrict reproduces glz::read_json
// (unknown key = error). On an error, the fields read before the error stay filled, as
// in C++ where the handler logs the error and carries on.
package packets

//go:generate go run ../../cmd/genpackets -in ../../upstream/bf-private-server/server/packet-generator/assets/all.kdl,../../upstream/bf-private-server/server/packet-generator/assets/archive.kdl -out .
//go:generate go run ../../cmd/genpackets -test -in testdata/vectors.kdl -out .

import (
	"bytes"
	"math"
	"math/bits"
	"sort"
	"strconv"
	"time"
)

// Packet is implemented by every generated type (and the scalar types of this file): it
// is written and read as glaze would.
type Packet interface {
	appendJSON(b []byte) []byte
	decodeJSON(d *decoder)
}

// Marshal writes p like glz::write_json. Glaze writing cannot fail for these types: no
// error to return.
func Marshal(p Packet) []byte { return p.appendJSON(nil) }

// AppendJSON appends the encoding of p to b.
func AppendJSON(b []byte, p Packet) []byte { return p.appendJSON(b) }

// Unmarshal reads data into p like glz::read<glz::opts{.error_on_unknown_keys = false}>:
// unknown keys ignored, missing keys left as they are, content after the value ignored.
// p should usually be a zero value (the C++ starts from Req{}).
func Unmarshal(data []byte, p Packet) error { return UnmarshalWith(data, p, Options{}) }

// UnmarshalStrict reads data into p like glz::read_json (default options: an unknown key
// is an error).
func UnmarshalStrict(data []byte, p Packet) error {
	return UnmarshalWith(data, p, Options{ErrorOnUnknownKeys: true})
}

// Options carries the glaze reading options the C++ server uses.
//   - Options{}: glz::opts{.error_on_unknown_keys = false} (handlers);
//   - Options{ErrorOnUnknownKeys: true}: glz::read_json, glz::opts{};
//   - all three true: kStrictOpts (forge/ArchiveOverlay.hpp) and kOverlayOpts
//     (archive/MissionOverlay.cpp), which validate the overlay files.
type Options struct {
	ErrorOnUnknownKeys bool // error_on_unknown_keys: unknown key = unknown_key
	// ErrorOnMissingKeys: error_on_missing_keys, each object must contain all its
	// non-"nullable" members (missing_key); optional fields (pointers omitted when
	// writing) may be missing, optional [T]::size(1) may not.
	ErrorOnMissingKeys bool
	// ValidateTrailingWhitespace: only whitespace may follow the value (syntax_error
	// otherwise).
	ValidateTrailingWhitespace bool
}

// UnmarshalWith reads data into p with the given glaze options.
func UnmarshalWith(data []byte, p Packet, o Options) error {
	if len(data) == 0 {
		return &Error{Code: "no_read_input"}
	}
	d := &decoder{data: data, strict: o.ErrorOnUnknownKeys, missingKeys: o.ErrorOnMissingKeys}
	d.skipWS()
	p.decodeJSON(d)
	if d.err == nil && o.ValidateTrailingWhitespace && d.pos < len(d.data) {
		d.skipWS()
		if d.pos != len(d.data) {
			d.fail(errSyntax)
		}
	}
	if d.err != nil {
		return d.err
	}
	return nil
}

// Ptr returns a pointer to a copy of v (optional fields).
func Ptr[T any](v T) *T { return &v }

// New returns a zero value of the named type (KDL name, e.g. "HomeInfoResp").
func New(name string) (Packet, bool) {
	f, ok := registry[name]
	if !ok {
		return nil, false
	}
	return f(), true
}

// TypeNames returns the KDL names of all the generated structures, sorted.
func TypeNames() []string {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Error is a reading error; Code carries the name of glz::error_code.
type Error struct {
	Code   string
	Offset int // position in the input
}

func (e *Error) Error() string {
	return "packets: " + e.Code + " (octet " + strconv.Itoa(e.Offset) + ")"
}

// Error codes (names of glz::error_code).
const (
	errUnexpectedEnd        = "unexpected_end"
	errExpectedBrace        = "expected_brace"
	errExpectedBracket      = "expected_bracket"
	errExpectedQuote        = "expected_quote"
	errExpectedComma        = "expected_comma"
	errExpectedColon        = "expected_colon"
	errExpectedTrueOrFalse  = "expected_true_or_false"
	errParseNumber          = "parse_number_failure"
	errSyntax               = "syntax_error"
	errUnknownKey           = "unknown_key"
	errInvalidEscape        = "invalid_escape"
	errUnicodeEscape        = "unicode_escape_conversion_failure"
	errExceededStaticArray  = "exceeded_static_array_size"
	errInvalidVariantString = "invalid_variant_string"
	errMissingKey           = "missing_key"
)

// ---------------------------------------------------------------------------
// Scalar types. The name follows the KDL form: I32Str = "i32::str".

// I32Str is KDL "i32::str", an integer written between quotes (glz::quoted_num): "12".
type I32Str int32

// U32Str is KDL "u32::str", an unsigned integer between quotes.
type U32Str uint32

// I64Str is KDL "i64::str", a 64-bit integer between quotes.
type I64Str int64

// U64Str is KDL "u64::str". Identical to the C++: written WITHOUT quotes (bare number),
// because get_glz_mapper (packet-generator) only maps glz::quoted_num to i32, u32, i64
// and f32.
type U64Str uint64

// F32Str is KDL "f32::str", a float between quotes, formatted like glaze ("1.5").
type F32Str float32

// I32Int is KDL "i32::int", a bare number.
type I32Int int32

// U32Int is KDL "u32::int", a bare number.
type U32Int uint32

// I64Int is KDL "i64::int", a bare number.
type I64Int int64

// U64Int is KDL "u64::int", a bare number.
type U64Int uint64

// F32Int is KDL "f32::int", a bare float formatted like glaze (1.5, 1.0E10, null for NaN).
type F32Int float32

// BoolInt is KDL "bool::int", written 1 or 0 (glz::bools_as_numbers); only 1 and 0 are
// accepted when reading.
type BoolInt bool

// BoolStr is KDL "bool::str", written "1" or "0" (pkg::glaze::bool_as_string); only the
// strings "1" and "0" are accepted when reading.
type BoolStr bool

// Datetime is KDL "datetime", pkg::chrono_time (time_point<system_clock, milliseconds>)
// written "YYYY-MM-DD HH:MM:SS" (UTC, seconds rounded down). The value is in
// milliseconds since the Unix epoch: zero is 1970-01-01 00:00:00, as in C++.
// When reading, "0000-00-00 00:00:00" gives the epoch (pkg::string_to_chrono).
type Datetime int64

// DatetimeUnix is KDL "datetime-unix" (and "datetime-unix::str", whose modifier the Rust
// generator ignores): Unix seconds written as a bare unsigned number
// (pkg::glaze::datetime_unix). The value is in milliseconds since the Unix epoch.
type DatetimeUnix int64

// DatetimeOf converts a time.Time (millisecond precision, like pkg::chrono_time).
func DatetimeOf(t time.Time) Datetime { return Datetime(t.UnixMilli()) }

// Time returns the instant (UTC).
func (v Datetime) Time() time.Time { return time.UnixMilli(int64(v)).UTC() }

// DatetimeUnixOf converts a time.Time (millisecond precision).
func DatetimeUnixOf(t time.Time) DatetimeUnix { return DatetimeUnix(t.UnixMilli()) }

// Time returns the instant (UTC).
func (v DatetimeUnix) Time() time.Time { return time.UnixMilli(int64(v)).UTC() }

// Lists written in a single string (KDL "[T]::sep(...)", pkg::glaze::array_string,
// pkg::string_list = std::deque). The element encoding (::str or ::int) has no effect:
// integers go through std::to_chars / std::from_chars.

// I32CommaList is KDL "[i32::str]::sep(comma)" or "[i32::int]::sep(comma)": "1,2,3".
type I32CommaList []int32

// I32ColonList is KDL "[i32::...]::sep(colon)": "1:2:3".
type I32ColonList []int32

// I32AtList is KDL "[i32::...]::sep(at)": "1@2@3".
type I32AtList []int32

// U32ColonList is KDL "[u32::...]::sep(colon)".
type U32ColonList []uint32

// StrCommaList is KDL "[str]::sep(comma)" (and the str-enums, which are std::string).
type StrCommaList []string

// StrColonList is KDL "[str]::sep(colon)".
type StrColonList []string

// StrAtList is KDL "[str]::sep(at)".
type StrAtList []string

// ---------------------------------------------------------------------------
// Writing (json/write.hpp, core/write_chars.hpp, util/dtoa.hpp).

// escapeTable reproduces char_escape_table (util/parse.hpp).
var escapeTable = func() (t [256][2]byte) {
	t['\b'] = [2]byte{'\\', 'b'}
	t['\t'] = [2]byte{'\\', 't'}
	t['\n'] = [2]byte{'\\', 'n'}
	t['\f'] = [2]byte{'\\', 'f'}
	t['\r'] = [2]byte{'\\', 'r'}
	t['"'] = [2]byte{'\\', '"'}
	t['\\'] = [2]byte{'\\', '\\'}
	return t
}()

func needsEscape(c byte) bool { return c == '"' || c == '\\' || c < 0x20 }

// appendString writes a string like to<JSON, std::string> (without
// escape_control_characters). Identical to glaze: only ", \ and \b \f \n \r \t are
// escaped; non-ASCII and invalid UTF-8 pass through as they are. Any other control
// character is written as two NUL bytes if it falls in the loop by blocks of 8 (while
// more than 7 bytes remain to read), and raw in the tail.
func appendString(b []byte, s string) []byte {
	b = append(b, '"')
	i, n := 0, len(s)
	if n > 7 {
		for i < n-7 {
			j := -1
			for k := 0; k < 8; k++ {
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
			e := escapeTable[s[i]]
			b = append(b, e[0], e[1])
			i++
		}
	}
	for ; i < n; i++ {
		if e := escapeTable[s[i]]; e[0] != 0 {
			b = append(b, e[0], e[1])
		} else {
			b = append(b, s[i])
		}
	}
	return append(b, '"')
}

func appendBool(b []byte, v bool) []byte {
	if v {
		return append(b, "true"...)
	}
	return append(b, "false"...)
}

// appendFloat32 reproduces glz::to_chars for float (dragonbox, minimal digits): fixed
// notation if -6 < decimal point position <= 9, otherwise "d.dddE±x"; 0 and -0 give
// "0" and "-0", NaN and infinities "null".
func appendFloat32(b []byte, f float32) []byte {
	x := float64(f)
	if f == 0 {
		if math.Signbit(x) {
			b = append(b, '-')
		}
		return append(b, '0')
	}
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return append(b, "null"...)
	}
	if f < 0 {
		b = append(b, '-')
		x = -x
	}
	var tmp [32]byte
	s := strconv.AppendFloat(tmp[:0], x, 'e', -1, 32) // "d.ddde±XX"
	ePos := bytes.IndexByte(s, 'e')
	exp10, _ := strconv.Atoi(string(s[ePos+1:]))
	var digits []byte
	digits = append(digits, s[0])
	if ePos > 1 {
		digits = append(digits, s[2:ePos]...)
	}
	nd := len(digits)
	dot := exp10 + 1 // position of the decimal point relative to the first digit
	if -6 < dot && dot <= 9 {
		switch {
		case dot <= 0:
			b = append(b, '0', '.')
			for ; dot < 0; dot++ {
				b = append(b, '0')
			}
			return append(b, digits...)
		case dot < nd:
			b = append(b, digits[:dot]...)
			b = append(b, '.')
			return append(b, digits[dot:]...)
		default:
			b = append(b, digits...)
			for ; nd < dot; nd++ {
				b = append(b, '0')
			}
			return b
		}
	}
	b = append(b, digits[0], '.')
	if nd == 1 {
		b = append(b, '0')
	} else {
		b = append(b, digits[1:]...)
	}
	b = append(b, 'E')
	if exp10 < 0 {
		b = append(b, '-')
		exp10 = -exp10
	}
	return strconv.AppendInt(b, int64(exp10), 10)
}

func (v I32Str) appendJSON(b []byte) []byte {
	b = append(b, '"')
	b = strconv.AppendInt(b, int64(v), 10)
	return append(b, '"')
}

func (v U32Str) appendJSON(b []byte) []byte {
	b = append(b, '"')
	b = strconv.AppendUint(b, uint64(v), 10)
	return append(b, '"')
}

func (v I64Str) appendJSON(b []byte) []byte {
	b = append(b, '"')
	b = strconv.AppendInt(b, int64(v), 10)
	return append(b, '"')
}

func (v U64Str) appendJSON(b []byte) []byte { return strconv.AppendUint(b, uint64(v), 10) }

func (v F32Str) appendJSON(b []byte) []byte {
	b = append(b, '"')
	b = appendFloat32(b, float32(v))
	return append(b, '"')
}

func (v I32Int) appendJSON(b []byte) []byte { return strconv.AppendInt(b, int64(v), 10) }
func (v U32Int) appendJSON(b []byte) []byte { return strconv.AppendUint(b, uint64(v), 10) }
func (v I64Int) appendJSON(b []byte) []byte { return strconv.AppendInt(b, int64(v), 10) }
func (v U64Int) appendJSON(b []byte) []byte { return strconv.AppendUint(b, uint64(v), 10) }
func (v F32Int) appendJSON(b []byte) []byte { return appendFloat32(b, float32(v)) }

func (v BoolInt) appendJSON(b []byte) []byte {
	if v {
		return append(b, '1')
	}
	return append(b, '0')
}

func (v BoolStr) appendJSON(b []byte) []byte {
	if v {
		return append(b, `"1"`...)
	}
	return append(b, `"0"`...)
}

// floorDiv divides rounding toward minus infinity (std::chrono::floor).
func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// appendDatetime reproduces pkg::chrono_to_string: std::format("{:%F %T}",
// floor<seconds>(t)).
func (v Datetime) appendJSON(b []byte) []byte {
	t := time.Unix(floorDiv(int64(v), 1000), 0).UTC()
	var tmp [40]byte
	s := tmp[:0]
	// %Y: at least 4 characters including the sign (-1 gives "-001").
	y := t.Year()
	if y < 0 {
		s = append(s, '-')
		s = appendPad(s, -y, 3)
	} else {
		s = appendPad(s, y, 4)
	}
	s = append(s, '-')
	s = appendPad(s, int(t.Month()), 2)
	s = append(s, '-')
	s = appendPad(s, t.Day(), 2)
	s = append(s, ' ')
	s = appendPad(s, t.Hour(), 2)
	s = append(s, ':')
	s = appendPad(s, t.Minute(), 2)
	s = append(s, ':')
	s = appendPad(s, t.Second(), 2)
	return appendString(b, string(s))
}

func appendPad(b []byte, v, width int) []byte {
	var tmp [20]byte
	s := strconv.AppendInt(tmp[:0], int64(v), 10)
	for i := len(s); i < width; i++ {
		b = append(b, '0')
	}
	return append(b, s...)
}

// appendJSON reproduces pkg::chrono_to_unix: duration_cast<seconds> (truncation toward
// zero) stored in a uint64_t, written without quotes.
func (v DatetimeUnix) appendJSON(b []byte) []byte {
	return strconv.AppendUint(b, uint64(int64(v)/1000), 10)
}

// appendSepList reproduces pkg::string_list_to followed by writing the std::string.
func appendSepList[E int32 | uint32 | string](b []byte, l []E, sep byte) []byte {
	if len(l) == 0 {
		return append(b, `""`...)
	}
	var tmp []byte
	for i, e := range l {
		if i > 0 {
			tmp = append(tmp, sep)
		}
		switch x := any(e).(type) {
		case int32:
			tmp = strconv.AppendInt(tmp, int64(x), 10)
		case uint32:
			tmp = strconv.AppendUint(tmp, uint64(x), 10)
		case string:
			tmp = append(tmp, x...)
		}
	}
	return appendString(b, string(tmp))
}

func (l I32CommaList) appendJSON(b []byte) []byte { return appendSepList(b, l, ',') }
func (l I32ColonList) appendJSON(b []byte) []byte { return appendSepList(b, l, ':') }
func (l I32AtList) appendJSON(b []byte) []byte    { return appendSepList(b, l, '@') }
func (l U32ColonList) appendJSON(b []byte) []byte { return appendSepList(b, l, ':') }
func (l StrCommaList) appendJSON(b []byte) []byte { return appendSepList(b, l, ',') }
func (l StrColonList) appendJSON(b []byte) []byte { return appendSepList(b, l, ':') }
func (l StrAtList) appendJSON(b []byte) []byte    { return appendSepList(b, l, '@') }

type appender interface{ appendJSON([]byte) []byte }

// appendSlice writes a std::vector<T>: [a,b,c].
func appendSlice[T any, P interface {
	*T
	appender
}](b []byte, s []T) []byte {
	b = append(b, '[')
	for i := range s {
		if i > 0 {
			b = append(b, ',')
		}
		b = P(&s[i]).appendJSON(b)
	}
	return append(b, ']')
}

// ---------------------------------------------------------------------------
// Reading (json/read.hpp, util/atoi.hpp, util/parse.hpp, json/skip.hpp).

// decoder follows the glaze iterator. The end of the input reads as a NUL byte, as in
// the zero-terminated std::string buffer the C++ reads.
type decoder struct {
	data        []byte
	pos         int
	err         *Error
	strict      bool // error_on_unknown_keys
	missingKeys bool // error_on_missing_keys
}

func (d *decoder) at(i int) byte {
	if i < len(d.data) {
		return d.data[i]
	}
	return 0
}

func (d *decoder) cur() byte { return d.at(d.pos) }

func (d *decoder) fail(code string) {
	if d.err == nil {
		d.err = &Error{Code: code, Offset: d.pos}
	}
}

// override replaces the error code, like the pkg::glaze helpers that set ctx.error
// after a read already in error.
func (d *decoder) override(code string) {
	if d.err == nil {
		d.err = &Error{Offset: d.pos}
	}
	d.err.Code = code
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// skipWS skips JSON whitespace (whitespace_table: space, \t, \n, \r).
func (d *decoder) skipWS() {
	for {
		switch d.cur() {
		case ' ', '\t', '\n', '\r':
			d.pos++
		default:
			return
		}
	}
}

// match consumes c or fails with code.
func (d *decoder) match(c byte, code string) bool {
	if d.cur() != c {
		d.fail(code)
		return false
	}
	d.pos++
	return true
}

// matchLit consumes lit (the rest of "null", "true"…).
func (d *decoder) matchLit(lit string) bool {
	for i := 0; i < len(lit); i++ {
		if d.at(d.pos+i) != lit[i] {
			d.fail(errSyntax)
			return false
		}
	}
	d.pos += len(lit)
	return true
}

// objectStart reads "{" and the whitespace that follows.
func (d *decoder) objectStart() bool {
	if d.err != nil {
		return false
	}
	if !d.match('{', errExpectedBrace) {
		return false
	}
	d.skipWS()
	return true
}

// nextKey moves to the next member: returns its raw key (not unescaped: glaze compares
// the bytes), leaving the position on the value. Returns false at the end of the object
// ("}" consumed) or on error.
func (d *decoder) nextKey(first *bool) ([]byte, bool) {
	if d.err != nil {
		return nil, false
	}
	if d.cur() == '}' {
		d.pos++
		return nil, false
	}
	if *first {
		*first = false
	} else {
		if !d.match(',', errExpectedComma) {
			return nil, false
		}
		d.skipWS()
	}
	if !d.match('"', errExpectedQuote) {
		return nil, false
	}
	start := d.pos
	if !d.skipStringView(errExpectedQuote) {
		return nil, false
	}
	key := d.data[start:d.pos]
	d.pos++
	d.skipWS()
	if !d.match(':', errExpectedColon) {
		return nil, false
	}
	d.skipWS()
	return key, true
}

// endMember skips the whitespace after a value.
func (d *decoder) endMember() {
	if d.err == nil {
		d.skipWS()
	}
}

// missingKey: a required member is missing (error_on_missing_keys).
func (d *decoder) missingKey() { d.fail(errMissingKey) }

// unknownKey: an error in strict mode, otherwise the value is skipped (skip_value).
func (d *decoder) unknownKey() {
	if d.strict {
		d.fail(errUnknownKey)
		return
	}
	d.skipValue()
}

// skipStringView advances to the closing (unescaped) quote: the position must follow
// the opening quote and ends on the closing quote.
func (d *decoder) skipStringView(code string) bool {
	i := d.pos
	for {
		j := bytes.IndexByte(d.data[i:], '"')
		if j < 0 {
			d.pos = len(d.data)
			d.fail(code)
			return false
		}
		q := i + j
		k := q - 1
		for k >= 0 && d.data[k] == '\\' {
			k--
		}
		if (q-k)%2 == 1 {
			d.pos = q
			return true
		}
		i = q + 1
	}
}

// skipValue reproduces skip_value<JSON> without validate_skipped: very permissive (an
// empty value or any text up to the next ", } ]" passes).
func (d *decoder) skipValue() {
	if d.err != nil {
		return
	}
	for {
		switch d.cur() {
		case '{':
			d.pos++
			d.skipUntilClosed('{', '}')
			return
		case '[':
			d.pos++
			d.skipUntilClosed('[', ']')
			return
		case '"':
			d.pos++
			if d.skipStringView(errExpectedQuote) {
				d.pos++
			}
			return
		case ',', '}', ']':
			return
		case 0:
			d.fail(errUnexpectedEnd)
			return
		default:
			d.pos++
		}
	}
}

// skipUntilClosed skips to the closing delimiter of the same level (only open and close
// are counted, strings are skipped).
func (d *decoder) skipUntilClosed(open, close byte) {
	depth := 1
	for d.pos < len(d.data) {
		switch d.data[d.pos] {
		case '"':
			d.pos++
			if !d.skipStringView(errExpectedQuote) {
				return
			}
			d.pos++
		case open:
			d.pos++
			depth++
		case close:
			d.pos++
			depth--
			if depth == 0 {
				return
			}
		default:
			d.pos++
		}
	}
	d.fail(errUnexpectedEnd)
}

// unescapeTable reproduces char_unescape_table.
var unescapeTable = func() (t [256]byte) {
	t['"'] = '"'
	t['/'] = '/'
	t['\\'] = '\\'
	t['b'] = '\b'
	t['f'] = '\f'
	t['n'] = '\n'
	t['r'] = '\r'
	t['t'] = '\t'
	return t
}()

func hexValue(c byte) (uint32, bool) {
	switch {
	case c >= '0' && c <= '9':
		return uint32(c - '0'), true
	case c >= 'a' && c <= 'f':
		return uint32(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return uint32(c-'A') + 10, true
	}
	return 0, false
}

func (d *decoder) hex4(i int) (uint32, bool) {
	var v uint32
	for k := 0; k < 4; k++ {
		h, ok := hexValue(d.at(i + k))
		if !ok {
			return 0, false
		}
		v = v<<4 | h
	}
	return v, true
}

// unicodeEscape reproduces handle_unicode_code_point: i follows "\u". Returns the code
// point and the position after the sequence (surrogate pair included).
func (d *decoder) unicodeEscape(i int) (rune, int, bool) {
	end := len(d.data)
	if i+4 >= end {
		return 0, 0, false
	}
	high, ok := d.hex4(i)
	if !ok {
		return 0, 0, false
	}
	i += 4
	if high&0xF800 != 0xD800 {
		return rune(high), i, true
	}
	if high&0xFC00 != 0xD800 || i+6 >= end || d.data[i] != '\\' || d.data[i+1] != 'u' {
		return 0, 0, false
	}
	low, ok := d.hex4(i + 2)
	if !ok || low&0xFC00 != 0xDC00 {
		return 0, 0, false
	}
	cp := (high&0x3FF)<<10 | (low & 0x3FF) + 0x10000
	return rune(cp), i + 6, true
}

// appendCodePoint encodes to UTF-8 like code_point_to_utf8 (without validation).
func appendCodePoint(b []byte, cp rune) []byte {
	c := uint32(cp)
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

// readStringValue reproduces from<JSON, std::string> in its "padded" variant (the one
// of the handlers, which read a non-const std::string): standard escapes, \u with
// surrogate pairs, raw control character rejected, non-ASCII bytes copied without
// validation.
//
// Returns the new value of the std::string and true if glaze modified it. Identical to
// glaze: on a decoding error (invalid escape, control character), the string keeps n+8
// partially copied bytes (n = raw length), starting from old (the previous content,
// kept by std::string::resize).
func (d *decoder) readStringValue(old string) (string, bool) {
	if d.err != nil {
		return "", false
	}
	if !d.match('"', errExpectedQuote) {
		return "", false
	}
	start := d.pos
	// Search for the closing quote by blocks of 8 (has_quote); past the data the glaze
	// buffer is padded with zeros, which at() returns.
	it := start
	for {
		if it >= len(d.data) {
			d.pos = it
			d.fail(errUnexpectedEnd)
			return "", false
		}
		q := -1
		for k := 0; k < 8; k++ {
			if d.at(it+k) == '"' {
				q = k
				break
			}
		}
		if q < 0 {
			it += 8
			continue
		}
		it += q
		prev := it - 1
		for d.at(prev) == '\\' {
			prev--
		}
		if (it-prev)%2 == 1 {
			break
		}
		it++
	}
	n := it - start
	raw := d.data[start:it]
	if bytes.IndexByte(raw, '\\') < 0 {
		plain := true
		for _, c := range raw {
			if c < 0x20 {
				plain = false
				break
			}
		}
		if plain {
			d.pos = it + 1
			return string(raw), true
		}
	}
	// Decoding by blocks of 8 like glaze: value.resize(n + 8), then a memcpy of 8 bytes at
	// each step, escapes rewritten in place.
	val := make([]byte, n+8)
	copy(val, old)
	p, s, out := 0, start, n
	for s < it {
		for k := 0; k < 8; k++ {
			val[p+k] = d.at(s + k)
		}
		next := -1
		for k := 0; k < 8; k++ {
			if c := val[p+k]; c == '\\' || c < 0x20 {
				next = k
				break
			}
		}
		if next < 0 {
			s += 8
			p += 8
			continue
		}
		s += next
		if s >= it {
			break
		}
		if d.at(s)&0xE0 == 0 {
			d.pos = s
			d.fail(errSyntax)
			return string(val), true
		}
		s++ // the backslash
		p += next
		if d.at(s) == 'u' {
			s++
			mark := s
			cp, after, ok := d.unicodeEscape(s)
			if !ok {
				d.pos = s
				d.fail(errUnicodeEscape)
				return string(val), true
			}
			enc := appendCodePoint(nil, cp)
			copy(val[p:], enc)
			p += len(enc)
			s = after
			out += len(enc) - (2 + (s - mark))
			continue
		}
		u := unescapeTable[d.at(s)]
		val[p] = u
		if u == 0 {
			d.pos = s
			d.fail(errInvalidEscape)
			return string(val), true
		}
		p++
		s++
		out--
	}
	d.pos = it + 1
	return string(val[:out]), true
}

// readString reads a std::string.
func (d *decoder) readString(dst *string) {
	if s, ok := d.readStringValue(*dst); ok {
		*dst = s
	}
}

// readBool reads true/false (from<JSON, bool_t>).
func (d *decoder) readBool(dst *bool) {
	if d.err != nil {
		return
	}
	if len(d.data)-d.pos < 4 {
		d.fail(errExpectedTrueOrFalse)
		return
	}
	w := string(d.data[d.pos : d.pos+4])
	d.pos += 4
	if w == "true" {
		*dst = true
		return
	}
	if d.pos >= len(d.data) {
		d.fail(errUnexpectedEnd)
		return
	}
	if w == "fals" && d.cur() == 'e' {
		*dst = false
		d.pos++
		return
	}
	d.fail(errExpectedTrueOrFalse)
}

// readOptString reads a std::optional<std::string>.
func (d *decoder) readOptString(dst **string) {
	if d.readNull() {
		*dst = nil
		return
	}
	if d.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(string)
	}
	d.readString(*dst)
}

// readOptBool reads a std::optional<bool>.
func (d *decoder) readOptBool(dst **bool) {
	if d.readNull() {
		*dst = nil
		return
	}
	if d.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(bool)
	}
	d.readBool(*dst)
}

// readNull consumes "null" if the value starts with "n" (glaze nullable reader: "n"
// then a mandatory "ull"). Returns true if null was read.
func (d *decoder) readNull() bool {
	if d.err != nil || d.cur() != 'n' {
		return false
	}
	d.pos++
	return d.matchLit("ull")
}

// ---- integers: glz::atoi (util/atoi.hpp), overflows included ----

var pow10 = [20]uint64{1, 10, 100, 1000, 10000, 100000, 1000000, 10000000, 100000000,
	1000000000, 10000000000, 100000000000, 1000000000000, 10000000000000,
	100000000000000, 1000000000000000, 10000000000000000, 100000000000000000,
	1000000000000000000, 10000000000000000000}

// parseUintDigits reproduces parse_int for a 32- or 64-bit unsigned: digits written as
// they come into *v (arithmetic modulo 2^bits), a leading zero followed by a digit
// rejected, last digit checked by the glaze heuristic.
func (d *decoder) parseUintDigits(v *uint64, is64 bool) (int, bool) {
	mask := uint64(math.MaxUint32)
	unrolled := 9
	if is64 {
		mask = math.MaxUint64
		unrolled = 19
	}
	c := d.pos
	if !isDigit(d.at(c)) {
		return c, false
	}
	*v = uint64(d.at(c) - '0')
	c++
	if !isDigit(d.at(c)) {
		return c, true
	}
	*v = (*v*10 + uint64(d.at(c)-'0')) & mask
	c++
	if d.at(c-2) == '0' {
		return c, false
	}
	for n := 2; n < unrolled; n++ {
		if !isDigit(d.at(c)) {
			return c, true
		}
		*v = (*v*10 + uint64(d.at(c)-'0')) & mask
		c++
	}
	if isDigit(d.at(c)) {
		*v = (*v*10 + uint64(d.at(c)-'0')) & mask
		split := mask/10 - 10
		if *v < split {
			return c, false
		}
		c++
		if isDigit(d.at(c)) {
			return c, false
		}
	}
	return c, true
}

// atoiUnsigned reproduces glz::atoi for uint32_t (is64 false) or uint64_t.
func (d *decoder) atoiUnsigned(v *uint64, is64 bool) bool {
	c, ok := d.parseUintDigits(v, is64)
	if !ok {
		return false
	}
	switch d.at(c) {
	case 'e', 'E':
		c++
	case '.':
		return false
	default:
		d.pos = c
		return true
	}
	if d.at(c) == '+' {
		c++
	}
	if !isDigit(d.at(c)) {
		return false
	}
	exp := d.at(c) - '0'
	c++
	for k := 0; k < 2 && isDigit(d.at(c)); k++ {
		exp = exp*10 + (d.at(c) - '0') // uint8_t: modulo 256 as in C++
		c++
	}
	d.pos = c
	if !is64 {
		if exp > 9 {
			return false
		}
		i := *v * pow10[exp]
		*v = i & math.MaxUint32
		return i <= math.MaxUint32
	}
	if exp > 19 {
		return false
	}
	hi, lo := bits.Mul64(*v, pow10[exp])
	*v = lo
	return hi == 0
}

// atoiSigned reproduces glz::atoi for int32_t (is64 false) or int64_t.
func (d *decoder) atoiSigned(v *int64, is64 bool) bool {
	sign := d.cur() == '-'
	c := d.pos
	if sign {
		c++
	}
	unrolled := 9
	maxv := int64(math.MaxInt32)
	if is64 {
		unrolled = 18
		maxv = math.MaxInt64
	}
	negate := func() {
		if sign {
			*v = -*v
		}
	}
	if !isDigit(d.at(c)) {
		return false
	}
	*v = int64(d.at(c) - '0')
	c++
	parsed := func() bool {
		if !isDigit(d.at(c)) {
			negate()
			return true
		}
		*v = *v*10 + int64(d.at(c)-'0')
		c++
		if d.at(c-2) == '0' {
			return false
		}
		for n := 2; n < unrolled; n++ {
			if !isDigit(d.at(c)) {
				negate()
				return true
			}
			*v = *v*10 + int64(d.at(c)-'0')
			c++
		}
		if isDigit(d.at(c)) {
			dig := int64(d.at(c) - '0')
			if sign {
				peak := (uint64(maxv) + 1 - uint64(dig)) / 10
				if *v > int64(peak) {
					return false
				}
				*v = -*v
				*v = *v*10 - dig
			} else {
				peak := (uint64(maxv) - uint64(dig)) / 10
				if *v > int64(peak) {
					return false
				}
				*v = *v*10 + dig
			}
			c++
			return !isDigit(d.at(c))
		}
		negate()
		return true
	}()
	if !parsed {
		return false
	}
	switch d.at(c) {
	case 'e', 'E':
		c++
	case '.':
		return false
	default:
		d.pos = c
		return true
	}
	if d.at(c) == '+' {
		c++
	}
	if !isDigit(d.at(c)) {
		return false
	}
	exp := d.at(c) - '0'
	c++
	if isDigit(d.at(c)) {
		exp = exp*10 + (d.at(c) - '0')
		c++
	}
	d.pos = c
	var s uint64
	if sign {
		s = 1
	}
	if !is64 {
		if exp > 9 {
			return false
		}
		i := uint32((uint32(*v) ^ uint32(-s)) + uint32(s))
		i = uint32(uint64(i) * pow10[exp])
		*v = int64(int32((i ^ uint32(-s)) + uint32(s)))
		return i-uint32(s) <= math.MaxInt32
	}
	if exp > 18 {
		return false
	}
	_, lo := bits.Mul64(uint64(*v), pow10[exp])
	*v = int64((lo ^ -s) + s)
	return lo <= math.MaxInt64+s
}

// atoiI32 and the following ones: on failure, the target keeps the digits already read,
// like glz::atoi which writes directly into the member.
func (d *decoder) atoiI32(dst *int32) bool {
	v := int64(*dst)
	ok := d.atoiSigned(&v, false)
	*dst = int32(v)
	return ok
}

func (d *decoder) atoiU32(dst *uint32) bool {
	v := uint64(*dst)
	ok := d.atoiUnsigned(&v, false)
	*dst = uint32(v)
	return ok
}

func (d *decoder) atoiI64(dst *int64) bool { return d.atoiSigned(dst, true) }

func (d *decoder) atoiU64(dst *uint64) bool { return d.atoiUnsigned(dst, true) }

// ---- floats: glz::from_chars (parse_number_string + fast_float) ----

// parseFloat reads a strict JSON number (no "+", no leading zero, at least one digit
// after the point) and rounds it to nearest, like fast_float. An overflow (infinity) or
// an underflow to zero of a non-zero mantissa is an error, the value being written
// anyway.
func (d *decoder) parseFloat(bitSize int) (float64, bool, bool) {
	p := d.pos
	start := p
	if d.at(p) == '-' {
		p++
		if !isDigit(d.at(p)) {
			return 0, false, false
		}
	}
	startDigits := p
	for isDigit(d.at(p)) {
		p++
	}
	nd := p - startDigits
	if nd == 0 || (d.at(startDigits) == '0' && nd > 1) {
		return 0, false, false
	}
	if d.at(p) == '.' {
		p++
		before := p
		for isDigit(d.at(p)) {
			p++
		}
		if p == before {
			return 0, false, false
		}
	}
	mantEnd := p
	if c := d.at(p); c == 'e' || c == 'E' {
		loc := p
		p++
		if c := d.at(p); c == '-' || c == '+' {
			p++
		}
		if !isDigit(d.at(p)) {
			p = loc
		} else {
			for isDigit(d.at(p)) {
				p++
			}
		}
	}
	d.pos = p
	f, err := strconv.ParseFloat(string(d.data[start:p]), bitSize)
	if err != nil {
		return f, true, false // infinity: value written, error
	}
	if f == 0 {
		for _, c := range d.data[startDigits:mantEnd] {
			if c >= '1' && c <= '9' {
				return f, true, false // underflow
			}
		}
	}
	return f, true, true
}

func (d *decoder) readF32(dst *float32) {
	if d.err != nil {
		return
	}
	f, assign, ok := d.parseFloat(32)
	if assign {
		*dst = float32(f)
	}
	if !ok {
		d.fail(errParseNumber)
	}
}

// readQuoted reads a number between quotes (glz::quoted_num). wsInside: in a
// std::optional, glaze skips the whitespace after the opening quote.
func (d *decoder) readQuoted(wsInside bool, parse func() bool) {
	if d.err != nil {
		return
	}
	if !d.match('"', errExpectedQuote) {
		return
	}
	if wsInside {
		d.skipWS()
	}
	if !parse() {
		d.fail(errParseNumber)
		return
	}
	d.match('"', errExpectedQuote)
}

func (v *I32Str) decodeJSON(d *decoder) {
	d.readQuoted(false, func() bool { return d.atoiI32((*int32)(v)) })
}
func (v *U32Str) decodeJSON(d *decoder) {
	d.readQuoted(false, func() bool { return d.atoiU32((*uint32)(v)) })
}
func (v *I64Str) decodeJSON(d *decoder) {
	d.readQuoted(false, func() bool { return d.atoiI64((*int64)(v)) })
}
func (v *F32Str) decodeJSON(d *decoder) {
	d.readQuoted(false, func() bool {
		f, assign, ok := d.parseFloat(32)
		if assign {
			*v = F32Str(f)
		}
		return ok
	})
}

// decodeOptI32Str reads a std::optional<int32_t> between quotes.
func decodeOptI32Str(d *decoder, dst **I32Str) {
	if d.readNull() {
		*dst = nil
		return
	}
	if d.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(I32Str)
	}
	v := *dst
	d.readQuoted(true, func() bool { return d.atoiI32((*int32)(v)) })
}

// decodeOptU32Str reads a std::optional<uint32_t> between quotes.
func decodeOptU32Str(d *decoder, dst **U32Str) {
	if d.readNull() {
		*dst = nil
		return
	}
	if d.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(U32Str)
	}
	v := *dst
	d.readQuoted(true, func() bool { return d.atoiU32((*uint32)(v)) })
}

func (v *U64Str) decodeJSON(d *decoder) {
	if d.err == nil && !d.atoiU64((*uint64)(v)) {
		d.fail(errParseNumber)
	}
}

func (v *I32Int) decodeJSON(d *decoder) {
	if d.err == nil && !d.atoiI32((*int32)(v)) {
		d.fail(errParseNumber)
	}
}

func (v *U32Int) decodeJSON(d *decoder) {
	if d.err == nil && !d.atoiU32((*uint32)(v)) {
		d.fail(errParseNumber)
	}
}

func (v *I64Int) decodeJSON(d *decoder) {
	if d.err == nil && !d.atoiI64((*int64)(v)) {
		d.fail(errParseNumber)
	}
}

func (v *U64Int) decodeJSON(d *decoder) {
	if d.err == nil && !d.atoiU64((*uint64)(v)) {
		d.fail(errParseNumber)
	}
}

func (v *F32Int) decodeJSON(d *decoder) { d.readF32((*float32)(v)) }

// decodeEnum reads an enum class without glz::meta: an int (32 bits) read into a zero
// variable, then assigned even on error.
func decodeEnum(d *decoder) int32 {
	var x int32
	if d.err == nil && !d.atoiI32(&x) {
		d.fail(errParseNumber)
	}
	return x
}

// decodeJSON: glz::bools_as_numbers only accepts the characters 1 and 0.
func (v *BoolInt) decodeJSON(d *decoder) {
	if d.err != nil {
		return
	}
	switch d.cur() {
	case '1':
		*v = true
	case '0':
		*v = false
	default:
		d.fail(errSyntax)
		return
	}
	d.pos++
}

// decodeJSON: bool_as_string reads a string and only accepts "1" and "0".
func (v *BoolStr) decodeJSON(d *decoder) {
	if d.err != nil {
		return
	}
	if d.pos >= len(d.data) {
		d.fail(errUnexpectedEnd)
		return
	}
	// as_str is a new std::string; after a reading error it is neither "1" nor "0", so
	// the value stays unchanged.
	s, _ := d.readStringValue("")
	switch s {
	case "1":
		*v = true
	case "0":
		*v = false
	default:
		d.override(errExpectedTrueOrFalse)
	}
}

func (v *Datetime) decodeJSON(d *decoder) {
	if d.err != nil {
		return
	}
	if d.pos >= len(d.data) {
		d.fail(errUnexpectedEnd)
		return
	}
	// Identical to glaze: string_to_chrono is called even if reading the string failed (on
	// the partial content glaze leaves, which may start with a valid date).
	s, _ := d.readStringValue("")
	if ms, ok := parseDatetime(s); ok {
		*v = Datetime(ms)
	} else {
		d.override(errInvalidVariantString)
	}
}

// decodeJSON reads a bare uint64; identical to the C++: pkg::unix_to_chrono is called even
// if reading the number failed, so the partial value (often 0) is assigned.
func (v *DatetimeUnix) decodeJSON(d *decoder) {
	if d.err != nil {
		return
	}
	if d.pos >= len(d.data) {
		d.fail(errUnexpectedEnd)
		return
	}
	var ts uint64
	if !d.atoiU64(&ts) {
		d.fail(errParseNumber)
	}
	*v = DatetimeUnix(int64(ts) * 1000)
}

// decodeSepList reproduces pkg::glaze::array_string when reading: the string is taken
// raw (std::string_view: escapes not interpreted), an empty string leaves the list
// untouched, otherwise the list is emptied then filled segment by segment
// (pkg::string_list_from: empty final segment ignored, invalid integer = error).
func decodeSepList[E int32 | uint32 | string](d *decoder, l *[]E, sep byte) {
	if d.err != nil {
		return
	}
	if !d.match('"', errExpectedQuote) {
		return
	}
	start := d.pos
	if !d.skipStringView(errExpectedQuote) {
		return
	}
	raw := d.data[start:d.pos]
	d.pos++
	if len(raw) == 0 {
		return
	}
	*l = (*l)[:0]
	push := func(seg []byte) bool {
		var e E
		switch p := any(&e).(type) {
		case *int32:
			if len(seg) == 0 || seg[0] == '+' {
				return false
			}
			n, err := strconv.ParseInt(string(seg), 10, 32)
			if err != nil {
				return false
			}
			*p = int32(n)
		case *uint32:
			if len(seg) == 0 || seg[0] == '+' || seg[0] == '-' {
				return false
			}
			n, err := strconv.ParseUint(string(seg), 10, 32)
			if err != nil {
				return false
			}
			*p = uint32(n)
		case *string:
			*p = string(seg)
		}
		*l = append(*l, e)
		return true
	}
	last := 0
	for {
		i := bytes.IndexByte(raw[last:], sep)
		if i < 0 {
			break
		}
		if !push(raw[last : last+i]) {
			d.fail(errInvalidVariantString)
			return
		}
		last += i + 1
	}
	if last < len(raw) && !push(raw[last:]) {
		d.fail(errInvalidVariantString)
	}
}

func (l *I32CommaList) decodeJSON(d *decoder) { decodeSepList(d, (*[]int32)(l), ',') }
func (l *I32ColonList) decodeJSON(d *decoder) { decodeSepList(d, (*[]int32)(l), ':') }
func (l *I32AtList) decodeJSON(d *decoder)    { decodeSepList(d, (*[]int32)(l), '@') }
func (l *U32ColonList) decodeJSON(d *decoder) { decodeSepList(d, (*[]uint32)(l), ':') }
func (l *StrCommaList) decodeJSON(d *decoder) { decodeSepList(d, (*[]string)(l), ',') }
func (l *StrColonList) decodeJSON(d *decoder) { decodeSepList(d, (*[]string)(l), ':') }
func (l *StrAtList) decodeJSON(d *decoder)    { decodeSepList(d, (*[]string)(l), '@') }

type decodable interface{ decodeJSON(*decoder) }

// decodeSlice reproduces reading a std::vector<T>: existing elements are re-read in
// place, extra elements removed, new ones appended from zero.
func decodeSlice[T any, P interface {
	*T
	decodable
}](d *decoder, s *[]T) {
	if d.err != nil {
		return
	}
	if !d.match('[', errExpectedBracket) {
		return
	}
	d.skipWS()
	if d.cur() == ']' {
		d.pos++
		*s = (*s)[:0]
		return
	}
	n := len(*s)
	for i := 0; i < n; i++ {
		P(&(*s)[i]).decodeJSON(d)
		if d.err != nil {
			return
		}
		d.skipWS()
		switch d.cur() {
		case ',':
			d.pos++
			d.skipWS()
		case ']':
			d.pos++
			*s = (*s)[:i+1]
			return
		default:
			d.fail(errExpectedBracket)
			return
		}
	}
	for d.pos < len(d.data) {
		var zero T
		*s = append(*s, zero)
		P(&(*s)[len(*s)-1]).decodeJSON(d)
		if d.err != nil {
			return
		}
		d.skipWS()
		switch d.cur() {
		case ',':
			d.pos++
			d.skipWS()
		case ']':
			d.pos++
			return
		default:
			d.fail(errExpectedBracket)
			return
		}
	}
}

// decodeOptSlice reads a std::optional<std::vector<T>>.
func decodeOptSlice[T any, P interface {
	*T
	decodable
}](d *decoder, s **[]T) {
	if d.readNull() {
		*s = nil
		return
	}
	if d.err != nil {
		return
	}
	if *s == nil {
		*s = new([]T)
	}
	decodeSlice[T, P](d, *s)
}

// decodePtr reads a std::optional<T>: null empties it, otherwise T is created if missing,
// then re-read in place.
func decodePtr[T any, P interface {
	*T
	decodable
}](d *decoder, dst **T) {
	if d.readNull() {
		*dst = nil
		return
	}
	if d.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(T)
	}
	P(*dst).decodeJSON(d)
}

// readArray1 reads a std::array<T, 1>: [] leaves the element as it is, a second element
// is an error (exceeded_static_array_size).
func (d *decoder) readArray1(elem func()) {
	if !d.match('[', errExpectedBracket) {
		return
	}
	d.skipWS()
	if d.cur() == ']' {
		d.pos++
		return
	}
	elem()
	if d.err != nil {
		return
	}
	d.skipWS()
	switch d.cur() {
	case ',':
		d.pos++
		d.skipWS()
		d.fail(errExceededStaticArray)
	case ']':
		d.pos++
	default:
		d.fail(errExpectedBracket)
	}
}

// decodeSingle reproduces pkg::glaze::single_array (KDL "[T]::size(1)"): the array is
// read into a new std::array<T, 1>, then copied into the member, even on error.
// Identical to the C++: for "[]", the C++ element is indeterminate; here it is zero.
func decodeSingle[T any, P interface {
	*T
	decodable
}](d *decoder, dst *T) {
	if d.err != nil {
		return
	}
	if d.pos >= len(d.data) {
		d.fail(errUnexpectedEnd)
		return
	}
	var tmp T
	d.readArray1(func() { P(&tmp).decodeJSON(d) })
	*dst = tmp
}

// decodeOptSingle: single_array of a std::optional<T> ("[null]" or "[{...}]").
func decodeOptSingle[T any, P interface {
	*T
	decodable
}](d *decoder, dst **T) {
	if d.err != nil {
		return
	}
	if d.pos >= len(d.data) {
		d.fail(errUnexpectedEnd)
		return
	}
	var tmp *T
	d.readArray1(func() { decodePtr[T, P](d, &tmp) })
	*dst = tmp
}

// appendSingle writes a single_array: [v].
func appendSingle[T any, P interface {
	*T
	appender
}](b []byte, v *T) []byte {
	b = append(b, '[')
	b = P(v).appendJSON(b)
	return append(b, ']')
}

// appendOptSingle writes a single_array of a std::optional: [null] or [v].
func appendOptSingle[T any, P interface {
	*T
	appender
}](b []byte, v *T) []byte {
	if v == nil {
		return append(b, "[null]"...)
	}
	return appendSingle[T, P](b, v)
}

// ---------------------------------------------------------------------------
// encoding/json interfaces. They go through the same code, but encoding/json
// recompacts the output and escapes <, > and & (json.Marshal): for a result identical
// to the C++, use Marshal and Unmarshal.

func (v I32Str) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *I32Str) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v U32Str) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *U32Str) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v I64Str) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *I64Str) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v U64Str) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *U64Str) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v F32Str) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *F32Str) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v I32Int) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *I32Int) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v U32Int) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *U32Int) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v I64Int) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *I64Int) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v U64Int) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *U64Int) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v F32Int) MarshalJSON() ([]byte, error)       { return v.appendJSON(nil), nil }
func (v *F32Int) UnmarshalJSON(b []byte) error      { return Unmarshal(b, v) }
func (v BoolInt) MarshalJSON() ([]byte, error)      { return v.appendJSON(nil), nil }
func (v *BoolInt) UnmarshalJSON(b []byte) error     { return Unmarshal(b, v) }
func (v BoolStr) MarshalJSON() ([]byte, error)      { return v.appendJSON(nil), nil }
func (v *BoolStr) UnmarshalJSON(b []byte) error     { return Unmarshal(b, v) }
func (v Datetime) MarshalJSON() ([]byte, error)     { return v.appendJSON(nil), nil }
func (v *Datetime) UnmarshalJSON(b []byte) error    { return Unmarshal(b, v) }
func (v DatetimeUnix) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }
func (v *DatetimeUnix) UnmarshalJSON(b []byte) error {
	return Unmarshal(b, v)
}
func (l I32CommaList) MarshalJSON() ([]byte, error)  { return l.appendJSON(nil), nil }
func (l *I32CommaList) UnmarshalJSON(b []byte) error { return Unmarshal(b, l) }
func (l I32ColonList) MarshalJSON() ([]byte, error)  { return l.appendJSON(nil), nil }
func (l *I32ColonList) UnmarshalJSON(b []byte) error { return Unmarshal(b, l) }
func (l I32AtList) MarshalJSON() ([]byte, error)     { return l.appendJSON(nil), nil }
func (l *I32AtList) UnmarshalJSON(b []byte) error    { return Unmarshal(b, l) }
func (l U32ColonList) MarshalJSON() ([]byte, error)  { return l.appendJSON(nil), nil }
func (l *U32ColonList) UnmarshalJSON(b []byte) error { return Unmarshal(b, l) }
func (l StrCommaList) MarshalJSON() ([]byte, error)  { return l.appendJSON(nil), nil }
func (l *StrCommaList) UnmarshalJSON(b []byte) error { return Unmarshal(b, l) }
func (l StrColonList) MarshalJSON() ([]byte, error)  { return l.appendJSON(nil), nil }
func (l *StrColonList) UnmarshalJSON(b []byte) error { return Unmarshal(b, l) }
func (l StrAtList) MarshalJSON() ([]byte, error)     { return l.appendJSON(nil), nil }
func (l *StrAtList) UnmarshalJSON(b []byte) error    { return Unmarshal(b, l) }

// ---------------------------------------------------------------------------
// pkg::string_to_chrono: std::chrono::parse("%F %T") of libstdc++ 14 (the oracle's:
// __cpp_lib_chrono = 201907L, so not date.h) on an istringstream.
// Reproduced quirks (checked against g++ 14, see glaze_vectors):
//   - reading digit by digit: 1 to 4 digits for the year, 1 or 2 for the rest;
//   - year sign read but ignored (bug: _S_read_signed only negates on
//     failure);
//   - the space of the format accepts zero or more whitespace characters;
//   - minutes up to 60 (added as they are), seconds >= 60 rejected;
//   - "SS.mmm": optional milliseconds, at most 3 digits read;
//   - a second read at the end of the text sets failbit (sentry), hence the failure of
//     "...:5" at the end of the string while "...:05" passes;
//   - trailing text ignored.

// chronoStream imitates the eofbit/failbit states of an istringstream.
type chronoStream struct {
	s         string
	i         int
	eof, fail bool
}

func (st *chronoStream) peek() int {
	if st.eof || st.fail {
		st.fail = true // sentry built on a stream that is no longer good()
		return -1
	}
	if st.i >= len(st.s) {
		st.eof = true
		return -1
	}
	return int(st.s[st.i])
}

func (st *chronoStream) get() { st.i++ } // only called after a successful peek

// ws reproduces std::ws: sentry, then whitespace skipped, eofbit at the end of the text.
func (st *chronoStream) ws() {
	if st.eof || st.fail {
		st.fail = true
		return
	}
	for st.i < len(st.s) && isCSpace(st.s[st.i]) {
		st.i++
	}
	if st.i >= len(st.s) {
		st.eof = true
	}
}

func isCSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

func parseDatetime(s string) (int64, bool) {
	if s == "0000-00-00 00:00:00" {
		return 0, true
	}
	st := &chronoStream{s: s}
	failed := false // __err & failbit
	tryDigit := func() int {
		c := st.peek()
		if c < 0 {
			return -1
		}
		if c >= '0' && c <= '9' {
			st.get()
			return c - '0'
		}
		return -1
	}
	readUnsigned := func(n int) int {
		v := tryDigit()
		if v == -1 {
			failed = true
			return -1
		}
		for i := 1; i < n; i++ {
			if d := tryDigit(); d != -1 {
				v = v*10 + d
			}
		}
		return v
	}
	readChr := func(c int) bool {
		if x := st.peek(); x == c {
			st.get()
			return true
		}
		failed = true
		return false
	}
	ms, ok := func() (int64, bool) {
		// %F
		if c := st.peek(); c == '-' || c == '+' {
			st.get()
		}
		y := readUnsigned(4)
		readChr('-')
		mo := readUnsigned(2)
		readChr('-')
		d := readUnsigned(2)
		if failed {
			return 0, false
		}
		dateOK := mo >= 1 && mo <= 12 && d >= 1 && d <= daysInMonth(y, mo)
		// " " in the format: std::ws
		st.ws()
		// %T
		h := readUnsigned(2)
		if h == -1 || h > 23 {
			return 0, false
		}
		if !readChr(':') {
			return 0, false
		}
		mi := readUnsigned(2)
		if mi == -1 || mi > 60 {
			return 0, false
		}
		if !readChr(':') {
			return 0, false
		}
		// %S with a fraction (duration in milliseconds)
		var buf []byte
		if dg := tryDigit(); dg != -1 {
			buf = append(buf, byte('0'+dg))
			if dg = tryDigit(); dg != -1 {
				buf = append(buf, byte('0'+dg))
			}
		}
		if c := st.peek(); c == '.' {
			st.get()
			buf = append(buf, '.')
			for prec := 3; prec > 0; prec-- {
				dg := tryDigit()
				if dg == -1 {
					break
				}
				buf = append(buf, byte('0'+dg))
			}
		}
		// std::from_chars(long double, fixed) puis round<milliseconds>
		intPart, frac := string(buf), ""
		if i := bytes.IndexByte(buf, '.'); i >= 0 {
			intPart, frac = string(buf[:i]), string(buf[i+1:])
		}
		if intPart == "" && frac == "" {
			return 0, false // "" or ".": from_chars fails
		}
		secMs := int64(0)
		for _, c := range intPart {
			secMs = secMs*10 + int64(c-'0')
		}
		secMs *= 1000
		f := int64(0)
		for k := 0; k < 3; k++ {
			f *= 10
			if k < len(frac) {
				f += int64(frac[k] - '0')
			}
		}
		secMs += f
		if !dateOK || secMs >= 60000 { // invalid date, or leap second rejected
			return 0, false
		}
		days := daysFromCivil(int64(y), mo, d)
		return days*86400000 + int64(h)*3600000 + int64(mi)*60000 + secMs, true
	}()
	if !ok || failed || st.fail {
		return 0, false
	}
	return ms, true
}

func daysInMonth(y, m int) int {
	switch m {
	case 2:
		if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// daysFromCivil returns the days since 1970-01-01 (Howard Hinnant's algorithm, the one
// of <chrono>).
func daysFromCivil(y int64, m, d int) int64 {
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 && y%400 != 0 {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := int64((153*mp+2)/5 + d - 1)
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}
