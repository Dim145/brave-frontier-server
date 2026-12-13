package events

// Port of gme/common/Achievements.hpp: Merit Points (the currency of Randall's achievements),
// achievement progress, the "Deliver" flow (trading Zel, Karma, units and spheres for points),
// packed rewards, the achievements badge and the Merit shop.
//
// The balance lives in user_info.achieve_point and goes out on the singleton Bnc4LpM8
// (UserAchievementInfo): every handler that changes it must send this block.

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// LoadAchievementInfo is loadAchievementInfo(database, identity): the Merit Points balance as
// the singleton Bnc4LpM8; its two unknown fields stay at 0.
func LoadAchievementInfo(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.UserAchievementInfo, error) {
	var info packets.UserAchievementInfo
	res, err := db.DatabaseInterface.Read(ctx, database, "user_info",
		db.Data("achieve_point"), db.Lookup("id", identity.UserID))
	if err != nil {
		return info, err
	}
	point, err := db.Front[int32](res, "achieve_point")
	if err != nil {
		return info, err
	}
	info.ID = packets.I32Str(point)
	return info, nil
}

// DeliverToday is deliverToday(): today as a day key of the Deliver register
// (user_achievement_deliver.day): THE GAME DAY (08:00 UTC), named by the calendar date it
// starts on.
func DeliverToday() string { return gme.DayKey(gme.GameDayAt(gme.UnixNow())) }

// KDeliverCategory is kDeliverCategory: the AchievementSubjectMst.category of the rows of the
// four Dedicate (Trade) screens.
const KDeliverCategory int32 = 3

// SplitCsv is detail::splitCsv(value, sep): a cond_param split on a separator, empty pieces
// removed.
func SplitCsv(value string, sep byte) []string {
	var out []string
	start := 0
	for start <= len(value) {
		at := strings.IndexByte(value[start:], sep)
		piece := value[start:]
		if at >= 0 {
			piece = value[start : start+at]
		}
		if piece != "" {
			out = append(out, piece)
		}
		if at < 0 {
			break
		}
		start += at + 1
	}
	return out
}

// AchievementCounters is detail::AchievementCounters: everything a pass over the achievement
// list reads to measure progress.
type AchievementCounters struct {
	Archive     packets.UserTeamArchive
	MeritPoints int64
	// MeritEarned is all the Merit Points ever earned (achieve_point_total, #76).
	MeritEarned      int64
	PlayerLevel      int32
	ItemSpecies      int64
	UnitSpecies      int64
	FavouritedUnits  int64
	OwnedSounds      int64
	DeliveredZel     int64
	DeliveredKarma   int64
	DeliveredUnits   int64
	DeliveredSpheres int64
	// DeliverPointsToday is the Merit Points earned today per flow (cond_type).
	DeliverPointsToday map[int32]int64
	ClearedMissions    map[string]bool

	FriendCount       int64
	FavouritedFriends int64
	FacilityLevel     map[int32]int64
	LocationLevel     map[int32]int64
	MaxSquadCost      int64
	// GrandQuestFullClears counts the Grand Quest missions finished at 100%.
	GrandQuestFullClears int64
	HeldItems            map[int64]bool
	CraftedItems         map[int64]int64
	NoContinueMissions   map[string]bool
	BestClearTurns       map[string]int64

	ArenaWins       int64
	ArenaBattles    int64
	ArenaBestStreak int64
	ArenaBestRank   int64

	BestBattleCrystals int64
	BestHeartCrystals  int64
	BestSparks         int64

	SummonerLevel          int64
	SummonerTrainingPoints int64 // friend_point on the wire
	SummonerSkillPoints    int64 // sp
	SummonerPedestals      int64 // summon_limit
	SummonerParameterLevel int64
	SummonerBestArmLevel   int64
	SummonerLsSpheres      int64
	// SummonerElementLevel holds the six Summoning Arts, 1..6 Fire..Dark.
	SummonerElementLevel map[int32]int64
}

// newAchievementCounters returns the default values of the C++ struct.
func newAchievementCounters() AchievementCounters {
	return AchievementCounters{
		PlayerLevel:          1,
		DeliverPointsToday:   map[int32]int64{},
		ClearedMissions:      map[string]bool{},
		FacilityLevel:        map[int32]int64{},
		LocationLevel:        map[int32]int64{},
		HeldItems:            map[int64]bool{},
		CraftedItems:         map[int64]int64{},
		NoContinueMissions:   map[string]bool{},
		BestClearTurns:       map[string]int64{},
		SummonerLevel:        1,
		SummonerPedestals:    1,
		SummonerElementLevel: map[int32]int64{},
	}
}

// townBandTarget is detail::townBandTarget(band): the town building a band refers to
// (facility or location: two id spaces).
func townBandTarget(band int32) (facilityID, locationID int32) {
	switch band {
	case 8000:
		return 2, 0 // "Synthesis House"
	case 9000:
		return 1, 0 // "Sphere House"
	case 10000:
		return 0, 4 // Forest
	case 11000:
		return 0, 3 // Farm
	case 12000:
		return 0, 2 // River
	case 13000:
		return 0, 1 // Mountain
	}
	return 0, 0
}

