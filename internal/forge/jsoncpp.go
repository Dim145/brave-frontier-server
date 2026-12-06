package forge

// Port of jsoncpp 1.9.6 (the oracle's, vcpkg) reduced to what forge/ uses:
// Json::Value, Json::CharReaderBuilder (default settings and strictMode, error
// messages included: OurReader) and
// Json::StreamWriterBuilder{indentation "", emitUTF8 true} (compactJson,
// statusJson).
//
// What the port does not reproduce: the comments collected by the default reader
// (collectComments), which the writer would copy; no file read this way (the
// image's MST tables, forge-clears.jsonl) contains any.

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// jsonType is Json::ValueType.
type jsonType uint8

const (
	jsonNull jsonType = iota
	jsonInt
	jsonUint
	jsonReal
	jsonString
	jsonBool
	jsonArray
	jsonObject
)

// jsonValue is a Json::Value. An object keeps its members in a map; the
// iteration order is that of std::map<CZString> (bytes compared, memcmp then
// length), that is, the order of Go strings.
//
// Values are never modified after reading, except by the MstOverlay merges,
// which first copy what they change: sharing subtrees stands in for the C++
// copies.
type jsonValue struct {
	t   jsonType
	i   int64
	u   uint64
	f   float64
	s   string
	b   bool
	arr []*jsonValue
	obj map[string]*jsonValue
}

// jsonNullValue is Json::Value::nullSingleton().
var jsonNullValue = &jsonValue{}

func jsonInt64(v int64) *jsonValue    { return &jsonValue{t: jsonInt, i: v} }
func jsonDouble(v float64) *jsonValue { return &jsonValue{t: jsonReal, f: v} }
func jsonStr(v string) *jsonValue     { return &jsonValue{t: jsonString, s: v} }
func jsonBoolean(v bool) *jsonValue   { return &jsonValue{t: jsonBool, b: v} }
func newJSONObject() *jsonValue       { return &jsonValue{t: jsonObject, obj: map[string]*jsonValue{}} }
func newJSONArray() *jsonValue        { return &jsonValue{t: jsonArray} }
func jsonTextOrNull(s string) *jsonValue {
	if s == "" {
		return jsonNullValue
	}
	return jsonStr(s)
}

func (v *jsonValue) isNull() bool   { return v.t == jsonNull }
func (v *jsonValue) isString() bool { return v.t == jsonString }
func (v *jsonValue) isArray() bool  { return v.t == jsonArray }
func (v *jsonValue) isObject() bool { return v.t == jsonObject }

// isIntegralReal is IsIntegral(double): modf(d) == 0.
func isIntegralReal(d float64) bool {
	_, frac := math.Modf(d)
	return frac == 0
}

// isInt is Value::isInt(): an integral real within the range counts too.
func (v *jsonValue) isInt() bool {
	switch v.t {
	case jsonInt:
		return v.i >= math.MinInt32 && v.i <= math.MaxInt32
	case jsonUint:
		return v.u <= math.MaxInt32
	case jsonReal:
		return v.f >= math.MinInt32 && v.f <= math.MaxInt32 && isIntegralReal(v.f)
	}
	return false
}

// isInt64 is Value::isInt64().
func (v *jsonValue) isInt64() bool {
	switch v.t {
	case jsonInt:
		return true
	case jsonUint:
		return v.u <= math.MaxInt64
	case jsonReal:
		return v.f >= float64(math.MinInt64) && v.f < float64(math.MaxInt64) && isIntegralReal(v.f)
	}
	return false
}

// maxUInt64AsDouble: 2^64, to which double(maxUInt64) rounds.
const maxUInt64AsDouble = 18446744073709551615.0

// isUInt64 is Value::isUInt64().
func (v *jsonValue) isUInt64() bool {
	switch v.t {
	case jsonInt:
		return v.i >= 0
	case jsonUint:
		return true
	case jsonReal:
		return v.f >= 0 && v.f < maxUInt64AsDouble && isIntegralReal(v.f)
	}
	return false
}

// isIntegral is Value::isIntegral().
func (v *jsonValue) isIntegral() bool {
	switch v.t {
	case jsonInt, jsonUint:
		return true
	case jsonReal:
		return v.f >= float64(math.MinInt64) && v.f < maxUInt64AsDouble && isIntegralReal(v.f)
	}
	return false
}

// asInt is Value::asInt(), called only after isInt().
func (v *jsonValue) asInt() int32 {
	switch v.t {
	case jsonInt:
		return int32(v.i)
	case jsonUint:
		return int32(v.u)
	case jsonReal:
		return int32(v.f)
	case jsonBool:
		if v.b {
			return 1
		}
	}
	return 0
}

// asInt64 is Value::asInt64(), called only after isInt64().
func (v *jsonValue) asInt64() int64 {
	switch v.t {
	case jsonInt:
		return v.i
	case jsonUint:
		return int64(v.u)
	case jsonReal:
		return int64(v.f)
	case jsonBool:
		if v.b {
			return 1
		}
	}
	return 0
}

// asUInt64 is Value::asUInt64(), called only after isUInt64().
func (v *jsonValue) asUInt64() uint64 {
	switch v.t {
	case jsonInt:
		return uint64(v.i)
	case jsonUint:
		return v.u
	case jsonReal:
		return uint64(v.f)
	case jsonBool:
		if v.b {
			return 1
		}
	}
	return 0
}

// size is Value::size().
func (v *jsonValue) size() int {
	switch v.t {
	case jsonArray:
		return len(v.arr)
	case jsonObject:
		return len(v.obj)
	}
	return 0
}

// empty is Value::empty(): true for null and for an empty array or object.
func (v *jsonValue) empty() bool {
	if v.t == jsonNull || v.t == jsonArray || v.t == jsonObject {
		return v.size() == 0
	}
	return false
}

// isMember is Value::isMember(key). Identical to the C++: jsoncpp throws a LogicError on
// an array or a scalar; forge/ only calls it on objects.
func (v *jsonValue) isMember(key string) bool {
	if v.t != jsonObject {
		return false
	}
	_, ok := v.obj[key]
	return ok
}

// get is operator[](key) const: the member, or nullSingleton.
func (v *jsonValue) get(key string) *jsonValue {
	if v.t == jsonObject {
		if m, ok := v.obj[key]; ok {
			return m
		}
	}
	return jsonNullValue
}

// at is operator[](index) const.
func (v *jsonValue) at(i int) *jsonValue {
	if v.t == jsonArray && i >= 0 && i < len(v.arr) {
		return v.arr[i]
	}
	return jsonNullValue
}

// elems returns the elements of an array or the values of an object (key order),
// like the begin()/end() iteration; nothing for a scalar.
func (v *jsonValue) elems() []*jsonValue {
	switch v.t {
	case jsonArray:
		return v.arr
	case jsonObject:
		out := make([]*jsonValue, 0, len(v.obj))
		for _, k := range v.memberNames() {
			out = append(out, v.obj[k])
		}
		return out
	}
	return nil
}

