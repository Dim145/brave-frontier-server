package challenge

// Port of gme/common/Arena.hpp and Arena.cpp (namespace gme::arena): the state of the classic
// Arena shared by the Arena handlers (gme/handlers/Arena.cpp), the Colosseum hub and the login
// response (UserInfo / GetPlayerInfo).

import (
	"context"
	"math"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// ArenaJsonObject is arena::JsonObject (std::map<std::string, std::string>), a P_* object of the
// npc_mst format: every value is a string. Written with sorted keys, like std::map.
type ArenaJsonObject map[string]string

// ArenaStanding is arena::Standing, a player's arena row. A player who has never fought has none:
// LoadStanding then returns NewArenaStanding (rank 1, 0 points).
type ArenaStanding struct {
	RankID          int32 // rankId
	MaxRankID       int32 // maxRankId
	Points          int32
	BattleCnt       int32
	WinCnt          int32
	BattleCntAccept int32
	WinCntAccept    int32
	AtkSeriesWin    int32
	MaxAtkSeriesWin int32
	DefSeriesWin    int32
	MaxDefSeriesWin int32
	DefeatUnitCnt   int32
	MaxTurnDamage   int32
	MaxTurnSpark    int32
	SumBCrystal     int32
	SumHCrystal     int32
	OfferUserID     string // offerUserId
	OrbTs           int64  // orbTs
}

// NewArenaStanding is Standing{} (ranks at 1, the rest at zero).
func NewArenaStanding() ArenaStanding { return ArenaStanding{RankID: 1, MaxRankID: 1} }

// ArenaSnapshot is arena::Snapshot, a side as the client reads it: three JSON texts in the P_*
// format of npc_mst, plus the card of the Matching screen. Bots and players have the same shape.
type ArenaSnapshot struct {
	UserID        string
	Name          string
	Message       string
	Level         int32
	RankID        int32
	Points        int32
	LeaderUnitID  string
	LeaderImgType int32
	LeaderLv      int32
	Team          string
	Party         string
	Units         string
	IsBot         bool
}

// newArenaSnapshot is Snapshot{} (level, rank and leader level at 1).
func newArenaSnapshot() ArenaSnapshot { return ArenaSnapshot{Level: 1, RankID: 1, LeaderLv: 1} }

// Arena holds the functions of the namespace gme::arena.
var Arena arenaNS

type arenaNS struct{}

// kBotPrefix is the prefix of bot ids ("ARENABOT" + npc_mst id).
const kArenaBotPrefix = "ARENABOT"

const kStandingColumns = "rank_id, max_rank_id, points, battle_cnt, win_cnt, battle_cnt_accept," +
	" win_cnt_accept, atk_series_win, max_atk_series_win, def_series_win," +
	" max_def_series_win, defeat_unit_cnt, max_turn_damage, max_turn_spark," +
	" sum_b_crystal, sum_h_crystal, offer_user_id, orb_ts"

// arenaCounter is counter(field), a counter read as 64 bits and saturated to int32
// (as<int32_t> is std::stoi, which throws beyond INT_MAX).
func arenaCounter(field db.Field) int32 {
	return int32(min(max(field.Int64(), math.MinInt32), math.MaxInt32))
}

func standingFromRow(row db.Row) ArenaStanding {
	var s ArenaStanding
	s.RankID = arenaCounter(row.Field("rank_id"))
	s.MaxRankID = arenaCounter(row.Field("max_rank_id"))
	s.Points = arenaCounter(row.Field("points"))
	s.BattleCnt = arenaCounter(row.Field("battle_cnt"))
	s.WinCnt = arenaCounter(row.Field("win_cnt"))
	s.BattleCntAccept = arenaCounter(row.Field("battle_cnt_accept"))
	s.WinCntAccept = arenaCounter(row.Field("win_cnt_accept"))
	s.AtkSeriesWin = arenaCounter(row.Field("atk_series_win"))
	s.MaxAtkSeriesWin = arenaCounter(row.Field("max_atk_series_win"))
	s.DefSeriesWin = arenaCounter(row.Field("def_series_win"))
	s.MaxDefSeriesWin = arenaCounter(row.Field("max_def_series_win"))
	s.DefeatUnitCnt = arenaCounter(row.Field("defeat_unit_cnt"))
	s.MaxTurnDamage = arenaCounter(row.Field("max_turn_damage"))
	s.MaxTurnSpark = arenaCounter(row.Field("max_turn_spark"))
	s.SumBCrystal = arenaCounter(row.Field("sum_b_crystal"))
	s.SumHCrystal = arenaCounter(row.Field("sum_h_crystal"))
	s.OfferUserID = row.String("offer_user_id")
	s.OrbTs = row.Int64("orb_ts")
	return s
}

// findUnitMst returns the UnitMst row of this id, nil if none.
func findUnitMst(unitID int32) *packets.UnitMst {
	units := theCache().UnitMst()
	for i := range units {
		if int32(units[i].ID) == unitID {
			return &units[i]
		}
	}
	return nil
}

// statAt is UnitMst min..max interpolated over 1..max_lv (the curve of scaleUnitBaseStats).
func statAt(mst *packets.UnitMst, level, minV, maxV int32) int32 {
	maxLv := int32(mst.MaxLv)
	if maxLv <= 1 || level <= 1 {
		return minV
	}
	if level >= maxLv {
		return maxV
	}
	return minV + int32(float64(maxV-minV)*float64(level-1)/float64(maxLv-1))
}

func orZero(value string) string {
	if value == "" {
		return "0"
	}
	return value
}

// missing reports whether the key is absent, empty or "0".
func missing(unit ArenaJsonObject, key string) bool {
	v, ok := unit[key]
	return !ok || v == "" || v == "0"
}

// fillMissingSkills fills in the unit's BB and SBB (unit archive) where the row has none
// (ticket #45: the second bot of npc_mst has none at all); ids already present stay.
func fillMissingSkills(unit ArenaJsonObject, unitID int32) {
	record, ok := archive.UnitArchiverInstance().Lookup(archive.UnitID(uint32(unitID)))
	if !ok {
		return
	}
	if missing(unit, "P_SKILL_ID") && record.BbID != "" {
		unit["P_SKILL_ID"] = record.BbID
		if missing(unit, "P_SKILL_LV") {
			unit["P_SKILL_LV"] = "1"
		}
	}
	if missing(unit, "P_EXTRA_SKILL_ID") && record.SbbID != "" {
		unit["P_EXTRA_SKILL_ID"] = record.SbbID
		if missing(unit, "P_EXTRA_SKILL_LV") {
			unit["P_EXTRA_SKILL_LV"] = "1"
		}
	}
}

// unitJSON is unitJson(u), the P_* row of a player's unit. P_EXT_* = ext + limit-over.
func unitJSON(u *packets.UserUnitInfo) ArenaJsonObject {
	return ArenaJsonObject{
		"P_USER_UNIT_ID":            itoa(uint32(u.UserUnitID)),
		"P_UNIT_ID":                 itoa(uint32(u.UnitID)),
		"P_UNIT_TYPE_ID":            itoa(uint32(u.UnitTypeID)),
		"P_LV":                      itoa(uint32(u.UnitLvl)),
		"P_HP":                      itoa(uint32(u.BaseHp)),
		"P_ATK":                     itoa(uint32(u.BaseAtk)),
		"P_DEF":                     itoa(uint32(u.BaseDef)),
		"P_HEL":                     itoa(uint32(u.BaseRec)),
		"P_ADD_HP":                  itoa(int32(u.AddHp)),
		"P_ADD_ATK":                 itoa(int32(u.AddAtk)),
		"P_ADD_DEF":                 itoa(int32(u.AddDef)),
		"P_ADD_HEL":                 itoa(int32(u.AddRec)),
		"P_EXT_HP":                  itoa(int64(uint32(u.ExtHp)) + int64(int32(u.LimitOverHp))),
		"P_EXT_ATK":                 itoa(int64(uint32(u.ExtAtk)) + int64(int32(u.LimitOverAtk))),
		"P_EXT_DEF":                 itoa(int64(uint32(u.ExtDef)) + int64(int32(u.LimitOverDef))),
		"P_EXT_HEL":                 itoa(int64(uint32(u.ExtRec)) + int64(int32(u.LimitOverRec))),
		"P_SKILL_ID":                orZero(u.BbID),
		"P_SKILL_LV":                itoa(uint32(u.BbLvl)),
		"P_EXTRA_SKILL_ID":          orZero(u.SbbID),
		"P_EXTRA_SKILL_LV":          itoa(uint32(u.SbbLvl)),
		"P_EXTRA_PASSIVE_SKILL_ID":  itoa(int32(u.ExtraPassiveSkillID)),
		"P_EXTRA_PASSIVE_SKILL_ID2": itoa(int32(u.ExtraPassiveSkillId2)),
		"P_EQP_ITEM_ID":             itoa(int32(u.EquipitemID)),
		"P_EQP_ITEM_ID2":            itoa(int32(u.EquipitemId2)),
		"P_IMG_TYPE":                itoa(int32(u.UnitImgType)),
		// The unit's SP points (ticket #136): the same text as
		// UserUnitInfo.fe_skill_info.
		"P_FE_INFO": u.FeSkillInfo,
		"P_OMNI_LV": itoa(int32(u.OmniLevel)),
	}
}

type deckRow struct {
	userUnitID uint32
	memberType int32
	dispOrder  int32
}

func readDeck(ctx context.Context, database db.Database, userID string, deckNum int32) ([]deckRow, error) {
	rows, err := database.Exec(ctx,
		"SELECT user_unit_id, member_type, disp_order FROM user_decks"+
			" WHERE user_id = $1 AND deck_type = 1 AND deck_num = $2 AND user_unit_id > 0"+
			" ORDER BY disp_order;",
		userID, deckNum)
	if err != nil {
		return nil, err
	}
	var deck []deckRow
	for _, row := range rows.Rows() {
		deck = append(deck, deckRow{
			userUnitID: row.Uint32("user_unit_id"),
			memberType: row.Int32("member_type"),
			dispOrder:  row.Int32("disp_order"),
		})
	}
	return deck, nil
}

// OrbRecoverSeconds is orbRecoverSeconds(), the seconds per regained arena orb
// (DefineMst recover_time_fight, 3600 if none).
func (arenaNS) OrbRecoverSeconds() int32 {
	if configured := int32(theCache().InitializeResp().Defines.RecoverTimeFight); configured > 0 {
		return configured
	}
	return 3600
}

// NowSeconds is nowSeconds(), the Unix time in seconds.
func (arenaNS) NowSeconds() int64 { return gme.UnixNow() }

// RankForPoints is rankForPoints(points), the highest ArenaRankMst rank whose bracket starts at
// these points or below.
func (arenaNS) RankForPoints(points int32) int32 {
	best := int32(1)
	for _, rank := range theCache().InitializeResp().ArenaRanks {
		if points >= int32(rank.RankPointStart) && int32(rank.ID) > best {
			best = int32(rank.ID)
		}
	}
	return best
}

// PointsForWin is pointsForWin(myPoints, enemyPoints), 100 for an even match, more against a
// stronger opponent, bounded to 50..300.
func (arenaNS) PointsForWin(myPoints, enemyPoints int32) int32 {
	return min(max(100+(enemyPoints-myPoints)/50, 50), 300)
}

// KarmaForWin is karmaForWin(rankAfter), 100 karma per rank held after the battle.
func (arenaNS) KarmaForWin(rankAfter int32) int32 { return 100 * max(rankAfter, 1) }

// LoadStanding is loadStanding(database, userId), the arena row or the default values.
func (arenaNS) LoadStanding(ctx context.Context, database db.Database, userID string) (ArenaStanding, error) {
	rows, err := database.Exec(ctx,
		"SELECT "+kStandingColumns+" FROM user_arena WHERE user_id = $1;",
		userID)
	if err != nil {
		return ArenaStanding{}, err
	}
	if rows.Empty() {
		return NewArenaStanding(), nil
	}
	return standingFromRow(rows.At(0)), nil
}

// EnsureStanding is ensureStanding(database, userId); it creates the default row if it is
// missing (every writer calls it first).
func (arenaNS) EnsureStanding(ctx context.Context, database db.Database, userID string) error {
	_, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_arena (user_id, updated_at) VALUES ($1, $2);",
		userID, Arena.NowSeconds())
	return err
}

// SyncOrbs is syncOrbs(database, userId): user_info.fight_point updated with the orbs regained
// since the last spend.
//
// Intended deviation (E16): the read and the write form a transaction (joined if database
// already is one). The C++ server read fight_point then wrote it as an absolute value: an orb
// spent in between (concurrent ArenaBattleStart) was given back.
func (arenaNS) SyncOrbs(ctx context.Context, database db.Database, userID string) error {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return err
	}
	defer tx.Release()
	return Arena.syncOrbs(ctx, tx, userID)
}

// syncOrbs is the body of SyncOrbs, inside its transaction.
func (arenaNS) syncOrbs(ctx context.Context, database db.Database, userID string) error {
	if err := Arena.EnsureStanding(ctx, database, userID); err != nil {
		return err
	}
	rows, err := database.Exec(ctx,
		"SELECT i.fight_point AS fp, i.max_fight_point AS maxfp, a.orb_ts AS ts"+
			" FROM user_info i JOIN user_arena a ON a.user_id = i.id WHERE i.id = $1;",
		userID)
	if err != nil {
		return err
	}
	if rows.Empty() {
		return nil
	}

	fp := rows.At(0).Int32("fp")
	maxFp := rows.At(0).Int32("maxfp")
	ts := rows.At(0).Int64("ts")
	now := Arena.NowSeconds()
	if fp >= maxFp && ts != 0 {
		// Full by another route (gem refill): a clock left here would give an orb on
		// the next spend.
		_, err := database.Exec(ctx,
			"UPDATE user_arena SET orb_ts = 0 WHERE user_id = $1;", userID)
		return err
	}
	if fp >= maxFp || ts <= 0 {
		// Full (or never spent): the clock only runs below the cap.
		return nil
	}

	step := Arena.OrbRecoverSeconds()
	gained := int32((now - ts) / int64(step))
	if gained <= 0 {
		return nil
	}

	newFp := min(maxFp, fp+gained)
	var newTs int64
	if newFp < maxFp {
		newTs = ts + int64(gained)*int64(step)
	}
	if _, err := database.Exec(ctx,
		"UPDATE user_info SET fight_point = $1 WHERE id = $2;", newFp, userID); err != nil {
		return err
	}
	_, err = database.Exec(ctx,
		"UPDATE user_arena SET orb_ts = $1 WHERE user_id = $2;", newTs, userID)
	return err
}

// OrbRestSeconds is orbRestSeconds(database, userId), the seconds before the next orb (0 at the
// cap), for UserTeamInfo.fight_rest_timer.
func (arenaNS) OrbRestSeconds(ctx context.Context, database db.Database, userID string) (int32, error) {
	rows, err := database.Exec(ctx,
		"SELECT i.fight_point AS fp, i.max_fight_point AS maxfp, a.orb_ts AS ts"+
			" FROM user_info i JOIN user_arena a ON a.user_id = i.id WHERE i.id = $1;",
		userID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 0, nil
	}
	ts := rows.At(0).Int64("ts")
	if rows.At(0).Int32("fp") >= rows.At(0).Int32("maxfp") || ts <= 0 {
		return 0, nil
	}
	left := ts + int64(Arena.OrbRecoverSeconds()) - Arena.NowSeconds()
	return int32(max(left, 0)), nil
}

// LoadArenaInfo is loadArenaInfo(database, identity), 8jBJ7uKR: exactly one row (the client
// reads a singleton). The position is counted within the player's pool (Sandbox).
func (arenaNS) LoadArenaInfo(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserArenaInfo, error) {
	s, err := Arena.LoadStanding(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	ahead, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_arena WHERE points > $1"+gme.Sandbox.PoolSQL("user_id", sandboxed)+";",
		s.Points)
	if err != nil {
		return nil, err
	}

	var info packets.UserArenaInfo
	info.UserID = identity.UserID
	// "1", never "" nor "0": "0" starts the arena tutorial and "" names no ArenaRankMst
	// row.
	info.ArenaRankID = itoa(s.RankID)
	info.MaxArenaRankID = itoa(s.MaxRankID)
	info.RankingPoint = packets.I32Str(s.Points)
	info.BattleCnt = packets.I32Str(s.BattleCnt)
	info.WinCnt = packets.I32Str(s.WinCnt)
	info.BattleCntAccept = packets.I32Str(s.BattleCntAccept)
	info.WinCntAccept = packets.I32Str(s.WinCntAccept)
	info.CurrentPosition = packets.I32Str(ahead.At(0).Int32("n") + 1)
	return []packets.UserArenaInfo{info}, nil
}

// LoadArenaArchive is loadArenaArchive(database, identity), PQ56vbkI: exactly one row.
func (arenaNS) LoadArenaArchive(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserTeamArenaArchive, error) {
	s, err := Arena.LoadStanding(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	var a packets.UserTeamArenaArchive
	a.UserID = identity.UserID
	a.ArenaDefeatUnitCnt = packets.I32Str(s.DefeatUnitCnt)
	a.AtkSeriesWinCnt = packets.I32Str(s.AtkSeriesWin)
	a.MaxAtkSeriesWinCnt = packets.I32Str(s.MaxAtkSeriesWin)
	a.MaxDefSeriesWinCnt = packets.I32Str(s.MaxDefSeriesWin)
	a.MaxTurnDamage = packets.I32Str(s.MaxTurnDamage)
	a.MaxTurnSpark = packets.I32Str(s.MaxTurnSpark)
	a.SumBCrystalCnt = packets.I32Str(s.SumBCrystal)
	a.SumHCrystalCnt = packets.I32Str(s.SumHCrystal)
	return []packets.UserTeamArenaArchive{a}, nil
}

// PlayerSnapshot is playerSnapshot(database, userId), a player's arena deck (their active deck
// when the arena one is empty); nil without a usable deck.
func (arenaNS) PlayerSnapshot(ctx context.Context, database db.Database, userID string) (*ArenaSnapshot, error) {
	info, err := database.Exec(ctx,
		"SELECT username, level, active_deck, active_arena_deck FROM user_info WHERE id = $1;",
		userID)
	if err != nil {
		return nil, err
	}
	if info.Empty() {
		return nil, nil
	}

	deck, err := readDeck(ctx, database, userID, info.At(0).Int32("active_arena_deck"))
	if err != nil {
		return nil, err
	}
	if len(deck) == 0 {
		if deck, err = readDeck(ctx, database, userID, info.At(0).Int32("active_deck")); err != nil {
			return nil, err
		}
	}
	if len(deck) == 0 {
		return nil, nil
	}

	ids := make([]uint32, 0, len(deck))
	for _, d := range deck {
		ids = append(ids, d.userUnitID)
	}
	units, err := gme.ReadUserUnits(ctx, database, gme.UserIdentity{UserID: userID}, ids)
	if err != nil {
		return nil, err
	}
	if len(units) == 0 {
		return nil, nil
	}

	snap := newArenaSnapshot()
	snap.UserID = userID
	snap.Name = info.At(0).String("username")
	snap.Level = info.At(0).Int32("level")

	var party, unitRows []ArenaJsonObject
	for _, d := range deck {
		var unit *packets.UserUnitInfo
		for i := range units {
			if uint32(units[i].UserUnitID) == d.userUnitID {
				unit = &units[i]
				break
			}
		}
		if unit == nil {
			continue
		}
		party = append(party, ArenaJsonObject{
			"P_USER_UNIT_ID": itoa(d.userUnitID),
			"P_MEMBER_TYPE":  itoa(d.memberType),
			"P_DISPORDER":    itoa(d.dispOrder),
		})
		unitRows = append(unitRows, unitJSON(unit))
		if d.memberType == 0 || snap.LeaderUnitID == "" {
			snap.LeaderUnitID = itoa(uint32(unit.UnitID))
			snap.LeaderImgType = int32(unit.UnitImgType)
			snap.LeaderLv = int32(uint32(unit.UnitLvl))
		}
	}

	standing, err := Arena.LoadStanding(ctx, database, userID)
	if err != nil {
		return nil, err
	}
	snap.RankID = standing.RankID
	snap.Points = standing.Points
	snap.Team = WriteJSONObject(ArenaJsonObject{
		"P_USER_ID":        userID,
		"P_FRIEND_MESSAGE": "",
		"P_LV":             itoa(snap.Level),
		"P_GUILD_ID":       "",
	})
	snap.Party = WriteJSONObjects(party)
	snap.Units = WriteJSONObjects(unitRows)
	return &snap, nil
}

// UnitRows is unitRows(database, userId, userUnitIds), the P_* rows of these units of the
// player, in the requested order; a unit they no longer have is skipped.
func (arenaNS) UnitRows(ctx context.Context, database db.Database, userID string, userUnitIDs []uint32) ([]ArenaJsonObject, error) {
	units, err := gme.ReadUserUnits(ctx, database, gme.UserIdentity{UserID: userID}, userUnitIDs)
	if err != nil {
		return nil, err
	}
	var rows []ArenaJsonObject
	for _, id := range userUnitIDs {
		for i := range units {
			if uint32(units[i].UserUnitID) == id {
				rows = append(rows, unitJSON(&units[i]))
				break
			}
		}
	}
	return rows, nil
}

// MstUnitRow is mstUnitRow(unitId, level, userUnitId), the P_* row of the UnitMst unit unitId
// at level level (bounded to its maximum), with its BB and SBB, for generated opponents; nil for
// an unknown unit. The unit type is drawn at random (RandomUInt(1, 5)).
func (arenaNS) MstUnitRow(unitID, level int32, userUnitID string) ArenaJsonObject {
	mst := findUnitMst(unitID)
	if mst == nil {
		return nil
	}
	lv := min(max(level, 1), max(int32(mst.MaxLv), 1))
	unit := ArenaJsonObject{}
	unit["P_USER_UNIT_ID"] = userUnitID
	unit["P_UNIT_ID"] = itoa(unitID)
	// Lord..Oracle: the type's stat bias is part of the squad.
	unit["P_UNIT_TYPE_ID"] = itoa(util.RandomUInt(1, 5))
	unit["P_LV"] = itoa(lv)
	unit["P_HP"] = itoa(statAt(mst, lv, int32(mst.MinHp), int32(mst.MaxHp)))
	unit["P_ATK"] = itoa(statAt(mst, lv, int32(mst.MinAtk), int32(mst.MaxAtk)))
	unit["P_DEF"] = itoa(statAt(mst, lv, int32(mst.MinDef), int32(mst.MaxDef)))
	unit["P_HEL"] = itoa(statAt(mst, lv, int32(mst.MinRec), int32(mst.MaxRec)))
	for _, k := range []string{"P_ADD_HP", "P_ADD_ATK", "P_ADD_DEF", "P_ADD_HEL",
		"P_EXT_HP", "P_EXT_ATK", "P_EXT_DEF", "P_EXT_HEL",
		"P_SKILL_ID", "P_SKILL_LV", "P_EXTRA_SKILL_ID", "P_EXTRA_SKILL_LV"} {
		unit[k] = "0"
	}
	// The unit's own Extra Skill (MST data, see ExtraSkills.hpp).
	unit["P_EXTRA_PASSIVE_SKILL_ID"] = itoa(gme.UnitOwnExtraSkill(uint32(unitID)))
	unit["P_EXTRA_PASSIVE_SKILL_ID2"] = "0"
	unit["P_EQP_ITEM_ID"] = "0"
	unit["P_EQP_ITEM_ID2"] = "0"
	unit["P_IMG_TYPE"] = "0"
	unit["P_FE_INFO"] = ""
	unit["P_OMNI_LV"] = "0"
	fillMissingSkills(unit, unitID)
	return unit
}

// IsBotID is isBotId(userId), reporting a bot id (real ids have 8 hexadecimal characters).
func (arenaNS) IsBotID(userID string) bool {
	return len(userID) >= len(kArenaBotPrefix) && userID[:len(kArenaBotPrefix)] == kArenaBotPrefix
}

// RandomBotID is randomBotId(), a bot drawn at random from npc_mst (RandomUInt); "" without
// NPCs.
func (arenaNS) RandomBotID() string {
	npcs := theCache().InitializeResp().Npcs
	if len(npcs) == 0 {
		return ""
	}
	pick := util.RandomUInt(0, uint32(len(npcs)-1))
	return kArenaBotPrefix + itoa(int32(npcs[pick].ID))
}

// BotSnapshot is botSnapshot(userId, attackerLevel, attackerPoints), the bot userId brought to
// the attacker's level; nil for an unknown id or unreadable squads.
func (arenaNS) BotSnapshot(userID string, attackerLevel, attackerPoints int32) *ArenaSnapshot {
	if !Arena.IsBotID(userID) {
		return nil
	}
	if Arena.IsGeneratedBotID(userID) {
		// Go extension X27: a bot composed from the unit pool (arena_bots.go).
		return generatedBotSnapshot(userID, attackerLevel, attackerPoints)
	}
	npcs := theCache().InitializeResp().Npcs
	var npc *packets.NpcMst
	for i := range npcs {
		if kArenaBotPrefix+itoa(int32(npcs[i].ID)) == userID {
			npc = &npcs[i]
			break
		}
	}
	if npc == nil {
		return nil
	}

	// The two squads of npc_mst are fixed at level 12: brought to the attacker's
	// level.
	units, err := ReadJSONObjects(npc.Units)
	if err != nil {
		return nil
	}
	party, err := ReadJSONObjects(npc.Parties)
	if err != nil {
		return nil
	}

	botLevel := min(max(attackerLevel, 1), 100)
	snap := newArenaSnapshot()
	snap.UserID = userID
	snap.Name = npc.HandleName
	snap.Level = botLevel
	snap.Points = attackerPoints
	snap.RankID = Arena.RankForPoints(attackerPoints)
	snap.IsBot = true

	for _, unit := range units {
		// ISO C++: unit["P_UNIT_ID"] (operator[]) adds the empty key if it is missing.
		if _, ok := unit["P_UNIT_ID"]; !ok {
			unit["P_UNIT_ID"] = ""
		}
		mst := findUnitMst(Atoi(unit["P_UNIT_ID"]))
		if mst == nil {
			continue
		}
		lv := min(botLevel, max(int32(mst.MaxLv), 1))
		unit["P_LV"] = itoa(lv)
		unit["P_HP"] = itoa(statAt(mst, lv, int32(mst.MinHp), int32(mst.MaxHp)))
		unit["P_ATK"] = itoa(statAt(mst, lv, int32(mst.MinAtk), int32(mst.MaxAtk)))
		unit["P_DEF"] = itoa(statAt(mst, lv, int32(mst.MinDef), int32(mst.MaxDef)))
		unit["P_HEL"] = itoa(statAt(mst, lv, int32(mst.MinRec), int32(mst.MaxRec)))
		fillMissingSkills(unit, int32(mst.ID))
	}

	for _, member := range party {
		if t, ok := member["P_MEMBER_TYPE"]; !ok || t != "0" {
			continue
		}
		partyID := MapAt(member, "P_USER_UNIT_ID")
		for _, unit := range units {
			if MapAt(unit, "P_USER_UNIT_ID") == partyID {
				snap.LeaderUnitID = MapAt(unit, "P_UNIT_ID")
				snap.LeaderLv = Atoi(MapAt(unit, "P_LV"))
			}
		}
	}

	snap.Team = WriteJSONObject(ArenaJsonObject{
		"P_USER_ID":        userID,
		"P_FRIEND_MESSAGE": "",
		"P_LV":             itoa(botLevel),
		"P_GUILD_ID":       "",
	})
	snap.Party = WriteJSONObjects(party)
	snap.Units = WriteJSONObjects(units)
	return &snap
}