// trialMissionFor is detail::trialMissionFor(condParam): the mission of a Trial of the Gods
// (2000000 -> 8380000, 2000001 -> 8381000…), 0 for a missing trial.
func trialMissionFor(condParam int64) int32 {
	const kTrialIDBase int64 = 2000000
	const kTrialMissionBase int32 = 8380000
	const kTrialsBuilt int64 = 6
	index := condParam - kTrialIDBase
	if index < 0 || index >= kTrialsBuilt {
		return 0
	}
	return kTrialMissionBase + int32(index)*1000
}

// isClearTurnsSubject is detail::isClearTurnsSubject: the "Cleared in N Turns" rows.
func isClearTurnsSubject(subject *packets.AchievementSubjectMst) bool {
	id := int32(subject.ID)
	band := id / 1000 * 1000
	return band == 400000 || band == 630000 || id == 600700 || id == 600800
}

// isItemGuideSubject reports the "Item Guide Entry Filled" rows (cond_param = one or more
// item ids).
func isItemGuideSubject(subject *packets.AchievementSubjectMst) bool {
	id := int32(subject.ID)
	return id == 18100 || id/1000*1000 == 17000 || (id/1000*1000 == 99900000 && subject.CondType == 6)
}

// subjectProgress is detail::subjectProgress(subject, counters): where the player stands.
// THE CONDITION IS THE ID BAND, NOT cond_type. -1: a band without a counter (reported as 0,
// never made up).
func subjectProgress(subject *packets.AchievementSubjectMst, counters *AchievementCounters) int64 {
	a := &counters.Archive
	id := int32(subject.ID)

	// Two rows in a band that is not theirs.
	if id == 7500 { // "600 Mission Records Cleared"
		return int64(a.QuestClearCnt)
	}
	if isItemGuideSubject(subject) {
		var have, want int64
		for _, piece := range SplitCsv(subject.CondParam, ',') {
			itemID, ok := stoll(piece)
			if !ok {
				continue
			}
			want++
			if counters.HeldItems[itemID] {
				have++
			}
		}
		if want > 0 && have == want {
			return 1
		}
		return 0
	}
	if id == 99900010 { // "[Ezra Special] Player Level 500 Reached"
		return int64(counters.PlayerLevel)
	}

	// "<Quest> Cleared in N Turns", cond_param "<mission>,0,<turns>".
	if isClearTurnsSubject(subject) {
		parts := SplitCsv(subject.CondParam, ',')
		if len(parts) != 3 {
			return -1
		}
		limit, ok := stoll(parts[2])
		if !ok {
			return -1
		}
		best, found := counters.BestClearTurns[parts[0]]
		if found && limit > 0 && best <= limit {
			return 1
		}
		return 0
	}
	if id == 600200 || id == 600201 { // "(SP) 50 Battles in Arena"
		return counters.ArenaBattles
	}

	switch band := id / 1000 * 1000; band {
	case 1000:
		return int64(a.LoginCnt)
	case 2000:
		return int64(a.FriendPGet) // the LIFETIME total
	case 3000:
		return int64(counters.PlayerLevel)
	case 88010000: // [Level Up Campaign]
		return int64(counters.PlayerLevel)
	case 7000:
		return counters.MeritEarned
	case 15000:
		return int64(a.ItemMixCnt)
	case 16000:
		return counters.ItemSpecies
	case 18000:
		return int64(a.SphereMixCnt)
	case 19000:
		return counters.UnitSpecies
	case 20000:
		return int64(a.UnitMixCnt)
	case 21000:
		return int64(a.UnitEvoCnt)
	case 14000:
		return counters.OwnedSounds
	case 22000:
		return counters.FavouritedUnits

	// The achievements of the Dedicate screens (category 3): the goods delivered over a LIFETIME.
	case 9000000:
		return counters.DeliveredZel
	case 9100000:
		return counters.DeliveredKarma
	case 9200000:
		return counters.DeliveredUnits
	case 9300000:
		return counters.DeliveredSpheres
	case 24000:
		return int64(a.BattleSparkCnt)
	case 25000:
		return int64(a.BCrystal)
	case 26000:
		return int64(a.HCrystal)
	case 27000:
		return int64(a.BattleSkillCnt)
	case 34000:
		return int64(a.QuestClearCnt)

	// The Arena (#46), read from user_arena.
	case 28000:
		return counters.ArenaWins
	case 29000:
		return counters.ArenaBestStreak
	case 33000:
		return counters.ArenaBestRank

	// cond_param names ONE mission: done as soon as it is cleared.
	case 35000, 36000, 40000:
		if counters.ClearedMissions[subject.CondParam] {
			return 1
		}
		return 0

	case 4000:
		return counters.FriendCount
	case 5000:
		return counters.FavouritedFriends

	// The town: the BAND says which building.
	case 8000, 9000, 10000, 11000, 12000, 13000:
		facility, location := townBandTarget(band)
		if facility != 0 {
			return counters.FacilityLevel[facility]
		}
		return counters.LocationLevel[location]

	case 23000:
		return counters.MaxSquadCost

	// Trials of the Gods. Faithful to the C++: subjectTarget returns 1 for this band, so
	// trialMissionFor(1) is 0 and these achievements are never reached.
	case 37000:
		mission := trialMissionFor(subjectTarget(subject))
		if mission != 0 && counters.ClearedMissions[itoa(mission)] {
			return 1
		}
		return 0

	case 41000:
		return counters.GrandQuestFullClears

	// "Cleared (No Continues)": a lone id; "<mission>,0,<turns>" is not observable.
	case 401000, 402000:
		parts := SplitCsv(subject.CondParam, ',')
		if len(parts) != 1 {
			return -1
		}
		if counters.NoContinueMissions[parts[0]] {
			return 1
		}
		return 0

	// The summoner avatar.
	case 52000:
		return counters.SummonerLevel
	case 53000:
		return counters.SummonerTrainingPoints
	case 54000:
		return counters.SummonerSkillPoints
	case 55000:
		return counters.SummonerBestArmLevel
	case 62000:
		return counters.SummonerLsSpheres
	case 63000:
		return counters.SummonerPedestals
	case 65000:
		return counters.SummonerParameterLevel

	// The six Summoning Arts: THE ELEMENT IS IN cond_param ("5,1").
	case 56000, 57000, 58000, 59000, 60000, 61000:
		parts := SplitCsv(subject.CondParam, ',')
		if len(parts) < 2 {
			return -1
		}
		element, ok := stoi(parts[1])
		if !ok {
			return -1
		}
		return counters.SummonerElementLevel[element]

	// The three "in ONE quest" bands, told apart by the hundreds digit.
	case 620000:
		switch id / 100 * 100 {
		case 620000:
			return counters.BestBattleCrystals
		case 620100:
			return counters.BestHeartCrystals
		case 620200:
			return counters.BestSparks
		}
		return -1

	// "<Item> Crafted": cond_param "<item id>:<count>".
	case 403000:
		parts := SplitCsv(subject.CondParam, ':')
		if len(parts) == 0 {
			return -1
		}
		item, ok := stoll(parts[0])
		if !ok {
			return -1
		}
		return counters.CraftedItems[item]
	}
	return -1
}

