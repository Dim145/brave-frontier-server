package social

// Helpers shared by the modules of the package: theServer()->cache(), the log, the
// conversions of the C++ standard library.

import (
	"strconv"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
)

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). With no cache installed (tests), an empty cache: the
// tables are empty, as before ServerCache::Setup.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logInfo, logWarn: LOG_INFO, LOG_WARN (the gme log).
func logInfo(msg string) { gme.Logger().Info(msg) }
func logWarn(msg string) { gme.Logger().Warn(msg) }

// itoa is std::to_string of a signed integer (operator<< writes the same thing).
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }
