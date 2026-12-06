package challenge

// Port of gme/handlers/Colosseum.cpp: the Colosseum as asynchronous PvP by class. A match is
// two battles simulated by the client against one opponent: the player's Attack squad against
// their Defense, then the player's Defense against their Attack. Opponents are other players'
// saved squads for the same class, or a generated squad when nobody fits. Each battle won
// pays Colosseum Battle Points (CBP), a flawless match pays a bonus, and the staked tickets
// multiply it all.
//
// Rejections go through RefuseToHome and never throw.

import (
	"context"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("ColosseumDeckEdit", ColosseumDeckEdit)
	handlers.Register("ColosseumBattleStart", ColosseumBattleStart)
	handlers.Register("ColosseumBattleRestart", ColosseumBattleRestart)
	handlers.Register("ColosseumBattleEnd", ColosseumBattleEnd)
	handlers.Register("ColosseumFriendList", ColosseumFriendList)
	handlers.Register("ColosseumGetRewardInfo", ColosseumGetRewardInfo)
	handlers.Register("ColosseumRewardReceipt", ColosseumRewardReceipt)
}

// jsonObject is arena::JsonObject.
type jsonObject = gmechallenge.ArenaJsonObject

// classOf returns the class a request names, 0 for an unknown class.
func classOf(entries *[]packets.ColosseumClassEntry) int32 {
	if entries == nil || len(*entries) == 0 {
		return 0
	}
	v, ok := parseInt((*entries)[0].ClassID)
	id := valueOr(v, ok, 0)
	if id >= 1 && id <= int64(gmechallenge.ColosseumClassCount) {
		return int32(id)
	}
	return 0
}

// CBP per battle and for both won, before the ticket multiplier.
const (
	kFightWinCbp   int32 = 40
	kFightLossCbp  int32 = 10
	kSweepBonusCbp int32 = 20
	kMaxCbp        int32 = 999_999_999
)

// kColosseumMaxDefeatUnits: five units at most per side.
const kColosseumMaxDefeatUnits int64 = 5

// kSquadSize: places 0..4 fight; ColosseumDeckEdit also sends the class's other chosen units
// in places 5+ (kept, never fielded).
const kSquadSize = 5

const kColoBotPrefix = "COLOBOT"

// parseParty is parseParty(json): a saved squad; empty if unreadable.
func parseParty(json string) []jsonObject {
	if json == "" {
		return nil
	}
	party, err := gmechallenge.ReadJSONObjects(json)
	if err != nil {
		return nil
	}
	return party
}

func dispOrder(member jsonObject) int32 {
	v, ok := member["P_DISPORDER"]
	if !ok {
		return 0
	}
	return gmechallenge.Atoi(v)
}

// fieldedSquad returns the fighting part of a saved squad, with a leader: the first place
// leads when the client marked none.
//
// Intended deviation (E8): one place from 0 to 4, one unit per place (the first one saved).
// The C++ kept any place < 5, negatives and duplicates included: ColosseumDeckEdit saves the
// client's places as they are, and a defense of 60 units was sent to opponents
// (ColosseumBattleStart), whose battle screen expects 5 places.
func fieldedSquad(party []jsonObject) []jsonObject {
	var squad []jsonObject
	var taken [kSquadSize]bool
	for _, member := range party {
		place := dispOrder(member)
		if _, ok := member["P_USER_UNIT_ID"]; ok && place >= 0 && place < kSquadSize && !taken[place] {
			taken[place] = true
			squad = append(squad, copyObject(member))
		}
	}
	util.Sort(squad, func(a, b jsonObject) bool { return dispOrder(a) < dispOrder(b) })
	hasLeader := false
	for _, m := range squad {
		if t, ok := m["P_MEMBER_TYPE"]; ok && t == "0" {
			hasLeader = true
			break
		}
	}
	if !hasLeader && len(squad) > 0 {
		squad[0]["P_MEMBER_TYPE"] = "0"
	}
	return squad
}

// copyObject is the copy of a std::map (a C++ value).
func copyObject(o jsonObject) jsonObject {
	c := make(jsonObject, len(o))
	for k, v := range o {
		c[k] = v
	}
	return c
}

// side is Side: one side of a match as the two response rows carry it.
type side struct {
	userID       string
	name         string
	friendID     string
	level        int32
	points       int32
	battleCnt    int32
	winCnt       int32
	position     int32
	team         string
	atkParty     string
	defParty     string
	units        string
	atkFormation int32
	atkSupport   int32
	defFormation int32
	defSupport   int32
	isBot        bool
}

func newSide() side {
	return side{level: 1, atkFormation: 101, atkSupport: 600, defFormation: 201, defSupport: 400}
}

func teamJSON(userID string, level int32) string {
	return gmechallenge.WriteJSONObject(jsonObject{
		"P_USER_ID":        userID,
		"P_FRIEND_MESSAGE": "",
		"P_LV":             itoa(level),
		"P_GUILD_ID":       "",
	})
}

