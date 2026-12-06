package mission

// Shared helpers of the package: the cache (theServer()->cache()), the log, the catch of
// database errors and the C++ library conversions that the files of batch L3 use.

import (
	"errors"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// noCache is the empty cache that theCache returns when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). Without an installed cache, an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// cacheMemo is a local static built on the first call from the cache, and rebuilt only
// if the installed cache changes (tests).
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

// logInfo and logWarn are LOG_INFO and LOG_WARN.
func logInfo(msg string) { gme.Logger().Info(msg) }
func logWarn(msg string) { gme.Logger().Warn(msg) }

// itoa is std::to_string of an integer.
func itoa[T ~int8 | ~int16 | ~int32 | ~int64 | ~int | ~uint8 | ~uint16 | ~uint32 | ~uint64](v T) string {
	switch x := any(v).(type) {
	case uint8:
		return strconv.FormatUint(uint64(x), 10)
	case uint16:
		return strconv.FormatUint(uint64(x), 10)
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	}
	return strconv.FormatInt(int64(v), 10)
}

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException& ex)"
// block: a *db.Error returned or raised is caught and returned in caught. Any other
// error is returned in err; any other panic (*db.ConvError: the std::invalid_argument
// exception of as<T>, which is not a DrogonDbException) propagates.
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

// getlineSplit returns the pieces that std::getline(stream, item, sep) gives on a
// std::stringstream: empty ones kept, except the last (getline fails without extracting
// anything at the end of the stream); an empty string gives none.
func getlineSplit(text string, sep byte) []string {
	if text == "" {
		return nil
	}
	parts := strings.Split(text, string(sep))
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}
