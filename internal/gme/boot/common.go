package boot

// Helpers shared by the modules of the package: theServer()->cache(), the log, the
// directories the C++ server reads through drogon and through its current directory.

import (
	"path/filepath"
	"strconv"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

var noCache = cache.New()

// theCache is theServer()->cache(). Without an installed cache (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logDebug, logInfo, logWarn, logError are LOG_DEBUG, LOG_INFO, LOG_WARN, LOG_ERROR.
func logDebug(msg string) { gme.Logger().Debug(msg) }
func logInfo(msg string)  { gme.Logger().Info(msg) }
func logWarn(msg string)  { gme.Logger().Warn(msg) }
func logError(msg string) { gme.Logger().Error(msg) }

// itoa is std::to_string of an integer.
func itoa[T ~int32 | ~int64 | ~int | ~uint32 | ~uint64](v T) string {
	switch x := any(v).(type) {
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	}
	return strconv.FormatInt(int64(v), 10)
}

// The directories of the C++ process: drogon's getDocumentRoot() (document_root of
// config.json) and the current directory (the chdir of standalone_frontend), against which
// the C++ server resolves every relative path.
var dirs struct {
	sync.RWMutex
	documentRoot string
	baseDir      string
}

// SetDirs sets the document root (drogon::app().getDocumentRoot()) and the directory against
// which the relative paths of the C++ server resolve (its current directory).
func SetDirs(documentRoot, baseDir string) {
	dirs.Lock()
	defer dirs.Unlock()
	dirs.documentRoot, dirs.baseDir = documentRoot, baseDir
}

func documentRoot() string {
	dirs.RLock()
	defer dirs.RUnlock()
	return dirs.documentRoot
}

// resolve returns a relative path of the C++ server ("./balance"), read from its current
// directory.
func resolve(p string) string {
	dirs.RLock()
	base := dirs.baseDir
	dirs.RUnlock()
	if base == "" || p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

// balanceRoot is theServer()->cache().serverConfig().balanceRoot, as is ("": overlay
// disabled).
func balanceRoot() string { return theCache().ServerConfig().BalanceRoot }

// glzLenientOpts is glz::opts{ .error_on_unknown_keys = false }.
var glzLenientOpts = packets.Options{}