// memberNames is getMemberNames(): the keys in std::map order.
func (v *jsonValue) memberNames() []string {
	if v.t != jsonObject {
		return nil
	}
	keys := make([]string, 0, len(v.obj))
	for k := range v.obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// set is operator[](key) = value: a null becomes an object.
func (v *jsonValue) set(key string, m *jsonValue) {
	if v.t == jsonNull {
		*v = jsonValue{t: jsonObject, obj: map[string]*jsonValue{}}
	}
	v.obj[key] = m
}

// member is the non-const operator[](key): the member, created null if missing.
func (v *jsonValue) member(key string) *jsonValue {
	if v.t == jsonNull {
		*v = jsonValue{t: jsonObject, obj: map[string]*jsonValue{}}
	}
	m, ok := v.obj[key]
	if !ok {
		m = &jsonValue{}
		v.obj[key] = m
	}
	return m
}

// append is Value::append(value): a null becomes an array.
func (v *jsonValue) append(m *jsonValue) {
	if v.t == jsonNull {
		v.t = jsonArray
	}
	v.arr = append(v.arr, m)
}

// shallowCopy copies the first level of an object (Json::Value merged = base
// before replacing some of its members).
func (v *jsonValue) shallowCopy() *jsonValue {
	c := *v
	if v.t == jsonObject {
		c.obj = make(map[string]*jsonValue, len(v.obj))
		for k, m := range v.obj {
			c.obj[k] = m
		}
	}
	if v.t == jsonArray {
		c.arr = slices.Clone(v.arr)
	}
	return &c
}

// ---------------------------------------------------------------------------
// Writing: StreamWriterBuilder{indentation "", emitUTF8 true}.

// jsonRealString is valueToString(double, false, 17, significantDigits):
// "%.17g", then ".0" if the text has neither a point nor an exponent.
func jsonRealString(f float64) string {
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

const hexDigits = "0123456789abcdef"

// appendJSONQuoted is valueToQuotedStringN(…, emitUTF8 = true): `"` and
// `\` escaped, \b \f \n \r \t, the other bytes < 0x20 as \u00xx
// (lowercase), the rest as is.
func appendJSONQuoted(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b = append(b, '\\', '"')
		case '\\':
			b = append(b, '\\', '\\')
		case '\b':
			b = append(b, '\\', 'b')
		case '\f':
			b = append(b, '\\', 'f')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\t':
			b = append(b, '\\', 't')
		default:
			if c < 0x20 {
				b = append(b, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xF])
			} else {
				b = append(b, c)
			}
		}
	}
	return append(b, '"')
}

// appendJSON writes v like BuiltStyledStreamWriter without indentation.
func appendJSON(b []byte, v *jsonValue) []byte {
	switch v.t {
	case jsonNull:
		return append(b, "null"...)
	case jsonInt:
		return strconv.AppendInt(b, v.i, 10)
	case jsonUint:
		return strconv.AppendUint(b, v.u, 10)
	case jsonReal:
		return append(b, jsonRealString(v.f)...)
	case jsonString:
		return appendJSONQuoted(b, v.s)
	case jsonBool:
		if v.b {
			return append(b, "true"...)
		}
		return append(b, "false"...)
	case jsonArray:
		if len(v.arr) == 0 {
			return append(b, "[]"...)
		}
		b = append(b, '[')
		for i, e := range v.arr {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJSON(b, e)
		}
		return append(b, ']')
	case jsonObject:
		if len(v.obj) == 0 {
			return append(b, "{}"...)
		}
		b = append(b, '{')
		for i, k := range v.memberNames() {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJSONQuoted(b, k)
			b = append(b, ':')
			b = appendJSON(b, v.obj[k])
		}
		return append(b, '}')
	}
	return b
}

// ---------------------------------------------------------------------------
// Reading: OurReader and OurFeatures from json_reader.cpp.

// jsonFeatures is OurFeatures, as CharReaderBuilder::newCharReader fills
// it.
type jsonFeatures struct {
	allowComments                bool
	allowTrailingCommas          bool
	strictRoot                   bool
	allowDroppedNullPlaceholders bool
	failIfExtra                  bool
	rejectDupKeys                bool
	allowSpecialFloats           bool
	skipBom                      bool
	stackLimit                   int
}

// jsonDefaultFeatures: CharReaderBuilder::setDefaults.
var jsonDefaultFeatures = jsonFeatures{
	allowComments:       true,
	allowTrailingCommas: true,
	skipBom:             true,
	stackLimit:          1000,
}

// jsonStrictFeatures: CharReaderBuilder::strictMode.
var jsonStrictFeatures = jsonFeatures{
	strictRoot:    true,
	failIfExtra:   true,
	rejectDupKeys: true,
	stackLimit:    1000,
}

type jsonTokenType uint8

const (
	tokEndOfStream jsonTokenType = iota
	tokObjectBegin
	tokObjectEnd
	tokArrayBegin
	tokArrayEnd
	tokString
	tokNumber
	tokTrue
	tokFalse
	tokNull
	tokNaN
	tokPosInf
	tokNegInf
	tokArraySeparator
	tokMemberSeparator
	tokComment
	tokError
)

type jsonToken struct {
	typ        jsonTokenType
	start, end int
}

type jsonErrorInfo struct {
	token   jsonToken
	message string
	extra   int // -1: no "See …" position
}

