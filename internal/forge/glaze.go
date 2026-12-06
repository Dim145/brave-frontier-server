package forge

// glaze 6.5.1 reading of the structures that forge/ describes by hand (glz::meta of
// RulesLoad.cpp, StarterPack.cpp; aggregate reflection of Tuning.cpp,
// Capture.cpp). The generated packets go through internal/packets; this reader
// takes its rules (whitespace, keys compared byte by byte, skip_value, strings,
// booleans, null of std::optional) and hands it the integers (glz::atoi).
//
// Later batches can use it for their own handwritten structures (ForgeOffer of
// Exchange.cpp…): ReadStrictFields.

import (
	"bytes"
	"errors"
	"strconv"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// GlzError is a read error: glz::error_ctx (code = name of the
// glz::error_code, Offset = count, Detail = custom_error_message).
type GlzError struct {
	Code   string
	Offset int
	Detail string
}

func (e *GlzError) Error() string {
	s := "glaze: " + e.Code + " (octet " + strconv.Itoa(e.Offset) + ")"
	if e.Detail != "" {
		s += " " + e.Detail
	}
	return s
}

// GlzField is a member of a handwritten glz::object: its key, whether it is
// required under error_on_missing_keys (everything except std::optional) and its reader.
type GlzField struct {
	Key      string
	Required bool
	Read     func(r *GlzReader)
}

// GlzReader follows glaze's iterator over a text; the end of the text reads as a
// null byte.
type GlzReader struct {
	data []byte
	pos  int
	err  *GlzError
	opts packets.Options
}

// NewGlzReader prepares the reading of data with the given glaze options.
func NewGlzReader(data []byte, o packets.Options) *GlzReader {
	return &GlzReader{data: data, opts: o}
}

// Err returns the read error, or nil.
func (r *GlzReader) Err() error {
	if r.err == nil {
		return nil
	}
	return r.err
}

// Failed reports whether an error has already stopped the reading.
func (r *GlzReader) Failed() bool { return r.err != nil }

// Read reads the root value with read, then applies validate_trailing_whitespace;
// glz::read returns no_read_input on an empty text.
func (r *GlzReader) Read(read func(r *GlzReader)) error {
	if len(r.data) == 0 {
		r.fail("no_read_input")
		return r.Err()
	}
	r.skipWS()
	read(r)
	if r.err == nil && r.opts.ValidateTrailingWhitespace && r.pos < len(r.data) {
		r.skipWS()
		if r.pos != len(r.data) {
			r.fail("syntax_error")
		}
	}
	return r.Err()
}

func (r *GlzReader) at(i int) byte {
	if i < len(r.data) {
		return r.data[i]
	}
	return 0
}

func (r *GlzReader) cur() byte { return r.at(r.pos) }

func (r *GlzReader) fail(code string) {
	if r.err == nil {
		r.err = &GlzError{Code: code, Offset: r.pos}
	}
}

func (r *GlzReader) skipWS() {
	for {
		switch r.cur() {
		case ' ', '\t', '\n', '\r':
			r.pos++
		default:
			return
		}
	}
}

func (r *GlzReader) match(c byte, code string) bool {
	if r.cur() != c {
		r.fail(code)
		return false
	}
	r.pos++
	return true
}

func (r *GlzReader) matchLit(lit string) bool {
	for i := 0; i < len(lit); i++ {
		if r.at(r.pos+i) != lit[i] {
			r.fail("syntax_error")
			return false
		}
	}
	r.pos += len(lit)
	return true
}

// skipStringView advances to the unescaped closing quote (the position follows the
// opening quote and ends on the closing one).
func (r *GlzReader) skipStringView(code string) bool {
	i := r.pos
	for {
		j := bytes.IndexByte(r.data[i:], '"')
		if j < 0 {
			r.pos = len(r.data)
			r.fail(code)
			return false
		}
		q := i + j
		k := q - 1
		for k >= 0 && r.data[k] == '\\' {
			k--
		}
		if (q-k)%2 == 1 {
			r.pos = q
			return true
		}
		i = q + 1
	}
}

// nextKey returns the raw key of the next member, the position on its value; false at
// the end of the object ("}" read) or on error.
func (r *GlzReader) nextKey(first *bool) ([]byte, bool) {
	if r.err != nil {
		return nil, false
	}
	if r.cur() == '}' {
		r.pos++
		return nil, false
	}
	if *first {
		*first = false
	} else {
		if !r.match(',', "expected_comma") {
			return nil, false
		}
		r.skipWS()
	}
	if !r.match('"', "expected_quote") {
		return nil, false
	}
	start := r.pos
	if !r.skipStringView("expected_quote") {
		return nil, false
	}
	key := r.data[start:r.pos]
	r.pos++
	r.skipWS()
	if !r.match(':', "expected_colon") {
		return nil, false
	}
	r.skipWS()
	return key, true
}

func (r *GlzReader) endMember() {
	if r.err == nil {
		r.skipWS()
	}
}

// skipValue is skip_value without validate_skipped: very permissive.
func (r *GlzReader) skipValue() {
	if r.err != nil {
		return
	}
	for {
		switch r.cur() {
		case '{':
			r.pos++
			r.skipUntilClosed('{', '}')
			return
		case '[':
			r.pos++
			r.skipUntilClosed('[', ']')
			return
		case '"':
			r.pos++
			if r.skipStringView("expected_quote") {
				r.pos++
			}
			return
		case ',', '}', ']':
			return
		case 0:
			r.fail("unexpected_end")
			return
		default:
			r.pos++
		}
	}
}

func (r *GlzReader) skipUntilClosed(open, close byte) {
	depth := 1
	for r.pos < len(r.data) {
		switch r.data[r.pos] {
		case '"':
			r.pos++
			if !r.skipStringView("expected_quote") {
				return
			}
			r.pos++
		case open:
			r.pos++
			depth++
		case close:
			r.pos++
			depth--
			if depth == 0 {
				return
			}
		default:
			r.pos++
		}
	}
	r.fail("unexpected_end")
}

// Object reads a glz::object: unknown key rejected (error_on_unknown_keys) or
// skipped; on closing, under error_on_missing_keys, the first missing required
// member (declaration order) gives missing_key and its name.
func (r *GlzReader) Object(fields []GlzField) {
	if r.err != nil {
		return
	}
	if !r.match('{', "expected_brace") {
		return
	}
	r.skipWS()
	seen := make([]bool, len(fields))
	for first := true; ; {
		key, ok := r.nextKey(&first)
		if !ok {
			if r.err == nil && r.opts.ErrorOnMissingKeys {
				for i, f := range fields {
					if f.Required && !seen[i] {
						r.fail("missing_key")
						r.err.Detail = f.Key
						break
					}
				}
			}
			return
		}
		idx := -1
		for i := range fields {
			if fields[i].Key == string(key) {
				idx = i
				break
			}
		}
		if idx < 0 {
			if r.opts.ErrorOnUnknownKeys {
				r.fail("unknown_key")
				return
			}
			r.skipValue()
		} else {
			fields[idx].Read(r)
			seen[idx] = true
		}
		r.endMember()
	}
}

// Map reads a std::map<std::string, T>: each key is a JSON string (escapes
// handled); member reads the value of that key.
func (r *GlzReader) Map(member func(key string)) {
	if r.err != nil {
		return
	}
	if !r.match('{', "expected_brace") {
		return
	}
	r.skipWS()
	if r.cur() == '}' {
		r.pos++
		return
	}
	for {
		var key string
		r.String(&key)
		if r.err != nil {
			return
		}
		r.skipWS()
		if !r.match(':', "expected_colon") {
			return
		}
		r.skipWS()
		member(key)
		if r.err != nil {
			return
		}
		r.skipWS()
		switch r.cur() {
		case ',':
			r.pos++
			r.skipWS()
		case '}':
			r.pos++
			return
		default:
			r.fail("expected_brace")
			return
		}
	}
}

// Array reads a std::vector<T>: elem reads element i (0, 1, …).
func (r *GlzReader) Array(elem func(i int)) {
	if r.err != nil {
		return
	}
	if !r.match('[', "expected_bracket") {
		return
	}
	r.skipWS()
	if r.cur() == ']' {
		r.pos++
		return
	}
	for i := 0; r.pos < len(r.data); i++ {
		elem(i)
		if r.err != nil {
			return
		}
		r.skipWS()
		switch r.cur() {
		case ',':
			r.pos++
			r.skipWS()
		case ']':
			r.pos++
			return
		default:
			r.fail("expected_bracket")
			return
		}
	}
	r.fail("unexpected_end")
}

// Null consumes "null" if the value starts with "n" (nullable reader).
func (r *GlzReader) Null() bool {
	if r.err != nil || r.cur() != 'n' {
		return false
	}
	r.pos++
	return r.matchLit("ull")
}

// String reads a std::string: standard escapes and \u (surrogate pairs), raw
// control character rejected, non-ASCII bytes copied.
func (r *GlzReader) String(dst *string) {
	if r.err != nil {
		return
	}
	if !r.match('"', "expected_quote") {
		return
	}
	start := r.pos
	end := start
	for {
		if end >= len(r.data) {
			r.pos = end
			r.fail("unexpected_end")
			return
		}
		c := r.data[end]
		if c == '"' {
			break
		}
		if c == '\\' {
			end++
		}
		end++
	}
	out := make([]byte, 0, end-start)
	for s := start; s < end; {
		c := r.data[s]
		if c < 0x20 {
			r.pos = s
			r.fail("syntax_error")
			return
		}
		if c != '\\' {
			out = append(out, c)
			s++
			continue
		}
		s++
		e := r.at(s)
		if e == 'u' {
			cp, after, ok := r.unicodeEscape(s + 1)
			if !ok {
				r.pos = s + 1
				r.fail("unicode_escape_conversion_failure")
				return
			}
			out = appendCodePointUTF8(out, cp)
			s = after
			continue
		}
		u := glzUnescape(e)
		if u == 0 {
			r.pos = s
			r.fail("invalid_escape")
			return
		}
		out = append(out, u)
		s++
	}
	r.pos = end + 1
	*dst = string(out)
}

func glzUnescape(c byte) byte {
	switch c {
	case '"':
		return '"'
	case '/':
		return '/'
	case '\\':
		return '\\'
	case 'b':
		return '\b'
	case 'f':
		return '\f'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	}
	return 0
}

func (r *GlzReader) hex4(i int) (uint32, bool) {
	var v uint32
	for k := 0; k < 4; k++ {
		c := r.at(i + k)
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

// unicodeEscape is handle_unicode_code_point: i follows "\u".
func (r *GlzReader) unicodeEscape(i int) (uint32, int, bool) {
	high, ok := r.hex4(i)
	if !ok {
		return 0, 0, false
	}
	i += 4
	if high&0xF800 != 0xD800 {
		return high, i, true
	}
	if high&0xFC00 != 0xD800 || r.at(i) != '\\' || r.at(i+1) != 'u' {
		return 0, 0, false
	}
	low, ok := r.hex4(i + 2)
	if !ok || low&0xFC00 != 0xDC00 {
		return 0, 0, false
	}
	return (high&0x3FF)<<10 | (low & 0x3FF) + 0x10000, i + 6, true
}

// Bool reads true/false (from<JSON, bool>).
func (r *GlzReader) Bool(dst *bool) {
	if r.err != nil {
		return
	}
	if len(r.data)-r.pos < 4 {
		r.fail("expected_true_or_false")
		return
	}
	w := string(r.data[r.pos : r.pos+4])
	r.pos += 4
	if w == "true" {
		*dst = true
		return
	}
	if r.pos >= len(r.data) {
		r.fail("unexpected_end")
		return
	}
	if w == "fals" && r.cur() == 'e' {
		*dst = false
		r.pos++
		return
	}
	r.fail("expected_true_or_false")
}

// integer hands an integer to glz::atoi (internal/packets) then advances by what
// it read: [-]digits[(e|E)[+]digits].
func (r *GlzReader) integer(p packets.Packet, signed bool) {
	if r.err != nil {
		return
	}
	end := r.pos
	for {
		switch c := r.at(end); {
		case c >= '0' && c <= '9', c == '-', c == '+', c == '.', c == 'e', c == 'E':
			end++
			continue
		}
		break
	}
	if end == r.pos {
		r.fail("parse_number_failure")
		return
	}
	if err := packets.UnmarshalWith(r.data[r.pos:end], p, packets.Options{}); err != nil {
		var pe *packets.Error
		if errors.As(err, &pe) {
			r.err = &GlzError{Code: pe.Code, Offset: r.pos + pe.Offset}
			return
		}
		r.fail("parse_number_failure")
		return
	}
	n := r.pos
	if signed && r.at(n) == '-' {
		n++
	}
	for r.at(n) >= '0' && r.at(n) <= '9' {
		n++
	}
	if c := r.at(n); c == 'e' || c == 'E' {
		n++
		if r.at(n) == '+' {
			n++
		}
		for r.at(n) >= '0' && r.at(n) <= '9' {
			n++
		}
	}
	r.pos = n
}

// Int32 reads an int32_t.
func (r *GlzReader) Int32(dst *int32) {
	v := packets.I32Int(*dst)
	r.integer(&v, true)
	*dst = int32(v)
}

// Int64 reads an int64_t.
func (r *GlzReader) Int64(dst *int64) {
	v := packets.I64Int(*dst)
	r.integer(&v, true)
	*dst = int64(v)
}

// Uint32 reads a uint32_t.
func (r *GlzReader) Uint32(dst *uint32) {
	v := packets.U32Int(*dst)
	r.integer(&v, false)
	*dst = uint32(v)
}

// Float64 reads a double (strict JSON number, rounded to nearest).
func (r *GlzReader) Float64(dst *float64) {
	if r.err != nil {
		return
	}
	p := r.pos
	start := p
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	bad := func() { r.fail("parse_number_failure") }
	if r.at(p) == '-' {
		p++
		if !isDigit(r.at(p)) {
			bad()
			return
		}
	}
	startDigits := p
	for isDigit(r.at(p)) {
		p++
	}
	if nd := p - startDigits; nd == 0 || (r.at(startDigits) == '0' && nd > 1) {
		bad()
		return
	}
	if r.at(p) == '.' {
		p++
		before := p
		for isDigit(r.at(p)) {
			p++
		}
		if p == before {
			bad()
			return
		}
	}
	if c := r.at(p); c == 'e' || c == 'E' {
		loc := p
		p++
		if c := r.at(p); c == '-' || c == '+' {
			p++
		}
		if !isDigit(r.at(p)) {
			p = loc
		} else {
			for isDigit(r.at(p)) {
				p++
			}
		}
	}
	r.pos = p
	f, err := strconv.ParseFloat(string(r.data[start:p]), 64)
	*dst = f
	if err != nil {
		bad()
	}
}

// OptInt32 reads a std::optional<int32_t>.
func (r *GlzReader) OptInt32(dst **int32) {
	if r.Null() {
		*dst = nil
		return
	}
	if r.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(int32)
	}
	r.Int32(*dst)
}

// OptString reads a std::optional<std::string>.
func (r *GlzReader) OptString(dst **string) {
	if r.Null() {
		*dst = nil
		return
	}
	if r.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(string)
	}
	r.String(*dst)
}

// OptBool reads a std::optional<bool>.
func (r *GlzReader) OptBool(dst **bool) {
	if r.Null() {
		*dst = nil
		return
	}
	if r.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(bool)
	}
	r.Bool(*dst)
}