// subjectTarget is detail::subjectTarget(subject): the progress threshold.
func subjectTarget(subject *packets.AchievementSubjectMst) int64 {
	if isClearTurnsSubject(subject) {
		return 1
	}
	if isItemGuideSubject(subject) {
		return 1
	}

	switch int32(subject.ID) / 1000 * 1000 {
	case 35000, 36000, 40000, 37000, 401000, 402000:
		return 1

	// "0,<threshold>": the leading 0 is a mission filter ("all").
	case 620000:
		parts := SplitCsv(subject.CondParam, ',')
		if len(parts) < 2 {
			return 0
		}
		v, ok := stoll(parts[1])
		if !ok {
			return 0
		}
		return v

	// "<item id>:<count>": the threshold is AFTER the colon.
	case 403000:
		parts := SplitCsv(subject.CondParam, ':')
		if len(parts) < 2 {
			return 1
		}
		v, ok := stoll(parts[1])
		if !ok {
			return 1
		}
		return v
	}
	// stoll stops at the first non-digit (Grand Quest's "<count>,100").
	v, ok := stoll(subject.CondParam)
	if !ok {
		return 0
	}
	return v
}

// achievementCounters is detail::achievementCounters(database, identity): everything
// subjectProgress measures, read once per request.
func achievementCounters(ctx context.Context, database db.Database, identity gme.UserIdentity) (AchievementCounters, error) {
	counters := newAchievementCounters()
	uid := identity.UserID

	archiveRows, err := gme.LoadTeamArchive(ctx, database, identity)
	if err != nil {
		return counters, err
	}
	if len(archiveRows) > 0 {
		counters.Archive = archiveRows[0]
	}

	query := func(sql string, args ...any) (db.Result, error) { return database.Exec(ctx, sql, args...) }

	info, err := query("SELECT achieve_point, achieve_point_total, level FROM user_info WHERE id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !info.Empty() {
		counters.MeritPoints = info.At(0).Int64("achieve_point")
		counters.MeritEarned = info.At(0).Int64("achieve_point_total")
		counters.PlayerLevel = info.At(0).Int32("level")
	}

	count := func(sql string, dst *int64) error {
		rows, err := query(sql, uid)
		if err != nil {
			return err
		}
		*dst = 0
		if !rows.Empty() {
			*dst = rows.At(0).Int64("n")
		}
		return nil
	}
	if err := count("SELECT COUNT(*) AS n FROM user_unit_dictionary WHERE user_id = $1;", &counters.UnitSpecies); err != nil {
		return counters, err
	}
	if err := count("SELECT COUNT(DISTINCT item_id) AS n FROM user_items WHERE user_id = $1;", &counters.ItemSpecies); err != nil {
		return counters, err
	}
	if err := count("SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1 AND favorite_flg <> 0;",
		&counters.FavouritedUnits); err != nil {
		return counters, err
	}
	// Band 14000, "Bought a Song from the Music House".
	if err := count("SELECT COUNT(*) AS n FROM user_sounds WHERE user_id = $1;", &counters.OwnedSounds); err != nil {
		return counters, err
	}

	// The Deliver register: the per-day rows for the cap, their sum for the lifetime totals.
	deliver, err := query("SELECT kind, SUM(amount) AS total,"+
		" SUM(CASE WHEN day = $1 THEN points ELSE 0 END) AS today"+
		" FROM user_achievement_deliver WHERE user_id = $2 GROUP BY kind;",
		DeliverToday(), uid)
	if err != nil {
		return counters, err
	}
	for _, row := range deliver.Rows() {
		total := row.Int64("total")
		counters.DeliverPointsToday[row.Int32("kind")] = row.Int64("today")
		switch row.Int32("kind") {
		case 4:
			counters.DeliveredZel = total
		case 5:
			counters.DeliveredKarma = total
		case 6:
			counters.DeliveredSpheres = total
		case 8:
			counters.DeliveredUnits = total
		}
	}

	cleared, err := query("SELECT mission_id FROM user_campaign_missions WHERE user_id = $1 AND state >= 2;", uid)
	if err != nil {
		return counters, err
	}
	for _, row := range cleared.Rows() {
		counters.ClearedMissions[row.String("mission_id")] = true
	}

	friends, err := query("SELECT COUNT(*) AS n, COALESCE(SUM(favorite <> 0), 0) AS fav"+
		" FROM user_friends WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !friends.Empty() {
		counters.FriendCount = friends.At(0).Int64("n")
		counters.FavouritedFriends = friends.At(0).Int64("fav")
	}

	facilities, err := query("SELECT facility_id, lv FROM user_town_facilities WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	for _, row := range facilities.Rows() {
		counters.FacilityLevel[row.Int32("facility_id")] = row.Int64("lv")
	}
	locations, err := query("SELECT location_id, lv FROM user_town_locations WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	for _, row := range locations.Rows() {
		counters.LocationLevel[row.Int32("location_id")] = row.Int64("lv")
	}

	// THE SQUAD COST: per-deck sum of the placed units, then the best deck.
	{
		unitCost := map[int32]int64{}
		for _, unit := range theCache().UnitMst() {
			if _, seen := unitCost[int32(unit.ID)]; !seen {
				unitCost[int32(unit.ID)] = int64(unit.Cost)
			}
		}
		costByDeck := map[int32]int64{}
		decks, err := query("SELECT d.deck_num AS deck_num, u.unit_id AS unit_id"+
			" FROM user_campaign_decks d"+
			" JOIN user_units u ON u.user_unit_id = d.user_unit_id AND u.user_id = d.user_id"+
			" WHERE d.user_id = $1 AND d.user_unit_id <> 0;", uid)
		if err != nil {
			return counters, err
		}
		for _, row := range decks.Rows() {
			if cost, ok := unitCost[row.Int32("unit_id")]; ok {
				costByDeck[row.Int32("deck_num")] += cost
			}
		}
		for _, cost := range costByDeck {
			counters.MaxSquadCost = max(counters.MaxSquadCost, cost)
		}
	}

	// GRAND QUEST AT 100%.
	if grand := theCache().GrandQuestPermits().Missions.Values(); len(grand) > 0 {
		var ids strings.Builder
		for _, id := range grand {
			if ids.Len() == 0 {
				ids.WriteString("'")
			} else {
				ids.WriteString(",'")
			}
			ids.WriteString(itoa(id) + "'")
		}
		rows, err := query("SELECT COUNT(*) AS n FROM user_campaign_missions"+
			" WHERE user_id = $1 AND attain_percent >= 100 AND mission_id IN ("+ids.String()+");", uid)
		if err != nil {
			return counters, err
		}
		if !rows.Empty() {
			counters.GrandQuestFullClears = rows.At(0).Int64("n")
		}
	}

	noContinue, err := query("SELECT mission_id FROM user_campaign_missions"+
		" WHERE user_id = $1 AND state >= 2 AND no_continue <> 0;", uid)
	if err != nil {
		return counters, err
	}
	for _, row := range noContinue.Rows() {
		counters.NoContinueMissions[row.String("mission_id")] = true
	}

	turns, err := query("SELECT mission_id, best_turns FROM user_campaign_missions"+
		" WHERE user_id = $1 AND state >= 2 AND best_turns > 0;", uid)
	if err != nil {
		return counters, err
	}
	for _, row := range turns.Rows() {
		counters.BestClearTurns[row.String("mission_id")] = row.Int64("best_turns")
	}

	arena, err := query("SELECT win_cnt, battle_cnt, max_atk_series_win, max_rank_id FROM user_arena WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !arena.Empty() {
		counters.ArenaWins = arena.At(0).Int64("win_cnt")
		counters.ArenaBattles = arena.At(0).Int64("battle_cnt")
		counters.ArenaBestStreak = arena.At(0).Int64("max_atk_series_win")
		counters.ArenaBestRank = arena.At(0).Int64("max_rank_id")
	}

	// THE SUMMONER: one row, like the block on the wire.
	summoner, err := query("SELECT sp, level, st_points_total, summon_limit, ability_info,"+
		" level1, level2, level3, level4, level5, level6"+
		" FROM user_summoner WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !summoner.Empty() {
		s := summoner.At(0)
		n := func(c string) int64 {
			if s.IsNull(c) {
				return 0
			}
			return s.Int64(c)
		}
		counters.SummonerLevel = n("level")
		counters.SummonerSkillPoints = n("sp")
		counters.SummonerTrainingPoints = n("st_points_total")
		counters.SummonerPedestals = n("summon_limit")
		for element := int32(1); element <= 6; element++ {
			counters.SummonerElementLevel[element] = n("level" + itoa(element))
		}
		packed := ""
		if !s.IsNull("ability_info") {
			packed = s.String("ability_info")
		}
		counters.SummonerParameterLevel = int64(len(SplitCsv(packed, ',')))
	}

	arm, err := query("SELECT COALESCE(MAX(lv), 0) AS best FROM user_summoner_arm_levels"+
		" WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !arm.Empty() {
		counters.SummonerBestArmLevel = arm.At(0).Int64("best")
	}

	ls, err := query("SELECT COALESCE(ls_spheres_created, 0) AS n FROM user_summoner"+
		" WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !ls.Empty() {
		counters.SummonerLsSpheres = ls.At(0).Int64("n")
	}

	best, err := query("SELECT b_crystal_max, h_crystal_max, spark_cnt_max"+
		" FROM user_team_archive WHERE user_id = $1;", uid)
	if err != nil {
		return counters, err
	}
	if !best.Empty() {
		counters.BestBattleCrystals = best.At(0).Int64("b_crystal_max")
		counters.BestHeartCrystals = best.At(0).Int64("h_crystal_max")
		counters.BestSparks = best.At(0).Int64("spark_cnt_max")
	}

	held, err := query("SELECT DISTINCT item_id FROM user_items WHERE user_id = $1 AND item_num > 0;", uid)
	if err != nil {
		return counters, err
	}
	for _, row := range held.Rows() {
		counters.HeldItems[row.Int64("item_id")] = true
	}

	// CRAFTED ITEMS: user_recipe_crafts counts RECIPES, the achievement names an ITEM; the
	// recipe's output links them.
	{
		type output struct{ item, perCraft int64 }
		recipeOutput := map[int32]output{}
		for _, recipe := range theCache().InitializeResp().Receipe {
			if _, seen := recipeOutput[int32(recipe.ID)]; !seen {
				recipeOutput[int32(recipe.ID)] = output{int64(recipe.ItemID), int64(max(int32(recipe.ItemCount), 1))}
			}
		}
		crafts, err := query("SELECT recipe_id, craft_count FROM user_recipe_crafts WHERE user_id = $1;", uid)
		if err != nil {
			return counters, err
		}
		for _, row := range crafts.Rows() {
			out, ok := recipeOutput[row.Int32("recipe_id")]
			if !ok {
				continue
			}
			counters.CraftedItems[out.item] += row.Int64("craft_count") * out.perCraft
		}
	}
	return counters, nil
}

