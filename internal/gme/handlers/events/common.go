package events

// Helpers shared by the package's handlers: the request identity and the transactional
// block of the C++ handlers.

import (
	"context"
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

// inTransaction is the block of the C++ handlers
//
//	{
//		auto transaction = co_await gme::newTransaction(theDb());
//		try { … } catch (...) { transaction->rollback(); throw; }
//	}
//
// body returns a rejection (after tx.Rollback()) or nothing; a returned error or a panic rolls
// back the transaction, otherwise it is committed on leaving the block (destruction of the
// shared_ptr).
func inTransaction(ctx context.Context, body func(tx *db.Tx) (*handlers.HandleResult, error)) (refusal *handlers.HandleResult, err error) {
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
		if err != nil {
			_ = tx.Rollback()
		}
		tx.Release()
	}()
	return body(tx)
}

// refuse returns a rejection HandleResult from body.
func refuse(r handlers.HandleResult) (*handlers.HandleResult, error) { return &r, nil }

// itoa is std::to_string of a signed integer.
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }

// theCache is theServer()->cache(); without an installed cache (tests), an empty cache.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return emptyCache
}

var emptyCache = cache.New()
