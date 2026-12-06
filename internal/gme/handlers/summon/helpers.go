package summon

// Helpers shared by the domain's handlers: the cache, the identity, the try/catch of a
// game transaction, the summon effect.

import (
	"context"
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

// tryTransaction is the C++ pattern
//
//	auto transaction = co_await gme::newTransaction(theDb());
//	try { … } catch (...) { transaction->rollback(); throw; }
//
// followed by the destruction of the shared_ptr at the end of the block (commit if the
// transaction is still open). An error returned by body or a panic rolls back the
// transaction, then propagates; body can also roll it back itself
// (transaction->rollback()) and return nil.
func tryTransaction(ctx context.Context, database db.Database, body func(tx *db.Tx) error) error {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return err
	}
	defer tx.Release()
	return catchRollback(tx, func() error { return body(tx) })
}

// catchRollback is try { body } catch (...) { transaction->rollback(); throw; }.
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

// gachaEffect is the loop shared by getGachaEffect (Gacha.cpp) and selectorGachaEffect
// (UnitSelectorGachaTicket.cpp): an animation effect drawn by weight among those of the
// rarity (the MST is already sorted by rarity); false if there is none.
func gachaEffect(rarity uint32) (uint32, bool) {
	mst := theCache().InitializeResp().GachaEffects
	var totalWeight uint32
	var effects []*packets.GachaEffectMst
	for i := 0; i < len(mst) && uint32(mst[i].Rarity) <= rarity; i++ {
		if uint32(mst[i].Rarity) == rarity && mst[i].Weight > 0 {
			effects = append(effects, &mst[i])
			totalWeight += uint32(mst[i].Weight)
		}
	}
	if len(effects) == 0 {
		return 0, false
	}
	roll := util.RandomUInt(1, totalWeight)
	for _, effect := range effects {
		if roll <= uint32(effect.Weight) {
			return uint32(effect.ID), true
		}
		roll -= uint32(effect.Weight)
	}
	return 0, false
}

// utoa is std::to_string of an unsigned integer.
func utoa(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

// itoa is std::to_string of a signed integer.
func itoa[T int32 | int64 | int](v T) string { return strconv.FormatInt(int64(v), 10) }

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// redacted returns the request as the C++ handlers log it (LOG_INFO << json), with tokens
// masked (intended deviation: only the logs change).
func redacted(json string) string { return util.RedactJSONStrings(json, nil) }
