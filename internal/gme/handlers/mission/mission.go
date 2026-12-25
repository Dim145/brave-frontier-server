package mission

// Port of gme/handlers/Mission.cpp: MissionStart and MissionEnd, the aggregator of
// quests. MissionStart checks the locks (story, dailies, helper already in the
// squad, forge rules, Hunter Orbs), serves the battle content (archive, or
// that of mission 10 relabelled), issues the battle number and spends the energy.
// MissionEnd settles the battle once: rewards, level-up, first clear,
// loot, daily tasks and challenges, Frontier Gate, Frontier Hunter, Summoner, badges.

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/inventory"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("MissionStart", MissionStart)
	handlers.Register("MissionEnd", MissionEnd)
}

const (
	kFirstTutorialMission  uint32 = 1
	kSecondTutorialMission uint32 = 2

	// Tutorial chapters (9sQM2XcN), RESUME points: 2 after mission 1, 50
	// (the chapter following tuto9) after mission 2. They are uint8_t in C++.
	kFirstTutorialCheckpoint  uint8 = 2
	kSecondTutorialCheckpoint uint8 = 50

	// What Karl hands over in tuto15.txt ("You received 5 Gems").
	kTutorialSummonGems uint32 = 5

	// The gem for a Grand Gaia quest dungeon completed in full, once.
	kDungeonClearGems int64 = 1

	// Like CampaignReceipt / DailySpin: the client's counter has 4 digits.
	kMaxGems int64 = 9_999

	// Intended deviation (E7): the cap on the player's zel and karma, the one the first
	// clear, the Presents box, selling and the Grand Quest already apply.
	kMaxZelKarma uint64 = 99_999_999

	// Intended deviation (E7): at most 256 drops of each kind per battle (a mission
	// rolls a few dozen at most), and 16 distinct squad members read for the
	// EXP bonus (a squad has 6 with the helper). The C++ processed everything the
	// body contained (1 MiB: 100,000 units created in the transaction).
	kMaxDropEntries  = 256
	kMaxPartyMembers = 16
)

// addCapped returns current + gain capped at kMaxZelKarma, never lowering a balance already
// above (MAX(col, MIN(col + gain, cap)) of the other gains). Intended deviation (E7).
func addCapped(current, gain uint64) uint64 {
	return max(current, min(current+gain, kMaxZelKarma))
}

// tooManyDrops is true when an "a,b,c" loot list has more than kMaxDropEntries
// entries (counted before any reading). Intended deviation (E7).
func tooManyDrops(list string) bool {
	return list != "" && strings.Count(list, ",") >= kMaxDropEntries
}

// encodeClearBonus is encodeClearBonus(rewards), the bonus line of the result
// screen: "type:0:amount" for 3 (zel), 11 (karma) and 17 (SP) only.
func encodeClearBonus(rewards []forge.ClearReward) string {
	out := ""
	for _, r := range rewards {
		if r.Type != 3 && r.Type != 11 && r.Type != 17 {
			continue
		}
		if out != "" {
			out += ","
		}
		out += itoa(r.Type) + ":0:" + itoa(r.Amount)
	}
	return out
}

// grantDungeonClearGem is grantDungeonClearGem(database, identity, missionId), called
// on a FIRST clear only: the quest dungeon this clear completed (all
// its missions cleared), paid with one gem, or 0 (it is also the dungeon MissionEnd
// announces as newly completed, 4sQ8vBXm).
func grantDungeonClearGem(ctx context.Context, database db.Database, identity gme.UserIdentity, missionID uint32) (int32, error) {
	c := theCache()
	dungeonID, ok := c.MissionQuestDungeon().Get(int32(missionID))
	if !ok {
		return 0, nil // Vortex, Frontier Gate, events: no gem.
	}
	dungeonMissions, ok := c.MissionsByDungeon().Get(dungeonID)
	if !ok {
		return 0, nil
	}

	// A single request; the ids are QUOTED (user_campaign_missions.mission_id is
	// TEXT).
	var idList strings.Builder
	idList.Grow(len(dungeonMissions) * 10)
	for i, id := range dungeonMissions {
		if i > 0 {
			idList.WriteByte(',')
		}
		idList.WriteByte('\'')
		idList.WriteString(itoa(id))
		idList.WriteByte('\'')
	}

	rows, err := database.Exec(ctx,
		"SELECT COUNT(DISTINCT mission_id) AS cleared FROM user_campaign_missions"+
			" WHERE user_id = $1 AND state = 2 AND mission_id IN ("+idList.String()+");",
		identity.UserID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 0, nil
	}

	cleared := rows.At(0).Int64("cleared")
	if cleared < int64(len(dungeonMissions)) {
		return 0, nil
	}

	// Intended deviation (E14): a balance already above the cap is never lowered.
	if _, err := database.Exec(ctx,
		"UPDATE user_info SET gems = MAX(gems, MIN(gems + $1, $2))"+
			" WHERE gumi_user_id = $3 AND id = $4;",
		kDungeonClearGems,
		kMaxGems,
		identity.GumiUserID,
		identity.UserID); err != nil {
		return 0, err
	}

	logInfo("MissionEnd: quest dungeon " + itoa(dungeonID) + " fully cleared by " +
		identity.UserID + " (" + itoa(len(dungeonMissions)) +
		" missions) — awarded " + itoa(kDungeonClearGems) + " gem")
	return dungeonID, nil
}

// dropNumber is dropNumber(text), a decimal field read as an integer (std::from_chars on
// the whole text), non-zero.
func dropNumber(text string) (uint32, error) {
	value, n, ec := util.FromCharsUint32(text)
	if ec != util.FromCharsOK || n != len(text) || value == 0 {
		return 0, runtimeError("Invalid mission drop number: " + text)
	}
	return value, nil
}

// getlineFields is n calls of std::getline(parts, field, sep) on an istringstream;
// false as soon as a call extracts nothing (end of stream). An empty field followed by the
// separator succeeds (the separator is extracted).
func getlineFields(s string, sep byte, n int) ([]string, bool) {
	fields := make([]string, 0, n)
	pos := 0
	for i := 0; i < n; i++ {
		if pos >= len(s) {
			return nil, false
		}
		if j := strings.IndexByte(s[pos:], sep); j >= 0 {
			fields = append(fields, s[pos:pos+j])
			pos += j + 1
		} else {
			fields = append(fields, s[pos:])
			pos = len(s)
		}
	}
	return fields, true
}

// withoutFirstClearCaptures returns units without those that the mission guarantees until the
// player's first clear (X39), as long as the player has not cleared it.
func withoutFirstClearCaptures(ctx context.Context, database db.Database, identity gme.UserIdentity,
	missionID uint32, units []packets.UserUnitInfo) ([]packets.UserUnitInfo, error) {
	rules := forge.GetCaptureRules()
	sure := func(u packets.UserUnitInfo) bool { return rules.FirstClear(missionID, uint32(u.UnitID)) }
	if !slices.ContainsFunc(units, sure) {
		return units, nil
	}
	won, err := database.Exec(ctx,
		"SELECT 1 FROM user_campaign_missions"+
			" WHERE user_id = $1 AND mission_id = $2 AND state = 2;",
		identity.UserID, itoa(missionID))
	if err != nil {
		return nil, err
	}
	if !won.Empty() {
		return units, nil
	}
	return slices.DeleteFunc(units, sure), nil
}

// parseUnitDrops is parseUnitDrops(unitDrops), the dropped units the client announces
// ("id:level:type", comma-separated), at the requested level capped at that of
// their master (156 entries ask for more than the maximum: capped, not rejected).
func parseUnitDrops(unitDrops string) ([]packets.UserUnitInfo, error) {
	var units []packets.UserUnitInfo
	if tooManyDrops(unitDrops) { // Intended deviation (E7)
		return nil, runtimeError("Too many mission drop units: " + itoa(strings.Count(unitDrops, ",")+1))
	}
	for _, drop := range getlineSplit(unitDrops, ',') {
		if drop == "" {
			continue
		}

		fields, ok := getlineFields(drop, ':', 3)
		if !ok {
			return nil, runtimeError("Invalid mission drop unit entry: " + drop)
		}
		id, level, typ := fields[0], fields[1], fields[2]

		dropType, err := dropNumber(typ)
		if err != nil {
			return nil, err
		}
		if dropType > 6 {
			return nil, runtimeError("Invalid mission drop unit type: " + typ)
		}
		unitID, err := dropNumber(id)
		if err != nil {
			return nil, err
		}
		unit, ok := gme.FromArchivedUnit(unitID, dropType)
		if !ok {
			return nil, runtimeError("Unknown mission drop unit or type: " + drop)
		}

		// A drop can ask for a level above 1, and base_* must follow.
		dropLevel, err := dropNumber(level)
		if err != nil {
			return nil, err
		}
		var mst *packets.UnitMst
		catalogue := theCache().UnitMst()
		for i := range catalogue {
			if int32(catalogue[i].ID) == int32(unit.UnitID) {
				mst = &catalogue[i]
				break
			}
		}
		if mst == nil || mst.MaxLv < 1 {
			return nil, runtimeError("Mission drop unit has no unit master: " + drop)
		}
		// CAPPED, NOT REJECTED.
		if dropLevel > uint32(mst.MaxLv) {
			logWarn("MissionEnd: drop " + drop + " asks for Lv " + itoa(dropLevel) +
				" but unit " + itoa(uint32(unit.UnitID)) + " stops at Lv " + itoa(int32(mst.MaxLv)) + "; capped")
			dropLevel = uint32(mst.MaxLv)
		}

		unit.UnitLvl = packets.U32Str(dropLevel)
		gme.ScaleUnitBaseStats(&unit, int(dropLevel))
		units = append(units, unit)
	}
	return units, nil
}