// deliverProgressToday is detail::deliverProgressToday(subject, counters): the progress of a
// Dedicate screen row: the Merit Points its flow earned TODAY; false for any other row.
func deliverProgressToday(subject *packets.AchievementSubjectMst, counters *AchievementCounters) (int64, bool) {
	if int32(subject.Category) != KDeliverCategory {
		return 0, false
	}
	switch int32(subject.CondType) {
	case 4, 5, 6, 8:
		return counters.DeliverPointsToday[int32(subject.CondType)], true
	}
	return 0, false
}

// LoadAchievementSubjects is loadAchievementSubjects(database, identity, category,
// condType): the player's progress on the requested achievements, in catalogue order. 0 AND
// -1 MEAN "ALL" for both filters. Every matching achievement is reported, finished or not;
// only "claimed" is stored, the rest is recomputed. The daily challenges (category 2) come
// from their own table.
func LoadAchievementSubjects(ctx context.Context, database db.Database, identity gme.UserIdentity, category, condType int32) ([]packets.UserAchievementSubjectInfo, error) {
	counters, err := achievementCounters(ctx, database, identity)
	if err != nil {
		return nil, err
	}

	claimed, err := loadClaimedSubjects(ctx, database, identity)
	if err != nil {
		return nil, err
	}

	subjects := []packets.UserAchievementSubjectInfo{}
	table := theCache().AchievementSubjectMst()
	for i := range table {
		subject := &table[i]
		if category > 0 && int32(subject.Category) != category {
			continue
		}
		if condType > 0 && int32(subject.CondType) != condType {
			continue
		}
		if int32(subject.Category) == ChallengeCategory {
			continue
		}

		progress := subjectProgress(subject, &counters)
		target := subjectTarget(subject)
		received, found := claimed[itoa(int32(subject.ID))]
		paid := found && received != 0
		done := paid || (progress >= 0 && target > 0 && progress >= target)

		var row packets.UserAchievementSubjectInfo
		row.SubjectID = itoa(int32(subject.ID))
		if today, ok := deliverProgressToday(subject, &counters); ok {
			row.Progress = packets.I64Str(today)
		} else {
			row.Progress = packets.I64Str(max(progress, 0))
		}
		row.NeedCount = packets.I32Str(min(max(target, 0), math.MaxInt32))
		// 1 in progress, 2 finished; never 0 ("not accepted", a Start button).
		row.State = 1
		if done {
			row.State = 2
		}
		// 0 nothing to claim / 1 claimable / 2 claimed.
		switch {
		case paid:
			row.RewardReceived = 2
		case done:
			row.RewardReceived = 1
		}
		// Nothing is timed here: -1, the timer line is skipped.
		row.TimeLeft = -1
		subjects = append(subjects, row)
	}

	// The Challenges tab: mode 1, category 2, subcategory 0.
	if (category <= 0 || category == ChallengeCategory) && (condType <= 0 || condType == ChallengeCondType) {
		rows, err := LoadDailyChallengeRows(ctx, database, identity)
		if err != nil {
			return nil, err
		}
		subjects = append(subjects, rows...)
	}
	return subjects, nil
}

