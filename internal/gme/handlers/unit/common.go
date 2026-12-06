package unit

// Helpers shared by the package's handlers: the request identity, the transactional block of
// the C++ handlers and their catch clauses, the cache and the log.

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

// teamInfo is (co_await gme::getTeamInfo(database, identity)).nonEmpty().
func teamInfo(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.UserTeamInfo, error) {
	res, err := gme.GetTeamInfo(ctx, database, identity)
	if err != nil {
		return packets.UserTeamInfo{}, err
	}
	return res.NonEmpty()
}

// readRoster is PacketInterfaceFor<UserUnitInfo>::read(database, "user_units",
// {Lookup("user_id", userId)}).data, the player's whole roster.
func readRoster(ctx context.Context, database db.Database, userID string) ([]packets.UserUnitInfo, error) {
	res, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, database, "user_units",
		db.Lookup("user_id", userID))
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

// guard is the block "try { body } catch (...) { transaction->rollback(); throw; }".
// body returns an early result (co_return inside the try: the transaction stays open and
// will be committed by its destructor, tx.Release) or nothing. A returned error rolls back the
// transaction and propagates; a panic rolls it back and continues.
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

// isCppException reports whether the panic is a ported C++ exception (getter of internal/db,
// util.Throw).
func isCppException(r any) (error, bool) {
	switch e := r.(type) {
	case *util.Exception, *db.Error, *db.ConvError:
		return e.(error), true
	}
	return nil, false
}

// catchStd is the block "try { body } catch (const std::exception& ex)": a returned error or
// a thrown exception (panic of a getter, util.Throw) is returned. A Go runtime panic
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

var emptyCache = cache.New()

// theCache is theServer()->cache(); with no cache installed (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return emptyCache
}

// findUnitMst returns the first UnitMst row with id id, nil if none.
func findUnitMst(id int32) *packets.UnitMst {
	units := theCache().UnitMst()
	for i := range units {
		if int32(units[i].ID) == id {
			return &units[i]
		}
	}
	return nil
}

// stripSuffix is unitSell_stripSuffix / unitMix_stripSuffix, "10011_100" -> "10011".
func stripSuffix(raw string) string {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '_' {
			return raw[:i]
		}
	}
	return raw
}

// mstIDOf is mstIdOf(raw) from UnitEvo.cpp and UnitOmniEvo.cpp, "10011" or the historical
// evolved form "10011_100" -> 10011; 0 if std::stoi throws.
func mstIDOf(raw string) int32 {
	numPart := stripSuffix(raw)
	if numPart == "" {
		return 0
	}
	v, err := util.Stoi(numPart)
	if err != nil {
		return 0
	}
	return v
}

// glazeString is a string written by glz::write_json (glaze's quotes and escapes), for the
// structures the C++ describes by hand (glz::meta).
func glazeString(s string) string {
	const prefix = `{"Kn51uR4Y":`
	out := string(packets.Marshal(&packets.SignalKey{Key: s}))
	return out[len(prefix) : len(out)-1]
}

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10: a leading "-" is
// accepted, neither "+" nor whitespace; n bytes read; on overflow, the value is not written.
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

// helperLists is buildHelperLists, its two lists set on a response (always COMPLETE:
// xZH6EIQ7 replaces the client's list at line 0).
func helperLists(ctx context.Context, database db.Database, identity gme.UserIdentity,
	helperList **[]packets.ReinforcementInfo, helperFriends **[]packets.FriendInfo) error {
	lists, err := gme.BuildHelperLists(ctx, database, identity)
	if err != nil {
		return err
	}
	*helperList = &lists.ReinforceInfo
	*helperFriends = &lists.FriendInfo
	return nil
}