// OptFloat64 reads a std::optional<double>.
func (r *GlzReader) OptFloat64(dst **float64) {
	if r.Null() {
		*dst = nil
		return
	}
	if r.err != nil {
		return
	}
	if *dst == nil {
		*dst = new(float64)
	}
	r.Float64(*dst)
}

// Int32s reads a std::vector<int32_t>.
func (r *GlzReader) Int32s(dst *[]int32) {
	out := (*dst)[:0]
	r.Array(func(int) {
		var v int32
		r.Int32(&v)
		out = append(out, v)
	})
	*dst = out
}

// ReadStrictFields is readStrict(out, text) for a handwritten structure:
// kStrictOpts (unknown key, missing required key, text after the value:
// errors); the error text (plainReadError), or nil.
func ReadStrictFields(text string, fields []GlzField) *string {
	r := NewGlzReader([]byte(text), kStrictOpts)
	if err := r.Read(func(r *GlzReader) { r.Object(fields) }); err != nil {
		s := PlainReadError(err, []byte(text))
		return &s
	}
	return nil
}

// kStrictOpts is forge::kStrictOpts (ArchiveOverlay.hpp).
var kStrictOpts = packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true}

// ReadStrict is forge::readStrict(out, text) for a generated packet: the
// error text (plainReadError), or nil.
func ReadStrict[T any, P util.PacketPtr[T]](out *T, text string) *string {
	err := packets.UnmarshalWith([]byte(text), P(out), kStrictOpts)
	if err == nil {
		return nil
	}
	err = withMissingKey[T](err, []byte(text))
	s := PlainReadError(err, []byte(text))
	return &s
}

