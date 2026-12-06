package social

// Helpers shared by the handlers of the package: the request identity, the
// "catch (const drogon::orm::DrogonDbException&)" of the C++ handlers, and the log.

import (
	"context"
	"errors"
	"strconv"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// userIdentity is (co_await gme::getUserIdentity(theDb(), req.login_info)).nonEmpty().
func userIdentity(ctx context.Context, login packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), login, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// catchDb runs fn as a block
//
//	try { … } catch (const drogon::orm::DrogonDbException& ex) { … }
//
// A *db.Error returned or thrown (panic of a getter, RangeError) is caught and returned
// in caught. Any other error is returned in err (the exception leaves the block); any
// other panic goes on (*db.ConvError: std::invalid_argument of as<T>, which is not
// a DrogonDbException).
func catchDb(fn func() error) (caught *db.Error, err error) {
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

// catchStd runs fn as a "try { … } catch (const std::exception&)" block: any returned
// error, and the panics of the internal/db getters, are caught.
func catchStd(fn func() error) error {
	return handlers.Catch(fn)
}

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). With no cache installed (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logInfo, logWarn, logError, logDebug are LOG_INFO, LOG_WARN, LOG_ERROR, LOG_DEBUG.
func logInfo(msg string)  { handlers.Logger().Info(msg) }
func logWarn(msg string)  { handlers.Logger().Warn(msg) }
func logError(msg string) { handlers.Logger().Error(msg) }
func logDebug(msg string) { handlers.Logger().Debug(msg) }

// itoa is std::to_string of a signed integer (operator<< writes the same thing).
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }
