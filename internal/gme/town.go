package gme

// Port of gme/common/Town.hpp and Town.cpp: the town (harvest tiles, facility levels,
// synthesis recipes). The server pre-rolls the loot of a whole harvest period;
// TownUpdate only reports NUMBERS of taps.

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Town is the Town class (static methods).
var Town town

type town struct{}

// KHarvestPeriodSeconds is Town::kHarvestPeriodSeconds, a harvest period (3 h).
const KHarvestPeriodSeconds int64 = 3 * 60 * 60

// townNowSeconds is nowSeconds() of Town.cpp (system_clock).
func townNowSeconds() int64 { return systemSeconds() }

// townSplit is split(in, sep) of Town.cpp, empty pieces kept (CommonUtils::split of the
// client).
func townSplit(in string, sep byte) []string { return strings.Split(in, string(sep)) }

// townToInt is toInt(in, fallback = 0), std::stoi that returns fallback instead of throwing.
func townToInt(in string, fallback int32) int32 {
	v, err := util.Stoi(in)
	if err != nil {
		return fallback
	}
	return v
}

// baseLevel is baseLevel(rows, id), the lowest level of an id; 1 without a row.
func baseLevel(n int, at func(i int) (id, lv int32), id int32) int32 {
	best := int32(-1)
	for i := range n {
		rid, lv := at(i)
		if rid == id && (best < 0 || lv < best) {
			best = lv
		}
	}
	if best < 0 {
		return 1
	}
	return best
}

// dropChance is DropChance, a weighted entry of a tile's loot.
type dropChance struct {
	itemID int32
	rate   int32
}

// dropPool is dropPool(locationId, lv), the loot of a tile at a level: the union of the
// TownLocationLvMst rows up to that level (item_info is cumulative), zero-rate entries
// discarded.
func dropPool(locationID, lv int32) []dropChance {
	var pool []dropChance
	for _, row := range theCache().InitializeResp().TownLocationLv {
		if int32(row.ID) != locationID || int32(row.Lv) > lv {
			continue
		}
		for _, pair := range townSplit(row.ItemInfo, ',') {
			if pair == "" {
				continue
			}
			parts := townSplit(pair, ':')
			if len(parts) < 2 {
				continue
			}
			chance := dropChance{townToInt(parts[0], 0), townToInt(parts[1], 0)}
			if chance.itemID > 0 && chance.rate > 0 {
				pool = append(pool, chance)
			}
		}
	}
	return pool
}

// locationLevelRow is locationLevelRow(locationId, lv), the row of a tile's current level,
// nil without a row.
func locationLevelRow(locationID, lv int32) *packets.TownLocationLvMst {
	rows := theCache().InitializeResp().TownLocationLv
	for i := range rows {
		if int32(rows[i].ID) == locationID && int32(rows[i].Lv) == lv {
			return &rows[i]
		}
	}
	return nil
}

// rollTap is rollTap(level, pool), the loot of one tap in the client format
// "<itemId>:<zel>:<karma>". Item drawn by weight, with a "nothing" remainder of
// 100 - sum of rates; zel and karma independent (rate in percent, then uniform amount).
func rollTap(level *packets.TownLocationLvMst, pool []dropChance) string {
	itemID := int32(0)
	poolWeight := int32(0)
	for _, chance := range pool {
		poolWeight += chance.rate
	}
	if poolWeight > 0 {
		roll := int32(randomUInt(1, uint32(max(poolWeight, 100))))
		for _, chance := range pool {
			if roll <= chance.rate {
				itemID = chance.itemID
				break
			}
			roll -= chance.rate
		}
	}

	zel := int32(0)
	if level.ZelRate > 0 && int32(randomUInt(1, 100)) <= int32(level.ZelRate) {
		lo := min(int32(level.ZelStart), int32(level.ZelEnd))
		hi := max(int32(level.ZelStart), int32(level.ZelEnd))
		zel = int32(randomUInt(uint32(max(lo, 0)), uint32(max(hi, 0))))
	}

	karma := int32(0)
	if level.KarmaRate > 0 && int32(randomUInt(1, 100)) <= int32(level.KarmaRate) {
		lo := min(int32(level.KarmaStart), int32(level.KarmaEnd))
		hi := max(int32(level.KarmaStart), int32(level.KarmaEnd))
		karma = int32(randomUInt(uint32(max(lo, 0)), uint32(max(hi, 0))))
	}

	return itoa(itemID) + ":" + itoa(zel) + ":" + itoa(karma)
}

// rollDrops is rollDrops(locationId, lv, tapCnt, dropInfo); it rolls exactly *tapCnt
// entries at the current level. Without a level row, *tapCnt goes to 0.
func rollDrops(locationID, lv int32, tapCnt *int32, dropInfo *string) {
	*dropInfo = ""

	level := locationLevelRow(locationID, lv)
	if level == nil {
		Logger().Warn(fmt.Sprintf("Town: no TownLocationLvMst row for location %d lv %d; dropping its %d"+
			" remaining tap(s) -- the tile will go quiet until it re-rolls", locationID, lv, *tapCnt))
		*tapCnt = 0
		return
	}

	pool := dropPool(locationID, lv)
	var b strings.Builder
	for i := int32(0); i < *tapCnt; i++ {
		if i != 0 {
			b.WriteByte(',')
		}
		b.WriteString(rollTap(level, pool))
	}
	*dropInfo = b.String()
}

// rollPeriod is rollPeriod(locationId, lv, tapCnt, dropInfo), a whole period: a number of
// taps and its pre-rolled loot.
func rollPeriod(locationID, lv int32, tapCnt *int32, dropInfo *string) {
	*tapCnt = 0
	*dropInfo = ""

	level := locationLevelRow(locationID, lv)
	if level == nil {
		Logger().Warn(fmt.Sprintf("Town: no TownLocationLvMst row for location %d lv %d; tile will not sparkle",
			locationID, lv))
		return
	}

	lo := max(min(int32(level.TapCntStart), int32(level.TapCntEnd)), 0)
	hi := max(int32(level.TapCntStart), int32(level.TapCntEnd))
	if hi <= 0 {
		return
	}

	*tapCnt = int32(randomUInt(uint32(max(lo, 1)), uint32(hi)))
	rollDrops(locationID, lv, tapCnt, dropInfo)
}

// toChrono is toChrono(epochSeconds), a Unix instant in the client's datetime format.
func toChrono(epochSeconds int64) packets.Datetime { return packets.Datetime(epochSeconds * 1000) }

// FacilityBaseLevel is Town::facilityBaseLevel(facilityId), the lowest level of
// TownFacilityLvMst for the facility; 1 without a row.
func (town) FacilityBaseLevel(facilityID int32) int32 {
	rows := theCache().InitializeResp().TownFacilityLv
	return baseLevel(len(rows), func(i int) (int32, int32) { return int32(rows[i].ID), int32(rows[i].Lv) }, facilityID)
}

// LocationBaseLevel is Town::locationBaseLevel(locationId), the same for a tile.
func (town) LocationBaseLevel(locationID int32) int32 {
	rows := theCache().InitializeResp().TownLocationLv
	return baseLevel(len(rows), func(i int) (int32, int32) { return int32(rows[i].ID), int32(rows[i].Lv) }, locationID)
}

// IsUnlocked is Town::isUnlocked(needMissionId, clearedMissions): 0 is always open,
// otherwise the mission must be cleared.
func (town) IsUnlocked(needMissionID int32, clearedMissions *util.SortedSet[int32]) bool {
	return needMissionID == 0 || clearedMissions.Contains(needMissionID)
}

// FacilityState is Town::facilityState(database, identity), each facility (YRgx49WG); a
// level missing from the master is brought back to the base level and repaired.
func (town) FacilityState(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UserTownFacilityInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT facility_id, lv, karma FROM user_town_facilities WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}

	levels := theCache().InitializeResp().TownFacilityLv
	var repairSQL strings.Builder

	out := make([]packets.UserTownFacilityInfo, 0, rows.Len())
	for _, row := range rows.Rows() {
		facilityID := row.Int32("facility_id")
		lv := row.Int32("lv")

		known := slices.ContainsFunc(levels, func(l packets.TownFacilityLvMst) bool {
			return int32(l.ID) == facilityID && int32(l.Lv) == lv
		})
		if !known {
			base := Town.FacilityBaseLevel(facilityID)
			Logger().Warn(fmt.Sprintf("Town: facility %d stored at lv %d which has no TownFacilityLvMst row; repairing to lv %d",
				facilityID, lv, base))
			lv = base

			if repairSQL.Len() == 0 {
				repairSQL.WriteString("INSERT INTO user_town_facilities (user_id, facility_id, lv) VALUES ")
			} else {
				repairSQL.WriteString(",")
			}
			repairSQL.WriteString("('" + identity.UserID + "'," + itoa(facilityID) + "," + itoa(base) + ")")
		}

		out = append(out, packets.UserTownFacilityInfo{
			UserID:     identity.UserID,
			FacilityID: packets.I32Str(facilityID),
			Lv:         packets.I32Str(lv),
			Karma:      packets.I32Str(row.Int32("karma")),
		})
	}

	if repairSQL.Len() > 0 {
		if _, err := database.Exec(ctx,
			repairSQL.String()+" ON CONFLICT(user_id, facility_id) DO UPDATE SET lv=excluded.lv;"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// LocationState is Town::locationState(database, identity, clearedMissions, info, detail),
// each tile (yj46Q2xw and s8TCo2MS, same cardinality), with a new period rolled when the
// old one has expired, or the remaining loot removed after an upgrade. A locked tile has
// its row but stays empty.
func (town) LocationState(ctx context.Context, database db.Database, identity UserIdentity, clearedMissions util.SortedSet[int32],
	info *[]packets.UserTownLocationInfo, detail *[]packets.UserTownLocationDetail) error {
	rows, err := database.Exec(ctx,
		"SELECT location_id, lv, karma, period_start, tap_cnt, drop_info, period_lv"+
			" FROM user_town_locations WHERE user_id = $1 ORDER BY location_id;",
		identity.UserID)
	if err != nil {
		return err
	}

	now := townNowSeconds()

	// The tiles to reroll, in a single upsert with several VALUES.
	var refreshSQL strings.Builder

	for _, row := range rows.Rows() {
		locationID := row.Int32("location_id")
		lv := row.Int32("lv")

		tapCnt := row.Int32("tap_cnt")
		dropInfo := row.String("drop_info")
		periodStart := row.Int64("period_start")
		periodLv := row.Int32("period_lv")

		locations := theCache().InitializeResp().TownLocation
		found := slices.IndexFunc(locations, func(m packets.TownLocationMst) bool { return int32(m.ID) == locationID })

		unlocked := found >= 0 && Town.IsUnlocked(int32(locations[found].NeedMissionID), &clearedMissions)

		// New period once the old one has elapsed.
		expired := now-periodStart >= KHarvestPeriodSeconds

		// An upgrade during a period removes the REMAINING taps; the clock does not
		// move.
		levelChanged := !expired && lv != periodLv && tapCnt > 0

		if unlocked && (expired || levelChanged) {
			if expired {
				periodStart = now
				rollPeriod(locationID, lv, &tapCnt, &dropInfo)
			} else {
				rollDrops(locationID, lv, &tapCnt, &dropInfo)
				Logger().Info(fmt.Sprintf("Town: location %d re-rolled %d remaining tap(s) at its new level %d"+
					" (period was rolled at lv %d)", locationID, tapCnt, lv, periodLv))
			}

			if refreshSQL.Len() == 0 {
				refreshSQL.WriteString("INSERT INTO user_town_locations" +
					" (user_id, location_id, lv, karma, period_start, tap_cnt, drop_info, period_lv)" +
					" VALUES ")
			} else {
				refreshSQL.WriteString(",")
			}
			refreshSQL.WriteString("('" + identity.UserID + "'," + itoa(locationID) + "," +
				itoa(lv) + "," + itoa(row.Int32("karma")) + "," +
				itoa(periodStart) + "," + itoa(tapCnt) + ",'" +
				dropInfo + "'," + itoa(lv) + ")")
		} else if !unlocked {
			tapCnt = 0
			dropInfo = ""
		}

		*info = append(*info, packets.UserTownLocationInfo{
			UserID:     identity.UserID,
			LocationID: packets.I32Str(locationID),
			Lv:         packets.I32Str(lv),
			Karma:      packets.I32Str(row.Int32("karma")),
		})

		// Always emitted, locked or not: without a row, the tile disappears.
		*detail = append(*detail, packets.UserTownLocationDetail{
			UserID:       identity.UserID,
			LocationID:   packets.I32Str(locationID),
			StartDate:    toChrono(periodStart),
			TapCnt:       packets.I32Str(tapCnt),
			DropItemInfo: dropInfo,
		})
	}

	if refreshSQL.Len() > 0 {
		if _, err := database.Exec(ctx, refreshSQL.String()+
			" ON CONFLICT(user_id, location_id) DO UPDATE SET"+
			" period_start=excluded.period_start, tap_cnt=excluded.tap_cnt,"+
			" drop_info=excluded.drop_info, period_lv=excluded.period_lv;"); err != nil {
			return err
		}
	}
	return nil
}

// ApplyTaps is Town::applyTaps(database, identity, collectLog); it applies a TownUpdate
// report (0mRaAo39, "<locationId>:<tapCnt>,…"): consumes the pre-rolled entries
// [count - tap_cnt, count - tap_cnt + taps), credits items, zel and karma, and counts down
// the taps. Returns the accepted taps. The caller holds a transaction.
func (town) ApplyTaps(ctx context.Context, database db.Database, identity UserIdentity, collectLog string) (int64, error) {
	if collectLog == "" {
		return 0, nil
	}

	// locationId -> claimed taps.
	claimed := map[int32]int64{}
	for _, entry := range townSplit(collectLog, ',') {
		parts := townSplit(entry, ':')
		if len(parts) < 2 {
			continue
		}
		locationID := townToInt(parts[0], 0)
		taps := townToInt(parts[1], 0)
		if locationID > 0 && taps > 0 {
			claimed[locationID] += int64(taps)
		}
	}
	if len(claimed) == 0 {
		return 0, nil
	}

	rows, err := database.Exec(ctx,
		"SELECT location_id, tap_cnt, drop_info FROM user_town_locations WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return 0, err
	}

	itemGains := map[int32]int32{}
	var acceptedTaps, zelGain, karmaGain int64
	var tapSQL strings.Builder

	for _, row := range rows.Rows() {
		locationID := row.Int32("location_id")
		want, ok := claimed[locationID]
		if !ok {
			continue
		}

		remaining := row.Int32("tap_cnt")
		drops := townSplit(row.String("drop_info"), ',')
		taken := int32(min(want, int64(remaining)))
		if taken <= 0 {
			continue
		}

		acceptedTaps += int64(taken)

		// getCollectItemInfo reads the element `count - tap_cnt`.
		first := int32(len(drops)) - remaining
		for i := int32(0); i < taken; i++ {
			index := first + i
			if index < 0 || index >= int32(len(drops)) {
				continue
			}
			parts := townSplit(drops[index], ':')
			if len(parts) < 3 {
				continue
			}
			if itemID := townToInt(parts[0], 0); itemID > 0 {
				itemGains[itemID]++
			}
			zelGain += int64(townToInt(parts[1], 0))
			karmaGain += int64(townToInt(parts[2], 0))
		}

		if tapSQL.Len() == 0 {
			tapSQL.WriteString("INSERT INTO user_town_locations (user_id, location_id, tap_cnt) VALUES ")
		} else {
			tapSQL.WriteString(",")
		}
		tapSQL.WriteString("('" + identity.UserID + "'," + itoa(locationID) + "," + itoa(remaining-taken) + ")")

		Logger().Info(fmt.Sprintf("TownUpdate: location %d taps %d (%d remaining before)", locationID, taken, remaining))
	}

	// One query per resource rather than one per tap (std::map: sorted ids).
	if len(itemGains) > 0 {
		var itemSQL strings.Builder
		itemSQL.WriteString("INSERT INTO user_items (user_id, item_id, item_num) VALUES ")
		for i, itemID := range slices.Sorted(maps.Keys(itemGains)) {
			if i > 0 {
				itemSQL.WriteByte(',')
			}
			itemSQL.WriteString("('" + identity.UserID + "'," + itoa(itemID) + "," + itoa(itemGains[itemID]) + ")")
		}
		itemSQL.WriteString(" ON CONFLICT(user_id, item_id) DO UPDATE SET" +
			" item_num = item_num + excluded.item_num;")
		if _, err := database.Exec(ctx, itemSQL.String()); err != nil {
			return 0, err
		}
	}

	if zelGain > 0 || karmaGain > 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET zel = zel + $1, karma = karma + $2 WHERE id = $3;",
			zelGain, karmaGain, identity.UserID); err != nil {
			return 0, err
		}
	}

	if tapSQL.Len() > 0 {
		if _, err := database.Exec(ctx, tapSQL.String()+
			" ON CONFLICT(user_id, location_id) DO UPDATE SET tap_cnt=excluded.tap_cnt;"); err != nil {
			return 0, err
		}
	}
	return acceptedTaps, nil
}

