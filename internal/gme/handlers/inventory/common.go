package inventory

// Helpers shared by the package's handlers: the request identity, the transactional block of
// the C++ handlers and their catch.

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

// userIdentity is (co_await gme::getUserIdentity(theDb(), req.login_info)).nonEmpty().
func userIdentity(ctx context.Context, login packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), login, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// guard is the block "try { body } catch (...) { transaction->rollback(); throw; }".
// body returns an early result (co_return inside the try: the transaction stays open and
// will be committed by its destructor, tx.Release) or nothing. A returned error rolls back
// the transaction and propagates; a panic rolls it back and continues.
func guard(tx *db.Tx, body func() (*handlers.HandleResult, error)) (*handlers.HandleResult, error) {
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()
	res, err := body()
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return res, nil
}

// result is an early result returned by body.
func result(r handlers.HandleResult) (*handlers.HandleResult, error) { return &r, nil }

// isCppException reports whether the panic is a ported C++ exception (internal/db getter,
// util.Throw).
func isCppException(r any) (error, bool) {
	switch e := r.(type) {
	case *util.Exception, *db.Error, *db.ConvError:
		return e.(error), true
	}
	return nil, false
}

// catchStd is the block "try { body } catch (const std::exception& ex)": a returned error
// or a thrown exception (panic of a getter, util.Throw) is returned. A Go runtime panic
// continues.
func catchStd(body func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := isCppException(r)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	return body()
}

// what is ex.what().
func what(err error) string {
	var ex *util.Exception
	if errors.As(err, &ex) {
		return ex.What
	}
	return err.Error()
}

// logInfo, logWarn, logError are LOG_INFO, LOG_WARN, LOG_ERROR.
func logInfo(msg string)  { handlers.Logger().Info(msg) }
func logWarn(msg string)  { handlers.Logger().Warn(msg) }
func logError(msg string) { handlers.Logger().Error(msg) }

// itoa is std::to_string of a signed integer.
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }

// utoa is std::to_string of an unsigned integer.
func utoa[T ~uint32 | ~uint64](v T) string { return strconv.FormatUint(uint64(v), 10) }

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// invalidArgument is throw std::invalid_argument(what).
func invalidArgument(what string) error {
	return &util.Exception{Type: util.InvalidArgument, What: what}
}

// isInvalidArgument reports whether the error is a std::invalid_argument (catch (const
// std::invalid_argument&)): explicit throw, rejected as<T> conversion, invalid
// DatabaseInterface call.
func isInvalidArgument(err error) bool {
	var ex *util.Exception
	if errors.As(err, &ex) {
		return ex.Type == util.InvalidArgument
	}
	var conv *db.ConvError
	if errors.As(err, &conv) {
		return !conv.OutOfRange
	}
	return errors.Is(err, db.ErrInvalidCall) || errors.Is(err, db.ErrEmptyInList) ||
		errors.Is(err, db.ErrValueLessCell) || errors.Is(err, db.ErrUpsertWithoutConflict)
}

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10: a leading "-"
// allowed, neither "+" nor whitespace; n bytes read; on overflow, the value is not written.
func fromCharsInt64(s string) (v int64, n int, ec util.FromCharsError) {
	neg := len(s) > 0 && s[0] == '-'
	digits := s
	limit := uint64(1<<63 - 1)
	if neg {
		digits = s[1:]
		limit = 1 << 63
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

var emptyCache = cache.New()

// theCache is theServer()->cache(); with no cache installed (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return emptyCache
}

// clearedMissionSet returns the std::set<int32_t> of cleared missions
// (gme::getClearedMissions), which Town::permittedRecipes and Town::locationState read.
func clearedMissionSet(ctx context.Context, database db.Database, identity gme.UserIdentity) (util.SortedSet[int32], error) {
	var cleared util.SortedSet[int32]
	missions, err := gme.GetClearedMissions(ctx, database, identity)
	if err != nil {
		return cleared, err
	}
	for _, done := range missions {
		cleared.Insert(int32(done.MissionID))
	}
	return cleared, nil
}