// ReadStrictSlice is forge::readStrict(out, text) for a std::vector<T> of
// packets at the top level.
func ReadStrictSlice[T any, P util.PacketPtr[T]](out *[]T, text string) *string {
	r := NewGlzReader([]byte(text), kStrictOpts)
	items := (*out)[:0]
	err := r.Read(func(r *GlzReader) {
		r.Array(func(int) {
			if r.err != nil {
				return
			}
			var v T
			start := r.pos
			raw, ok := r.delimit()
			if !ok {
				return
			}
			if err := packets.UnmarshalWith(raw, P(&v), kStrictOpts); err != nil {
				var pe *packets.Error
				if errors.As(err, &pe) {
					r.err = &GlzError{Code: pe.Code, Offset: start + pe.Offset}
					if pe.Code == "missing_key" {
						if key, found := missingKeyOf(typeOf[T](), raw, pe.Offset); found {
							r.err.Detail = key
						}
					}
				} else {
					r.fail("syntax_error")
				}
			}
			items = append(items, v)
		})
	})
	*out = items
	if err != nil {
		s := PlainReadError(err, []byte(text))
		return &s
	}
	return nil
}

// delimit returns the bytes of the next value and advances past it.
func (r *GlzReader) delimit() ([]byte, bool) {
	start := r.pos
	jr := util.NewJSONReader(r.data[start:])
	if err := jr.Skip(); err != nil {
		var je *util.JSONError
		if errors.As(err, &je) {
			r.err = &GlzError{Code: je.Code, Offset: start + je.Offset}
		} else {
			r.fail("syntax_error")
		}
		return nil, false
	}
	r.pos = start + jr.Offset()
	return r.data[start:r.pos], true
}

// glzFormatError approximates glz::format_error(ec, text) (logs only):
// "line:column: code", the offending line and a "^" under the position;
// the code alone if the position is outside the text.
func glzFormatError(err error, text []byte) string {
	code, detail, at, ok := readErrorParts(err)
	if !ok {
		return err.Error()
	}
	out := code
	if at < len(text) {
		lineStart := bytes.LastIndexByte(text[:at], '\n') + 1
		lineEnd := bytes.IndexByte(text[at:], '\n')
		if lineEnd < 0 {
			lineEnd = len(text)
		} else {
			lineEnd += at
		}
		line := bytes.Count(text[:at], []byte{'\n'}) + 1
		column := at - lineStart + 1
		out = strconv.Itoa(line) + ":" + strconv.Itoa(column) + ": " + code + "\n   " +
			string(text[lineStart:lineEnd]) + "\n   " + string(bytes.Repeat([]byte{' '}, column-1)) + "^"
	}
	if detail != "" {
		out += "; " + detail
	}
	return out
}