func loadClaimedSubjects(ctx context.Context, database db.Database, identity gme.UserIdentity) (map[string]int32, error) {
	claimed := map[string]int32{}
	rows, err := database.Exec(ctx,
		"SELECT subject_id, reward_received FROM user_achievement_subjects WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		claimed[row.String("subject_id")] = row.Int32("reward_received")
	}
	return claimed, nil
}

// DeliverKind is enum class DeliverKind: the Deliver flows (the request's cond_type).
type DeliverKind int32

const (
	DeliverZel    DeliverKind = 4
	DeliverKarma  DeliverKind = 5
	DeliverSphere DeliverKind = 6
	DeliverUnit   DeliverKind = 8
)

// IsDeliverKind is isDeliverKind(condType).
func IsDeliverKind(condType int32) bool {
	return condType == 4 || condType == 5 || condType == 6 || condType == 8
}

// SellAchievePointRate is sellAchievePointRate(): the global multiplier
// (GeneralEventMst type 19, first parameter), 1 without such a row.
func SellAchievePointRate() int32 {
	for _, ev := range theCache().UserInfoResp().GeneralEvent {
		if ev.EventType != 19 {
			continue
		}
		params := ev.Params
		if comma := strings.IndexByte(params, ','); comma >= 0 {
			params = params[:comma]
		}
		v, ok := stoi(params)
		if !ok {
			break
		}
		return max(v, 0)
	}
	return 1
}

