package raid

// Port of gme/common/RaidBlackList.hpp and RaidBlackList.cpp: the raid blacklist
// (RaidUpdateBlackList 4igfcyIm).
//
// raid_blacklist(user_id, target_user_id) keeps one row per player that the owner blocked
// from a member card. It only hides rooms: lists, auto and RaidEnter skip a room when a
// link exists in EITHER direction. Only real players (user_info rows) can be blocked.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KBlacklistMax is kBlacklistMax, a DEDUCED cap (the client shows none).
const KBlacklistMax int32 = 100

// OBSERVED values of mnZ5K4Ii: add from RaidUnitScene, remove from 1226. 2 is never sent.
const (
	KBlackListOpAdd    int32 = 1
	KBlackListOpRemove int32 = 3
)

// BlackListResult is enum class BlackListResult.
type BlackListResult int

const (
	// BlackListOk: applied, or nothing to do (idempotent, unknown operation).
	BlackListOk BlackListResult = iota
	// BlackListFull: add rejected, already kBlacklistMax rows.
	BlackListFull
	// BlackListInvalid: empty target, the caller themselves, or nonexistent player.
	BlackListInvalid
)

// RaidUpdateBlackListRequest::createBody.
const (
	kEditGroup = "kKpAdqAu"
	kTargetKey = "KpTZlmkh"
	kOpKey     = "mnZ5K4Ii"
)

// kBlockedType is FriendInfo.friend_type, binary on the client side (only 1 means
// "friend"); 0 prevents a blocked player from passing as a friend.
const kBlockedType int32 = 0

// BlackListEdit is struct BlackListEdit, a kKpAdqAu node: KpTZlmkh target, mnZ5K4Ii
// operation.
type BlackListEdit struct {
	TargetUserID string // targetUserId
	Op           int32  // op
}

// bareRow is bareRow(userId, name, level), a target with no unit to show (loadPlayerCard
// has nothing): name and level, so that it is still listed and can still be removed.
func bareRow(userID, name string, level int32) packets.FriendInfo {
	var row packets.FriendInfo
	row.UserID = userID
	row.HandleName = name
	row.TeamLv = packets.I32Str(level)
	row.FriendType = packets.I32Str(kBlockedType)
	row.AbilityInfo = "0" // mgNdrCEe, as always sent
	// priority > 1 hides a row from every FriendInfo list (Relations.cpp).
	row.Priority = 1
	return row
}

// addTarget is addTarget(database, userId, targetId).
func addTarget(ctx context.Context, database db.Database, userID, targetID string) (BlackListResult, error) {
	real, err := gme.IsRealPlayer(ctx, database, targetID)
	if err != nil {
		return BlackListInvalid, err
	}
	if !real {
		return BlackListInvalid, nil
	}

	// The cap is checked by the INSERT itself; only the targets that still exist count, as
	// BlackListRows shows them.
	inserted, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO raid_blacklist(user_id, target_user_id, created_at)"+
			" SELECT $1, $2, $3 WHERE (SELECT COUNT(*) FROM raid_blacklist b"+
			" JOIN user_info u ON u.id = b.target_user_id WHERE b.user_id = $4) < $5;",
		userID, targetID, NowSeconds(), userID, KBlacklistMax)
	if err != nil {
		return BlackListInvalid, err
	}
	if inserted.AffectedRows() > 0 {
		return BlackListOk, nil
	}

	// Nothing written: already listed (Ok, idempotent even at the cap) or the list is full.
	listed, err := database.Exec(ctx,
		"SELECT 1 FROM raid_blacklist WHERE user_id = $1 AND target_user_id = $2;", userID, targetID)
	if err != nil {
		return BlackListInvalid, err
	}
	if listed.Empty() {
		return BlackListFull, nil
	}
	return BlackListOk, nil
}

