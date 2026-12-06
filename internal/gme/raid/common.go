package raid

// Common helpers of the package: the cache (theServer()->cache()), the log, the clock and
// the conversions of the C++ library that the Raid*.cpp files use.

import (
	"math"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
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

// cacheMemo is a local static built on the first call from the cache, and rebuilt only if
// the installed cache changes (tests).
type cacheMemo[T any] struct {
	mu    sync.Mutex
	owner *cache.ServerCache
	built bool
	val   T
}

func (m *cacheMemo[T]) get(build func(c *cache.ServerCache) T) T {
	c := theCache()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.built || m.owner != c {
		m.val, m.owner, m.built = build(c), c, true
	}
	return m.val
}

// logInfo, logWarn, logError are LOG_INFO, LOG_WARN, LOG_ERROR.
func logInfo(msg string)  { gme.Logger().Info(msg) }
func logWarn(msg string)  { gme.Logger().Warn(msg) }
func logError(msg string) { gme.Logger().Error(msg) }

// itoa is std::to_string of an integer.
func itoa[T ~int32 | ~int64 | ~int | ~uint32 | ~uint64](v T) string {
	switch any(v).(type) {
	case uint32, uint64:
		return strconv.FormatUint(uint64(v), 10)
	}
	return strconv.FormatInt(int64(v), 10)
}

// nowSec is nowSec() of Raids.cpp, std::time(nullptr).
func nowSec() int64 { return gme.UnixNow() }

// NowSeconds is nowSeconds() (RaidField.hpp), std::time(nullptr).
func NowSeconds() int64 { return gme.UnixNow() }

// nowMillis is nowMillis() of RaidChat.cpp, system_clock::now() in milliseconds.
func nowMillis() int64 { return gme.SystemClock().UnixMilli() }

// getlineSplit returns the pieces that std::getline(stream, item, sep) gives on a
// std::stringstream: empty ones kept, except the last (getline fails without extracting
// anything at the end of the stream); an empty string gives none.
func getlineSplit(text string, sep byte) []string {
	parts := strings.Split(text, string(sep))
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// cString returns the string as seen by a C function (c_str()): cut at the first null byte.
func cString(s string) string {
	if i := strings.IndexByte(s, 0); i >= 0 {
		return s[:i]
	}
	return s
}

// strtoll is std::strtoll(s.c_str(), &end, 10): leading whitespace, sign, digits; bounded
// to LLONG_MIN/LLONG_MAX; false if no digit (end == c_str()).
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

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10: a leading "-"
// allowed, neither whitespace nor "+". n is the number of bytes read; ok is false without a
// digit (invalid_argument) or out of range (result_out_of_range, the value is not written).
func fromCharsInt64(s string) (v int64, n int, ok bool) {
	neg := len(s) > 0 && s[0] == '-'
	i := 0
	if neg {
		i = 1
	}
	start := i
	var u uint64
	over := false
	for i < len(s) && util.IsDigit(s[i]) {
		d := uint64(s[i] - '0')
		if !over {
			if u > (math.MaxUint64-d)/10 {
				over = true
			} else {
				u = u*10 + d
			}
		}
		i++
	}
	if i == start {
		return 0, 0, false
	}
	switch {
	case over, !neg && u > math.MaxInt64, neg && u > 1<<63:
		return 0, i, false
	case neg:
		return -int64(u), i, true
	}
	return int64(u), i, true
}

// fromCharsInt32Whole is std::from_chars of an int32_t that must read the whole text
// (ec == errc{} and ptr == last).
func fromCharsInt32Whole(s string) (int32, bool) {
	v, n, ec := util.FromCharsInt32(s)
	if ec != util.FromCharsOK || n != len(s) {
		return 0, false
	}
	return v, true
}

// glazeString returns a string written by glz::write_json (quotes and escapes of glaze),
// borrowed from the simplest generated packet.
func glazeString(s string) string {
	const prefix = `{"Kn51uR4Y":`
	out := string(packets.Marshal(&packets.SignalKey{Key: s}))
	return out[len(prefix) : len(out)-1]
}

// writeSlice is glz::write_json(std::vector<T>) of a vector of packets: "[a,b]".
func writeSlice[T any, P interface {
	*T
	packets.Packet
}](rows []T) string {
	b := []byte{'['}
	for i := range rows {
		if i > 0 {
			b = append(b, ',')
		}
		b = packets.AppendJSON(b, P(&rows[i]))
	}
	return string(append(b, ']'))
}

// WriteSlice is writeSlice exported for the handlers (same writing as glaze).
func WriteSlice[T any, P interface {
	*T
	packets.Packet
}](rows []T) string {
	return writeSlice[T, P](rows)
}