// deliverRate is detail::deliverRate(rarity, gettingType): the rate row, nil if none.
func deliverRate(rarity, gettingType int32) *packets.AchievementDeliverRateMst {
	table := theCache().AchievementDeliverRateMst()
	for i := range table {
		if int32(table[i].Rarity) == rarity && int32(table[i].GettingType) == gettingType {
			return &table[i]
		}
	}
	return nil
}

// deliverBase is detail::deliverBase(row): base read by StrToInt (stops at the first
// non-digit).
func deliverBase(row *packets.AchievementDeliverRateMst) int32 {
	var digits []byte
	for i := 0; i < len(row.Base); i++ {
		c := row.Base[i]
		if util.IsDigit(c) || (c == '-' && len(digits) == 0) {
			digits = append(digits, c)
		} else {
			break
		}
	}
	if len(digits) == 0 || string(digits) == "-" {
		return 0
	}
	v, ok := stoi(string(digits))
	if !ok {
		return 0
	}
	return v
}

// deliverMultiplier is detail::deliverMultiplier(row): std::stof(multiplier), 0 if it
// throws.
func deliverMultiplier(row *packets.AchievementDeliverRateMst) float32 {
	v, ok := stof(row.Multiplier)
	if !ok {
		return 0
	}
	return v
}

// stof is std::stof (strtof on the longest decimal prefix); false when it throws.
// The hexadecimal, inf and nan forms of strtof are not carried over (absent from the
// tables).
func stof(s string) (float32, bool) {
	i := 0
	for i < len(s) && util.IsSpace(s[i]) {
		i++
	}
	start := i
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	mantissa := 0
	for i < len(s) && util.IsDigit(s[i]) {
		i++
		mantissa++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && util.IsDigit(s[i]) {
			i++
			mantissa++
		}
	}
	if mantissa == 0 {
		return 0, false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && util.IsDigit(s[j]) {
			for j < len(s) && util.IsDigit(s[j]) {
				j++
			}
			i = j
		}
	}
	v, err := strconv.ParseFloat(s[start:i], 32)
	if err != nil {
		return 0, false // ERANGE: std::out_of_range
	}
	return float32(v), true
}

// UnitDeliverPoints is unitDeliverPoints(unit, unitLevel): what a unit is worth
// (GameUtils::getSellAchievePoint): rate * (base + trunc(multiplier * level)). Without a
// rate row (rarity, getting_type), it is worth NOTHING.
func UnitDeliverPoints(unit *packets.UnitMst, unitLevel int32) int32 {
	row := deliverRate(int32(unit.Rarity), int32(unit.GettingType))
	if row == nil {
		return 0
	}
	scaled := float32(deliverMultiplier(row) * float32(unitLevel))
	points := deliverBase(row) + int32(scaled)
	return max(points, 0) * SellAchievePointRate()
}

// ItemDeliverPoints is itemDeliverPoints(item): what an item is worth: rate *
// trunc(multiplier + base), row found on (rarity, 5).
func ItemDeliverPoints(item *packets.ItemMst) int32 {
	const kItemGettingType int32 = 5
	row := deliverRate(int32(item.Rarity), kItemGettingType)
	if row == nil {
		return 0
	}
	sum := float32(deliverMultiplier(row) + float32(deliverBase(row)))
	return max(int32(sum), 0) * SellAchievePointRate()
}

// DeliverDailyCap is deliverDailyCap(condType): the daily points cap of a flow
// (DefineMst); spheres share the cap of items.
func DeliverDailyCap(condType int32) int32 {
	defines := &theCache().InitializeResp().Defines
	switch condType {
	case 4:
		return int32(defines.MaxAchievePointZelPerDay)
	case 5:
		return int32(defines.MaxAchievePointKarmaPerDay)
	case 6:
		return int32(defines.MaxAchievePointItemPerDay)
	case 8:
		return int32(defines.MaxAchievePointUnitPerDay)
	}
	return 0
}

