package raid

// Port of gme/common/RaidStats.hpp and RaidStats.cpp: the player's raid records, shown by
// RaidPlayerInfoResultScene (1209) via RaidGetPlayerInfo (81zkMjfN).
//
// ONE ROW PER COUNTER, KEYED BY ITS WIRE KEY: raid_user_stat(user_id, stat, value) stores
// each counter of RaidUserTeamArchiveInfo (6nqGvdY1) under the key the client reads it with.
// An absent row reads as 0. Each writer is ONE upsert, safe in the caller's transaction.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// RaidUserTeamArchiveInfo keys (namespace gme::raid::stat); the comment is the name of the
// client's setter.
const (
	StatChallenge           = "T7BvL1kh" // Challenge: runs started
	StatWin                 = "8CEu9Kcm" // Win: runs won
	StatRc1Win              = "58rGsYvL" // Rc1win: victories on an RC 1 mission
	StatRc2Win              = "2dVBPNQ5" // Rc2win
	StatRc3Win              = "ai0gh9Vo" // Rc3win
	StatRc4Win              = "UNycbmV0" // Rc4win
	StatRc5Win              = "x0s78E4G" // Rc5win
	StatRc6Win              = "y6fVdTch" // Rc6win
	StatItemHarvest         = "Js8Amd2N" // ItemHarvest
	StatCrystalBMax         = "0LwvAF3H" // CrystalBMax (keeps the max)
	StatCrystalHMax         = "rQ3TAy6I" // CrystalHMax (keeps the max)
	StatCrystalB            = "hoG2ieT5" // CrystalB
	StatCrystalH            = "6PLsn8xo" // CrystalH
	StatBattleTurnMaxDamage = "5NRJQ1LU" // BattleTurnMaxDamage (keeps the max)
	StatBattleTurnMaxSpark  = "XP06YWdT" // BattleTurnMaxSpark (keeps the max)
	StatOverkillCnt         = "Wnc6A31E" // OverkillCnt
	StatBattleDamage        = "kqI45VU1" // BattleDamage
	StatSparkCnt            = "kHbYZ9w1" // SparkCnt
	StatSkillCnt            = "4vx39EIB" // SkillCnt
	StatItemMixCnt          = "c3Bo97kI" // ItemMixCnt
	StatRaidItemUse         = "1VbdgX76" // RaidItemUse
	StatEscapeCnt           = "E5S7XgR6" // EscapeCnt
	StatBossFinishCnt       = "bprW7k3f" // BossFinishCnt
	StatSingleWin           = "D8EZfi4p" // SingleWin
	StatCooperationWin      = "nLb68MSq" // CooperationWin
	StatFastestPlaytime     = "54imIPa2" // FastestPlaytime (keeps the smallest non-zero)
	StatPlaytime            = "nbu1dyP5" // Playtime
	StatCampRecover         = "b28wpmvq" // CampRecover
	// StatUnresolvedB5 is in the reader's table but its setter is not resolved; nothing
	// writes it, it reads as "0".
	StatUnresolvedB5 = "b5LZj7fy"
)

// StatRcWin is stat::rcWin(rc), the Rc<N>win key of a mission of class rc; false outside
// 1..6 (nullptr).
func StatRcWin(rc int32) (string, bool) {
	keys := [...]string{StatRc1Win, StatRc2Win, StatRc3Win, StatRc4Win, StatRc5Win, StatRc6Win}
	if rc >= 1 && rc <= 6 {
		return keys[rc-1], true
	}
	return "", false
}

// statSlot is struct StatSlot, where each stored counter lands in the response.
type statSlot struct {
	key   string
	field func(*packets.RaidUserTeamArchiveInfo) *packets.I64Str
}

