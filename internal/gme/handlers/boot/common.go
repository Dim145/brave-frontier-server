package boot

// Helpers shared by the handlers of the package: the cache, the identity of the request, the
// transactional block of the C++ handlers.

import (
	"context"
	"errors"
	"strconv"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache().
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// userIdentity is (co_await gme::getUserIdentity(theDb(), loginInfo)).nonEmpty().
func userIdentity(ctx context.Context, loginInfo packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), loginInfo, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// teamInfo is (co_await gme::getTeamInfo(database, identity)).nonEmpty().
func teamInfo(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.UserTeamInfo, error) {
	res, err := gme.GetTeamInfo(ctx, database, identity)
	if err != nil {
		return packets.UserTeamInfo{}, err
	}
	return res.NonEmpty()
}

// catchRollback: try { body } catch (...) { transaction->rollback(); throw; }. A returned
// error or a panic rolls back the transaction then propagates.
func catchRollback(tx *db.Tx, body func() error) error {
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := body(); err != nil {
		_ = tx.Rollback()
		return err
	}
	return nil
}

// logDebug, logInfo, logWarn, logError: LOG_DEBUG, LOG_INFO, LOG_WARN, LOG_ERROR.
func logDebug(msg string) { handlers.Logger().Debug(msg) }
func logInfo(msg string)  { handlers.Logger().Info(msg) }
func logWarn(msg string)  { handlers.Logger().Warn(msg) }
func logError(msg string) { handlers.Logger().Error(msg) }

// itoa is std::to_string of a signed integer.
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }

// utoa is std::to_string of an unsigned integer.
func utoa[T ~uint32 | ~uint64](v T) string { return strconv.FormatUint(uint64(v), 10) }

// quoteShort returns a value received from the client, in quotes and cut to 40 bytes, for the
// log (Go extension).
func quoteShort(s string) string {
	if len(s) > 40 {
		s = s[:40]
	}
	return strconv.Quote(s)
}

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// redacted returns the request as the C++ handlers log it (LOG_INFO << json), tokens masked
// (intended deviation: only the logs change).
func redacted(json string) string { return util.RedactJSONStrings(json, nil) }

// tryDb: try { … } catch (const drogon::orm::DrogonDbException& ex): a returned or thrown
// *db.Error is caught and returned in caught; any other error in err; any other panic
// (*db.ConvError, the std::invalid_argument exception of as<T>) continues.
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