// itemDrop is an (itemId, count) pair of parseItemDrops.
type itemDrop struct {
	id, count uint32
}

// parseItemDrops is parseItemDrops(itemDrops), the dropped items the client announces
// (4T0Q2Bh5, comma-separated "itemId:count"). An invalid batch is rejected
// before any payment.
func parseItemDrops(itemDrops string) ([]itemDrop, error) {
	var items []itemDrop
	catalogue := theCache().ItemMst()
	if itemDrops == "" {
		return items, nil
	}
	if tooManyDrops(itemDrops) { // Intended deviation (E7)
		return nil, runtimeError("Too many mission item drops: " + itoa(strings.Count(itemDrops, ",")+1))
	}
	at := 0
	for at < len(itemDrops) {
		comma := strings.IndexByte(itemDrops[at:], ',')
		var entry string
		if comma < 0 {
			entry = itemDrops[at:]
		} else {
			comma += at
			entry = itemDrops[at:comma]
		}
		colon := strings.IndexByte(entry, ':')
		if colon < 0 || strings.IndexByte(entry[colon+1:], ':') >= 0 {
			return nil, runtimeError("Invalid mission item drop: " + entry)
		}
		id, err := dropNumber(entry[:colon])
		if err != nil {
			return nil, err
		}
		count, err := dropNumber(entry[colon+1:])
		if err != nil {
			return nil, err
		}
		known := false
		for i := range catalogue {
			if int32(catalogue[i].ID) == int32(id) {
				known = true
				break
			}
		}
		if id > math.MaxInt32 || count > math.MaxInt32 || !known {
			return nil, runtimeError("Unknown or oversized mission item drop: " + entry)
		}
		items = append(items, itemDrop{id: id, count: count})
		if comma < 0 {
			break
		}
		at = comma + 1
		if at == len(itemDrops) {
			return nil, runtimeError("Trailing mission item delimiter")
		}
	}
	return items, nil
}

// encodeUnitDrops is encodeUnitDrops(unitDrops, newFlags), reward_units:
// comma-separated "unit_id:user_unit_id:animation:1".
func encodeUnitDrops(unitDrops []packets.UserUnitInfo, newFlags []bool) string {
	var encoded strings.Builder
	for idx := range unitDrops {
		if encoded.Len() > 0 {
			encoded.WriteByte(',')
		}
		drop := &unitDrops[idx]
		encoded.WriteString(itoa(uint32(drop.UnitID)))
		encoded.WriteByte(':')
		encoded.WriteString(itoa(uint32(drop.UserUnitID)))
		encoded.WriteByte(':')
		if idx < len(newFlags) && newFlags[idx] {
			encoded.WriteByte('1')
		} else {
			encoded.WriteByte('0')
		}
		encoded.WriteString(":1")
	}
	return encoded.String()
}

// clearTurnCount is clearTurnCount(perWave), the turns of a clear from MissionEnd's
// per-wave list ("2,1,2,1,1" -> 7); 0 if the list is empty or if a piece
// is not a positive number.
func clearTurnCount(perWave string) int64 {
	total := int64(0)
	for _, piece := range getlineSplit(perWave, ',') {
		turns, n, ec := fromCharsInt64(piece)
		if ec != util.FromCharsOK || n != len(piece) || turns <= 0 {
			return 0
		}
		total += turns
	}
	return total
}

// kLevelRaceLevel is the level of the race to 999 (21102026_LevelRace).
const kLevelRaceLevel uint32 = 999

// maxPlayerLevel is maxPlayerLevel(), DefineMst max_team_lv (Kt8H4LN7), 999 by default.
func maxPlayerLevel() uint32 {
	levelCap := int32(theCache().InitializeResp().Defines.MaxTeamLv)
	if levelCap > 0 {
		return uint32(levelCap)
	}
	return 999
}

// kPlayerExpBoost is process 97 "Player EXP Boost".
const kPlayerExpBoost int32 = 97

// leaderExpBoostPercent is leaderExpBoostPercent(unitId), the percentage that a unit's
// LEADER SKILL adds to quest EXP (process 97, first
// parameter). LeaderSkillMst's parameters are joined then split on '@'.
func leaderExpBoostPercent(unitID int32) int32 {
	c := theCache()
	var unit *packets.UnitMst
	units := c.UnitMst()
	for i := range units {
		if int32(units[i].ID) == unitID {
			unit = &units[i]
			break
		}
	}
	if unit == nil || unit.LeaderSkillID <= 0 {
		return 0
	}
	var ls *packets.LeaderSkillMst
	skills := c.LeaderSkillMst()
	for i := range skills {
		if skills[i].LeaderSkillID == unit.LeaderSkillID {
			ls = &skills[i]
			break
		}
	}
	if ls == nil {
		return 0
	}

	joined := ""
	for i, p := range ls.ProcessParam {
		if i > 0 {
			joined += ","
		}
		joined += p
	}
	params := getlineSplit(joined, '@')

	percent := int32(0)
	for i := 0; i < len(ls.ProcessID) && i < len(params); i++ {
		if int32(ls.ProcessID[i]) != kPlayerExpBoost {
			continue
		}
		first := params[i]
		if comma := strings.IndexByte(first, ','); comma >= 0 {
			first = first[:comma]
		}
		value, _, ec := util.FromCharsInt32(first)
		if ec == util.FromCharsOK && value > 0 {
			percent += value
		}
	}
	return percent
}

// leadingNumber is leadingNumber(text), the first field (before the comma) of an id or
// of a process parameter, 0 unless a positive number.
func leadingNumber(text string) int32 {
	field := text
	if comma := strings.IndexByte(field, ','); comma >= 0 {
		field = field[:comma]
	}
	value, _, ec := util.FromCharsInt32(field)
	if ec == util.FromCharsOK && value > 0 {
		return value
	}
	return 0
}

// extraSkillExpBoostPercent is extraSkillExpBoostPercent(skillId), the Player EXP Boost
// of an EXTRA SKILL (process 97, first parameter).
func extraSkillExpBoostPercent(skillID int32) int32 {
	if skillID <= 0 {
		return 0
	}
	skills := theCache().InitializeResp().ExtraPassiveSkills
	var skill *packets.ExtraPassiveSkillMst
	for i := range skills {
		if int32(skills[i].ID) == skillID {
			skill = &skills[i]
			break
		}
	}
	if skill == nil {
		return 0
	}
	processes := inventory.FeSkillSetSplit(skill.ProcessID, '@')
	params := inventory.FeSkillSetSplit(skill.ProcessParam, '@')
	percent := int32(0)
	for i := 0; i < len(processes) && i < len(params); i++ {
		if leadingNumber(processes[i]) == kPlayerExpBoost {
			percent += leadingNumber(params[i])
		}
	}
	return percent
}

// spExpBoostPercent is spExpBoostPercent(feSkillInfo), the Player EXP Boost that a
// LEADER's SP enhancements add to its skill (process 97 under effect 5).
// A node does not count if another bought node of the same series has a higher lv.
func spExpBoostPercent(feSkillInfo string) int32 {
	const kPassiveSkillUpgrade int32 = 5
	acquired := inventory.FeSkillSetParse(feSkillInfo)
	all := theCache().FeSkillMst()
	var owned []*packets.FeSkillMst
	for _, group := range acquired.Groups {
		for _, text := range group.Skills {
			id, ok := inventory.FeSkillSetID(text)
			if !ok {
				continue
			}
			var skill *packets.FeSkillMst
			for i := range all {
				if int64(all[i].ID) == id {
					skill = &all[i]
					break
				}
			}
			if skill == nil {
				continue
			}
			seen := false
			for _, o := range owned {
				if o == skill {
					seen = true
					break
				}
			}
			if !seen {
				owned = append(owned, skill)
			}
		}
	}

	percent := int32(0)
	for _, skill := range owned {
		superseded := false
		for _, other := range owned {
			if other.Series == skill.Series && other.Lv > skill.Lv {
				superseded = true
				break
			}
		}
		if superseded {
			continue
		}
		effects := inventory.FeSkillSetSplit(skill.EffectType, '@')
		processes := inventory.FeSkillSetSplit(skill.ProcessType, '@')
		params := inventory.FeSkillSetSplit(skill.ProcessParam, '@')
		for i := 0; i < len(processes) && i < len(params) && i < len(effects); i++ {
			if leadingNumber(effects[i]) == kPassiveSkillUpgrade && leadingNumber(processes[i]) == kPlayerExpBoost {
				percent += leadingNumber(params[i])
			}
		}
	}
	return percent
}

// kMaxHelperIDLength is longer than any helper id the server hands out.
const kMaxHelperIDLength = 32

// isAlnum is std::isalnum(unsigned char) in the "C" locale.
func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// helperIDCharacters is helperIdCharacters(id), every character could appear in
// a handed-out helper id ([0-9A-Za-z]).
func helperIDCharacters(id string) bool {
	for i := 0; i < len(id); i++ {
		if !isAlnum(id[i]) {
			return false
		}
	}
	return true
}

