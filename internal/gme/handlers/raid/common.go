package raid

// Conversions of the C++ library used by the raid handlers, and the reading of RaidHelperPeek
// (glz::raw_json).

import (
	"math"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). Without an installed cache, an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// theCacheRaidMissionPoints is theServer()->cache().raidMissionPointMst().
func theCacheRaidMissionPoints() []packets.RaidMissionPointMst {
	return theCache().RaidMissionPointMst()
}

// theCacheItems is theServer()->cache().itemMst().
func theCacheItems() []packets.ItemMst { return theCache().ItemMst() }

// cString is the string as seen by a C function (c_str()): cut at the first null byte.
func cString(s string) string {
	if i := strings.IndexByte(s, 0); i >= 0 {
		return s[:i]
	}
	return s
}

// strtoll is std::strtoll(s.c_str(), &end, 10): leading whitespace, sign, digits; bounded to
// LLONG_MIN/LLONG_MAX; false if there is no digit.
func strtoll(s string) (int64, bool) {
	s = cString(s)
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

// atoi is std::atoi (glibc: (int) strtol(s, NULL, 10)); 0 without a digit.
func atoi(s string) int32 {
	v, _ := strtoll(s)
	return int32(v)
}

// atoll is std::atoll; 0 without a digit.
func atoll(s string) int64 {
	v, _ := strtoll(s)
	return v
}

// strtoul is std::strtoul(s.c_str(), nullptr, 10) (64-bit unsigned long): whitespace, sign ("-"
// negates modulo 2^64), ULONG_MAX on overflow; 0 without a digit.
func strtoul(s string) uint64 {
	s = cString(s)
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
	switch {
	case i == start:
		return 0
	case over:
		return math.MaxUint64
	case neg:
		return -u
	}
	return u
}

// substrToColon is text.substr(0, text.find(':')), the whole text when there is no colon.
func substrToColon(text string) string {
	if i := strings.IndexByte(text, ':'); i >= 0 {
		return text[:i]
	}
	return text
}

// ---------------------------------------------------------------------------
// RaidHelperPeek: glz::read<{.error_on_unknown_keys = false}> of a struct whose only member is
// a glz::raw_json (key ZX7gzQ6s).

// jsonWS reports the whitespace that glaze skips between elements.
func jsonWS(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// at is *it, 0 past the end (the glaze buffer ends with a null).
func at(data string, i int) byte {
	if i < len(data) {
		return data[i]
	}
	return 0
}

// skipStringView goes from the byte after the opening quote to the unescaped closing quote;
// false without a closing quote.
func skipStringView(data string, i int) (int, bool) {
	for {
		j := strings.IndexByte(data[i:], '"')
		if j < 0 {
			return len(data), false
		}
		q := i + j
		k := q - 1
		for k >= 0 && data[k] == '\\' {
			k--
		}
		if (q-k)%2 == 1 {
			return q, true
		}
		i = q + 1
	}
}

// skipUntilClosed is skip_until_closed, up to the closing delimiter of the same level (strings
// are skipped); i follows the opening delimiter.
func skipUntilClosed(data string, i int, open, close byte) (int, bool) {
	depth := 1
	for i < len(data) {
		switch data[i] {
		case '"':
			q, ok := skipStringView(data, i+1)
			if !ok {
				return q, false
			}
			i = q + 1
		case open:
			i++
			depth++
		case close:
			i++
			depth--
			if depth == 0 {
				return i, true
			}
		default:
			i++
		}
	}
	return i, false
}

// skipValue is skip_value<JSON> without validate_skipped (an empty value or any text up to the
// next ", } ]" passes).
func skipValue(data string, i int) (int, bool) {
	for {
		switch at(data, i) {
		case '{':
			return skipUntilClosed(data, i+1, '{', '}')
		case '[':
			return skipUntilClosed(data, i+1, '[', ']')
		case '"':
			q, ok := skipStringView(data, i+1)
			if !ok {
				return q, false
			}
			return q + 1, true
		case ',', '}', ']':
			return i, true
		case 0:
			return i, false
		default:
			i++
		}
	}
}

// numericChar is the numeric_table of glaze (skip_number without validation).
func numericChar(c byte) bool {
	return util.IsDigit(c) || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-'
}

// rawValue is from<JSON, basic_raw_json>: null, number or skip_value; the raw text of the
// value, false on error (nothing is assigned then).
func rawValue(data string, i int) (string, int, bool) {
	start := i
	switch c := at(data, i); {
	case c == 'n':
		if !strings.HasPrefix(data[i:], "null") {
			return "", i, false
		}
		i += 4
	case util.IsDigit(c):
		for numericChar(at(data, i)) {
			i++
		}
	default:
		var ok bool
		if i, ok = skipValue(data, i); !ok {
			return "", i, false
		}
	}
	return data[start:i], i, true
}

// peekRawMember returns the raw text of the key key of an object, as glaze stores it in a
// glz::raw_json single member of a struct read with error_on_unknown_keys = false.
// "" without the key; a failing read keeps what was already read (the last occurrence of a
// repeated key wins).
func peekRawMember(data, key string) string {
	i := 0
	for i < len(data) && jsonWS(data[i]) {
		i++
	}
	if at(data, i) != '{' {
		return ""
	}
	i++
	for i < len(data) && jsonWS(data[i]) {
		i++
	}
	if at(data, i) == '}' {
		return ""
	}
	out := ""
	for {
		if at(data, i) != '"' {
			return out
		}
		q, ok := skipStringView(data, i+1)
		if !ok {
			return out
		}
		name := data[i+1 : q]
		i = q + 1
		for i < len(data) && jsonWS(data[i]) {
			i++
		}
		if at(data, i) != ':' {
			return out
		}
		i++
		for i < len(data) && jsonWS(data[i]) {
			i++
		}
		if name == key {
			raw, next, ok := rawValue(data, i)
			if !ok {
				return out
			}
			out, i = raw, next
		} else {
			next, ok := skipValue(data, i)
			if !ok {
				return out
			}
			i = next
		}
		for i < len(data) && jsonWS(data[i]) {
			i++
		}
		switch at(data, i) {
		case ',':
			i++
			for i < len(data) && jsonWS(data[i]) {
				i++
			}
		default:
			return out
		}
	}
}