// GrantAchievementReward is grantAchievementReward(database, identity, packed): pays the
// packed reward JQ23rIvk ("type:target:count:…") into the PRESENTS BOX, currencies
// included; an alternate artwork (type 15) is unlocked directly (E58). Empty: nothing, no
// error. True when a present was added.
func GrantAchievementReward(ctx context.Context, database db.Database, identity gme.UserIdentity, packed string) (bool, error) {
	if packed == "" {
		return false, nil
	}

	var typ int32
	var target string
	count := int32(1)
	for start, field := 0, 0; start <= len(packed) && field < 3; field++ {
		end := strings.IndexByte(packed[start:], ':')
		part := packed[start:]
		if end >= 0 {
			end += start
			part = packed[start:end]
		}
		switch field {
		case 0:
			if v, ok := stoi(part); ok {
				typ = v
			}
		case 1:
			target = part
		case 2:
			if v, ok := stoi(part); ok {
				count = max(v, 1)
			}
		}
		if end < 0 {
			break
		}
		start = end + 1
	}

	switch typ {
	case 3, 5, 6, 7, 8, 4, 11:
	case 15:
		// Intended deviation (E58): an alternate artwork ("15:<unit>:1:0:0", achievement
		// 99900011 "Strategy Zone Battle No. X2") is unlocked at once, like the Merit Shop's
		// AchievementTrade: the Presents box has no type 15. The C++ logged it and paid
		// nothing. The client learns it from the next unit dictionary (login, end of a
		// mission, summon).
		unit, ok := stoi(target)
		if !ok || unit <= 0 {
			logWarn("grantAchievementReward: bad alternate artwork \"" + packed + "\"; nothing unlocked")
			return false, nil
		}
		if _, err := gme.UnlockAltArt(ctx, database, identity.UserID, uint32(unit)); err != nil {
			return false, err
		}
		return false, nil
	default:
		logWarn("grantAchievementReward: unhandled reward type " + itoa(typ) +
			" in \"" + packed + "\"; nothing queued")
		return false, nil
	}

	// Currency presents carry no target id, like those of CampaignReceipt.
	isCurrency := typ == 3 || typ == 8 || typ == 11
	presentTarget := target
	if isCurrency {
		presentTarget = ""
	}
	var skill int32
	if typ == 6 {
		// "6:50792:1:1:0:1012800": the sixth field of an Elgif is its skill (#38).
		// Intended deviation (E40): only the Elgif, and only in the six-field form that the
		// client reads. The C++ read the last field of any unit: "6:30022:1:1:2" (Level Up
		// Campaign, level 5) gave Marksman Lario test skill 2.
		skill = gme.AchievementRewardSkill(packed)
	}
	if err := gme.AddUserPresent(ctx, database, identity, typ, presentTarget, count, 0, "", skill); err != nil {
		return false, err
	}
	return true, nil
}

// AchievementBadgeData is achievementBadgeData(database, identity): the achievements badge
// string (dUujjBBK of BadgeInfo): "category:subcategory:count" separated by ",", in
// (category, cond_type) order. Counts the achievements finished and NOT YET claimed;
// category 2 counts the claimable daily challenges. Empty: nothing to claim (a full
// replacement on the client side).
func AchievementBadgeData(ctx context.Context, database db.Database, identity gme.UserIdentity) (string, error) {
	counters, err := achievementCounters(ctx, database, identity)
	if err != nil {
		return "", err
	}
	claimed, err := loadClaimedSubjects(ctx, database, identity)
	if err != nil {
		return "", err
	}

	type badgeKey struct{ category, condType int32 }
	pending := map[badgeKey]int32{}
	var keys []badgeKey
	bump := func(k badgeKey, n int32) {
		if _, ok := pending[k]; !ok {
			keys = append(keys, k)
		}
		pending[k] += n
	}
	table := theCache().AchievementSubjectMst()
	for i := range table {
		subject := &table[i]
		if int32(subject.Category) == ChallengeCategory {
			continue // counted on their own table below
		}
		if received, ok := claimed[itoa(int32(subject.ID))]; ok && received != 0 {
			continue // already paid: must not keep the badge lit
		}
		progress := subjectProgress(subject, &counters)
		target := subjectTarget(subject)
		if progress < 0 || target <= 0 || progress < target {
			continue
		}
		bump(badgeKey{int32(subject.Category), int32(subject.CondType)}, 1)
	}
	challenges, err := DailyChallengesClaimable(ctx, database, identity)
	if err != nil {
		return "", err
	}
	if challenges > 0 {
		bump(badgeKey{ChallengeCategory, ChallengeCondType}, challenges)
	}

	util.Sort(keys, func(a, b badgeKey) bool {
		return a.category < b.category || (a.category == b.category && a.condType < b.condType)
	})
	var packed strings.Builder
	for _, k := range keys {
		if packed.Len() > 0 {
			packed.WriteByte(',')
		}
		packed.WriteString(itoa(k.category) + ":" + itoa(k.condType) + ":" + itoa(pending[k]))
	}
	return packed.String(), nil
}

// AchievementBadge is achievementBadge(database, identity): AchievementBadgeData as the
// optional block h23iRjGN for the battle ends that count daily challenges. nil (key omitted)
// when the count cannot be built: a badge must never cost a battle its result. A database
// error is returned (drogon has already rolled back the transaction).
func AchievementBadge(ctx context.Context, database db.Database, identity gme.UserIdentity) (*packets.BadgeAchievementCount, error) {
	data, err := func() (data string, err error) {
		defer db.Recover(&err)
		return AchievementBadgeData(ctx, database, identity)
	}()
	if err == nil {
		return &packets.BadgeAchievementCount{BadgeData: data}, nil
	}
	var dbErr *db.Error
	if errors.As(err, &dbErr) {
		return nil, err
	}
	logWarn("achievementBadge: left out of the reply for " + identity.UserID + " -- " + err.Error())
	return nil, nil
}

