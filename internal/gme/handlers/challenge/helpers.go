package challenge

// Helpers shared by the package's handlers, taken from the anonymous namespaces of Arena.cpp
// and Colosseum.cpp (identical in both C++ files).

import (
	"context"
	"errors"
	"math"
	"strconv"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// userIdentity is (co_await gme::getUserIdentity(database, req.login_info)).nonEmpty().
func userIdentity(ctx context.Context, database db.Database, login packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, database, login, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// teamInfo is teamInfo(database, identity) from Arena.cpp and Colosseum.cpp: the HUD with the
// arena orb timer.
func teamInfo(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.UserTeamInfo, error) {
	res, err := gme.GetTeamInfo(ctx, database, identity)
	if err != nil {
		return packets.UserTeamInfo{}, err
	}
	team, err := res.NonEmpty()
	if err != nil {
		return packets.UserTeamInfo{}, err
	}
	left, err := gmechallenge.Arena.OrbRestSeconds(ctx, database, identity.UserID)
	if err != nil {
		return packets.UserTeamInfo{}, err
	}
	team.FightRestTimer = packets.I32Str(left)
	return team, nil
}

// parseInt is parseInt(raw) from Arena.cpp and Colosseum.cpp: std::from_chars of an int64_t
// over the whole text; false for an absent, empty, partial or out-of-range text.
func parseInt(raw *string) (int64, bool) {
	if raw == nil || *raw == "" {
		return 0, false
	}
	v, n, ok := fromCharsInt64(*raw)
	if !ok || n != len(*raw) {
		return 0, false
	}
	return v, true
}

// valueOr is optional<int64_t>::value_or(fallback) of a parseInt.
func valueOr(v int64, ok bool, fallback int64) int64 {
	if !ok {
		return fallback
	}
	return v
}

// strOr is optional<std::string>::value_or(fallback).
func strOr(s *string, fallback string) string {
	if s == nil {
		return fallback
	}
	return *s
}

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10: a leading "-"
// allowed, neither whitespace nor "+". n is the number of bytes read (ptr - first); ok is
// false with no digit (errc::invalid_argument) or out of range (errc::result_out_of_range:
// all the digits are read, the value is not written).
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

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException& ex)" block:
// a *db.Error returned or thrown is caught and returned in caught; any other error is
// returned in err, any other panic carries on.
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

// memoByCache is a static local built on the first call, and rebuilt only if the installed
// cache changes (tests). In production the cache does not change: it is the C++'s static.
type memoByCache[T any] struct {
	build func() T
	mu    sync.Mutex
	owner *cache.ServerCache
	built bool
	val   T
}

func (m *memoByCache[T]) get() T {
	c := theCache()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.built || m.owner != c {
		m.val, m.owner, m.built = m.build(), c, true
	}
	return m.val
}

// theCache is theServer()->cache(); with no installed cache (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return emptyCache
}

var emptyCache = cache.New()

// redacted returns the request as the C++ handlers log it (LOG_INFO << json), tokens masked
// (intended deviation: only the logs change).
func redacted(json string) string { return util.RedactJSONStrings(json, nil) }

// logInfo, logWarn, logError are LOG_INFO, LOG_WARN, LOG_ERROR.
func logInfo(msg string)  { handlers.Logger().Info(msg) }
func logWarn(msg string)  { handlers.Logger().Warn(msg) }
func logError(msg string) { handlers.Logger().Error(msg) }

// itoa is std::to_string of an integer.
func itoa[T ~int32 | ~int64 | ~int | ~uint32 | ~uint64](v T) string {
	switch any(v).(type) {
	case uint32, uint64:
		return strconv.FormatUint(uint64(v), 10)
	}
	return strconv.FormatInt(int64(v), 10)
}

// catchStd runs fn like a "try { … } catch (const std::exception& ex)" block local to the
// handler: the returned error and the panics of the internal/db getters or of util.Throw are
// returned; any other panic carries on up to the dispatcher.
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

// inTransaction is settleBattle (Arena.cpp, Colosseum.cpp):
//
//	const auto transaction = co_await gme::newTransaction(database);
//	try { co_return co_await body(transaction); }
//	catch (const drogon::orm::DrogonDbException&) { throw; }   // already rolled back
//	catch (...) { transaction->rollback(); throw; }
//
// followed by the destruction of the shared_ptr (commit if still open). A failing query
// already rolls back the transaction (internal/db): catching it or not makes no difference.
func inTransaction(ctx context.Context, database db.Database, body func(tx *db.Tx) (string, error)) (out string, err error) {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return "", err
	}
	defer tx.Release()
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	return body(tx)
}