// jsonRuntimeError is Json::RuntimeError (throwRuntimeError), an exception
// that goes through CharReader::parse.
type jsonRuntimeError struct{ msg string }

func (e *jsonRuntimeError) Error() string { return e.msg }

type jsonReader struct {
	f       jsonFeatures
	doc     []byte
	begin   int
	end     int
	current int
	errors  []jsonErrorInfo
}

// jsonParse is CharReader::parse: the root, the text of
// getFormattedErrorMessages() and the success. rerr is the exception the C++
// would let through (stackLimit).
func jsonParse(doc []byte, f jsonFeatures) (root *jsonValue, errs string, ok bool, rerr error) {
	r := &jsonReader{f: f, doc: doc, end: len(doc)}
	defer func() {
		if p := recover(); p != nil {
			re, isRuntime := p.(*jsonRuntimeError)
			if !isRuntime {
				panic(p)
			}
			root, errs, ok, rerr = nil, "", false, re
		}
	}()
	if f.skipBom && len(doc) >= 3 && doc[0] == 0xEF && doc[1] == 0xBB && doc[2] == 0xBF {
		r.begin = 3
		r.current = 3
	}
	root = &jsonValue{}
	successful := r.readValue(root, 1)
	var token jsonToken
	r.readTokenSkippingComments(&token)
	if f.failIfExtra && token.typ != tokEndOfStream {
		r.addError("Extra non-whitespace after JSON value.", token, -1)
		return root, r.formattedErrors(), false, nil
	}
	if f.strictRoot && !root.isArray() && !root.isObject() {
		r.addError("A valid JSON document must be either an array or an object value.",
			jsonToken{typ: tokError, start: 0, end: len(doc)}, -1)
		return root, r.formattedErrors(), false, nil
	}
	return root, r.formattedErrors(), successful, nil
}

func (r *jsonReader) getNextChar() byte {
	if r.current == r.end {
		return 0
	}
	c := r.doc[r.current]
	r.current++
	return c
}

func (r *jsonReader) skipSpaces() {
	for r.current != r.end {
		switch r.doc[r.current] {
		case ' ', '\t', '\r', '\n':
			r.current++
		default:
			return
		}
	}
}

func (r *jsonReader) match(pattern string) bool {
	if r.end-r.current < len(pattern) {
		return false
	}
	for i := len(pattern) - 1; i >= 0; i-- {
		if r.doc[r.current+i] != pattern[i] {
			return false
		}
	}
	r.current += len(pattern)
	return true
}

func (r *jsonReader) readTokenSkippingComments(token *jsonToken) bool {
	success := r.readToken(token)
	if r.f.allowComments {
		for success && token.typ == tokComment {
			success = r.readToken(token)
		}
	}
	return success
}

func (r *jsonReader) readToken(token *jsonToken) bool {
	r.skipSpaces()
	token.start = r.current
	c := r.getNextChar()
	ok := true
	switch c {
	case '{':
		token.typ = tokObjectBegin
	case '}':
		token.typ = tokObjectEnd
	case '[':
		token.typ = tokArrayBegin
	case ']':
		token.typ = tokArrayEnd
	case '"':
		token.typ = tokString
		ok = r.readString()
	case '\'':
		ok = false // OurFeatures::allowSingleQuotes_ is always false here
	case '/':
		token.typ = tokComment
		ok = r.readComment()
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		token.typ = tokNumber
		r.readNumber(false)
	case '-':
		if r.readNumber(true) {
			token.typ = tokNumber
		} else {
			token.typ = tokNegInf
			ok = r.f.allowSpecialFloats && r.match("nfinity")
		}
	case '+':
		if r.readNumber(true) {
			token.typ = tokNumber
		} else {
			token.typ = tokPosInf
			ok = r.f.allowSpecialFloats && r.match("nfinity")
		}
	case 't':
		token.typ = tokTrue
		ok = r.match("rue")
	case 'f':
		token.typ = tokFalse
		ok = r.match("alse")
	case 'n':
		token.typ = tokNull
		ok = r.match("ull")
	case 'N':
		if r.f.allowSpecialFloats {
			token.typ = tokNaN
			ok = r.match("aN")
		} else {
			ok = false
		}
	case 'I':
		if r.f.allowSpecialFloats {
			token.typ = tokPosInf
			ok = r.match("nfinity")
		} else {
			ok = false
		}
	case ',':
		token.typ = tokArraySeparator
	case ':':
		token.typ = tokMemberSeparator
	case 0:
		// Identical to the C++: a null byte reads as the end of the text.
		token.typ = tokEndOfStream
	default:
		ok = false
	}
	if !ok {
		token.typ = tokError
	}
	token.end = r.current
	return ok
}

func (r *jsonReader) readComment() bool {
	c := r.getNextChar()
	switch c {
	case '*':
		for r.current+1 < r.end {
			c := r.getNextChar()
			if c == '*' && r.doc[r.current] == '/' {
				break
			}
		}
		return r.getNextChar() == '/'
	case '/':
		for r.current != r.end {
			c := r.getNextChar()
			if c == '\n' {
				break
			}
			if c == '\r' {
				if r.current != r.end && r.doc[r.current] == '\n' {
					r.getNextChar()
				}
				break
			}
		}
		return true
	}
	return false
}

// readNumber advances over [digits][.digits][e[+-]digits]; false only
// for "-I" / "+I" (infinities).
func (r *jsonReader) readNumber(checkInf bool) bool {
	p := r.current
	if checkInf && p != r.end && r.doc[p] == 'I' {
		p++
		r.current = p
		return false
	}
	c := byte('0')
	step := func() {
		r.current = p
		if p < r.end {
			c = r.doc[p]
			p++
		} else {
			c = 0
		}
	}
	for c >= '0' && c <= '9' {
		step()
	}
	if c == '.' {
		step()
		for c >= '0' && c <= '9' {
			step()
		}
	}
	if c == 'e' || c == 'E' {
		step()
		if c == '+' || c == '-' {
			step()
		}
		for c >= '0' && c <= '9' {
			step()
		}
	}
	return true
}

func (r *jsonReader) readString() bool {
	var c byte
	for r.current != r.end {
		c = r.getNextChar()
		if c == '\\' {
			r.getNextChar()
		} else if c == '"' {
			break
		}
	}
	return c == '"'
}

func (r *jsonReader) readValue(v *jsonValue, depth int) bool {
	if depth > r.f.stackLimit {
		panic(&jsonRuntimeError{"Exceeded stackLimit in readValue()."})
	}
	var token jsonToken
	r.readTokenSkippingComments(&token)
	successful := true
	switch token.typ {
	case tokObjectBegin:
		successful = r.readObject(token, v, depth)
	case tokArrayBegin:
		successful = r.readArray(v, depth)
	case tokNumber:
		successful = r.decodeNumberInto(token, v)
	case tokString:
		s, ok := r.decodeString(token)
		if ok {
			*v = jsonValue{t: jsonString, s: s}
		}
		successful = ok
	case tokTrue:
		*v = jsonValue{t: jsonBool, b: true}
	case tokFalse:
		*v = jsonValue{t: jsonBool}
	case tokNull:
		*v = jsonValue{}
	case tokNaN:
		*v = jsonValue{t: jsonReal, f: math.NaN()}
	case tokPosInf:
		*v = jsonValue{t: jsonReal, f: math.Inf(1)}
	case tokNegInf:
		*v = jsonValue{t: jsonReal, f: math.Inf(-1)}
	case tokArraySeparator, tokObjectEnd, tokArrayEnd:
		if r.f.allowDroppedNullPlaceholders {
			r.current--
			*v = jsonValue{}
			break
		}
		return r.addError("Syntax error: value, object or array expected.", token, -1)
	default:
		return r.addError("Syntax error: value, object or array expected.", token, -1)
	}
	return successful
}

