// Package challenge ports the gme/common modules of batch L6: the classic Arena (Arena), the
// Colosseum (Colosseum), Frontier Hunter (FrontierHunter*) and the hunter orbs (HunterOrbs). One
// Go file per C++ file, same function names in CamelCase, SQL copied word for word (see
// README.md). The handlers are in internal/gme/handlers/challenge.
//
// The C++ namespaces become variables with methods: gme::arena → Arena,
// gme::colosseum → Colosseum, gme::frohun → Frohun; their types and constants take the namespace
// name as a prefix (ArenaStanding, ColosseumClassCount…). HunterOrbs.hpp is in the namespace
// gme: plain functions (HunterOrbCap…).
//
// As in internal/gme: a C++ exception becomes a returned error, the getters of internal/db panic
// like as<T>(), the C++ default parameters are passed explicitly.
package challenge

import (
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). With no cache installed, an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// cacheMemo is a local static built on the first call from the cache, and rebuilt only if the
// installed cache changes (tests). In production the cache does not change: it is the C++
// static.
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

// logInfo, logWarn, logError: LOG_INFO, LOG_WARN, LOG_ERROR.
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

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// MapAt is std::map::at(key), which throws std::out_of_range on a missing key.
func MapAt(m ArenaJsonObject, key string) string {
	v, ok := m[key]
	if !ok {
		util.Throw(util.OutOfRange, "map::at")
	}
	return v
}

// ---------------------------------------------------------------------------
// try / catch

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException& ex)" block: a
// *db.Error returned or thrown (rejected request, unknown column) is caught and returned in
// caught. Any other error is returned in err; any other panic (*db.ConvError:
// std::invalid_argument of as<T>, which is not a DrogonDbException) continues.
func tryDb(fn func() error) (caught *db.Error, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*db.Error)
			if !ok {
				panic(r)
			}
			caught, err = e, nil
		}
	}()
	if err = fn(); err != nil {
		var dbErr *db.Error
		if errors.As(err, &dbErr) {
			return dbErr, nil
		}
	}
	return nil, err
}

// catchStd runs fn like a "try { … } catch (const std::exception& ex)" block: the returned
// error (C++ exception: base, SessionError, runtime_error…) and the panics of the internal/db
// getters or of util.Throw are returned; any other panic continues.
func catchStd(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case *db.Error:
				err = e
			case *db.ConvError:
				err = e
			case *util.Exception:
				err = e
			default:
				panic(r)
			}
		}
	}()
	return fn()
}

// ---------------------------------------------------------------------------
// C library conversions

// strtoll is std::strtoll(text.c_str(), &end, 10): the C string stops at the first NUL; leading
// whitespace, sign, digits; bounded to LLONG_MIN/LLONG_MAX. ok is false when no digit is read
// (end == c_str()).
func strtoll(s string) (v int64, ok bool) {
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

// Atoi is std::atoi (glibc: (int) strtol(s, NULL, 10)); 0 without a digit.
func Atoi(s string) int32 {
	v, _ := strtoll(s)
	return int32(v)
}

// Strtoul32 is static_cast<uint32_t>(std::strtoul(s.c_str(), nullptr, 10)): whitespace, sign
// ("-" negates modulo 2^64), ULONG_MAX on overflow, then truncation to 32 bits.
func Strtoul32(s string) uint32 {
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
	var u uint64
	over := false
	start := i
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
		return 0
	}
	if over {
		return math.MaxUint32 // ULONG_MAX truncated
	}
	if neg {
		u = -u
	}
	return uint32(u)
}

// strtod is std::strtod(s.c_str(), nullptr): 0 without a conversion.
//
// Known deviation: an overflow (ERANGE) returns 0 instead of ±HUGE_VAL or the subnormal; no MST
// table contains one.
func strtod(s string) float64 {
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	v, err := util.Stod(s)
	if err != nil {
		return 0
	}
	return v
}

// ---------------------------------------------------------------------------
// Hand-written JSON (glaze)

// glazeString returns a string written by glz::write_json (glaze quotes and escapes), borrowed
// from the simplest generated package.
func glazeString(s string) string {
	const prefix = `{"Kn51uR4Y":`
	out := string(packets.Marshal(&packets.SignalKey{Key: s}))
	return out[len(prefix) : len(out)-1]
}

// appendJSONObject is glz::write_json(std::map<std::string, std::string>): the keys in std::map
// order (unsigned bytes), compact JSON.
func appendJSONObject(b []byte, o ArenaJsonObject) []byte {
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b = append(b, '{')
	for i, k := range keys {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, glazeString(k)...)
		b = append(b, ':')
		b = append(b, glazeString(o[k])...)
	}
	return append(b, '}')
}

// WriteJSONObject is glz::write_json(JsonObject).value_or("{}").
func WriteJSONObject(o ArenaJsonObject) string { return string(appendJSONObject(nil, o)) }

// WriteJSONObjects is glz::write_json(std::vector<JsonObject>).value_or("[]").
func WriteJSONObjects(list []ArenaJsonObject) string {
	b := []byte{'['}
	for i, o := range list {
		if i > 0 {
			b = append(b, ',')
		}
		b = appendJSONObject(b, o)
	}
	return string(append(b, ']'))
}

// ReadJSONObjects is glz::read_json(std::vector<JsonObject>&, text) with glz::opts{}: an array
// of objects whose every value is a JSON string; otherwise the glaze error (empty text,
// non-string value…). Text after the value is ignored.
func ReadJSONObjects(text string) ([]ArenaJsonObject, error) {
	var out []ArenaJsonObject
	r := forge.NewGlzReader([]byte(text), packets.Options{ErrorOnUnknownKeys: true})
	err := r.Read(func(r *forge.GlzReader) {
		r.Array(func(int) {
			o := ArenaJsonObject{}
			r.Map(func(key string) {
				var v string
				r.String(&v)
				o[key] = v
			})
			out = append(out, o)
		})
	})
	if err != nil {
		return out, err
	}
	return out, nil
}

// str is detail::str, an integer written between quotes.
func str(value int64) string { return `"` + strconv.FormatInt(value, 10) + `"` }