// WithCurrentBadge is withCurrentBadge(database, identity, stored): a battle-end response
// kept for resends (ArenaBattleEnd, RaidMissionEnd), with the CURRENT badges added as the
// last group; stored unchanged when the badge cannot be built or the body already has one.
func WithCurrentBadge(ctx context.Context, database db.Database, identity gme.UserIdentity, stored string) (string, error) {
	if len(stored) < 2 || stored[len(stored)-1] != '}' || strings.Contains(stored, "\"h23iRjGN\"") {
		return stored, nil
	}
	badge, err := AchievementBadge(ctx, database, identity)
	if err != nil {
		return "", err
	}
	if badge == nil {
		return stored, nil
	}
	block := string(packets.Marshal(badge))

	stored = stored[:len(stored)-1]
	if len(stored) > 1 {
		stored += ","
	}
	return stored + "\"h23iRjGN\":" + block + "}", nil
}

// AchievementComplete is achievementComplete(database, identity, subject): is the
// achievement's condition met? (for the handler that pays it).
func AchievementComplete(ctx context.Context, database db.Database, identity gme.UserIdentity, subject *packets.AchievementSubjectMst) (bool, error) {
	counters, err := achievementCounters(ctx, database, identity)
	if err != nil {
		return false, err
	}
	return subjectComplete(subject, &counters), nil
}

// subjectComplete reports the achievement's condition, validated against these counters.
func subjectComplete(subject *packets.AchievementSubjectMst, counters *AchievementCounters) bool {
	progress := subjectProgress(subject, counters)
	target := subjectTarget(subject)
	return progress >= 0 && target > 0 && progress >= target
}

// AchievementJudge is AchievementComplete for a whole list of achievements, with the
// player's counters read only once, at the first question.
//
// Review 127 (3-3): AchievementRewardReceive recomputed achievementCounters (about fifteen
// queries and a table built over the whole UnitMst) for each achievement of the list, inside
// its transaction, like the C++ (achievementComplete). The 873 ids of the catalogue held the
// single connection for more than two seconds, and the request can be replayed endlessly.
// A claim changes only one counter, the Merit Points it pays (band 7000): AddMeritPoints
// carries it over in memory, and the following achievements are validated as before.
type AchievementJudge struct {
	identity gme.UserIdentity
	counters *AchievementCounters
}

// NewAchievementJudge returns a judge for the claims of one request.
func NewAchievementJudge(identity gme.UserIdentity) *AchievementJudge {
	return &AchievementJudge{identity: identity}
}

// Complete is achievementComplete(database, identity, subject), on the counters read at the
// first question (in the caller's transaction).
func (j *AchievementJudge) Complete(ctx context.Context, database db.Database, subject *packets.AchievementSubjectMst) (bool, error) {
	if j.counters == nil {
		counters, err := achievementCounters(ctx, database, j.identity)
		if err != nil {
			return false, err
		}
		j.counters = &counters
	}
	return subjectComplete(subject, j.counters), nil
}

// AddMeritPoints records what the caller has just written to the balance for a paid
// achievement, "achieve_point = MIN(achieve_point + points, 999999), achieve_point_total +
// points". Without counters read yet, nothing: the first read will see the database.
func (j *AchievementJudge) AddMeritPoints(points int64) {
	if j.counters == nil {
		return
	}
	j.counters.MeritPoints = min(j.counters.MeritPoints+points, 999_999)
	j.counters.MeritEarned += points
}

// LoadAchievementTrades is loadAchievementTrades(database, identity): the player's
// purchases in the Merit shop as 9j3ALx8I rows: every offer of the catalogue, zeros
// included. VDKB0Y5h (state): countdown to the restock for a weekly offer, 0 (Time
// Expired) for a sold-out one-time offer, -1 otherwise.
func LoadAchievementTrades(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserAchievementTradeInfo, error) {
	type purchase struct {
		count  int32
		period int64
	}
	bought := map[string]purchase{}
	rows, err := database.Exec(ctx,
		"SELECT trade_id, count, period FROM user_achievement_trades WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		bought[row.String("trade_id")] = purchase{row.Int32("count"), row.Int64("period")}
	}

	now := gme.UnixNow()
	trades := []packets.UserAchievementTradeInfo{}
	shop := theCache().AchievementTradeMst()
	for i := range shop {
		offer := &shop[i]
		var row packets.UserAchievementTradeInfo
		row.TradeID = itoa(int32(offer.ID))
		// The count of a weekly offer from a past week is spent: it reads 0 until the next
		// purchase updates the row.
		if it, ok := bought[row.TradeID]; ok && it.period == MeritShop.PeriodOf(offer, now) {
			row.Count = packets.I32Str(it.count)
		}
		if MeritShop.RestocksWeekly(offer) {
			row.State = packets.I32Str(int32(MeritShop.SecondsToNextWeek(now)))
		} else if row.Count >= offer.LimitCount {
			row.State = 0
		} else {
			row.State = -1
		}
		trades = append(trades, row)
	}
	return trades, nil
}
