package mission

// Common helpers for the package's handlers: theDb(), the cache, the log, the
// conversions of the C++ library (std::from_chars, std::to_string) and the
// try/catch of a handler's transaction.

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// theDb is theDb().
func theDb() *db.DB { return handlers.TheDb() }

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). With no cache installed, an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logInfo, logWarn, logError are LOG_INFO, LOG_WARN, LOG_ERROR.
func logInfo(msg string)  { gme.Logger().Info(msg) }
func logWarn(msg string)  { gme.Logger().Warn(msg) }
func logError(msg string) { gme.Logger().Error(msg) }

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

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10: a leading "-"
// allowed, no "+" nor whitespace. n: bytes read.
func fromCharsInt64(s string) (v int64, n int, ec util.FromCharsError) {
	neg := len(s) > 0 && s[0] == '-'
	digits := s
	limit := uint64(math.MaxInt64)
	if neg {
		digits = s[1:]
		limit = uint64(math.MaxInt64) + 1
	}
	var u uint64
	over := false
	for n < len(digits) && digits[n] >= '0' && digits[n] <= '9' {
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
	if n == 0 {
		return 0, 0, util.FromCharsInvalid
	}
	if neg {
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

// getlineSplit returns the pieces that std::getline(stream, item, sep) gives on a
// std::stringstream: empty ones kept, except the last; an empty string gives
// none.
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

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException&
// ex)" block: a *db.Error returned or raised is caught and returned in caught. Any other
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

// jsonArray is glz::write_json(items).value_or("[]"), a std::vector of packets written
// as a JSON array.
func jsonArray[T any, P util.PacketPtr[T]](items []T) string {
	b := []byte{'['}
	for i := range items {
		if i > 0 {
			b = append(b, ',')
		}
		b = packets.AppendJSON(b, P(&items[i]))
	}
	return string(append(b, ']'))
}

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// inTransaction is the block
//
//	auto transaction = co_await gme::newTransaction(theDb());
//	try { … } catch (...) { transaction->rollback(); throw; }
//
// whose end of scope commits the transaction (destruction of the shared_ptr). A returned
// error or a panic rolls back then propagates.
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