func (r *jsonReader) readObject(_ jsonToken, v *jsonValue, depth int) bool {
	*v = jsonValue{t: jsonObject, obj: map[string]*jsonValue{}}
	var tokenName jsonToken
	name := ""
	for r.readTokenSkippingComments(&tokenName) {
		// Identical to the C++: "name" is the key of the previous member; a trailing comma
		// after an empty key therefore passes even in strictMode.
		if tokenName.typ == tokObjectEnd && (name == "" || r.f.allowTrailingCommas) {
			return true
		}
		name = ""
		if tokenName.typ == tokString {
			s, ok := r.decodeString(tokenName)
			if !ok {
				return r.recoverFromError(tokObjectEnd)
			}
			name = s
		} else {
			break // OurFeatures::allowNumericKeys_ is always false here
		}
		if r.f.rejectDupKeys && v.isMember(name) {
			return r.addErrorAndRecover("Duplicate key: '"+name+"'", tokenName, tokObjectEnd)
		}
		var colon jsonToken
		if !r.readToken(&colon) || colon.typ != tokMemberSeparator {
			return r.addErrorAndRecover("Missing ':' after object member name", colon, tokObjectEnd)
		}
		child := v.member(name)
		if !r.readValue(child, depth+1) {
			return r.recoverFromError(tokObjectEnd)
		}
		var comma jsonToken
		if !r.readTokenSkippingComments(&comma) ||
			(comma.typ != tokObjectEnd && comma.typ != tokArraySeparator && comma.typ != tokComment) {
			return r.addErrorAndRecover("Missing ',' or '}' in object declaration", comma, tokObjectEnd)
		}
		finalizeTokenOk := true
		for comma.typ == tokComment && finalizeTokenOk {
			finalizeTokenOk = r.readTokenSkippingComments(&comma)
		}
		if comma.typ == tokObjectEnd {
			return true
		}
	}
	return r.addErrorAndRecover("Missing '}' or object member name", tokenName, tokObjectEnd)
}

func (r *jsonReader) readArray(v *jsonValue, depth int) bool {
	*v = jsonValue{t: jsonArray}
	index := 0
	for {
		r.skipSpaces()
		if r.current != r.end && r.doc[r.current] == ']' &&
			(index == 0 || (r.f.allowTrailingCommas && !r.f.allowDroppedNullPlaceholders)) {
			var endArray jsonToken
			r.readToken(&endArray)
			return true
		}
		child := &jsonValue{}
		v.arr = append(v.arr, child)
		index++
		if !r.readValue(child, depth+1) {
			return r.recoverFromError(tokArrayEnd)
		}
		var token jsonToken
		ok := r.readTokenSkippingComments(&token)
		if !ok || (token.typ != tokArraySeparator && token.typ != tokArrayEnd) {
			return r.addErrorAndRecover("Missing ',' or ']' in array declaration", token, tokArrayEnd)
		}
		if token.typ == tokArrayEnd {
			return true
		}
	}
}

// decodeNumberInto is decodeNumber(token): integer if possible (Int64, or
// UInt64 beyond maxInt64), otherwise decodeDouble.
func (r *jsonReader) decodeNumberInto(token jsonToken, v *jsonValue) bool {
	cur := token.start
	negative := r.doc[cur] == '-'
	if negative {
		cur++
	}
	const positiveThreshold = math.MaxUint64 / 10
	const positiveLastDigit = math.MaxUint64 % 10
	const negativeThreshold = uint64(-(math.MinInt64 / 10))
	const negativeLastDigit = uint64(-(math.MinInt64 % 10))
	threshold, maxLast := uint64(positiveThreshold), uint64(positiveLastDigit)
	if negative {
		threshold, maxLast = negativeThreshold, negativeLastDigit
	}
	var value uint64
	for cur < token.end {
		c := r.doc[cur]
		cur++
		if c < '0' || c > '9' {
			return r.decodeDouble(token, v)
		}
		digit := uint64(c - '0')
		if value >= threshold {
			if value > threshold || cur != token.end || digit > maxLast {
				return r.decodeDouble(token, v)
			}
		}
		value = value*10 + digit
	}
	switch {
	case negative:
		// Identical to the C++: "-" alone is worth 0.
		last := value % 10
		*v = jsonValue{t: jsonInt, i: -int64(value/10)*10 - int64(last)}
	case value <= math.MaxInt64:
		*v = jsonValue{t: jsonInt, i: int64(value)}
	default:
		*v = jsonValue{t: jsonUint, u: value}
	}
	return true
}

