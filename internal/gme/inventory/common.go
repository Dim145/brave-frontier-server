// Package inventory holds the gme/common modules of batch L2 (units, items, spheres, Dual
// Brave Burst, enhancement skills, synthesis, Omni+, Summoner's Journal, auto-sell, summoner
// progression, balance curve synchronization): one Go file per C++ file, same function names
// in CamelCase, SQL copied word for word (see README.md).
//
// Handlers are in internal/gme/handlers/inventory and internal/gme/handlers/unit. As in
// internal/gme: a C++ exception becomes a returned error, the internal/db getters panic like
// as<T>(), the C++ default parameters are passed explicitly.
package inventory

import (
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). Without an installed cache, an empty cache: the tables
// are empty, as before ServerCache::Setup.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logger is the C++ log (LOG_INFO, LOG_WARN…), gme's.
func logger() *slog.Logger { return gme.Logger() }

func logInfo(msg string)  { logger().Info(msg) }
func logWarn(msg string)  { logger().Warn(msg) }
func logError(msg string) { logger().Error(msg) }

// itoa is std::to_string of a signed integer.
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }

// utoa is std::to_string of an unsigned integer.
func utoa[T ~uint32 | ~uint64](v T) string { return strconv.FormatUint(uint64(v), 10) }

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// what is ex.what() of a returned error (ported C++ exception, database error…).
func what(err error) string {
	var ex *util.Exception
	if errors.As(err, &ex) {
		return ex.What
	}
	return err.Error()
}

// findFrom is std::string::find(c, from), -1 for npos.
func findFrom(s string, c byte, from int) int {
	if from > len(s) {
		return -1
	}
	if i := strings.IndexByte(s[from:], c); i >= 0 {
		return from + i
	}
	return -1
}

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10: a leading "-" allowed,
// neither "+" nor whitespace. n is the number of bytes read; on overflow, all digits are read
// and the value is not written (0 here).
func fromCharsInt64(s string) (v int64, n int, ec util.FromCharsError) {
	neg := len(s) > 0 && s[0] == '-'
	digits := s
	limit := uint64(math.MaxInt64)
	if neg {
		digits = s[1:]
		limit = uint64(math.MaxInt64) + 1
	}
	var u uint64
	over := false
	for n < len(digits) && util.IsDigit(digits[n]) {
		d := uint64(digits[n] - '0')
		if !over {
			if u > (limit-d)/10 {
				over = true
			} else {
				u = u*10 + d
			}
		}
		n++
	}
	switch {
	case n == 0:
		return 0, 0, util.FromCharsInvalid
	case neg:
		n++
	}
	if over {
		return 0, n, util.FromCharsOutOfRange
	}
	if neg {
		return int64(-u), n, util.FromCharsOK
	}
	return int64(u), n, util.FromCharsOK
}

// sortedAdd is m[k] += v on a std::map (operator[] creates the entry at zero).
func sortedAdd[K int32 | int64 | string, V int32 | int64](m *util.SortedMap[K, V], k K, v V) {
	cur, _ := m.Get(k)
	m.Set(k, cur+v)
}