// recordableHelper is recordableHelper(identity, helperId), the helper a MissionStart
// can record for MissionEnd's Honor, or "". Kept only if it names
// someone the helper picker could have offered: a REAL player of the same pool
// (other than the borrower), or an NPC that helperLeader resolves. The story's
// guests (handle names) earn nothing. Reads through theDb(): must not hold
// a transaction.
func recordableHelper(ctx context.Context, identity gme.UserIdentity, helperID string) (string, error) {
	if !gme.BorrowedHelper(helperID) || len(helperID) > kMaxHelperIDLength ||
		!helperIDCharacters(helperID) || helperID == identity.UserID ||
		gme.IsOwnHelperID(helperID) { // the player's own unit (FriendGet): alone
		return "", nil
	}

	real, err := gme.IsRealPlayer(ctx, theDb(), helperID)
	if err != nil {
		return "", err
	}
	if real {
		same, err := gme.Sandbox.SamePool(ctx, theDb(), identity.UserID, helperID)
		if err != nil {
			return "", err
		}
		if !same {
			return "", nil
		}
		return helperID, nil
	}
	leader, err := gme.GetHelperLeader(ctx, theDb(), identity, helperID)
	if err != nil {
		return "", err
	}
	if leader.UnitID != 0 {
		return helperID, nil
	}
	return "", nil
}

// settlesOpenBattle reports the battle a MissionEnd settles, from the user_info state
// (open_mission_id, open_mission_serial). A number issued by MissionStart must be that
// of the open battle; below the floor, the number is the mission, settled only
// before the numbers era (open_mission_serial NULL) and if it is the open mission.
//
// Intended deviation (E20): an account that never started a mission (both columns
// NULL) no longer settles anything. The C++ then accepted any id ("unknown open
// battle"): a new account cashed in, without MissionStart, without energy or
// locking, the archive and the first clear of the mission of its choice. A real
// client always starts MissionStart first (tutorial included), which opens the
// numbers era.
func settlesOpenBattle(hasRow, serialEra, openUnknown bool, openMission, openSerial int64,
	issuedSerial bool, wireSerial, missionID uint32) bool {
	if issuedSerial {
		return serialEra && openSerial == int64(wireSerial)
	}
	return hasRow && !serialEra && !openUnknown && openMission == int64(missionID)
}

// tutorialCheckpoint sets the tutorial resume points of a won mission, in
// MissionEnd's transaction, BEFORE the user_campaign_missions upsert.
func tutorialCheckpoint(ctx context.Context, transaction db.Database, identity gme.UserIdentity, missionID uint32) error {
	switch missionID {
	case kFirstTutorialMission:
		_, err := transaction.Exec(ctx,
			"UPDATE user_info SET tutorial_status = $1"+
				" WHERE id = $2 AND gumi_user_id = $3 AND tutorial_status < $1;",
			kFirstTutorialCheckpoint, identity.UserID, identity.GumiUserID)
		return err
	case kSecondTutorialMission:
		// Only a player still in the first band advances (and receives the gems of the
		// tutorial summon).
		//
		// Intended deviation (E3): the gems are only given on the FIRST clear of
		// mission 2. TutorialUpdate writes tutorial_status as the client sends it: by
		// putting it back in 1..9, the C++ gave 5 gems again on each new victory of
		// mission 2 (unlimited gems, energy being free). The resume point
		// (50) stays set as in C++.
		_, err := transaction.Exec(ctx,
			"UPDATE user_info"+
				" SET tutorial_status = $1, gems = gems + CASE WHEN EXISTS"+
				" (SELECT 1 FROM user_campaign_missions WHERE user_id = $2 AND mission_id = $3 AND state = 2)"+
				" THEN 0 ELSE $4 END"+
				" WHERE gumi_user_id = $5 AND id = $2"+
				"   AND tutorial_status BETWEEN 1 AND 9;",
			kSecondTutorialCheckpoint,
			identity.UserID,
			itoa(kSecondTutorialMission),
			kTutorialSummonGems,
			identity.GumiUserID)
		return err
	}
	return nil
}