// PermittedRecipes is Town::permittedRecipes(database, identity, clearedMissions), the
// recipes (51yQrDBR) that the facility levels unlock: the union of
// TownFacilityLvMst.release_receipe up to the current level, unlocked facilities only,
// recipes present in the master.
func (town) PermittedRecipes(ctx context.Context, database db.Database, identity UserIdentity, clearedMissions util.SortedSet[int32]) ([]packets.PermitReceipe, error) {
	ini := theCache().InitializeResp()

	rows, err := database.Exec(ctx,
		"SELECT facility_id, lv FROM user_town_facilities WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}

	var permitted util.SortedSet[int32]
	for _, row := range rows.Rows() {
		facilityID := row.Int32("facility_id")
		lv := row.Int32("lv")

		found := slices.IndexFunc(ini.TownFacility, func(m packets.TownFacilityMst) bool { return int32(m.ID) == facilityID })
		if found < 0 || !Town.IsUnlocked(int32(ini.TownFacility[found].NeedMissionID), &clearedMissions) {
			continue
		}

		// release_receipe lists what each level adds: everything at the current level or
		// below is unlocked.
		for _, level := range ini.TownFacilityLv {
			if int32(level.ID) != facilityID || int32(level.Lv) > lv {
				continue
			}
			for _, recipeID := range level.ReleaseReceipe {
				permitted.Insert(recipeID)
			}
		}
	}

	if permitted.Empty() {
		return []packets.PermitReceipe{}, nil
	}

	crafted := map[int32]int32{}
	craftRows, err := database.Exec(ctx,
		"SELECT recipe_id, craft_count FROM user_recipe_crafts WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range craftRows.Rows() {
		crafted[row.Int32("recipe_id")] = row.Int32("craft_count")
	}

	out := make([]packets.PermitReceipe, 0, permitted.Len())
	for _, recipeID := range permitted.Values() {
		// A recipe the master does not have would put an id that RecipeMstList cannot resolve.
		found := slices.IndexFunc(ini.Receipe, func(r packets.ReceipeMst) bool { return int32(r.ID) == recipeID })
		if found < 0 {
			continue
		}

		craftCount := crafted[recipeID]

		// -1: permanent (all shipped recipes end on 9999-12-31).
		availableSeconds := int32(-1)
		{
			end := int64(ini.Receipe[found].AvailabilityEnd) / 1000
			now := townNowSeconds()
			if end > 0 && end < now+math.MaxInt32 {
				availableSeconds = int32(max(end-now, 0))
			}
		}

		out = append(out, packets.PermitReceipe{
			RecipeID:         packets.I32Str(recipeID),
			CraftCount:       packets.I32Str(craftCount),
			AvailableSeconds: packets.I32Str(availableSeconds),
		})
	}
	return out, nil
}
