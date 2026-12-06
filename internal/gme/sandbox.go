package gme

// Port of gme/common/Sandbox.hpp and Sandbox.cpp (namespace gme::sandbox): the Sandbox
// mode (ticket #137). A Sandbox account sees all progression unlocked and only meets
// other Sandbox accounts: two pools that never mix.
// user_info.sandbox_at: the moment of confirmation, 0 for a normal account.

import (
	"context"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/util"
)

// SandboxSerialCode is sandbox::kSerialCode, the code of the Serial Code screen.
const SandboxSerialCode = "SANDBOX"

// SandboxConfirmSeconds is sandbox::kConfirmSeconds, the time allowed to confirm.
const SandboxConfirmSeconds int64 = 600

// Sandbox holds the functions of the gme::sandbox namespace.
var Sandbox sandboxNS

type sandboxNS struct{}

// IsOn is sandbox::isOn(database, userId): the account is in Sandbox mode (an unknown or
// NPC id is not).
func (sandboxNS) IsOn(ctx context.Context, database db.Database, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	rows, err := database.Exec(ctx, "SELECT sandbox_at FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return false, err
	}
	return !rows.Empty() && rows.At(0).Int64("sandbox_at") > 0, nil
}

// SamePool is sandbox::samePool(database, userId, otherId): both accounts are in the
// same pool (an NPC id counts as normal).
func (sandboxNS) SamePool(ctx context.Context, database db.Database, userID, otherID string) (bool, error) {
	mine, err := Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return false, err
	}
	theirs, err := Sandbox.IsOn(ctx, database, otherID)
	if err != nil {
		return false, err
	}
	return mine == theirs, nil
}

// PoolSQL is sandbox::poolSql(userColumn, sandbox), the SQL filter of a pool:
// " AND <col> IN (SELECT id FROM user_info WHERE sandbox_at > 0)", NOT IN for the normal
// pool (ids without user_info stay with normal players). No parameter.
func (sandboxNS) PoolSQL(userColumn string, sandbox bool) string {
	sql := " AND " + userColumn
	if sandbox {
		sql += " IN"
	} else {
		sql += " NOT IN"
	}
	return sql + " (SELECT id FROM user_info WHERE sandbox_at > 0)"
}

var everyMissionMemo cacheMemo[*util.SortedSet[int32]]

// EveryMission is sandbox::everyMission(), all the ids of mission_mst, computed once.
// Do not modify.
func (sandboxNS) EveryMission() *util.SortedSet[int32] {
	return everyMissionMemo.get(func(c *cache.ServerCache) *util.SortedSet[int32] {
		out := &util.SortedSet[int32]{}
		for _, mission := range c.MissionMst() {
			out.Insert(int32(mission.ID))
		}
		return out
	})
}

// ForGates is sandbox::forGates(cleared, sandbox), the cleared set the locks read: every
// mission for a Sandbox account.
func (sandboxNS) ForGates(cleared *util.SortedSet[int32], sandbox bool) *util.SortedSet[int32] {
	if sandbox {
		return Sandbox.EveryMission()
	}
	return cleared
}