// decodeDouble is "IStringStream is(text); is >> value" (libstdc++'s num_get
// then strtod), with jsoncpp's infinities for an overflow.
func (r *jsonReader) decodeDouble(token jsonToken, v *jsonValue) bool {
	text := string(r.doc[token.start:token.end])
	value, ok := numGetDouble(text)
	if !ok {
		switch {
		case value == math.MaxFloat64:
			value = math.Inf(1)
		case value == -math.MaxFloat64:
			value = math.Inf(-1)
		case !math.IsInf(value, 0):
			return r.addError("'"+text+"' is not a number.", token, -1)
		}
	}
	*v = jsonValue{t: jsonReal, f: value}
	return true
}

// numGetDouble reproduces libstdc++'s num_get<char>::do_get(double) in the "C"
// locale: sign, digits, point, exponent (only after digits), then strtod on
// what was collected, which must be read entirely; an overflow gives ±DBL_MAX
// and the failure.
func numGetDouble(text string) (float64, bool) {
	i := 0
	acc := make([]byte, 0, len(text))
	if i < len(text) && (text[i] == '+' || text[i] == '-') {
		acc = append(acc, text[i])
		i++
	}
	mantissa := false
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		acc = append(acc, text[i])
		mantissa = true
		i++
	}
	if i < len(text) && text[i] == '.' {
		acc = append(acc, '.')
		i++
		for i < len(text) && text[i] >= '0' && text[i] <= '9' {
			acc = append(acc, text[i])
			mantissa = true
			i++
		}
	}
	if mantissa && i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		acc = append(acc, 'e')
		i++
		if i < len(text) && (text[i] == '+' || text[i] == '-') {
			acc = append(acc, text[i])
			i++
		}
		for i < len(text) && text[i] >= '0' && text[i] <= '9' {
			acc = append(acc, text[i])
			i++
		}
	}
	s := string(acc)
	if !strtodWhole(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if math.IsInf(f, 1) {
		return math.MaxFloat64, false
	}
	if math.IsInf(f, -1) {
		return -math.MaxFloat64, false
	}
	if err != nil {
		if ne, isNum := err.(*strconv.NumError); isNum && ne.Err == strconv.ErrRange {
			return f, true // underflow: strtod returns 0 or a denormal
		}
		return 0, false
	}
	return f, true
}

// strtodWhole reports whether strtod would read all of s ([+-]digits[.digits][e[+-]digits]).
func strtodWhole(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && s[i] == 'e' {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		exp := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
			exp++
		}
		if exp == 0 {
			return false // strtod stops before the "e": the rest is not read
		}
		i = j
	}
	return i == len(s)
}

// decodeString is decodeString(token, decoded).
func (r *jsonReader) decodeString(token jsonToken) (string, bool) {
	out := make([]byte, 0, token.end-token.start)
	cur := token.start + 1
	end := token.end - 1
	for cur != end {
		c := r.doc[cur]
		cur++
		if c == '"' {
			break
		}
		if c != '\\' {
			out = append(out, c)
			continue
		}
		if cur == end {
			return "", r.addError("Empty escape sequence in string", token, cur)
		}
		escape := r.doc[cur]
		cur++
		switch escape {
		case '"':
			out = append(out, '"')
		case '/':
			out = append(out, '/')
		case '\\':
			out = append(out, '\\')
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
			cp, ok := r.decodeUnicodeCodePoint(token, &cur, end)
			if !ok {
				return "", false
			}
			out = appendCodePointUTF8(out, cp)
		default:
			return "", r.addError("Bad escape sequence in string", token, cur)
		}
	}
	return string(out), true
}

func (r *jsonReader) decodeUnicodeCodePoint(token jsonToken, cur *int, end int) (uint32, bool) {
	unicode, ok := r.decodeUnicodeEscapeSequence(token, cur, end)
	if !ok {
		return 0, false
	}
	if unicode >= 0xD800 && unicode <= 0xDBFF {
		if end-*cur < 6 {
			return 0, r.addError("additional six characters expected to parse unicode surrogate pair.", token, *cur)
		}
		c1 := r.doc[*cur]
		*cur++
		if c1 == '\\' {
			c2 := r.doc[*cur]
			*cur++
			if c2 == 'u' {
				pair, ok := r.decodeUnicodeEscapeSequence(token, cur, end)
				if !ok {
					return 0, false
				}
				return 0x10000 + ((unicode & 0x3FF) << 10) + (pair & 0x3FF), true
			}
		}
		return 0, r.addError("expecting another \\u token to begin the second half of a unicode surrogate pair", token, *cur)
	}
	return unicode, true
}

