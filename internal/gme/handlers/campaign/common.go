package campaign

// Helpers shared by the Grand Quest handlers: theDb(), the cache, the log,
// the identity, catching database errors and a handler's transaction.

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

// theDb ports theDb().
func theDb() *db.DB { return handlers.TheDb() }

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache ports theServer()->cache(). With no cache installed, an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logInfo and logWarn port LOG_INFO and LOG_WARN.
func logInfo(msg string) { gme.Logger().Info(msg) }
func logWarn(msg string) { gme.Logger().Warn(msg) }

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

// userIdentity ports (co_await gme::getUserIdentity(theDb(), loginInfo)).nonEmpty().
func userIdentity(ctx context.Context, loginInfo packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, theDb(), loginInfo, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// scenarioInfo ports req.login_info.scenario_info.value_or(std::string{}).
func scenarioInfo(loginInfo *packets.LoginInfoReq) string {
	if loginInfo.ScenarioInfo != nil {
		return *loginInfo.ScenarioInfo
	}
	return ""
}

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException& ex)"
// block: a *db.Error returned or thrown is caught and returned in caught. Any other
// error is returned in err; any other panic continues.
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

// inTransaction ports the block
//
//	auto transaction = co_await gme::newTransaction(theDb());
//	try { … } catch (...) { transaction->rollback(); throw; }
//
// whose end of scope commits the transaction. A returned error or a panic rolls
// back, then propagates.
func inTransaction(ctx context.Context, fn func(tx *db.Tx) error) (err error) {
	tx, err := gme.NewTransaction(ctx, theDb())
	if err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
		if err != nil {
			_ = tx.Rollback()
			return
		}
		tx.Release()
	}()
	return fn(tx)
}