// playerSide returns a player's saved squads for a class, with their units as they are now;
// nil when a squad is empty or no longer owned.
func playerSide(ctx context.Context, database db.Database, userID string, classID int32) (*side, error) {
	rows, err := database.Exec(ctx,
		"SELECT c.*, i.username AS username, i.level AS level, COALESCE(i.friend_id, '') AS fid"+
			" FROM user_colosseum_class c JOIN user_info i ON i.id = c.user_id"+
			" WHERE c.user_id = $1 AND c.class_id = $2;",
		userID, classID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	row := rows.At(0)

	atk := fieldedSquad(parseParty(row.String("atk_party")))
	def := fieldedSquad(parseParty(row.String("def_party")))
	var ids []uint32
	for _, squad := range [][]jsonObject{atk, def} {
		for _, member := range squad {
			id := gmechallenge.Strtoul32(gmechallenge.MapAt(member, "P_USER_UNIT_ID"))
			if id > 0 && !containsU32(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	units, err := gmechallenge.Arena.UnitRows(ctx, database, userID, ids)
	if err != nil {
		return nil, err
	}
	owned := map[string]bool{}
	for _, unit := range units {
		owned[gmechallenge.MapAt(unit, "P_USER_UNIT_ID")] = true
	}
	keep := func(squad []jsonObject) []jsonObject {
		var kept []jsonObject
		for _, m := range squad {
			if owned[gmechallenge.MapAt(m, "P_USER_UNIT_ID")] {
				kept = append(kept, m)
			}
		}
		return fieldedSquad(kept)
	}
	atk = keep(atk)
	def = keep(def)
	if len(atk) == 0 || len(def) == 0 {
		return nil, nil
	}

	s := newSide()
	s.userID = userID
	s.name = row.String("username")
	s.friendID = row.String("fid")
	s.level = row.Int32("level")
	s.points = row.Int32("points")
	s.battleCnt = row.Int32("battle_cnt")
	s.winCnt = row.Int32("win_cnt")
	if s.position, err = gmechallenge.Colosseum.LivePosition(ctx, database, userID, classID, s.points,
		row.Int32("season_battle_cnt")); err != nil {
		return nil, err
	}
	s.team = teamJSON(userID, s.level)
	s.atkParty = gmechallenge.WriteJSONObjects(atk)
	s.defParty = gmechallenge.WriteJSONObjects(def)
	s.units = gmechallenge.WriteJSONObjects(units)
	s.atkFormation = row.Int32("atk_formation")
	s.atkSupport = row.Int32("atk_support")
	s.defFormation = row.Int32("def_formation")
	s.defSupport = row.Int32("def_support")
	return &s, nil
}

func containsU32(list []uint32, v uint32) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// botPool returns the units a generated squad can field in each class: ordinary 7★ and Omni
// under the class's cost cap, with an archive record (art and BB). Built once (static local).
func botPool(classID int32) []int32 {
	pools := botPoolsMemo.get()
	return pools[min(max(classID, 1), gmechallenge.ColosseumClassCount)-1]
}

var botPoolsMemo = memoByCache[[gmechallenge.ColosseumClassCount][]int32]{build: func() (out [gmechallenge.ColosseumClassCount][]int32) {
	for c := int32(1); c <= gmechallenge.ColosseumClassCount; c++ {
		limit := gmechallenge.Colosseum.MaxUnitCost(c)
		for _, unit := range theCache().UnitMst() {
			if int32(unit.Kind) != 0 || int32(unit.Rarity) < 7 || int32(unit.Cost) > limit || int32(unit.AiID) <= 0 {
				continue
			}
			record, ok := archive.UnitArchiverInstance().Lookup(archive.UnitID(uint32(int32(unit.ID))))
			if ok && record.BbID != "" {
				out[c-1] = append(out[c-1], int32(unit.ID))
			}
		}
	}
	return out
}}

var kBotNames = [...]string{
	"Iron Gladiator", "Crimson Duelist", "Azure Sentinel", "Golden Champion",
	"Shadow Fencer", "Storm Warden", "Ember Knight", "Frost Valkyrie",
}

var kSupports = [...]int32{400, 600, 700, 800}

// botSide returns a generated opponent: ten different units from the class pool at max level,
// random formations and supports, the attacker's squad level. Everything is drawn at random
// (RandomUInt, unseeded).
func botSide(classID, level, points int32) *side {
	pool := append([]int32(nil), botPool(classID)...)
	if len(pool) < 2*kSquadSize {
		return nil
	}
	for i := 0; i < 2*kSquadSize; i++ {
		j := i + int(util.RandomUInt(0, uint32(len(pool)-i-1)))
		pool[i], pool[j] = pool[j], pool[i]
	}

	var units, atk, def []jsonObject
	for i := int32(0); i < 2*kSquadSize; i++ {
		userUnitID := itoa(900001 + i)
		unit := gmechallenge.Arena.MstUnitRow(pool[i], 999, userUnitID)
		if unit == nil {
			return nil
		}
		units = append(units, unit)
		squad := &atk
		if i >= kSquadSize {
			squad = &def
		}
		memberType := "1"
		if len(*squad) == 0 {
			memberType = "0"
		}
		*squad = append(*squad, jsonObject{
			"P_USER_UNIT_ID": userUnitID,
			"P_MEMBER_TYPE":  memberType,
			"P_DISPORDER":    itoa(len(*squad)),
		})
	}

	s := newSide()
	s.userID = kColoBotPrefix + itoa(util.RandomUInt(1000, 9999))
	s.name = kBotNames[util.RandomUInt(0, uint32(len(kBotNames)-1))]
	s.level = min(max(level, 1), 999)
	s.points = max(0, points+int32(util.RandomUInt(0, 200))-100)
	s.team = teamJSON(s.userID, s.level)
	s.atkParty = gmechallenge.WriteJSONObjects(atk)
	s.defParty = gmechallenge.WriteJSONObjects(def)
	s.units = gmechallenge.WriteJSONObjects(units)
	s.atkFormation = 101 + int32(util.RandomUInt(0, 2))
	s.defFormation = 201 + int32(util.RandomUInt(0, 2))
	s.atkSupport = kSupports[util.RandomUInt(0, 3)]
	s.defSupport = kSupports[util.RandomUInt(0, 3)]
	s.isBot = true
	return &s
}

// pickPlayer returns another player's squads for the class: someone close to our season CBP
// if possible, anyone otherwise, the last opponent only when nobody else fits (SQLite's
// RANDOM()).
func pickPlayer(ctx context.Context, database db.Database, userID string, classID, myPoints int32, lastEnemy string) (*side, error) {
	band := max(500, myPoints/4)
	// The player's pool only (Sandbox).
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return nil, err
	}
	pool := gme.Sandbox.PoolSQL("user_id", sandboxed)
	for _, banded := range []int32{1, 0} {
		rows, err := database.Exec(ctx,
			"SELECT user_id FROM user_colosseum_class"+
				" WHERE class_id = $1 AND user_id != $2 AND atk_party != '[]' AND def_party != '[]'"+
				" AND ($3 = 0 OR ABS(points - $4) <= $5)"+pool+
				" ORDER BY (user_id = $6), RANDOM() LIMIT 8;",
			classID, userID, banded, myPoints, band, lastEnemy)
		if err != nil {
			return nil, err
		}
		for _, row := range rows.Rows() {
			s, err := playerSide(ctx, database, row.String("user_id"), classID)
			if err != nil {
				return nil, err
			}
			if s != nil {
				return s, nil
			}
		}
	}
	return nil, nil
}

func enemyRow(s *side, battleNum string) packets.ColosseumBattleEnemyInfo {
	var row packets.ColosseumBattleEnemyInfo
	row.UserID = s.userID
	row.BattleNum = battleNum
	row.HandleName = s.name
	row.Lv = packets.I32Str(s.level)
	row.WinCnt = packets.I32Str(s.winCnt)
	row.BattleCnt = packets.I32Str(s.battleCnt)
	row.Team = s.team
	row.AtkParty = s.atkParty
	row.DefParty = s.defParty
	row.Units = s.units
	row.AtkFormationID = packets.I32Str(s.atkFormation)
	row.AtkSupportID = packets.I32Str(s.atkSupport)
	row.DefFormationID = packets.I32Str(s.defFormation)
	row.DefSupportID = packets.I32Str(s.defSupport)
	row.FriendID = s.friendID
	row.TotalCbp = packets.I32Str(s.points)
	row.Position = packets.I32Str(s.position)
	return row
}

func partyRow(s *side) packets.ColosseumBattlePartyInfo {
	var row packets.ColosseumBattlePartyInfo
	row.AtkParty = s.atkParty
	row.DefParty = s.defParty
	row.Units = s.units
	row.AtkFormationID = packets.I32Str(s.atkFormation)
	row.AtkSupportID = packets.I32Str(s.atkSupport)
	row.DefFormationID = packets.I32Str(s.defFormation)
	row.DefSupportID = packets.I32Str(s.defSupport)
	return row
}

func findColosseumBattle(ctx context.Context, database db.Database, userID string, battleID *int64) (db.Row, bool, error) {
	var rows db.Result
	var err error
	if battleID != nil {
		rows, err = database.Exec(ctx,
			"SELECT * FROM colosseum_battle WHERE battle_id = $1 AND attacker_id = $2;", *battleID, userID)
	} else {
		rows, err = database.Exec(ctx,
			"SELECT * FROM colosseum_battle WHERE attacker_id = $1 AND status = 0"+
				" ORDER BY battle_id DESC LIMIT 1;", userID)
	}
	if err != nil {
		return db.Row{}, false, err
	}
	if rows.Empty() {
		return db.Row{}, false, nil
	}
	return rows.At(0), true, nil
}

// glzDefault is glz::read_json (glz::opts{}): an unknown key is an error.
var glzDefault = packets.Options{ErrorOnUnknownKeys: true}

// battleStartBody returns the BattleStart / BattleRestart response of a saved match; "" if
// its kept sides are unreadable.
func battleStartBody(ctx context.Context, database db.Database, identity gme.UserIdentity, battle db.Row) (string, error) {
	var resp packets.ColosseumBattleStartResp
	var enemy packets.ColosseumBattleEnemyInfo
	var party packets.ColosseumBattlePartyInfo
	if packets.UnmarshalWith([]byte(battle.String("enemy_json")), &enemy, glzDefault) != nil ||
		packets.UnmarshalWith([]byte(battle.String("party_json")), &party, glzDefault) != nil {
		return "", nil
	}
	resp.EnemyInfo = []packets.ColosseumBattleEnemyInfo{enemy}
	resp.PartyInfo = []packets.ColosseumBattlePartyInfo{party}
	var err error
	if resp.TeamInfo, err = teamInfo(ctx, database, identity); err != nil {
		return "", err
	}
	// Both sides fight on AI: without these rows nobody casts a BB (#45).
	resp.Ais = archive.MissionArchiverInstance().UnitAiRows()
	return string(packets.Marshal(&resp)), nil
}

// sumList returns the sum of a comma-separated list of numbers ("" and the rest count 0;
// each value bounded to 0..1e9).
func sumList(raw *string) int64 {
	if raw == nil {
		return 0
	}
	s := *raw
	var sum int64
	for start := 0; start <= len(s); {
		end := strings.IndexByte(s[start:], ',')
		if end < 0 {
			end = len(s)
		} else {
			end += start
		}
		// std::from_chars: the value stays 0 with no digit or out of range.
		value, _, _ := fromCharsInt64(s[start:end])
		sum += min(max(value, 0), 1_000_000_000)
		start = end + 1
	}
	return sum
}

type matchResult struct {
	wins       int32
	fights     int32
	overallWin bool
	defeated   int32
}

// findEntry returns the battle of this type (battle_type) in the results sent.
func findEntry(entries []packets.ColosseumBattleEndEntry, typ string) *packets.ColosseumBattleEndEntry {
	for i := range entries {
		if strOr(entries[i].BattleType, "") == typ {
			return &entries[i]
		}
	}
	return nil
}

func defeatedOf(entry *packets.ColosseumBattleEndEntry) int32 {
	v, ok := parseInt(entry.DefeatUnitCnt)
	return int32(min(max(valueOr(v, ok, 0), 0), kColosseumMaxDefeatUnits))
}

// judge: both battles won is a win; none, a loss; one each goes to the side that keeps the
// most HP over the two battles (INFERRED).
func judge(entries []packets.ColosseumBattleEndEntry) matchResult {
	var match matchResult
	var ourHp, theirHp int64
	for _, typ := range []string{"1", "2"} {
		entry := findEntry(entries, typ)
		match.fights++
		if entry == nil {
			continue
		}
		if strOr(entry.Result, "0") == "1" {
			match.wins++
		}
		match.defeated += defeatedOf(entry)
		ourHp += sumList(entry.HpPartyRest)
		theirHp += sumList(entry.HpEnemyRest)
	}
	match.overallWin = match.wins == 2 || (match.wins == 1 && ourHp > theirHp)
	return match
}

func settleColosseumInTransaction(ctx context.Context, database db.Database, identity gme.UserIdentity, battle db.Row,
	entries []packets.ColosseumBattleEndEntry) (string, error) {
	battleID := battle.Int64("battle_id")
	claimed, err := database.Exec(ctx,
		"UPDATE colosseum_battle SET status = 1, settled_at = $1 WHERE battle_id = $2 AND status = 0;",
		gme.UnixNow(), battleID)
	if err != nil {
		return "", err
	}
	if claimed.AffectedRows() == 0 {
		return "", nil
	}

	classID := battle.Int32("class_id")
	tickets := max(1, battle.Int32("tickets"))
	match := judge(entries)
	losses := match.fights - match.wins
	var bonus int32
	if match.wins == 2 {
		bonus = kSweepBonusCbp * tickets
	}
	gained := tickets*(match.wins*kFightWinCbp+losses*kFightLossCbp) + bonus

	before, err := database.Exec(ctx,
		"SELECT points FROM user_colosseum_class WHERE user_id = $1 AND class_id = $2;",
		identity.UserID, classID)
	if err != nil {
		return "", err
	}
	var beforeCbp int32
	if !before.Empty() {
		beforeCbp = before.At(0).Int32("points")
	}
	afterCbp := int32(min(int64(beforeCbp)+int64(gained), int64(kMaxCbp)))

	var win, sweep int32
	if match.overallWin {
		win = 1
	}
	if match.wins == 2 {
		sweep = 1
	}
	if _, err := database.Exec(ctx,
		"UPDATE user_colosseum_class SET points = $1, season_battle_cnt = season_battle_cnt + 1,"+
			" battle_cnt = battle_cnt + 1, win_cnt = win_cnt + $2,"+
			" atk_series_win = CASE WHEN $2 = 1 THEN atk_series_win + 1 ELSE 0 END,"+
			" max_atk_series_win = MAX(max_atk_series_win, CASE WHEN $2 = 1 THEN atk_series_win + 1 ELSE 0 END),"+
			" all_win_cnt = all_win_cnt + $3,"+
			" all_series_win = CASE WHEN $3 = 1 THEN all_series_win + 1 ELSE 0 END,"+
			" max_all_series_win = MAX(max_all_series_win, CASE WHEN $3 = 1 THEN all_series_win + 1 ELSE 0 END),"+
			" updated_at = $4 WHERE user_id = $5 AND class_id = $6;",
		afterCbp, win, sweep, gme.UnixNow(), identity.UserID, classID); err != nil {
		return "", err
	}
	if _, err := database.Exec(ctx,
		"UPDATE user_colosseum SET cbp = MIN(cbp + $1, $2), total_cbp = MIN(total_cbp + $1, $2) WHERE user_id = $3;",
		gained, kMaxCbp, identity.UserID); err != nil {
		return "", err
	}
	if battle.Int32("is_bot") == 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_colosseum_class SET battle_cnt_accept = battle_cnt_accept + 1,"+
				" win_cnt_accept = win_cnt_accept + $1 WHERE user_id = $2 AND class_id = $3;",
			1-win, battle.String("defender_id"), classID); err != nil {
			return "", err
		}
	}

	battleNum := itoa(battleID)
	var resp packets.ColosseumBattleEndResp
	for _, typ := range []int32{1, 2} {
		entry := findEntry(entries, itoa(typ))
		var row packets.ColosseumBattleResult
		row.BattleNum = battleNum
		row.BattleType = packets.I32Str(typ)
		if entry != nil && strOr(entry.Result, "0") == "1" {
			row.Result = 1
		}
		if entry != nil {
			row.DefeatUnitCnt = packets.I32Str(defeatedOf(entry))
		}
		row.BeforeCbp = packets.I32Str(beforeCbp)
		row.AfterCbp = packets.I32Str(afterCbp)
		row.BattleCnt = packets.I32Str(tickets)
		row.BonusType = battle.String("bonus_type")
		row.BonusParam = battle.String("bonus_param")
		resp.Results = append(resp.Results, row)
	}
	var summary packets.ColosseumBattleResult
	summary.BattleNum = battleNum
	summary.BattleType = 3
	summary.Result = packets.I32Str(win)
	summary.DefeatUnitCnt = packets.I32Str(match.defeated)
	summary.BeforeCbp = packets.I32Str(beforeCbp)
	summary.AfterCbp = packets.I32Str(afterCbp)
	summary.BonusPoint = packets.I32Str(bonus)
	summary.BattleCnt = packets.I32Str(tickets)
	summary.BonusType = battle.String("bonus_type")
	summary.BonusParam = battle.String("bonus_param")
	resp.Results = append(resp.Results, summary)
	if resp.Classes, err = gmechallenge.Colosseum.LoadClasses(ctx, database, identity.UserID); err != nil {
		return "", err
	}
	if resp.UserInfo, err = gmechallenge.Colosseum.LoadUserInfo(ctx, database, identity.UserID, false); err != nil {
		return "", err
	}
	if resp.TeamInfo, err = teamInfo(ctx, database, identity); err != nil {
		return "", err
	}
	body := string(packets.Marshal(&resp))

	if _, err := database.Exec(ctx,
		"UPDATE colosseum_battle SET result_json = $1 WHERE battle_id = $2;", body, battleID); err != nil {
		return "", err
	}
	logInfo("Colosseum: battle " + itoa(battleID) + " settled for " + identity.UserID + " class " + itoa(classID) +
		" fights won " + itoa(match.wins) + "/2 x" + itoa(tickets) + " tickets, CBP " +
		itoa(beforeCbp) + " -> " + itoa(afterCbp))
	return body, nil
}

// settleColosseumBattle is settleBattle, settled once, in one transaction from the claim to
// the kept response, like the Arena.
func settleColosseumBattle(ctx context.Context, database db.Database, identity gme.UserIdentity, battle db.Row,
	entries []packets.ColosseumBattleEndEntry) (string, error) {
	return inTransaction(ctx, database, func(tx *db.Tx) (string, error) {
		return settleColosseumInTransaction(ctx, tx, identity, battle, entries)
	})
}

// colosseumRankingRow is the Colosseum's rankingRow, the leader taken from the Attack squad.
func colosseumRankingRow(ctx context.Context, database db.Database, row db.Row, infoType, position int32) (packets.FriendUserArenaInfo, error) {
	var info packets.FriendUserArenaInfo
	info.UserID = row.String("user_id")
	info.HandleName = row.String("username")
	info.Lv = packets.I32Str(row.Int32("level"))
	info.ArenaRankID = 1
	info.RankingPoint = packets.I32Str(row.Int32("points"))
	info.BattleCnt = packets.I32Str(row.Int32("battle_cnt"))
	info.WinCnt = packets.I32Str(row.Int32("win_cnt"))
	info.BattleCntAccept = packets.I32Str(row.Int32("battle_cnt_accept"))
	info.WinCntAccept = packets.I32Str(row.Int32("win_cnt_accept"))
	info.InfoType = packets.I32Str(infoType)
	info.Position = packets.I32Str(position)

	squad := fieldedSquad(parseParty(row.String("atk_party")))
	for _, member := range squad {
		if gmechallenge.MapAt(member, "P_MEMBER_TYPE") != "0" {
			continue
		}
		id := gmechallenge.Strtoul32(gmechallenge.MapAt(member, "P_USER_UNIT_ID"))
		units, err := gmechallenge.Arena.UnitRows(ctx, database, info.UserID, []uint32{id})
		if err != nil {
			return info, err
		}
		if len(units) > 0 {
			info.UnitID = gmechallenge.MapAt(units[0], "P_UNIT_ID")
			info.UnitLv = packets.I32Str(gmechallenge.Atoi(gmechallenge.MapAt(units[0], "P_LV")))
			info.UnitImgType = packets.I32Str(gmechallenge.Atoi(gmechallenge.MapAt(units[0], "P_IMG_TYPE")))
		}
	}
	return info, nil
}

// ColosseumDeckEdit implements HANDLEF(ColosseumDeckEdit): a class's Attack and Defense
// squads: owned units only, each one once per squad.
func ColosseumDeckEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumDeckEditReq
	_ = handlers.ReadRequest("ColosseumDeckEdit", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Colosseum.Sync(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	classID := classOf(req.ClassInfo)
	if classID > 0 && req.Members != nil && len(*req.Members) > 0 {
		members := *req.Members
		var ids []uint32
		for _, m := range members {
			v, ok := parseInt(m.UserUnitID)
			if id := valueOr(v, ok, 0); id > 0 {
				ids = append(ids, uint32(id))
			}
		}
		units, err := gmechallenge.Arena.UnitRows(ctx, database, identity.UserID, ids)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		owned := map[string]bool{}
		for _, unit := range units {
			owned[gmechallenge.MapAt(unit, "P_USER_UNIT_ID")] = true
		}

		var atk, def []jsonObject
		for _, m := range members {
			v, ok := parseInt(m.UserUnitID)
			id := itoa(valueOr(v, ok, 0))
			if !owned[id] {
				continue
			}
			isDef := strOr(m.DeckNum, "0") == "1"
			if m.DeckType != nil {
				isDef = *m.DeckType == "2"
			}
			squad := &atk
			if isDef {
				squad = &def
			}
			duplicate := false
			for _, o := range *squad {
				if gmechallenge.MapAt(o, "P_USER_UNIT_ID") == id {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			mt, mtOK := parseInt(m.MemberType)
			do, doOK := parseInt(m.DispOrder)
			*squad = append(*squad, jsonObject{
				"P_USER_UNIT_ID": id,
				"P_MEMBER_TYPE":  itoa(valueOr(mt, mtOK, 1)),
				"P_DISPORDER":    itoa(valueOr(do, doOK, int64(len(*squad)))),
			})
		}

		stored, err := database.Exec(ctx,
			"SELECT atk_formation, atk_support, def_formation, def_support FROM user_colosseum_class"+
				" WHERE user_id = $1 AND class_id = $2;", identity.UserID, classID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		ids4 := [4]int32{101, 600, 201, 400}
		if !stored.Empty() {
			ids4[0] = stored.At(0).Int32("atk_formation")
			ids4[1] = stored.At(0).Int32("atk_support")
			ids4[2] = stored.At(0).Int32("def_formation")
			ids4[3] = stored.At(0).Int32("def_support")
		}
		formations := theCache().ColosseumFormationMst()
		supports := theCache().ColosseumSupportMst()
		if req.Supports != nil {
			for _, s := range *req.Supports {
				slot := 0
				if strOr(s.DeckType, "1") == "2" {
					slot = 2
				}
				fv, fok := parseInt(s.FormationID)
				sv, sok := parseInt(s.SupportID)
				formation := int32(valueOr(fv, fok, 0))
				support := int32(valueOr(sv, sok, 0))
				for _, f := range formations {
					if int32(f.ID) == formation {
						ids4[slot] = formation
						break
					}
				}
				for _, f := range supports {
					if int32(f.ID) == support {
						ids4[slot+1] = support
						break
					}
				}
			}
		}

		if _, err := database.Exec(ctx,
			"UPDATE user_colosseum_class SET atk_party = $1, def_party = $2, atk_formation = $3, atk_support = $4,"+
				" def_formation = $5, def_support = $6, updated_at = $7 WHERE user_id = $8 AND class_id = $9;",
			gmechallenge.WriteJSONObjects(atk), gmechallenge.WriteJSONObjects(def),
			ids4[0], ids4[1], ids4[2], ids4[3], gme.UnixNow(), identity.UserID, classID); err != nil {
			return handlers.HandleResult{}, err
		}
		logInfo("ColosseumDeckEdit: " + identity.UserID + " class " + itoa(classID) +
			" atk " + itoa(len(atk)) + " def " + itoa(len(def)) + " units")
	}

	var resp packets.ColosseumDeckEditResp
	if resp.UserInfo, err = gmechallenge.Colosseum.LoadUserInfo(ctx, database, identity.UserID, false); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// ColosseumBattleStart implements HANDLEF(ColosseumBattleStart): a match against another
// player of the class (or a generated squad), the tickets staked.
func ColosseumBattleStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumBattleStartReq
	_ = handlers.ReadRequest("ColosseumBattleStart", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Colosseum.Sync(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	classID := classOf(req.ClassInfo)
	if classID == 0 {
		return handlers.RefuseToHome("This Colosseum class could not be found."), nil
	}
	var info packets.ColosseumBattleInfoEntry
	if req.BattleInfo != nil && len(*req.BattleInfo) > 0 {
		info = (*req.BattleInfo)[0]
	}
	tv, tok := parseInt(info.TicketCnt)
	tickets := int32(min(max(valueOr(tv, tok, 1), 1), int64(gmechallenge.ColosseumMaxTickets)))

	mine, err := playerSide(ctx, database, identity.UserID, classID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if mine == nil {
		return handlers.RefuseToHome("Set up both an Attack and a Defence squad for this class first."), nil
	}

	// A match left open (the app closed before ColosseumBattleEnd) is forfeited: its
	// tickets stay spent and it pays nothing.
	if _, err := database.Exec(ctx,
		"UPDATE colosseum_battle SET status = 3, settled_at = $1 WHERE attacker_id = $2 AND status = 0;",
		gme.UnixNow(), identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	me, err := database.Exec(ctx,
		"SELECT last_enemy FROM user_colosseum WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	lastEnemy := ""
	if !me.Empty() {
		lastEnemy = me.At(0).String("last_enemy")
	}
	enemy, err := pickPlayer(ctx, database, identity.UserID, classID, mine.points, lastEnemy)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if enemy == nil {
		enemy = botSide(classID, mine.level, mine.points)
	}
	if enemy == nil {
		return handlers.RefuseToHome("No opponent could be found right now. Please try again later."), nil
	}

	spent, err := database.Exec(ctx,
		"UPDATE user_info SET colosseum_tickets = colosseum_tickets - $1 WHERE id = $2 AND colosseum_tickets >= $1;",
		tickets, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if spent.AffectedRows() == 0 {
		return handlers.RefuseToHome("You don't have enough Colosseum Tickets."), nil
	}

	var isBot int32
	if enemy.isBot {
		isBot = 1
	}
	party := partyRow(mine)
	inserted, err := database.Exec(ctx,
		"INSERT INTO colosseum_battle (attacker_id, defender_id, class_id, season_id, is_bot, tickets,"+
			" enemy_json, party_json, bonus_type, bonus_param, created_at)"+
			" VALUES ($1, $2, $3, $4, $5, $6, '', $7, $8, $9, $10);",
		identity.UserID, enemy.userID, classID, gmechallenge.Colosseum.CurrentSeason(), isBot, tickets,
		string(packets.Marshal(&party)),
		strOr(info.BonusType, ""), strOr(info.BonusParam, ""), gme.UnixNow())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	battleID := inserted.InsertID()
	enemyInfo := enemyRow(enemy, itoa(battleID))
	if _, err := database.Exec(ctx,
		"UPDATE colosseum_battle SET enemy_json = $1 WHERE battle_id = $2;",
		string(packets.Marshal(&enemyInfo)), battleID); err != nil {
		return handlers.HandleResult{}, err
	}
	if _, err := database.Exec(ctx,
		"UPDATE user_colosseum SET last_enemy = $1 WHERE user_id = $2;", enemy.userID, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	battle, ok, err := findColosseumBattle(ctx, database, identity.UserID, &battleID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	body := ""
	if ok {
		if body, err = battleStartBody(ctx, database, identity, battle); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if body == "" {
		return handlers.RefuseToHome("The match could not be started. Please try again."), nil
	}
	generated := ""
	if enemy.isBot {
		generated = " (generated)"
	}
	logInfo("ColosseumBattleStart: battle " + itoa(battleID) + " " + identity.UserID + " class " + itoa(classID) +
		" vs " + enemy.userID + generated + " x" + itoa(tickets))
	return handlers.Success(body), nil
}

// ColosseumBattleRestart implements HANDLEF(ColosseumBattleRestart): the open match restarted.
func ColosseumBattleRestart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumClassReq
	_ = handlers.ReadRequest("ColosseumBattleRestart", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	battle, ok, err := findColosseumBattle(ctx, database, identity.UserID, nil)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	body := ""
	if ok {
		if body, err = battleStartBody(ctx, database, identity, battle); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if body == "" {
		return handlers.RefuseToHome("This Colosseum match has already ended."), nil
	}
	return handlers.Success(body), nil
}

// ColosseumBattleEnd implements HANDLEF(ColosseumBattleEnd): both battles settled once.
func ColosseumBattleEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumBattleEndReq
	_ = handlers.ReadRequest("ColosseumBattleEnd", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var entries []packets.ColosseumBattleEndEntry
	if req.Results != nil {
		entries = *req.Results
	}
	var battleID int64
	haveID := false
	for _, entry := range entries {
		if !haveID {
			battleID, haveID = parseInt(entry.BattleNum)
		}
	}
	var battle db.Row
	found := false
	if haveID {
		if battle, found, err = findColosseumBattle(ctx, database, identity.UserID, &battleID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if !found {
		return handlers.RefuseToHome("This Colosseum match could not be found."), nil
	}

	// Already settled: the kept response, so that a resend pays nothing.
	if battle.Int32("status") != 0 {
		if stored := battle.String("result_json"); stored != "" {
			return handlers.Success(stored), nil
		}
		return handlers.RefuseToHome("This Colosseum match has already ended."), nil
	}

	if err := gmechallenge.Colosseum.Sync(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	body, err := settleColosseumBattle(ctx, database, identity, battle, entries)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if body == "" {
		again, ok, err := findColosseumBattle(ctx, database, identity.UserID, &battleID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if ok {
			body = again.String("result_json")
		}
	}
	if body == "" {
		return handlers.RefuseToHome("This Colosseum match has already ended."), nil
	}
	return handlers.Success(body), nil
}

// ColosseumFriendList implements HANDLEF(ColosseumFriendList): a class's rankings: the
// current season, a past season, or "Overall Ranking" (duration "0": the CBP of all
// seasons). Type 1 is the list of everyone and 0 the friends' one; the player's row goes in
// both.
func ColosseumFriendList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumClassReq
	_ = handlers.ReadRequest("ColosseumFriendList", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Colosseum.Sync(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	classID := max(1, classOf(req.ClassInfo))
	asked := ""
	if req.ClassInfo != nil && len(*req.ClassInfo) > 0 {
		asked = strOr((*req.ClassInfo)[0].DurationID, "")
	}
	season := gmechallenge.Colosseum.CurrentSeason()
	overall := asked == "0"
	past := !overall && asked != "" && asked != season

	// Each query binds $1 to the class and $2 to the season: the overall one carries a
	// no-op "$2 = $2".
	var selectSQL string
	switch {
	case past:
		selectSQL = "SELECT s.user_id AS user_id, i.username AS username, i.level AS level, s.points AS points," +
			" COALESCE(c.battle_cnt, 0) AS battle_cnt, COALESCE(c.win_cnt, 0) AS win_cnt," +
			" COALESCE(c.battle_cnt_accept, 0) AS battle_cnt_accept, COALESCE(c.win_cnt_accept, 0) AS win_cnt_accept," +
			" COALESCE(c.atk_party, '[]') AS atk_party" +
			" FROM user_colosseum_season s JOIN user_info i ON i.id = s.user_id" +
			" LEFT JOIN user_colosseum_class c ON c.user_id = s.user_id AND c.class_id = s.class_id" +
			" WHERE s.class_id = $1 AND s.season_id = $2"
	case overall:
		selectSQL = "SELECT c.user_id AS user_id, i.username AS username, i.level AS level," +
			" c.points + COALESCE((SELECT SUM(a.points) FROM user_colosseum_season a" +
			" WHERE a.user_id = c.user_id AND a.class_id = c.class_id), 0) AS points," +
			" c.battle_cnt AS battle_cnt, c.win_cnt AS win_cnt, c.battle_cnt_accept AS battle_cnt_accept," +
			" c.win_cnt_accept AS win_cnt_accept, c.atk_party AS atk_party" +
			" FROM user_colosseum_class c JOIN user_info i ON i.id = c.user_id" +
			" WHERE c.class_id = $1 AND c.battle_cnt > 0 AND $2 = $2"
	default:
		selectSQL = "SELECT c.user_id AS user_id, i.username AS username, i.level AS level, c.points AS points," +
			" c.battle_cnt AS battle_cnt, c.win_cnt AS win_cnt, c.battle_cnt_accept AS battle_cnt_accept," +
			" c.win_cnt_accept AS win_cnt_accept, c.atk_party AS atk_party" +
			" FROM user_colosseum_class c JOIN user_info i ON i.id = c.user_id" +
			" WHERE c.class_id = $1 AND c.season_id = $2 AND c.season_battle_cnt > 0"
	}
	userCol := "c.user_id"
	seasonArg := season
	if past {
		userCol = "s.user_id"
		seasonArg = asked
	}

	// Both lists contain only the player's pool (Sandbox).
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	pool := gme.Sandbox.PoolSQL(userCol, sandboxed)
	var resp packets.ColosseumFriendListResp
	everyone, err := database.Exec(ctx,
		selectSQL+pool+" ORDER BY points DESC, "+userCol+" LIMIT 50;", classID, seasonArg)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var position int32
	for _, row := range everyone.Rows() {
		position++
		info, err := colosseumRankingRow(ctx, database, row, 1, position)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.List = append(resp.List, info)
	}
	friends, err := database.Exec(ctx,
		selectSQL+pool+" AND ("+userCol+" = $3 OR "+userCol+" IN (SELECT friend_id FROM user_friends WHERE user_id = $3))"+
			" ORDER BY points DESC, "+userCol+" LIMIT 100;",
		classID, seasonArg, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	position = 0
	for _, row := range friends.Rows() {
		position++
		info, err := colosseumRankingRow(ctx, database, row, 0, position)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.List = append(resp.List, info)
	}

	if resp.Durations, err = gmechallenge.Colosseum.LoadDurations(ctx, database, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.PastRankings, err = gmechallenge.Colosseum.LoadPastRankings(ctx, database, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// ColosseumGetRewardInfo implements HANDLEF(ColosseumGetRewardInfo): the CBP exchange of the
// player's stage; "Go to Next Stage" asks for the next stage and moves the player to it.
func ColosseumGetRewardInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumGetRewardInfoReq
	_ = handlers.ReadRequest("ColosseumGetRewardInfo", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Colosseum.Sync(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	stage, err := gmechallenge.Colosseum.CurrentStage(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var asked int64
	if req.Filter != nil && len(*req.Filter) > 0 {
		v, ok := parseInt((*req.Filter)[0].StageID)
		asked = valueOr(v, ok, 0)
	}
	// "Go to Next Stage" asks for the stage after: the player moves to it, what they did not
	// buy here stays behind. Any other request returns the stage they are on (ticket #133).
	if asked > 0 && asked == int64(gmechallenge.Colosseum.NextStage(stage)) {
		if err := gmechallenge.Colosseum.MoveToStage(ctx, database, identity.UserID, int32(asked)); err != nil {
			return handlers.HandleResult{}, err
		}
		logInfo("ColosseumGetRewardInfo: " + identity.UserID + " moved on to stage " + itoa(asked))
		stage = int32(asked)
	}

	var resp packets.ColosseumRewardResp
	if resp.Rewards, err = gmechallenge.Colosseum.RewardRows(ctx, database, identity.UserID, stage); err != nil {
		return handlers.HandleResult{}, err
	}
	resp.Stages = gmechallenge.Colosseum.StageRows(stage)
	if resp.UserInfo, err = gmechallenge.Colosseum.LoadUserInfo(ctx, database, identity.UserID, false); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// ColosseumRewardReceipt implements HANDLEF(ColosseumRewardReceipt): a CBP exchange: the
// rewards of the player's stage, paid into the Presents box.
func ColosseumRewardReceipt(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ColosseumRewardReceiptReq
	_ = handlers.ReadRequest("ColosseumRewardReceipt", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Colosseum.Sync(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	current, err := gmechallenge.Colosseum.CurrentStage(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	takenRows, err := database.Exec(ctx,
		"SELECT reward_id FROM user_colosseum_reward WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	taken := map[int32]bool{}
	for _, row := range takenRows.Rows() {
		taken[row.Int32("reward_id")] = true
	}
	var picks []*gmechallenge.ColosseumReward
	var price int64
	if req.Rewards != nil {
		for _, entry := range *req.Rewards {
			v, ok := parseInt(entry.RewardID)
			reward := gmechallenge.Colosseum.FindReward(int32(valueOr(v, ok, 0)))
			// The player's stage only: the next ones are not open, the previous ones
			// were left behind.
			if reward == nil || reward.StageID != current || containsReward(picks, reward) {
				continue
			}
			if taken[reward.ID] && !reward.Repeatable {
				continue
			}
			picks = append(picks, reward)
			price += int64(reward.NeedCbp)
		}
	}
	if len(picks) == 0 {
		return handlers.RefuseToHome("That reward is no longer available."), nil
	}

	// The block ends the transaction (commit on its destruction) before the response is
	// read on the single connection, which the transaction holds.
	refusal, err := func() (string, error) {
		tx, err := gme.NewTransaction(ctx, database)
		if err != nil {
			return "", err
		}
		defer tx.Release()
		refused := ""
		caught, err := tryDb(func() error {
			paid, err := tx.Exec(ctx,
				"UPDATE user_colosseum SET cbp = cbp - $1 WHERE user_id = $2 AND cbp >= $1;", price, identity.UserID)
			if err != nil {
				return err
			}
			if paid.AffectedRows() == 0 {
				_ = tx.Rollback()
				refused = "You don't have enough CBP for that."
				return nil
			}
			for _, reward := range picks {
				if !reward.Repeatable {
					taken, err := tx.Exec(ctx,
						"INSERT OR IGNORE INTO user_colosseum_reward (user_id, reward_id, received_at) VALUES ($1, $2, $3);",
						identity.UserID, reward.ID, gme.UnixNow())
					if err != nil {
						return err
					}
					// Intended deviation (E9): a unique reward already recorded is not paid
					// a second time. The C++ read the rewards taken OUTSIDE the transaction
					// and ignored the no-op INSERT: two simultaneous requests paid the same
					// unique reward twice.
					if taken.AffectedRows() == 0 {
						_ = tx.Rollback()
						refused = "That reward is no longer available."
						return nil
					}
				}
				if err := gme.AddUserPresent(ctx, tx, identity, reward.PresentType, reward.TargetID,
					reward.Count, 0, "Colosseum exchange: "+reward.Name, 0); err != nil {
					return err
				}
			}
			return nil
		})
		if caught != nil {
			// catch (const drogon::orm::DrogonDbException&): the rejected query has already
			// rolled back the transaction.
			logError("ColosseumRewardReceipt: " + caught.Msg)
			return "The exchange failed. Please try again.", nil
		}
		return refused, err
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != "" {
		return handlers.RefuseToHome(refusal), nil
	}
	logInfo("ColosseumRewardReceipt: " + identity.UserID + " exchanged " + itoa(len(picks)) +
		" reward(s) for " + itoa(price) + " CBP")

	var resp packets.ColosseumRewardResp
	if resp.Rewards, err = gmechallenge.Colosseum.RewardRows(ctx, database, identity.UserID, picks[0].StageID); err != nil {
		return handlers.HandleResult{}, err
	}
	resp.Stages = gmechallenge.Colosseum.StageRows(current)
	if resp.UserInfo, err = gmechallenge.Colosseum.LoadUserInfo(ctx, database, identity.UserID, false); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

func containsReward(picks []*gmechallenge.ColosseumReward, reward *gmechallenge.ColosseumReward) bool {
	for _, p := range picks {
		if p == reward {
			return true
		}
	}
	return false
}