// ReadBlackListEdit is readBlackListEdit(req), the kKpAdqAu group read leniently (group
// absent: empty target, operation 0).
func ReadBlackListEdit(req *gme.RaidRequest) BlackListEdit {
	node := req.Node(kEditGroup)
	op := gme.RaidRequestNumberOf(node, kOpKey, 0)
	var edit BlackListEdit
	edit.TargetUserID = gme.RaidRequestTextOf(node, kTargetKey)
	// Out of range, it is an unknown operation, never a value that falls back on 1 or 3.
	if op >= -2147483648 && op <= 2147483647 {
		edit.Op = int32(op)
	}
	return edit
}

// UpdateBlackList is updateBlackList(database, identity, targetUserId, op): it applies a
// change: op 1 adds, op 3 removes, any other op is an Ok with no effect. Both idempotent;
// re-adding a listed player is Ok even with a full list.
func UpdateBlackList(ctx context.Context, database db.Database, identity gme.UserIdentity, targetUserID string, op int32) (BlackListResult, error) {
	// 2 is never sent; anything but add/remove is a success with no effect.
	if op != KBlackListOpAdd && op != KBlackListOpRemove {
		return BlackListOk, nil
	}
	if identity.UserID == "" || targetUserID == "" || targetUserID == identity.UserID {
		logWarn("Raid blacklist: " + identity.UserID + " sent op " + itoa(op) + " for invalid target '" + targetUserID + "'")
		return BlackListInvalid, nil
	}

	if op == KBlackListOpRemove {
		// No existence check: removing a row whose account has disappeared is harmless,
		// and an absent row makes it a no-op (idempotent).
		if _, err := database.Exec(ctx,
			"DELETE FROM raid_blacklist WHERE user_id = $1 AND target_user_id = $2;",
			identity.UserID, targetUserID); err != nil {
			return BlackListInvalid, err
		}
		logInfo("Raid blacklist: " + identity.UserID + " unblocked " + targetUserID)
		return BlackListOk, nil
	}

	result, err := addTarget(ctx, database, identity.UserID, targetUserID)
	if err != nil {
		return result, err
	}
	if result == BlackListOk {
		logInfo("Raid blacklist: " + identity.UserID + " blocked " + targetUserID)
	} else {
		why := " (no such player)"
		if result == BlackListFull {
			why = " (list full)"
		}
		logWarn("Raid blacklist: " + identity.UserID + " could not block " + targetUserID + why)
	}
	return result, nil
}

// BlackListRows is blackListRows(database, identity), the caller's whole list as Qazc0Qv8
// rows, most recent first: the public card of each target (the one of the Social menu),
// friend type 0. A target whose account has disappeared is skipped.
func BlackListRows(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.FriendInfo, error) {
	// The join drops the disappeared targets; LIMIT is only a guard.
	rows, err := database.Exec(ctx,
		"SELECT b.target_user_id, u.username, u.level FROM raid_blacklist b"+
			" JOIN user_info u ON u.id = b.target_user_id"+
			" WHERE b.user_id = $1 ORDER BY b.created_at DESC, b.target_user_id LIMIT $2;",
		identity.UserID, KBlacklistMax)
	if err != nil {
		return nil, err
	}

	out := make([]packets.FriendInfo, 0, rows.Len())
	for _, row := range rows.Rows() {
		targetID := row.String("target_user_id")
		// The same public card that the Social menu draws for a real player.
		card, ok, err := gme.LoadPlayerCard(ctx, database, targetID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, gme.FriendInfoFromCard(card, kBlockedType, nil))
		} else {
			out = append(out, bareRow(targetID, row.String("username"), row.Int32("level")))
		}
	}
	return out, nil
}

// BlackListLinks is blackListLinks(database, userId), all those userId has blocked or who
// have blocked them: the set that room search and RaidEnter exclude.
func BlackListLinks(ctx context.Context, database db.Database, userID string) (*util.SortedSet[string], error) {
	out := &util.SortedSet[string]{}
	if userID == "" {
		return out, nil
	}
	// In both directions: the player hides the rooms of those they blocked AND of those
	// who blocked them.
	rows, err := database.Exec(ctx,
		"SELECT target_user_id AS other FROM raid_blacklist WHERE user_id = $1"+
			" UNION SELECT user_id AS other FROM raid_blacklist WHERE target_user_id = $2;",
		userID, userID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		out.Insert(row.String("other"))
	}
	return out, nil
}