// kSlots is the single list of known counters: ArchiveInfo fills from it and the writers
// only accept its keys. Order of the client's table.
var kSlots = [...]statSlot{
	{StatChallenge, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Challenge }},
	{StatWin, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Win }},
	{StatRc1Win, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Rc1Win }},
	{StatRc2Win, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Rc2Win }},
	{StatRc3Win, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Rc3Win }},
	{StatRc4Win, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Rc4Win }},
	{StatRc5Win, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Rc5Win }},
	{StatRc6Win, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Rc6Win }},
	{StatItemHarvest, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.ItemHarvest }},
	{StatCrystalBMax, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.CrystalBMax }},
	{StatCrystalHMax, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.CrystalHMax }},
	{StatCrystalB, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.CrystalB }},
	{StatCrystalH, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.CrystalH }},
	{StatBattleTurnMaxDamage, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.BattleTurnMaxDamage }},
	{StatBattleTurnMaxSpark, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.BattleTurnMaxSpark }},
	{StatOverkillCnt, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.OverkillCnt }},
	{StatBattleDamage, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.BattleDamage }},
	{StatSparkCnt, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.SparkCnt }},
	{StatSkillCnt, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.SkillCnt }},
	{StatItemMixCnt, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.ItemMixCnt }},
	{StatRaidItemUse, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.RaidItemUse }},
	{StatEscapeCnt, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.EscapeCnt }},
	{StatBossFinishCnt, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.BossFinishCnt }},
	{StatSingleWin, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.SingleWin }},
	{StatCooperationWin, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.CooperationWin }},
	{StatFastestPlaytime, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.FastestPlaytime }},
	{StatPlaytime, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.Playtime }},
	{StatCampRecover, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.CampRecover }},
	{StatUnresolvedB5, func(i *packets.RaidUserTeamArchiveInfo) *packets.I64Str { return &i.UnkB5lzj7fy }},
}

// findSlot is findSlot(key), nil for an unknown key.
func findSlot(key string) *statSlot {
	for i := range kSlots {
		if kSlots[i].key == key {
			return &kSlots[i]
		}
	}
	return nil
}

// writable is writable(userId, stat, writer), a writer's guard: a known key for a real
// caller. An unknown key is a caller error, logged.
func writable(userID, stat, writer string) bool {
	if findSlot(stat) == nil {
		logWarn("Raid stats: " + writer + " ignored unknown counter '" + stat + "' for " + userID)
		return false
	}
	return userID != ""
}

// wireValue is wireValue(stored), each counter is read by an int setter on the client side:
// bounded on output, the stored value stays exact.
func wireValue(stored int64) int64 { return min(max(stored, 0), 2147483647) }

// BumpStat is bumpStat(database, userId, stat, delta = 1), adds delta to a counter. Unknown
// keys and non-positive deltas are ignored.
func BumpStat(ctx context.Context, database db.Database, userID, stat string, delta int64) error {
	if delta <= 0 || !writable(userID, stat, "bumpStat") {
		return nil
	}
	_, err := database.Exec(ctx,
		"INSERT INTO raid_user_stat(user_id, stat, value) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id, stat) DO UPDATE SET value = value + excluded.value;",
		userID, stat, delta)
	return err
}

// RaiseStat is raiseStat(database, userId, stat, value), keeps the larger of the stored
// value and value (the *Max records).
func RaiseStat(ctx context.Context, database db.Database, userID, stat string, value int64) error {
	// An absent row already reads as 0: a non-positive record changes nothing.
	if value <= 0 || !writable(userID, stat, "raiseStat") {
		return nil
	}
	_, err := database.Exec(ctx,
		"INSERT INTO raid_user_stat(user_id, stat, value) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id, stat) DO UPDATE SET value = MAX(value, excluded.value);",
		userID, stat, value)
	return err
}

// LowerStat is lowerStat(database, userId, stat, value), keeps the smallest NON-ZERO of the
// stored value and value (FastestPlaytime): 0 means "no record yet".
func LowerStat(ctx context.Context, database db.Database, userID, stat string, value int64) error {
	// 0 is "no record": keeping it would lose every later time.
	if value <= 0 || !writable(userID, stat, "lowerStat") {
		return nil
	}
	_, err := database.Exec(ctx,
		"INSERT INTO raid_user_stat(user_id, stat, value) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id, stat) DO UPDATE SET value ="+
			" CASE WHEN value <= 0 THEN excluded.value ELSE MIN(value, excluded.value) END;",
		userID, stat, value)
	return err
}

// ArchiveInfo is archiveInfo(database, userId), the 6nqGvdY1 node: every counter, absent
// rows at 0.
func ArchiveInfo(ctx context.Context, database db.Database, userID string) (packets.RaidUserTeamArchiveInfo, error) {
	var info packets.RaidUserTeamArchiveInfo
	info.UserID = userID
	rows, err := database.Exec(ctx, "SELECT stat, value FROM raid_user_stat WHERE user_id = $1;", userID)
	if err != nil {
		return info, err
	}
	for _, row := range rows.Rows() {
		slot := findSlot(row.String("stat"))
		if slot == nil {
			continue // a removed key left in the table: not on the wire
		}
		*slot.field(&info) = packets.I64Str(wireValue(row.Int64("value")))
	}
	return info, nil
}