func (r *jsonReader) decodeUnicodeEscapeSequence(token jsonToken, cur *int, end int) (uint32, bool) {
	if end-*cur < 4 {
		return 0, r.addError("Bad unicode escape sequence in string: four digits expected.", token, *cur)
	}
	var unicode uint32
	for k := 0; k < 4; k++ {
		c := r.doc[*cur]
		*cur++
		unicode *= 16
		switch {
		case c >= '0' && c <= '9':
			unicode += uint32(c - '0')
		case c >= 'a' && c <= 'f':
			unicode += uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			unicode += uint32(c-'A') + 10
		default:
			return 0, r.addError("Bad unicode escape sequence in string: hexadecimal digit expected.", token, *cur)
		}
	}
	return unicode, true
}

// appendCodePointUTF8 is codePointToUTF8 (lone surrogates encoded as is).
func appendCodePointUTF8(b []byte, cp uint32) []byte {
	switch {
	case cp <= 0x7F:
		return append(b, byte(cp))
	case cp <= 0x7FF:
		return append(b, 0xC0|byte(0x1F&(cp>>6)), 0x80|byte(0x3F&cp))
	case cp <= 0xFFFF:
		return append(b, 0xE0|byte(0xF&(cp>>12)), 0x80|byte(0x3F&(cp>>6)), 0x80|byte(0x3F&cp))
	case cp <= 0x10FFFF:
		return append(b, 0xF0|byte(0x7&(cp>>18)), 0x80|byte(0x3F&(cp>>12)), 0x80|byte(0x3F&(cp>>6)), 0x80|byte(0x3F&cp))
	}
	return b
}

func (r *jsonReader) addError(message string, token jsonToken, extra int) bool {
	r.errors = append(r.errors, jsonErrorInfo{token: token, message: message, extra: extra})
	return false
}

func (r *jsonReader) recoverFromError(skipUntil jsonTokenType) bool {
	errorCount := len(r.errors)
	var skip jsonToken
	for {
		if !r.readToken(&skip) {
			r.errors = r.errors[:errorCount]
		}
		if skip.typ == skipUntil || skip.typ == tokEndOfStream {
			break
		}
	}
	r.errors = r.errors[:errorCount]
	return false
}

func (r *jsonReader) addErrorAndRecover(message string, token jsonToken, skipUntil jsonTokenType) bool {
	r.addError(message, token, -1)
	return r.recoverFromError(skipUntil)
}

// lineAndColumn is getLocationLineAndColumn(location).
func (r *jsonReader) lineAndColumn(location int) string {
	cur := r.begin
	lastLineStart := cur
	line := 0
	for cur < location && cur != r.end {
		c := r.doc[cur]
		cur++
		if c == '\r' {
			if cur != r.end && r.doc[cur] == '\n' {
				cur++
			}
			lastLineStart = cur
			line++
		} else if c == '\n' {
			lastLineStart = cur
			line++
		}
	}
	column := location - lastLineStart + 1
	line++
	return "Line " + strconv.Itoa(line) + ", Column " + strconv.Itoa(column)
}

// formattedErrors is getFormattedErrorMessages().
func (r *jsonReader) formattedErrors() string {
	var b strings.Builder
	for _, e := range r.errors {
		b.WriteString("* " + r.lineAndColumn(e.token.start) + "\n")
		b.WriteString("  " + e.message + "\n")
		if e.extra >= 0 {
			b.WriteString("See " + r.lineAndColumn(e.extra) + " for detail.\n")
		}
	}
	return b.String()
}

// trimJSONErrors removes the trailing "\n" and spaces from the error text, like
// parseStrict / parseStrictJson.
func trimJSONErrors(errs string) string {
	return strings.TrimRight(errs, "\n ")
}