// MissionEnd is HANDLEF(MissionEnd).
func MissionEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.MissionEndReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("MissionEndReq deserialization failed:\n" + e)
		return handlers.Error("Deserialization error", e), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// THE NUMBER NAMES THE BATTLE, NOT THE MISSION (MissionRuns.hpp).
	wireSerial := uint32(req.MissionNum.SerialID)
	issuedSerial := wireSerial >= gmemission.KMissionRunSerialFloor
	missionID, resolved, err := gmemission.MissionForSerial(ctx, theDb(), identity, wireSerial)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !resolved {
		logWarn("MissionEnd: " + identity.UserID + " sent battle serial " + itoa(wireSerial) +
			", which was never issued to them")
		return handlers.Error("Unknown battle", "No battle was started with that serial"), nil
	}

	// Same content fallback as MissionStart.
	missionRecord, ok := archive.MissionArchiverInstance().Lookup(missionID)
	if !ok {
		missionRecord, ok = archive.MissionArchiverInstance().Lookup(10)
		if !ok {
			return handlers.Error("Archive error", "Unable to find mission record"), nil
		}
		missionRecord.ID = packets.U32Int(missionID)

		logWarn("MissionEnd: mission " + itoa(missionID) +
			" has no authored battle content; using the template record " +
			"relabelled as this mission")
	}

	var resp packets.MissionEndResp
	var buffer string

	// A Frontier Gate battle sends MissionEnd won or lost; 2 is a victory.
	frontierBattle := req.FrontierBattle != nil && len(*req.FrontierBattle) > 0
	frontierLost := frontierBattle && req.MissionNum.MissionStatus != nil &&
		int32(*req.MissionNum.MissionStatus) != 2

	// The same status decides for a NORMAL mission.
	missionLost := req.MissionNum.MissionStatus != nil && int32(*req.MissionNum.MissionStatus) != 2

	// The helper whose OWNER must be paid in Honor, once the result is
	// committed.
	lenderToCredit := ""
	lenderIsFriend := false

	// Transaction: never partial rewards.
	settled := false
	err = inTransaction(ctx, func(transaction *db.Tx) error {
		userInfo, err := db.DatabaseInterface.Read(ctx, transaction, "user_info",
			db.Data("level"),
			db.Data("exp"),
			db.Data("zel"),
			db.Data("karma"),
			db.Data("brave_coin"),
			db.Data("friend_points"),
			db.Data("reinforce_user_id"),
			db.Lookup("gumi_user_id", identity.GumiUserID),
			db.Lookup("id", identity.UserID))
		if err != nil {
			return err
		}

		currentZel, err := db.Front[uint64](userInfo, "zel")
		if err != nil {
			return err
		}
		currentKarma, err := db.Front[uint64](userInfo, "karma")
		if err != nil {
			return err
		}
		currentLevel, err := db.Front[uint32](userInfo, "level")
		if err != nil {
			return err
		}
		currentExp, err := db.Front[uint32](userInfo, "exp")
		if err != nil {
			return err
		}
		if _, err := db.Front[int32](userInfo, "brave_coin"); err != nil {
			return err
		}
		currentHonor, err := db.Front[int32](userInfo, "friend_points")
		if err != nil {
			return err
		}
		helperUserID, err := db.Front[string](userInfo, "reinforce_user_id")
		if err != nil {
			return err
		}

		// ONE RESULT PER BATTLE (open_mission_id / open_mission_serial).
		{
			open, err := transaction.Exec(ctx,
				"SELECT open_mission_id, open_mission_serial FROM user_info WHERE id = $1;",
				identity.UserID)
			if err != nil {
				return err
			}
			serialEra := !open.Empty() && !open.At(0).IsNull("open_mission_serial")
			openUnknown := open.Empty() || open.At(0).IsNull("open_mission_id")
			openMission := int64(-1)
			if !openUnknown {
				openMission = open.At(0).Int64("open_mission_id")
			}
			openSerial := int64(0)
			if serialEra {
				openSerial = open.At(0).Int64("open_mission_serial")
			}
			settles := settlesOpenBattle(!open.Empty(), serialEra, openUnknown, openMission, openSerial,
				issuedSerial, wireSerial, missionID)
			if !settles {
				logWarn("MissionEnd: " + identity.UserID + " ended mission " + itoa(missionID) +
					" (serial " + itoa(wireSerial) + ") but the open battle is " + itoa(openMission) +
					" (serial " + itoa(openSerial) + "); answering with no rewards")

				loginInfo, err := gme.GetLoginInfo(ctx, transaction, identity)
				if err != nil {
					return err
				}
				if resp.LoginInfo, err = loginInfo.NonEmpty(); err != nil {
					return err
				}
				gme.OmitClientScenarioMarkers(&resp.LoginInfo)
				teamInfo, err := gme.GetTeamInfo(ctx, transaction, identity)
				if err != nil {
					return err
				}
				if resp.TeamInfo, err = teamInfo.NonEmpty(); err != nil {
					return err
				}
				resp.EnergyRecover.ActionPointThreshold = resp.TeamInfo.MaxActionPoint
				// Nothing cleared by THIS response, in the client's sentinels.
				resp.RewardInfo.ClearMissionID = 0
				resp.RewardInfo.ClearDungeonID = ""
				resp.RewardInfo.ClearAreaID = "0"
				resp.RewardInfo.BeforeLevel = packets.I32Str(int32(currentLevel))
				if resp.ClearMissionInfo, err = gme.GetClearedMissions(ctx, transaction, identity); err != nil {
					return err
				}
				// The current badges.
				if resp.Badge, err = events.AchievementBadge(ctx, transaction, identity); err != nil {
					return err
				}
				permit, err := gmemission.BuildPermitPlace(ctx, transaction, identity)
				if err != nil {
					return err
				}
				buffer = string(packets.Marshal(&resp))
				if err := gmemission.InjectPermitPlace(&buffer, permit); err != nil {
					return err
				}
				// A new Frontier Hunter attempt: nothing won, lists emptied.
				members, err := challenge.Frohun.ReplayRun(ctx, transaction, identity, int32(missionID))
				if err != nil {
					return err
				}
				challenge.Frohun.AppendMembers(&buffer, members)
				return nil
			}
			if _, err := transaction.Exec(ctx,
				"UPDATE user_info SET open_mission_id = 0, open_mission_serial = 0 WHERE id = $1;",
				identity.UserID); err != nil {
				return err
			}
		}
		settled = true

		// Read before any payment: a malformed log makes the whole result fail.
		usedItems, err := inventory.ParseUseItemLog(req.BattleResult.UseItemLog)
		if err != nil {
			return err
		}

		// The HONOR of the borrowed helper, at the rate the card promised, read on THIS
		// transaction.
		helperWasFriend, err := gme.IsFriend(ctx, transaction, identity, helperUserID)
		if err != nil {
			return err
		}
		honorEarned := int32(0)
		if !missionLost {
			honorEarned = gme.HonorForMission(helperUserID, helperWasFriend)
		}
		// CHAPTER 3 pays this helper in Summoner training points.
		chapter3Quest := inventory.IsChapter3Quest(int32(missionID))
		honorToBalance := honorEarned
		if chapter3Quest {
			honorToBalance = 0
		}
		if !missionLost && !chapter3Quest && gme.BorrowedHelper(helperUserID) {
			lenderToCredit = helperUserID
			lenderIsFriend = helperWasFriend
		}

		// THE LAB PAYS ONLY ONCE. Read before the clear is stored.
		labReplay := false
		if !missionLost && gmemission.IsResearchLabMission(int32(missionID)) {
			rows, err := transaction.Exec(ctx,
				"SELECT 1 FROM user_campaign_missions"+
					" WHERE user_id = $1 AND mission_id = $2 AND state = 2;",
				identity.UserID,
				itoa(missionID))
			if err != nil {
				return err
			}
			labReplay = !rows.Empty()
		}

		// An announced defeat earns no archive reward.
		payClear := !missionLost && !labReplay
		archiveZel, archiveKarma := uint32(0), uint32(0)
		if payClear {
			archiveZel, archiveKarma = uint32(missionRecord.Zel), uint32(missionRecord.Karma)
		}
		rewardZel := uint32(req.BattleResult.Zel) + archiveZel
		rewardKarma := uint32(req.BattleResult.Karma) + archiveKarma
		// Nothing at the level cap.
		maxLevel := maxPlayerLevel()
		baseExp := uint32(0)
		if payClear && currentLevel < maxLevel {
			baseExp = uint32(missionRecord.Exp)
		}

		// PLAYER EXP BOOST: leaders' skills, the leader's SP enhancements,
		// Extra Skills of the squad and of the helper.
		expBoostPercent := int32(0)
		if baseExp > 0 {
			leaderCounted := false
			squad := map[uint64]bool{}
			for _, member := range req.PartyDeckInfo {
				key := uint64(int64(member.UserUnitID))
				if squad[key] {
					continue
				}
				if len(squad) == kMaxPartyMembers { // Intended deviation (E7)
					break
				}
				squad[key] = true
				unitRows, err := transaction.Exec(ctx,
					"SELECT unit_id, extra_passive_skill_id2, fe_skill_info FROM user_units"+
						" WHERE user_id = $1 AND user_unit_id = $2;",
					identity.UserID, int64(member.UserUnitID))
				if err != nil {
					return err
				}
				if unitRows.Empty() {
					continue
				}
				row := unitRows.At(0)
				species := leadingNumber(row.String("unit_id"))
				elgifSkill := leadingNumber(row.String("extra_passive_skill_id2"))
				expBoostPercent += extraSkillExpBoostPercent(gme.UnitOwnExtraSkill(uint32(species))) +
					extraSkillExpBoostPercent(elgifSkill)
				if int32(member.MemberType) == 0 && !leaderCounted {
					leaderCounted = true
					expBoostPercent += leaderExpBoostPercent(species) +
						spExpBoostPercent(row.String("fe_skill_info"))
				}
			}
			if gme.BorrowedHelper(helperUserID) {
				helper, err := gme.GetHelperLeader(ctx, transaction, identity, helperUserID)
				if err != nil {
					return err
				}
				expBoostPercent += leaderExpBoostPercent(helper.UnitID) +
					spExpBoostPercent(helper.FeSkillInfo) +
					extraSkillExpBoostPercent(gme.UnitOwnExtraSkill(uint32(helper.UnitID))) +
					extraSkillExpBoostPercent(helper.ElgifSkillID)
			}
		}
		// THE EXP BOOSTERS (ticket #50) of the bonus bar.
		var expBooster *inventory.ExpBooster
		if baseExp > 0 {
			if expBooster, err = inventory.FindExpBooster(ctx, transaction, identity); err != nil {
				return err
			}
			if expBooster != nil {
				expBoostPercent += expBooster.Percent
			}
		}
		rewardExp := uint32(uint64(baseExp) * uint64(int64(100+expBoostPercent)) / 100)
		if expBoostPercent > 0 {
			booster := ""
			if expBooster != nil {
				booster = " (booster item " + itoa(expBooster.ItemID) + ")"
			}
			logInfo("MissionEnd: EXP boost +" + itoa(expBoostPercent) + "%" + booster +
				" -> " + itoa(baseExp) + " becomes " + itoa(rewardExp))
		}

		// Level-up, wide sum.
		newLevel := currentLevel
		newExp := uint32(min(uint64(currentExp)+uint64(rewardExp), uint64(math.MaxUint32)))
		leveledUp := gme.LevelUp(&newLevel, &newExp, maxLevel) // levelUp, moved into gme (batch W4)

		// The client expects the total after the mission.
		//
		// Intended deviation (E7): zel and karma capped at 99,999,999 (never lowering a
		// balance already above), the cap all the other gains apply (first
		// clear just after, gifts, selling, wheel, Grand Quest). The C++ added here without
		// a cap the gain announced by the client, up to 2^32-1 per battle.
		zelGain := uint64(req.BattleResult.Zel) + uint64(archiveZel)
		karmaGain := uint64(req.BattleResult.Karma) + uint64(archiveKarma)
		updated, err := db.DatabaseInterface.Update(ctx, transaction, "user_info",
			db.Data("level", newLevel),
			db.Data("exp", newExp),
			db.Data("zel", addCapped(currentZel, zelGain)),
			db.Data("karma", addCapped(currentKarma, karmaGain)),
			db.Data("friend_points", currentHonor+honorToBalance),
			db.Data("reinforce_user_id", ""),
			db.Lookup("gumi_user_id", identity.GumiUserID),
			db.Lookup("id", identity.UserID))
		if err != nil {
			return err
		}
		if _, err := updated.NonEmpty(); err != nil {
			return err
		}

		if leveledUp {
			refreshed, err := gme.UserEnergy.Refresh(ctx, transaction, identity, newLevel, true)
			if err != nil {
				return err
			}
			if _, err := refreshed.NonEmpty(); err != nil {
				return err
			}
			// A level-up also refills the Arena Orbs.
			if _, err := transaction.Exec(ctx,
				"UPDATE user_info SET fight_point = max_fight_point WHERE id = $1;",
				identity.UserID); err != nil {
				return err
			}
			if _, err := transaction.Exec(ctx,
				"UPDATE user_arena SET orb_ts = 0 WHERE user_id = $1;", identity.UserID); err != nil {
				return err
			}
		}
		// THE RACE TO LEVEL 999 (outside Sandbox).
		if currentLevel < kLevelRaceLevel && newLevel >= kLevelRaceLevel {
			sandboxed, err := gme.Sandbox.IsOn(ctx, transaction, identity.UserID)
			if err != nil {
				return err
			}
			if sandboxed {
				logInfo("Level race: " + identity.UserID + " reached level " + itoa(newLevel) +
					" in Sandbox mode; not entered")
			} else {
				if _, err := transaction.Exec(ctx,
					"INSERT OR IGNORE INTO level_race (user_id, reached_at) VALUES ($1, $2);",
					identity.UserID, gme.UnixNow()); err != nil {
					return err
				}
				logInfo("Level race: " + identity.UserID + " reached level " + itoa(newLevel))
			}
		}
		if expBooster != nil {
			if err := inventory.SpendExpBooster(ctx, transaction, identity, *expBooster); err != nil {
				return err
			}
		}

		// Tutorial resume points.
		if !missionLost {
			if err := tutorialCheckpoint(ctx, transaction, identity, missionID); err != nil {
				return err
			}
		}

		firstClearBonus := ""
		firstClearZel, firstClearKarma := int64(0), int64(0)
		newlyCleared := false
		completedDungeon := int32(0)

		// FRONTIER GATE: the run stores its floors and its score; a defeat
		// ends the run here.
		var frontierRun *gmemission.FrontierRun
		if frontierBattle {
			report := &(*req.FrontierBattle)[0]
			run, ok, err := gmemission.LoadFrontierRun(ctx, transaction, identity)
			if err != nil {
				return err
			}
			// Intended deviation (review 127, 3-1): only a battle of the gate counts, and its
			// floors are bounded by the waves served (gmemission.ApplyFrontierReport).
			if ok && !gmemission.FrontierGateMission(run.GateID, missionID) {
				logWarn("MissionEnd: " + identity.UserID + " reported Frontier Gate floors for mission " +
					itoa(missionID) + ", which is not a mission of gate " + itoa(run.GateID) + "; report ignored")
			} else if ok {
				frontierRun = &run
				// The waves MissionStart served (archive or template), or those of
				// mission_mst if there are more.
				waves := max(int32(len(missionRecord.Stages)), gmemission.MissionBattleCount(missionID))
				if gmemission.ApplyFrontierReport(frontierRun, int64(report.NowScore), int32(report.Progress), waves) {
					logWarn("MissionEnd: Frontier Gate report of " + identity.UserID + " bounded to " +
						itoa(frontierRun.Progress) + " floor(s) and " + itoa(frontierRun.Score) + " point(s) (announced " +
						itoa(int32(report.Progress)) + " and " + itoa(int64(report.NowScore)) + "; mission " +
						itoa(missionID) + ", " + itoa(waves) + " wave(s))")
				}
				frontierRun.Note = report.Note
				frontierRun.OdInfo = report.OdInfo
				if err := gmemission.StoreFrontierRun(ctx, transaction, identity, frontierRun); err != nil {
					return err
				}
				// Pay what the run has now reached.
				if _, err := gmemission.PayFrontierRewards(ctx, transaction, identity, frontierRun); err != nil {
					return err
				}
				if frontierRun.TokensChanged {
					tokens, err := events.LoadEventTokens(ctx, transaction, identity)
					if err != nil {
						return err
					}
					resp.EventTokenInfo = &tokens
				}
				if frontierRun.TicketsChanged {
					tickets, err := summon.LoadSummonTicketsV2(ctx, transaction, identity)
					if err != nil {
						return err
					}
					resp.SummonTicketV2User = &tickets
				}
			} else {
				logWarn("MissionEnd: Frontier Gate battle with no open run for " + identity.UserID)
			}
		}

		// The clear in the history (user_campaign_missions, state=2): UT1SVg59.
		if !missionLost {
			clearedAt := gme.UnixNow()

			// FIRST clear? Read before the upsert increases clear_count.
			first, err := transaction.Exec(ctx,
				"SELECT 1 FROM user_campaign_missions"+
					" WHERE user_id = $1 AND mission_id = $2 AND state = 2;",
				identity.UserID,
				itoa(missionID))
			if err != nil {
				return err
			}
			firstClear := first.Empty()
			newlyCleared = firstClear

			if _, err := transaction.Exec(ctx,
				"INSERT INTO user_campaign_missions"+
					" (user_id, mission_id, state, attain_percent, clear_count, last_cleared_at)"+
					" VALUES ($1, $2, 2, 100, 1, $3)"+
					" ON CONFLICT(user_id, mission_id) DO UPDATE SET"+
					" state=2, attain_percent=100,"+
					" clear_count=clear_count+1, last_cleared_at=$3;",
				identity.UserID,
				itoa(missionID),
				clearedAt); err != nil {
				return err
			}

			// TOKENS OF THE FEATURED EVENT.
			paidTokens, err := events.PayFeaturedEventTokens(ctx, transaction, identity, missionID, clearedAt)
			if err != nil {
				return err
			}
			if paidTokens {
				tokens, err := events.LoadEventTokens(ctx, transaction, identity)
				if err != nil {
					return err
				}
				resp.EventTokenInfo = &tokens
			}

			// DAILY TASKS: QE (two areas of the day) and VV (Vortex), on the same day.
			taskDay := events.DailyTaskToday()
			{
				areas, err := events.DailyTaskQuestAreas(ctx, transaction, identity, taskDay)
				if err != nil {
					return err
				}
				area := events.MissionAreaID(int32(missionID))
				for _, a := range areas {
					if a == area {
						if err := events.AdvanceDailyTask(ctx, transaction, identity, "QE", 1, &taskDay); err != nil {
							return err
						}
						break
					}
				}
			}
			if theCache().VortexMissions().Contains(int32(missionID)) {
				if err := events.AdvanceDailyTask(ctx, transaction, identity, "VV", 1, &taskDay); err != nil {
					return err
				}
			}

			// "CLEARED (NO CONTINUES)": sticky.
			continued, err := transaction.Exec(ctx,
				"SELECT 1 FROM user_mission_continues"+
					" WHERE user_id = $1 AND mission_id = $2;",
				identity.UserID, itoa(missionID))
			if err != nil {
				return err
			}
			if continued.Empty() {
				if _, err := transaction.Exec(ctx,
					"UPDATE user_campaign_missions SET no_continue = 1"+
						" WHERE user_id = $1 AND mission_id = $2;",
					identity.UserID, itoa(missionID)); err != nil {
					return err
				}
			}
			if _, err := transaction.Exec(ctx,
				"DELETE FROM user_mission_continues WHERE user_id = $1 AND mission_id = $2;",
				identity.UserID, itoa(missionID)); err != nil {
				return err
			}

			// "CLEARED IN N TURNS": only lowered.
			if turns := clearTurnCount(req.BattleResult.ClearTurns); turns > 0 {
				if _, err := transaction.Exec(ctx,
					"UPDATE user_campaign_missions SET best_turns = $1"+
						" WHERE user_id = $2 AND mission_id = $3 AND (best_turns = 0 OR best_turns > $1);",
					turns, identity.UserID, itoa(missionID)); err != nil {
					return err
				}
			}

			if firstClear {
				if completedDungeon, err = grantDungeonClearGem(ctx, transaction, identity, missionID); err != nil {
					return err
				}

				// First-clear rewards, put in the Presents box; zel and
				// karma are part of the result.
				if raw, ok := theCache().MissionClearRewards().Get(int32(missionID)); ok {
					rewards := forge.ParseClearRewards(raw)
					for _, r := range rewards {
						if r.Type == 3 && r.Amount > 0 {
							firstClearZel += int64(r.Amount)
							continue
						}
						if r.Type == 11 && r.Amount > 0 {
							firstClearKarma += int64(r.Amount)
							continue
						}
						if err := gme.AddUserPresent(ctx, transaction, identity, r.Type, r.ID, r.Amount,
							0, "First clear reward", r.ExtraSkill); err != nil {
							return err
						}
					}
					if firstClearZel > 0 || firstClearKarma > 0 {
						// Capped like the zel and karma of the Presents box.
						if _, err := transaction.Exec(ctx,
							"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)),"+
								" karma = MAX(karma, MIN(karma + $3, $2)) WHERE id = $4;",
							firstClearZel, int64(99_999_999), firstClearKarma,
							identity.UserID); err != nil {
							return err
						}
					}
					// The result screen shows only the currency part.
					firstClearBonus = encodeClearBonus(rewards)
					logInfo("MissionEnd: first clear of " + itoa(missionID) + " -> " +
						itoa(len(rewards)) + " reward(s) queued (" + raw + ")")
				}
			} else if !labReplay && !frontierBattle {
				// REPEAT-CLEAR REWARDS (overlay, mission_mst S2ChOKo6).
				if repeat := forge.GetRepeatRewards(int32(missionID)); repeat != nil {
					pay := true
					if repeat.DailyLimit > 0 {
						// $N in order of first appearance ($1, $2, $3).
						counted, err := transaction.Exec(ctx,
							"INSERT INTO user_exchange_purchases(user_id,shop,offer_id,count)"+
								" VALUES($1,'repeat-clear',$2,1)"+
								" ON CONFLICT(user_id,shop,offer_id) DO UPDATE SET count = count + 1 WHERE count < $3"+
								" RETURNING count;",
							identity.UserID,
							itoa(missionID)+"@d"+itoa(gme.GameDayAt(clearedAt)),
							repeat.DailyLimit)
						if err != nil {
							return err
						}
						pay = !counted.Empty()
					}
					if pay {
						for _, r := range repeat.Rewards {
							if err := gme.AddUserPresent(ctx, transaction, identity, r.Type, r.ID, r.Amount,
								0, "Repeat clear reward", r.ExtraSkill); err != nil {
								return err
							}
						}
						logInfo("MissionEnd: repeat clear of " + itoa(missionID) + " -> " +
							itoa(len(repeat.Rewards)) + " reward(s) queued")
					} else {
						logInfo("MissionEnd: repeat clear of " + itoa(missionID) +
							" pays nothing: today's " + itoa(repeat.DailyLimit) + " are paid")
					}
				}
			}
		}

		// The run's state returned to the client; a defeat ends it and pays it.
		if frontierRun != nil {
			best, err := gmemission.FrontierBestScore(ctx, transaction, identity, frontierRun.GateID)
			if err != nil {
				return err
			}
			resp.FrontierBattle = &[]packets.FrontierBattleInfo{gmemission.FrontierBattleInfoOf(frontierRun, best)}
			if frontierLost {
				result, err := gmemission.FinishFrontierRun(ctx, transaction, identity, *frontierRun)
				if err != nil {
					return err
				}
				resp.FrontierEnd = &[]packets.FrontierEndInfo{result.End}
				rewards := result.Rewards
				if rewards == nil {
					rewards = []packets.FrontierResRewardInfo{}
				}
				resp.FrontierRewards = &rewards
			}
		} else if frontierLost {
			// No run to pay: send a result anyway.
			end := packets.FrontierEndInfo{GradeID: gmemission.FrontierGrade(0), BonusRate: 1.0}
			resp.FrontierEnd = &[]packets.FrontierEndInfo{end}
			resp.FrontierRewards = &[]packets.FrontierResRewardInfo{}
		}

		loginInfoResult, err := gme.GetLoginInfo(ctx, transaction, identity)
		if err != nil {
			return err
		}
		loginInfo, err := loginInfoResult.NonEmpty()
		if err != nil {
			return err
		}
		teamInfoResult, err := gme.GetTeamInfo(ctx, transaction, identity)
		if err != nil {
			return err
		}
		teamInfo, err := teamInfoResult.NonEmpty()
		if err != nil {
			return err
		}

		droppedUnits, err := parseUnitDrops(req.BattleResult.UnitRewards)
		if err != nil {
			return err
		}
		// Go extension X39: a guaranteed capture is earned by the clear. A lost battle does
		// not give it, since the next try guarantees it again.
		if missionLost && len(droppedUnits) > 0 {
			if droppedUnits, err = withoutFirstClearCaptures(ctx, transaction, identity, missionID, droppedUnits); err != nil {
				return err
			}
		}

		// The units already seen by the player.
		newFlags := make([]bool, 0, len(droppedUnits))
		for i := range droppedUnits {
			seen, err := db.PacketInterfaceFor[packets.UserUnitDictionary]{}.Read(ctx, transaction,
				"user_unit_dictionary",
				db.Lookup("user_id", identity.UserID),
				db.Lookup("unit_id", uint32(droppedUnits[i].UnitID)))
			if err != nil {
				return err
			}
			newFlags = append(newFlags, seen.Affected == 0)

			added, err := gme.AddUserUnit(ctx, transaction, identity, droppedUnits[i], true)
			if err != nil {
				return err
			}
			if droppedUnits[i], err = added.NonEmpty(); err != nil {
				return err
			}
			// A captured copy trades for less Merit (ticket #82).
			if _, err := transaction.Exec(ctx,
				"UPDATE user_units SET source = 'drop' WHERE user_id = $1 AND user_unit_id = $2;",
				identity.UserID, int64(droppedUnits[i].UserUnitID)); err != nil {
				return err
			}
		}

		// The FULL dictionary, only when a unit dropped.
		if len(droppedUnits) > 0 {
			if resp.UnitDictionary, err = gme.LoadUnitDictionary(ctx, transaction, identity); err != nil {
				return err
			}
		}

		// AUTO-SELL (ticket #27).
		if len(droppedUnits) > 0 {
			on, err := inventory.AutoSell.IsOn(ctx, transaction, identity.UserID)
			if err != nil {
				return err
			}
			if on {
				sold, err := inventory.AutoSell.SellDrops(ctx, transaction, identity, &droppedUnits, &newFlags)
				if err != nil {
					return err
				}
				if sold > 0 {
					zel, err := transaction.Exec(ctx,
						"SELECT zel FROM user_info WHERE id = $1;", identity.UserID)
					if err != nil {
						return err
					}
					teamInfo.Zel = packets.U64Str(zel.At(0).Uint64("zel"))
				}
			}
		}

		// The dropped items and spheres, credited to the item storage.
		items, err := parseItemDrops(req.BattleResult.ItemRewards)
		if err != nil {
			return err
		}
		for _, item := range items {
			stack, err := transaction.Exec(ctx,
				"SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;",
				identity.UserID, item.id)
			if err != nil {
				return err
			}
			owned := int64(0)
			if !stack.Empty() {
				owned = stack.At(0).Int64("item_num")
			}
			if owned < 0 || owned > math.MaxInt32-int64(item.count) {
				return runtimeError("Mission item stack exceeds wire range")
			}
			if _, err := gme.AddUserItem(ctx, transaction, identity, item.id, item.count); err != nil {
				return err
			}
		}

		// The used items leave the OWNED bar, won or lost.
		if usedItems.Len() > 0 && inventory.MissionUsesOwnedLoadout(int32(missionID)) {
			if _, err := inventory.ConsumeLoadoutItems(ctx, transaction, identity, usedItems); err != nil {
				return err
			}
		}
		// The bar as it is, at every battle.
		equip, err := inventory.LoadEquipBar(ctx, transaction, identity)
		if err != nil {
			return err
		}
		resp.EquipInfo = &equip

		// The whole positive item storage (the client empties its list).
		{
			warehouse, err := gme.LoadWarehouseSnapshot(ctx, transaction, identity)
			if err != nil {
				return err
			}
			resp.WarehouseInfo = warehouse.Warehouse
			favorites := warehouse.Favorites
			resp.ItemFavorite = &favorites
			resp.ItemDictionaryInfo = warehouse.Dictionary
		}

		resp.RewardInfo.Zel = packets.U32Str(uint32(int64(rewardZel) + firstClearZel))
		resp.RewardInfo.Karma = packets.U32Str(uint32(int64(rewardKarma) + firstClearKarma))
		resp.RewardInfo.BeforeLevel = packets.I32Str(int32(currentLevel))
		if leveledUp {
			resp.RewardInfo.LvlupFlag = 1
		} else {
			resp.RewardInfo.LvlupFlag = 0
		}
		resp.RewardInfo.IncExp = packets.I32Str(int32(rewardExp))
		resp.RewardInfo.RewardUnits = encodeUnitDrops(droppedUnits, newFlags)
		resp.RewardInfo.ClearBonus = firstClearBonus
		// The clear, NOW (merged by the client). On the transaction.
		if resp.ClearMissionInfo, err = gme.GetClearedMissions(ctx, transaction, identity); err != nil {
			return err
		}
		var cleared util.SortedSet[int32]
		for _, done := range resp.ClearMissionInfo {
			cleared.Insert(int32(done.MissionID))
		}
		// All unlocked recipes (PermitRecipeResponse replaces the list).
		if resp.PermitReceipes, err = gme.Town.PermittedRecipes(ctx, transaction, identity, cleared); err != nil {
			return err
		}
		// THE TOWN TILES, against the same set.
		{
			var unusedInfo []packets.UserTownLocationInfo
			var tiles []packets.UserTownLocationDetail
			if err := gme.Town.LocationState(ctx, transaction, identity, cleared, &unusedInfo, &tiles); err != nil {
				return err
			}
			resp.TownLocationDetail = &tiles
		}

		// WHAT THIS RESULT NEWLY CLEARED, and nothing on a repeat.
		resp.RewardInfo.ClearMissionID = 0
		resp.RewardInfo.ClearDungeonID = ""
		resp.RewardInfo.ClearAreaID = "0"
		if newlyCleared {
			resp.RewardInfo.ClearMissionID = packets.U32Str(missionID)
			// The dungeon only when this clear completed it.
			if completedDungeon > 0 {
				resp.RewardInfo.ClearDungeonID = itoa(completedDungeon)
			}
			// The area only when this clear OPENED another story area.
			c := theCache()
			if dungeonID, ok := c.MissionQuestDungeon().Get(int32(missionID)); ok &&
				gmemission.StoryAreaOpenedBy(int32(missionID), &cleared) {
				for _, d := range c.DungeonMst() {
					if int32(d.DungeonID) == dungeonID {
						if d.AreaID > 0 {
							resp.RewardInfo.ClearAreaID = itoa(int32(d.AreaID))
						}
						break
					}
				}
			}
			dungeonText := resp.RewardInfo.ClearDungeonID
			if dungeonText == "" {
				dungeonText = "-"
			}
			logInfo("MissionEnd: first clear of " + itoa(missionID) +
				" (dungeon cleared: " + dungeonText +
				", area opened by: " + resp.RewardInfo.ClearAreaID + ")")
		}

		// THE SUMMONER (ticket #132).
		if payClear {
			gain, ep3 := inventory.Ep3QuestGain(int32(missionID), newlyCleared)
			if !ep3 {
				gain = inventory.RegularQuestGain(
					inventory.LifetimePlayerExp(currentLevel, currentExp),
					inventory.LifetimePlayerExp(newLevel, newExp))
			}
			if chapter3Quest {
				gain.StPoints = int64(honorEarned)
			}
			if !gain.Empty() {
				credit, err := inventory.CreditSummoner(ctx, transaction, identity, gain)
				if err != nil {
					return err
				}
				summoner, err := gme.LoadSummonerInfo(ctx, transaction, identity)
				if err != nil {
					return err
				}
				resp.SummonerInfo = &[]packets.UserSummonerInfo{summoner}
				// The result screens only exist for Chapter 3.
				if ep3 {
					pair := func(earned, bonus int64) string {
						return itoa(earned) + "," + itoa(bonus)
					}
					flag := func(b bool) packets.I32Str {
						if b {
							return 1
						}
						return 0
					}
					armExp := int64(0)
					if credit.ArmCredited {
						armExp = gain.ArmExp
					}
					resp.Ep3Reward = &[]packets.MissionEp3Reward{{
						LvupFlg:          flag(credit.AfterLevel > credit.BeforeLevel),
						BeforeLv:         packets.I32Str(credit.BeforeLevel),
						Exp:              pair(gain.Exp, gain.ExpClearBonus),
						ElemLvupFlg:      flag(credit.AfterElemLevel > credit.BeforeElemLevel),
						BeforeElemLv:     packets.I32Str(credit.BeforeElemLevel),
						ElemExp:          pair(gain.ElemExp, 0),
						ArmLvupFlg:       0,
						BeforeArmLv:      packets.I32Str(credit.ArmLevel),
						ArmExp:           pair(armExp, 0),
						Sp:               itoa(gain.Sp + credit.LevelUpSp),
						ExpGuildSummoner: 0,
						BoostItemID:      "",
					}}
				}
			}
		}

		// The battle statistics in the trophy archive.
		if err := gme.AccumulateBattleArchive(ctx, transaction, identity, req.BattleResult); err != nil {
			return err
		}

		// DAILY CHALLENGES: the same battle log.
		progress := events.Challenge.ProgressFromMissionEnd(json, !missionLost)
		if err := events.AdvanceDailyChallenges(ctx, transaction, identity, &progress); err != nil {
			return err
		}

		// The lifetime totals the handler observes.
		won := int64(1)
		if missionLost {
			won = 0
		}
		if err := gme.BumpArchiveCounters(ctx, transaction, identity, []gme.CounterDelta{
			{Column: "zel_get", Delta: int64(rewardZel) + firstClearZel},
			{Column: "karma_get", Delta: int64(rewardKarma) + firstClearKarma},
			{Column: "quest_clear_cnt", Delta: won},
			{Column: "quest_win_cnt", Delta: won},
			{Column: "friend_p_get", Delta: int64(honorToBalance)},
		}, false); err != nil {
			return err
		}

		// THE BATTLE IS OVER: no more resume. In the rewards transaction.
		if err := gmemission.ClearMissionBreak(ctx, transaction, identity); err != nil {
			return err
		}

		resp.LoginInfo = loginInfo
		// Never the scene markers here.
		gme.OmitClientScenarioMarkers(&resp.LoginInfo)
		resp.TeamInfo = teamInfo
		resp.EnergyRecover.ActionPointThreshold = resp.TeamInfo.MaxActionPoint
		resp.UnitInfo = droppedUnits

		// THE BADGES, after all the counts above.
		if resp.Badge, err = events.AchievementBadge(ctx, transaction, identity); err != nil {
			return err
		}

		// Build and write before committing.
		permit, err := gmemission.BuildPermitPlace(ctx, transaction, identity)
		if err != nil {
			return err
		}
		buffer = string(packets.Marshal(&resp))
		if err := gmemission.InjectPermitPlace(&buffer, permit); err != nil {
			return err
		}
		// The used booster leaves the bar on screen.
		if expBooster != nil {
			bar, err := inventory.LoadBonusBar(ctx, transaction, identity)
			if err != nil {
				return err
			}
			inventory.AppendBonusBar(&buffer, bar)
		}

		// FRONTIER HUNTER (ticket #8): only a battle with an issued number.
		if issuedSerial {
			members, err := challenge.Frohun.SettleRun(ctx, transaction, identity, json, int32(missionID), !missionLost,
				int64(rewardZel), int64(rewardKarma))
			if err != nil {
				return err
			}
			challenge.Frohun.AppendMembers(&buffer, members)
		}
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !settled {
		return handlers.Success(buffer), nil
	}

	// THE DIFFICULTY LOG, after the commit.
	status := int32(-1)
	if req.MissionNum.MissionStatus != nil {
		status = int32(*req.MissionNum.MissionStatus)
	}
	forge.ClearsEnded(identity.UserID, int32(missionID), wireSerial, status,
		clearTurnCount(req.BattleResult.ClearTurns))

	// THE LENDER'S HONOR, after the commit and in its own transaction: nothing
	// on the lender's side must undo the clear or turn this response into an error.
	if lenderToCredit != "" {
		if err := handlers.Catch(func() error {
			_, err := gme.CreditHelperLender(ctx, identity.UserID, lenderToCredit, lenderIsFriend)
			return err
		}); err != nil {
			logWarn("MissionEnd: lender Honor for " + lenderToCredit + " failed: " + err.Error())
		}
	}

	return handlers.Success(buffer), nil
}

// userIdentity is (co_await gme::getUserIdentity(theDb(), loginInfo)).nonEmpty().
func userIdentity(ctx context.Context, loginInfo packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, theDb(), loginInfo, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// missionSets holds MissionStart's static sets, built once from the
// cache.
type missionSets struct {
	owner      *cache.ServerCache
	fixedParty util.SortedSet[int32]
	daily      util.SortedSet[int32]
}

var (
	missionSetsMu  sync.Mutex
	missionSetsVal *missionSets
)

func getMissionSets() *missionSets {
	c := theCache()
	missionSetsMu.Lock()
	defer missionSetsMu.Unlock()
	if missionSetsVal != nil && missionSetsVal.owner == c {
		return missionSetsVal
	}
	s := &missionSets{owner: c}
	for _, mission := range c.MissionMst() {
		if strings.IndexByte(mission.NpcEncounterID, ':') >= 0 {
			s.fixedParty.Insert(int32(mission.ID))
		}
	}
	for _, dungeon := range c.DungeonMst() {
		if dungeon.DungeonType != 100 {
			continue
		}
		if missions, ok := c.MissionsByDungeon().Get(int32(dungeon.DungeonID)); ok {
			for _, id := range missions {
				s.daily.Insert(id)
			}
		}
	}
	missionSetsVal = s
	return s
}

// usesFixedParty is usesFixedParty(missionId), a quest with an IMPOSED SQUAD (MissionMst
// 1e6jxQzf contains a ':'): the squad checks do not apply to it.
func usesFixedParty(missionID uint32) bool {
	return getMissionSets().fixedParty.Contains(int32(missionID))
}

// isDailyMission is isDailyMission(missionId), ONCE PER DAY (ticket #100): every
// type-100 dungeon and every "daily" mission of a featured event.
func isDailyMission(missionID uint32) bool {
	return getMissionSets().daily.Contains(int32(missionID)) || events.IsDailyPayoutMission(missionID)
}

// MissionStart is HANDLEF(MissionStart).
func MissionStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	// The tag of THIS request (the context, not the shared session: review 127, 3-9).
	startTag := handlers.RequestTag(ctx)

	var req packets.MissionStartReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("MissionStartReq deserialization failed:\n" + e)
		return handlers.Error("Deserialization error", e), nil
	}

	missionIDReq := int32(req.StartInfo.MissionID)
	// X39: the player has never cleared this mission (what MissionEnd calls a first clear,
	// Sandbox or not).
	neverCleared := false

	// The same prerequisites as the map, before spending anything.
	{
		identity, err := userIdentity(ctx, req.LoginInfo)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		done, err := gme.GetClearedMissions(ctx, theDb(), identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		cleared := &util.SortedSet[int32]{}
		for _, d := range done {
			cleared.Insert(int32(d.MissionID))
		}
		neverCleared = !cleared.Contains(missionIDReq)
		// A Sandbox account: all gates open.
		sandboxed, err := gme.Sandbox.IsOn(ctx, theDb(), identity.UserID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if sandboxed {
			cleared = gme.Sandbox.EveryMission()
		}
		// A STALE TILE, NOT CHEATING: the reason, then the home screen.
		if !gmemission.StoryMissionUnlocked(missionIDReq, cleared) {
			return handlers.RefuseToHome(
				"This quest is still locked. Clear the quests it requires first.",
				"Mission locked: prerequisites not cleared"), nil
		}

		// Same soft rejection for a daily already won today.
		if isDailyMission(uint32(missionIDReq)) {
			last, err := theDb().Exec(ctx,
				"SELECT last_cleared_at FROM user_campaign_missions"+
					" WHERE user_id = $1 AND mission_id = $2 AND state = 2;",
				identity.UserID, itoa(missionIDReq))
			if err != nil {
				return handlers.HandleResult{}, err
			}
			now := gme.UnixNow()
			if !last.Empty() && gme.GameDayAt(last.At(0).Int64("last_cleared_at")) == gme.GameDayAt(now) {
				return handlers.RefuseToHome(
					"You have already cleared this daily quest today. It opens again at 08:00 UTC.",
					"Daily mission already cleared today"), nil
			}
		}

		// Intended deviation (E55): a quest of the Vortex day rotation starts on its days only
		// (the C++ let a Vortex screen left open past midnight start it).
		if refused := gmemission.VortexDayRefusal(theCache(), missionIDReq, gme.UnixNow(), sandboxed); refused != "" {
			return handlers.RefuseToHome(refused,
				"Vortex quest "+itoa(missionIDReq)+" started off its day; start refused"), nil
		}

		// A "MY UNIT" HELPER ALREADY IN THE SQUAD (ticket #98). A trial checks
		// its whole group of trial squads.
		ownUnit, isOwn := gme.OwnHelperUnitID(req.StartInfo.ReinforceUserID)
		if isOwn && !usesFixedParty(uint32(missionIDReq)) {
			trialFirst, trialLast, trial := forge.TrialDeckRange(missionIDReq)
			var inSquad db.Result
			if trial {
				inSquad, err = theDb().Exec(ctx,
					"SELECT 1 FROM user_trial_decks WHERE user_id = $1 AND deck_num BETWEEN $2 AND $3"+
						" AND user_unit_id = $4 LIMIT 1;",
					identity.UserID, trialFirst, trialLast, ownUnit)
			} else {
				inSquad, err = theDb().Exec(ctx,
					"SELECT 1 FROM user_decks WHERE user_id = $1 AND deck_type = 1 AND deck_num = $2"+
						" AND user_unit_id = $3 LIMIT 1;",
					identity.UserID, int32(req.StartInfo.DeckNum), ownUnit)
			}
			if err != nil {
				return handlers.HandleResult{}, err
			}
			if !inSquad.Empty() {
				logWarn("MissionStart: " + identity.UserID + " refused: own helper " +
					req.StartInfo.ReinforceUserID + " is in squad " + itoa(int32(req.StartInfo.DeckNum)) +
					" (mission " + itoa(missionIDReq) + ")")
				group := itoa(int32(req.StartInfo.DeckNum))
				if trial {
					group = "of trial group " + itoa(trialFirst)
				}
				return handlers.RefuseToHome(
					"That helper is already in the squad you are fighting with. "+
						"Pick another helper, or change your squad.",
					"Own helper "+req.StartInfo.ReinforceUserID+" is in squad "+group+"; start refused"), nil
			}
		}

		// FORGE RULES (rules.json): calendars, unlocks, squads.
		forgeRules := forge.Rules()
		if !forgeRules.Empty() {
			if refused := forgeRules.QuestRefusal(missionIDReq, cleared, gme.UnixNow()); refused != nil {
				return handlers.RefuseToHome(refused.Message,
					"forge rule "+refused.Rule+": quest "+itoa(missionIDReq)+" refused"), nil
			}
			if !usesFixedParty(uint32(missionIDReq)) {
				refused, err := forge.CheckSquad(ctx, theDb(), forgeRules, forge.Identity(identity), missionIDReq,
					int32(req.StartInfo.DeckNum), req.StartInfo.ReinforceUserID)
				if err != nil {
					return handlers.HandleResult{}, err
				}
				if refused != nil {
					return handlers.RefuseToHome(refused.Message,
						"forge rule "+refused.Rule+": squad refused for quest "+itoa(missionIDReq)), nil
				}
			}
		}
	}

	// A FRONTIER HUNTER QUEST COSTS A HUNTER ORB (the client never takes it).
	frontierHunter := challenge.IsFrontierHunterMission(missionIDReq)
	const kNoHunterOrbs = "You have no Hunter Orbs left. They recover over time, or you can restore them at the Survey Office."
	if frontierHunter {
		identity, err := userIdentity(ctx, req.LoginInfo)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		orbs, err := challenge.LoadHunterOrbRefresh(ctx, theDb(), identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if orbs.Aube <= 0 {
			alreadyPaid, err := challenge.IsHunterOrbResend(ctx, theDb(), identity, missionIDReq, startTag)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			if !alreadyPaid {
				return handlers.RefuseToRetry(kNoHunterOrbs, "Frontier Hunter start with no Hunter Orbs"), nil
			}
		}
	}

	// BATTLE CONTENT FALLBACK: only a mission missing from the archive borrows the
	// content of mission 10, RELABELLED as the requested mission.
	const kTemplateMissionID archive.MissionID = 10

	archiver := archive.MissionArchiverInstance()
	missionRecord, found := archiver.Lookup(archive.MissionID(uint32(missionIDReq)))
	usingTemplate := !found
	if usingTemplate {
		missionRecord, found = archiver.Lookup(kTemplateMissionID)
		if !found {
			// The template itself is missing: the archive is unusable.
			return handlers.Error("Archive error", "Unable to find mission record"), nil
		}
		missionRecord.ID = packets.U32Int(uint32(missionIDReq))
		// Chests belong to written content, not to fallback missions.
		missionRecord.MimicChests = nil
		missionRecord.RandomMimics = nil
		archiver.ApplyCaptureFloor(&missionRecord, forge.GetTuning().CaptureFloorPct)

		logWarn("MissionStart: mission " + itoa(missionIDReq) +
			" has no authored battle content; serving mission " +
			itoa(uint32(kTemplateMissionID)) + "'s waves relabelled as this mission")
	} else {
		// The enemies of this run, for the slots that roll randomly.
		archiver.RollVariants(&missionRecord)
		// The capture floor, before the boss loot.
		archiver.ApplyCaptureFloor(&missionRecord, forge.GetTuning().CaptureFloorPct)
		// Then the capture of the bosses' base form (ticket #82), outside Frontier Gate.
		if req.FrontierRun == nil || len(*req.FrontierRun) == 0 {
			archiver.ApplyBossDrops(&missionRecord)
		}
	}
	// Last, the overlay's capture rules (ticket #155).
	captureRules := forge.GetCaptureRules()
	capturable := func(unit uint32) bool { return archive.UnitArchiverInstance().Contains(archive.UnitID(unit)) }
	forge.ApplyCaptureRules(&missionRecord, captureRules, capturable,
		archiver.HandBuilt(archive.MissionID(uint32(missionIDReq))))
	// Go extension X39: the captures the mission guarantees until the first clear.
	if neverCleared {
		forge.ApplyFirstClearCaptures(&missionRecord, captureRules, capturable)
	}

	var resp packets.MissionStartResp
	resp.SignalKey = req.SignalKey
	resp.StartInfo = req.StartInfo

	// A Frontier Gate battle starts from the run's floors and score.
	if req.FrontierRun != nil && len(*req.FrontierRun) > 0 {
		identity, err := userIdentity(ctx, req.LoginInfo)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		run, ok, err := gmemission.LoadFrontierRun(ctx, theDb(), identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if ok {
			best, err := gmemission.FrontierBestScore(ctx, theDb(), identity, run.GateID)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			resp.FrontierBattle = &[]packets.FrontierBattleInfo{gmemission.FrontierBattleInfoOf(&run, best)}
		} else {
			logWarn("MissionStart: Frontier Gate battle with no open run for " + identity.UserID)
		}
	}

	if !archiver.PopulatePacketMissionNumInfo(&missionRecord, &resp.MissionNum) ||
		!archiver.PopulatePacketAIMst(&missionRecord, &resp.Ais) ||
		!archiver.PopulatePacketMonsterMst(&missionRecord, &resp.Monsters) ||
		!archiver.PopulatePacketMonsterCgsMst(&missionRecord, &resp.MonsterCgs) ||
		!archiver.PopulatePacketSkillMst(&missionRecord, &resp.BattleSkills) ||
		!archiver.PopulatePacketBattleMonsterGroupMst(&missionRecord, &resp.BattleMonsterGroups) ||
		!archiver.PopulatePacketBattleGroupMst(&missionRecord, &resp.BattleGroups) {
		return handlers.Error("Archive error", "Unable to populate mission start response"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// THE NUMBER OF THIS BATTLE, instead of the mission id (MissionRuns.hpp).
	runSerial, err := gmemission.IssueMissionSerial(ctx, theDb(), identity, uint32(missionIDReq))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.MissionNum.SerialID = packets.U32Str(runSerial)

	buffer := string(packets.Marshal(&resp))

	// THE HUNTER ORB, debited on the number of this start (a resend is not debited
	// twice).
	var hunterOrbs *packets.HunterOrbRefresh
	if frontierHunter {
		if hunterOrbs, err = challenge.ChargeHunterOrbForStart(ctx, identity, missionIDReq, runSerial, startTag); err != nil {
			return handlers.HandleResult{}, err
		}
		if hunterOrbs == nil {
			return handlers.RefuseToRetry(kNoHunterOrbs, "Frontier Hunter start with no Hunter Orbs"), nil
		}
	}

	if !usingTemplate && missionRecord.EnergyCost > 0 {
		consumed, err := gme.UserEnergy.Consume(ctx, theDb(), identity, uint32(missionRecord.EnergyCost))
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if _, err := consumed.NonEmpty(); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	// THE BORROWED HELPER, for MissionEnd's Honor. For the log only:
	// bounded, and any character outside an id shown as '?'.
	named := req.StartInfo.ReinforceUserID
	if len(named) > kMaxHelperIDLength+1 {
		named = named[:kMaxHelperIDLength+1]
	}
	{
		b := []byte(named)
		for i := range b {
			if !isAlnum(b[i]) {
				b[i] = '?'
			}
		}
		named = string(b)
	}
	helper := ""
	if err := handlers.Catch(func() error {
		h, err := recordableHelper(ctx, identity, req.StartInfo.ReinforceUserID)
		if err != nil {
			return err
		}
		helper = h
		if helper == "" && gme.BorrowedHelper(named) && !gme.IsOwnHelperID(named) {
			logInfo("MissionStart: " + identity.UserID + " named helper " + named +
				", nobody they could borrow; recorded as solo, no Honor for this run")
		}
		return nil
	}); err != nil {
		logWarn("MissionStart: could not check helper " + named + " for " +
			identity.UserID + ", recorded as solo: " + err.Error())
	}
	if _, err := theDb().Exec(ctx,
		"UPDATE user_info SET reinforce_user_id = $1 WHERE id = $2;",
		helper, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	// THE BATTLE THIS START OPENS.
	if _, err := theDb().Exec(ctx,
		"UPDATE user_info SET open_mission_id = $1, open_mission_serial = $2 WHERE id = $3;",
		int64(missionIDReq), int64(runSerial),
		identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	// A NEW RUN STARTS WITH AN EMPTY CONTINUES RECORD.
	if _, err := theDb().Exec(ctx,
		"DELETE FROM user_mission_continues WHERE user_id = $1 AND mission_id = $2;",
		identity.UserID, itoa(missionIDReq)); err != nil {
		return handlers.HandleResult{}, err
	}

	// A NEW BATTLE REPLACES ANY INTERRUPTED BATTLE.
	if err := gmemission.ClearMissionBreak(ctx, theDb(), identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// THE DIFFICULTY LOG: this run and its squad, in memory.
	{
		strength := forge.ClearsReadStrength(ctx, theDb(), forge.Identity(identity), missionIDReq,
			int32(req.StartInfo.DeckNum), req.StartInfo.ReinforceUserID, helper, usesFixedParty(uint32(missionIDReq)))
		forge.ClearsStarted(identity.UserID, missionIDReq, runSerial, strength)
	}

	// The count after the debit.
	if hunterOrbs != nil {
		challenge.AppendHunterOrbs(&buffer, *hunterOrbs)
	}

	// The week's best for the quest (7B5Ue9kH).
	if frontierHunter {
		challenge.Frohun.AppendMissionStart(ctx, theDb(), identity.UserID, missionIDReq, &buffer)
	}

	return handlers.Success(buffer), nil
}
