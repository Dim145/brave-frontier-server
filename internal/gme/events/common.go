package events

// Helpers shared by the modules of the package: theServer()->cache(), the log, the
// conversions of the C++ standard library and the local statics.

import (
	"strconv"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

var noCache = cache.New()

// kReadJSONOpts is glz::opts{} (glz::read_file_json of LoadJson, glz::read<glz::opts{}>):
// an unknown key is an error, a missing key keeps its default value.
var kReadJSONOpts = packets.Options{ErrorOnUnknownKeys: true}

// kStrictOpts is forge::kStrictOpts (unknown key, missing required key, text after the
// value: errors).
var kStrictOpts = packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true}

// theCache is theServer()->cache(). Without an installed cache (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// cacheMemo is a local static built from the cache on the first call, and rebuilt only if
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

// stoi is std::stoi; false when it throws (std::invalid_argument, std::out_of_range).
func stoi(s string) (int32, bool) {
	v, err := util.Stoi(s)
	return v, err == nil
}

// stoll is std::stoll (long long: 64 bits); false when it throws.
func stoll(s string) (int64, bool) {
	v, err := util.Stol(s)
	return v, err == nil
}

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// glazeString returns a string as written by glz::write_json (glaze's quotes and
// escapes), borrowed from the simplest generated package.
func glazeString(s string) string {
	const prefix = `{"Kn51uR4Y":`
	out := string(packets.Marshal(&packets.SignalKey{Key: s}))
	return out[len(prefix) : len(out)-1]
}
