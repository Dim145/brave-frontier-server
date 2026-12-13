package mission

// Port of gme/common/PermitPlace.cpp: the PermitPlace snapshot (yXNM8kL3, Y73tHKS8,
// Y73mHKS8) that UserInfo, MissionEnd and the other responses graft into their JSON, and
// the story rules (storyLandUnlocked, storyMissionUnlocked, storyAreaOpenedBy).
// Taken from the provisional port of batch L1 (internal/gme/boot/l3_permit_place.go),
// reviewed against the C++.
//
// WHICH CHANNEL FOR A ROW: PermitPlaceInfoList holds three disjoint partitions, each
// permit response clears only its own (normal, special: area of type 1 or 3, ML: type
// 10). A row of a special area sent on yXNM8kL3 would never be removed: each row goes on
// the channel that can clear it. A row that belongs to no area (land, gate) stays on the
// normal channel.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

type permitChannel int

const (
	permitNormal permitChannel = iota
	permitSpecial
	permitML
)

func channelForArea(areaID int32) permitChannel {
	if areaID <= 0 {
		return permitNormal
	}
	for _, area := range theCache().AreaMst() {
		if int32(area.AreaID) != areaID {
			continue
		}
		if area.AreaType == 10 {
			return permitML
		}
		// isSpecial: (type | 2) == 3, i.e. 1 or 3.
		if int32(area.AreaType)|2 == 3 {
			return permitSpecial
		}
		return permitNormal
	}
	return permitNormal
}

func channelForDungeon(dungeonID int32) permitChannel {
	for _, dungeon := range theCache().DungeonMst() {
		if int32(dungeon.DungeonID) == dungeonID {
			return channelForArea(int32(dungeon.AreaID))
		}
	}
	return permitNormal
}

func channelForMission(missionID int32) permitChannel {
	for dungeonID, missions := range theCache().MissionsByDungeon().All() {
		for _, id := range missions {
			if id == missionID {
				return channelForDungeon(dungeonID)
			}
		}
	}
	return permitNormal
}

// channelForRow returns the channel of a row, by the key of its entity.
func channelForRow(key string, id int64) permitChannel {
	switch key {
	case "VjCY7rX4":
		return channelForArea(int32(id))
	case "MHx05sXt":
		return channelForDungeon(int32(id))
	case "j28VNcUW":
		return channelForMission(int32(id))
	}
	// Lands (9C64Qwe0) and gates (0Cq2AlXW): no area, no channel removes them.
	return permitNormal
}

// kSpecialIDFloor splits the ids: the story ones (Grand Gaia) are below it; Vortex,
// Frontier Gate, trials and other modes are numbered above.
const kSpecialIDFloor int32 = 100000

func parentAreaOf(parent *string) int32 {
	if parent == nil || *parent == "" {
		return 0
	}
	v, err := util.Stoi(*parent)
	if err != nil {
		return 0
	}
	return v
}

// servableVortexAreas returns the Vortex area tiles that lead somewhere. A leaf area
// keeps its tile if one of its dungeons is served some day; a category keeps it as long
// as one of its children does (a Vortex child by the same rule, any other child only if
// another collector allows it: elsewhere).
func servableVortexAreas(candidates, elsewhere *util.SortedSet[int32], servableDungeon func(int32) bool) *util.SortedSet[int32] {
	c := theCache()

	var withBattle util.SortedSet[int32]
	for _, dungeon := range c.DungeonMst() {
		if servableDungeon(int32(dungeon.DungeonID)) {
			withBattle.Insert(int32(dungeon.AreaID))
		}
	}

	children := map[int32][]int32{}
	for _, area := range c.AreaMst() {
		if parent := parentAreaOf(area.ParentAreaID); parent != 0 {
			children[parent] = append(children[parent], int32(area.AreaID))
		}
	}

	memo := map[int32]bool{}
	var keep func(areaID int32, depth int) bool
	keep = func(areaID int32, depth int) bool {
		if v, ok := memo[areaID]; ok {
			return v
		}
		result := withBattle.Contains(areaID)
		if kids, ok := children[areaID]; !result && ok && depth < 8 {
			for _, child := range kids {
				if elsewhere.Contains(child) || (candidates.Contains(child) && keep(child, depth+1)) {
					result = true
					break
				}
			}
		}
		memo[areaID] = result
		return result
	}

	out := &util.SortedSet[int32]{}
	for _, areaID := range candidates.Values() {
		if keep(areaID, 0) {
			out.Insert(areaID)
		}
	}
	return out
}

// StoryLandUnlocked is storyLandUnlocked(landId, cleared): the Lizeria gate (land 4:
// 666 AND 20067).
func StoryLandUnlocked(landID int32, cleared *util.SortedSet[int32]) bool {
	return landID != 4 || (cleared.Contains(666) && cleared.Contains(20067))
}

// StoryMissionUnlocked is storyMissionUnlocked(missionId, cleared): can a story mission
// start: the same "all" rules that the map applies to its dungeon, its area and its own
// prerequisites. Special modes always pass.
func StoryMissionUnlocked(missionID int32, cleared *util.SortedSet[int32]) bool {
	if missionID <= 0 || missionID >= kSpecialIDFloor {
		return true
	}
	allOf := func(list []int32) bool {
		for _, need := range list {
			if need != 0 && !cleared.Contains(need) {
				return false
			}
		}
		return true
	}
	c := theCache()
	for dungeonID, missions := range c.MissionsByDungeon().All() {
		at := -1
		for i, id := range missions {
			if id == missionID {
				at = i
				break
			}
		}
		if at < 0 {
			continue
		}
		for _, dungeon := range c.DungeonMst() {
			if int32(dungeon.DungeonID) != dungeonID {
				continue
			}
			if !StoryLandUnlocked(int32(dungeon.LandID), cleared) || !allOf(dungeon.NeedMissionID) {
				return false
			}
			for _, area := range c.AreaMst() {
				if area.AreaID == dungeon.AreaID {
					if !allOf(area.NeedMissionID) {
						return false
					}
					break
				}
			}
			break
		}
		if at != 0 {
			if need, ok := c.MissionNeeds().Get(missionID); ok && !allOf(need) {
				return false
			}
		}
		return true
	}
	return true
}

// StoryAreaOpenedBy is storyAreaOpenedBy(missionId, cleared): is clearing this mission
// what opened a story area? cleared must already contain it.
func StoryAreaOpenedBy(missionID int32, cleared *util.SortedSet[int32]) bool {
	if missionID <= 0 || missionID >= kSpecialIDFloor || !cleared.Contains(missionID) {
		return false
	}
	for _, area := range theCache().AreaMst() {
		if area.AreaID <= 0 || int32(area.AreaID) >= kSpecialIDFloor {
			continue
		}
		needs := area.NeedMissionID
		found := false
		for _, need := range needs {
			if need == missionID {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if !StoryLandUnlocked(int32(area.LandID), cleared) {
			continue
		}
		all := true
		for _, need := range needs {
			if need != 0 && !cleared.Contains(need) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// permitBuckets is Buckets, the three partitions, each filling the channel that can
// clear it.
type permitBuckets struct {
	normal, special, ml strings.Builder
}

func (b *permitBuckets) raw(channel permitChannel, row string) {
	out := &b.normal
	switch channel {
	case permitSpecial:
		out = &b.special
	case permitML:
		out = &b.ml
	}
	if out.Len() > 0 {
		out.WriteByte(',')
	}
	out.WriteString(row)
}

func (b *permitBuckets) add(key string, id int64) {
	b.raw(channelForRow(key, id), `{"`+key+`":"`+itoa(id)+`"}`)
}

// permitBase is kPermitBase, the static part computed on the first request.
type permitBase struct {
	normal, special, ml string
}

var (
	permitBaseMu     sync.Mutex
	permitBaseOwner  *cache.ServerCache
	permitBaseFixes  bool  // gme.LockFixes() when the base was built (E27)
	permitBaseHunter int32 // the Frontier Hunter event of the base (rotation, extension X30)
	permitBaseVal    *permitBase
)

// gatedGate is a gate of the 1..100 loop that gate_mst makes wait for a mission.
type gatedGate struct {
	gate, need int32
}

// gatedGates is an intended deviation (E27): the gates of gate_mst that the C++ 1..100
// loop permits to everyone although they have a required mission (need_mission_id ≠ 0;
// today gate 2, Ishgria, mission 1577 "Facing the Sealed God"), in gate_mst order, each
// once. The client never reads need_mission_id (GateMst::getNeedMissionID has no
// caller): it opens the world selection as soon as two gates are permitted
// (GateMstList::getActiveCountNormal) and shows only the permitted gates
// (GateScene::setList). A gate outside 1..100 is permitted to no one: it is not
// concerned.
func gatedGates(c *cache.ServerCache) []gatedGate {
	var out []gatedGate
	seen := map[int32]bool{}
	for _, gate := range c.GateMst() {
		id, need := int32(gate.GateID), int32(gate.NeedMissionID)
		if need == 0 || id < 1 || id > 100 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, gatedGate{gate: id, need: need})
	}
	return out
}

func archived(id int32) bool { return archive.MissionArchiverInstance().Archived(uint32(id)) }

// missionsServable returns the archive guard (a dungeon is served only if one of its
// missions has a battle).
func missionsServable(c *cache.ServerCache) func(int32) bool {
	return func(dungeonID int32) bool {
		missions, ok := c.MissionsByDungeon().Get(dungeonID)
		if !ok {
			return false
		}
		for _, id := range missions {
			if archived(id) {
				return true
			}
		}
		return false
	}
}

// getPermitBase is the C++ static kPermitBase (built once, rebuilt only if the installed
// cache changes, or BF_LOCK_FIXES: tests). fixes: intended deviation (E27), the gates
// with a required mission leave the base (BuildPermitPlace adds them).
func getPermitBase(fixes bool, hunter int32) *permitBase {
	c := theCache()
	permitBaseMu.Lock()
	defer permitBaseMu.Unlock()
	if permitBaseVal != nil && permitBaseOwner == c && permitBaseFixes == fixes && permitBaseHunter == hunter {
		return permitBaseVal
	}

	var s permitBuckets
	s.normal.Grow(32000)
	s.special.Grow(32000)
	add := func(key string, ids ...int32) {
		for _, id := range ids {
			s.add(key, int64(id))
		}
	}

	// Intended deviation (E27): a gate with a required mission is not in the base.
	held := map[int32]bool{}
	if fixes {
		for _, g := range gatedGates(c) {
			held[g.gate] = true
		}
	}
	for i := int32(1); i <= 100; i++ {
		if held[i] {
			continue
		}
		add("0Cq2AlXW", i) // gates, including 99 (Vortex)
	}

	fg := c.FrontierGatePermits()
	add("9C64Qwe0", fg.Lands.Values()...)
	add("VjCY7rX4", fg.Areas.Values()...)
	add("MHx05sXt", fg.Dungeons.Values()...)
	add("j28VNcUW", fg.Missions.Values()...)

	// Grand Quest: without its dungeon, the mode's icon does not appear.
	gq := c.GrandQuestPermits()
	add("9C64Qwe0", gq.Lands.Values()...)
	add("VjCY7rX4", gq.Areas.Values()...)
	add("MHx05sXt", gq.Dungeons.Values()...)
	add("j28VNcUW", gq.Missions.Values()...)

	// Frontier Hunter: its DUNGEON row is built per request (countdown).
	fh := c.ChallengePermitsFor(hunter) // the week's event with a rotation (extension X30)
	add("9C64Qwe0", fh.Lands.Values()...)
	add("VjCY7rX4", fh.Areas.Values()...)
	add("j28VNcUW", fh.Missions.Values()...)

	// Trial of the Gods: never a tile whose battle does not exist; the Lab missions open
	// in order, per request.
	tr := c.TrialPermits()
	add("9C64Qwe0", tr.Lands.Values()...)
	add("VjCY7rX4", tr.Areas.Values()...)
	add("MHx05sXt", tr.Dungeons.Values()...)
	for _, id := range tr.Missions.Values() {
		if archived(id) && !IsResearchLabMission(id) {
			add("j28VNcUW", id)
		}
	}

	// THE TRAINING GROUNDS: their mission only (dungeon_type 6).
	for _, dungeon := range c.DungeonMst() {
		if dungeon.DungeonType != 6 {
			continue
		}
		missions, ok := c.MissionsByDungeon().Get(int32(dungeon.DungeonID))
		if !ok {
			continue
		}
		for _, id := range missions {
			if archived(id) {
				add("j28VNcUW", id)
			}
		}
	}

	// THE VORTEX, SAME ARCHIVE GUARD: a mission tile only if its battle exists, a dungeon
	// only if one of its missions has one.
	vx := c.VortexPermits()
	servable := missionsServable(c)

	var elsewhere util.SortedSet[int32]
	for _, other := range []*cache.TopologyPermits{fg, gq, fh, tr} {
		for _, id := range other.Areas.Values() {
			elsewhere.Insert(id)
		}
	}
	areas := servableVortexAreas(&vx.Areas, &elsewhere, servable)
	logInfo("PermitPlace: Vortex — " + itoa(areas.Len()) + " of " + itoa(vx.Areas.Len()) +
		" area tile(s) lead to a mission with an authored battle")
	add("9C64Qwe0", vx.Lands.Values()...)
	add("VjCY7rX4", areas.Values()...)
	for _, id := range vx.Dungeons.Values() {
		if servable(id) {
			add("MHx05sXt", id)
		}
	}
	for _, id := range vx.Missions.Values() {
		if archived(id) {
			add("j28VNcUW", id)
		}
	}

	permitBaseVal = &permitBase{normal: s.normal.String(), special: s.special.String(), ml: s.ml.String()}
	permitBaseOwner = c
	permitBaseFixes = fixes
	permitBaseHunter = hunter
	return permitBaseVal
}

// BuildPermitPlace is buildPermitPlace(db, identity): the complete PermitPlace slice
// according to progress, the day of the week and the key windows. Pass the held
// transaction when the call happens during a write (a single connection).
func BuildPermitPlace(ctx context.Context, database db.Database, identity gme.UserIdentity) (string, error) {
	// Grand Gaia progress (ids below kSpecialIDFloor); the special modes have their own
	// collectors.
	var clearedMissions util.SortedSet[int32]
	done, err := gme.GetClearedMissions(ctx, database, identity)
	if err != nil {
		return "", err
	}
	for _, mission := range done {
		clearedMissions.Insert(int32(mission.MissionID))
	}
	// A Sandbox account has all gates open.
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, identity.UserID)
	if err != nil {
		return "", err
	}

	c := theCache()
	fixes := gme.LockFixes() // BF_LOCK_FIXES, read once for the whole response
	// The Frontier Hunter event of the week: the one in service, or the rotation's (X30).
	hunter := c.ChallengeForWeek(gme.GameWeekAt(int64(gme.GameClock.NowSeconds())))
	base := getPermitBase(fixes, hunter)

	now := gme.UnixNow()
	local := time.Unix(now, 0).In(gme.LocalZone())
	weekdayIndex := (int(local.Weekday()) + 6) % 7

	days := []*cache.TopologyPermits{c.VortexDayPermits(weekdayIndex)}
	if sandboxed {
		days = days[:0]
		for day := 0; day < 7; day++ {
			days = append(days, c.VortexDayPermits(day))
		}
	}

	var buckets permitBuckets
	buckets.normal.WriteString(base.normal)
	buckets.special.WriteString(base.special)
	buckets.ml.WriteString(base.ml)

	cleared := gme.Sandbox.ForGates(&clearedMissions, sandboxed)
	needs := c.MissionNeeds()

	// Intended deviation (E27): a gate with a required mission (Ishgria: 1577), only once
	// its mission is cleared; a Sandbox account has them all (cleared then holds
	// mission_mst). Before that, the client counts only one permitted gate: Quests opens
	// the Grand Gaia map.
	if fixes {
		for _, g := range gatedGates(c) {
			if cleared.Contains(g.need) {
				buckets.add("0Cq2AlXW", int64(g.gate))
			}
		}
	}

	// STORY PREREQUISITES ARE "ALL" (#30).
	satisfiedAll := func(list []int32) bool {
		for _, need := range list {
			if need != 0 && !cleared.Contains(need) {
				return false
			}
		}
		return true
	}

	// Special modes keep their rule: one listed prerequisite is enough.
	satisfied := func(list []int32) bool {
		if len(list) == 0 {
			return true
		}
		anyReal := false
		for _, need := range list {
			if need == 0 {
				return true // 0 = no prerequisite
			}
			anyReal = true
			if cleared.Contains(need) {
				return true
			}
		}
		return !anyReal
	}

	gatedAreas, gatedDungeons, gatedMissions, unarchivedMissions := 0, 0, 0, 0

	var permittedLands util.SortedSet[int32]

	for _, area := range c.AreaMst() {
		if area.AreaID <= 0 || int32(area.AreaID) >= kSpecialIDFloor {
			continue
		}
		if !StoryLandUnlocked(int32(area.LandID), cleared) {
			continue
		}
		if !satisfiedAll(area.NeedMissionID) {
			continue
		}
		buckets.add("VjCY7rX4", int64(area.AreaID))
		gatedAreas++
		if area.LandID > 0 {
			permittedLands.Insert(int32(area.LandID))
		}
	}

	for _, landID := range permittedLands.Values() {
		buckets.add("9C64Qwe0", int64(landID))
	}

	for _, dungeon := range c.DungeonMst() {
		if dungeon.DungeonID <= 0 || int32(dungeon.DungeonID) >= kSpecialIDFloor {
			continue
		}
		if !StoryLandUnlocked(int32(dungeon.LandID), cleared) {
			continue
		}
		if !satisfiedAll(dungeon.NeedMissionID) {
			continue
		}
		buckets.add("MHx05sXt", int64(dungeon.DungeonID))
		gatedDungeons++

		missions, ok := c.MissionsByDungeon().Get(int32(dungeon.DungeonID))
		if !ok {
			continue
		}

		// The first mission stays available as soon as its dungeon opens.
		entryMission := int32(0)
		if len(missions) > 0 {
			entryMission = missions[0]
		}

		for _, missionID := range missions {
			if missionID <= 0 || missionID >= kSpecialIDFloor {
				continue
			}
			// NEVER A TILE WE DO NOT KNOW HOW TO SERVE (missions without archive).
			if !archived(missionID) {
				unarchivedMissions++
				continue
			}
			if missionID != entryMission {
				if need, ok := needs.Get(missionID); ok && !satisfiedAll(need) {
					continue
				}
			}
			buckets.add("j28VNcUW", int64(missionID))
			gatedMissions++
		}
	}

	landList := ""
	for _, landID := range permittedLands.Values() {
		if landList != "" {
			landList += ","
		}
		landList += itoa(landID)
	}

	// THE LAB OPENS IN ORDER.
	labMissions := 0
	for _, missionID := range ResearchLabMissions().Values() {
		if !archived(missionID) || !ResearchLabUnlocked(missionID, cleared) {
			continue
		}
		buckets.add("j28VNcUW", int64(missionID))
		labMissions++
	}
	logInfo("PermitPlace: Research Lab — permitting " + itoa(labMissions) + " trial(s)")

	logInfo("PermitPlace: progression gate — " + itoa(cleared.Len()) +
		" mission(s) cleared, permitting " + itoa(gatedAreas) + " area(s), " +
		itoa(gatedDungeons) + " dungeon(s), " + itoa(gatedMissions) + " mission(s)" +
		", land(s) [" + landList + "]" +
		"; withheld " + itoa(unarchivedMissions) +
		" mission(s) with no archive record")

	// The same archive guard for the rotating half of the list.
	servable := missionsServable(c)

	// A dungeon spanning several days (Sandbox lists them all) goes out only once.
	var dayDungeons, dayMissions util.SortedSet[int32]
	for _, today := range days {
		for _, id := range today.Dungeons.Values() {
			if servable(id) && dayDungeons.Insert(id) {
				buckets.add("MHx05sXt", int64(id))
			}
		}
		for _, id := range today.Missions.Values() {
			if archived(id) && dayMissions.Insert(id) {
				buckets.add("j28VNcUW", int64(id))
			}
		}
	}

	gatedVortex := 0
	permitGated := func(permits *cache.TopologyPermits) {
		for missionID, need := range permits.GatedMissions.All() {
			if !satisfied(need) || !archived(missionID) || !dayMissions.Insert(missionID) {
				continue
			}
			buckets.add("j28VNcUW", int64(missionID))
			gatedVortex++
		}
		for dungeonID, missions := range permits.GatedDungeons.All() {
			open := false
			for _, id := range missions {
				need, ok := permits.GatedMissions.Get(id)
				if ok && satisfied(need) && archived(id) {
					open = true
					break
				}
			}
			if open && dayDungeons.Insert(dungeonID) {
				buckets.add("MHx05sXt", int64(dungeonID))
			}
		}
	}
	permitGated(c.VortexPermits())
	for _, today := range days {
		permitGated(today)
	}

	nowEpoch := now

	// THE CHALLENGE DUNGEON NEEDS A COUNTDOWN (otherwise "No events currently being
	// held."): the window announced for the active event, until 2038.
	{
		const kAdvertisedChallengeEnd int64 = 2145916800 // 2038-01-01
		left := kAdvertisedChallengeEnd - now
		period := challengePeriod(now)
		for _, id := range c.ChallengePermitsFor(hunter).Dungeons.Values() {
			buckets.raw(channelForDungeon(id), challengeRow(id, left, period))
		}
	}

	// Each parade rebuilt from the stored state, expired windows included.
	keyTierMissions := 0
	for _, key := range c.DungeonKeyMst() {
		st, err := database.Exec(ctx,
			"SELECT active_tier, active_until FROM user_dungeon_keys"+
				" WHERE user_id = $1 AND dungeon_key_id = $2;",
			identity.UserID, int32(key.ID))
		if err != nil {
			return "", err
		}
		if st.Len() == 0 {
			continue
		}

		tier := st.At(0).Int32("active_tier")
		until := st.At(0).Int64("active_until")
		live := tier > 0 && nowEpoch < until

		// A parade is ENTERABLE with or without a window; the countdown says "open",
		// its absence opens the key prompt.
		paradeRow := `{"MHx05sXt":"` + itoa(int32(key.DungeonID)) + `","C1vG0iKh":"1"`
		if live {
			paradeRow += `,"qY49LBjw":"` + itoa(until-nowEpoch) + `"`
		}
		paradeRow += "}"
		buckets.raw(channelForDungeon(int32(key.DungeonID)), paradeRow)

		if !live {
			continue // never bought, or window expired
		}

		for _, rung := range gme.ParseUsagePatternTiers(key.UsagePattern) {
			if rung.KeysRequired != tier {
				continue
			}
			for _, missionID := range rung.MissionIDs {
				buckets.add("j28VNcUW", int64(missionID))
				keyTierMissions++
			}
		}
	}
	if keyTierMissions != 0 {
		logInfo("PermitPlace: parade tier — permitting " + itoa(keyTierMissions) +
			" mission(s) from active dungeon keys")
	}

	logInfo("PermitPlace: Vortex tier gate — permitting " + itoa(gatedVortex) + " gated mission(s)")

	normal, special, ml := buckets.normal.String(), buckets.special.String(), buckets.ml.String()

	// FORGE RULES (rules.json): what a calendar closes or an unlock still holds
	// leaves the map, after every addition.
	forgeRules := forge.Rules()
	if forgeRules.HidesTiles() {
		hidden := forgeRules.HiddenFor(cleared, gme.UnixNow())
		if !hidden.Empty() {
			for _, rows := range []*string{&normal, &special, &ml} {
				forge.DropHiddenPermitRows(rows, &hidden)
			}
			logInfo("PermitPlace: Forge rules hide " + itoa(hidden.Areas.Len()) + " area(s), " +
				itoa(hidden.Dungeons.Len()) + " dungeon(s), " + itoa(hidden.Missions.Len()) + " mission(s)")
		}
	}

	// Intended deviation (E52): the Vortex dungeons that will close show their time left
	// (permit_countdown.go). BF_VORTEX_COUNTDOWN=false: the C++ rows.
	if gme.VortexCountdown() {
		closes := vortexCloses(c, forgeRules, now, local, weekdayIndex, sandboxed)
		counted := 0
		for _, rows := range []*string{&normal, &special, &ml} {
			counted += addCountdowns(rows, closes, now)
		}
		logInfo("PermitPlace: Vortex countdown on " + itoa(counted) + " dungeon row(s)")
		// Intended deviation (E57): the dungeons that never close and whose banner has an
		// empty time frame get the period text "∞", which the client mod writes in it.
		if plates := c.VortexEmptyPlates(); plates != nil {
			marked := 0
			for _, rows := range []*string{&normal, &special, &ml} {
				marked += addNoLimit(rows, plates)
			}
			logInfo("PermitPlace: no time limit on " + itoa(marked) + " dungeon row(s)")
		}
	}

	logInfo("PermitPlace: channels — " + itoa(strings.Count(normal, "{")) +
		" normal row(s), " + itoa(strings.Count(special, "{")) +
		" special, " + itoa(strings.Count(ml, "{")) + " ML")

	// The three keys, always: an empty array never reaches readParam, so a partition
	// without rows is simply not cleared.
	var out strings.Builder
	out.Grow(len(normal) + len(special) + len(ml) + 64)
	out.WriteString(`"yXNM8kL3":[`)
	out.WriteString(normal)
	out.WriteString("]")
	out.WriteString(`,"Y73tHKS8":[`)
	out.WriteString(special)
	out.WriteString("]")
	out.WriteString(`,"Y73mHKS8":[`)
	out.WriteString(ml)
	out.WriteString("]")
	return out.String(), nil
}

// InjectPermitPlace is injectPermitPlace(body, permit): replaces the generated empty
// array with the snapshot. The serializer's two other empty keys (SP, ML) are removed
// first: the snapshot carries its own. An unexpected shape is an error
// (std::runtime_error), so that an empty replacement never locks the map.
func InjectPermitPlace(body *string, permit string) error {
	const (
		normalEmpty  = `"yXNM8kL3":[]`
		specialEmpty = `,"Y73tHKS8":[]`
		mlEmpty      = `,"Y73mHKS8":[]`
	)

	if !strings.HasPrefix(permit, `"yXNM8kL3":[`) || !strings.HasSuffix(permit, "]") {
		return &util.Exception{Type: util.RuntimeError, What: "Invalid PermitPlace snapshot"}
	}

	for _, placeholder := range []string{specialEmpty, mlEmpty} {
		if at := strings.Index(*body, placeholder); at >= 0 {
			*body = (*body)[:at] + (*body)[at+len(placeholder):]
		}
	}

	pos := strings.Index(*body, normalEmpty)
	if pos < 0 || strings.Contains((*body)[pos+len(normalEmpty):], normalEmpty) {
		return &util.Exception{Type: util.RuntimeError, What: "Invalid PermitPlace response placeholder"}
	}
	*body = (*body)[:pos] + permit + (*body)[pos+len(normalEmpty):]
	return nil
}

// challengePeriod is the period text of the challenge dungeon's row, as JSON, or "".
//
// Intended deviation E56: the Vortex tile of the Frontier Hunter event writes "Event Period"
// and this text (s2gM3deu, PermitPlaceInfo::setPeriodText); the C++ sent none, so the tile
// showed the words alone. The event's period is the game week, as the lobby says
// (gme.GameWeekTerm). Under BF_VORTEX_COUNTDOWN, like the Vortex countdown (E52).
func challengePeriod(now int64) string {
	if !gme.VortexCountdown() {
		return ""
	}
	b, err := json.Marshal(gme.GameWeekTerm(gme.GameWeekAt(now)))
	if err != nil {
		return ""
	}
	return string(b)
}

// challengeRow is the PermitPlace row of a challenge dungeon: its countdown when left > 0,
// and its period text (challengePeriod) when there is one.
func challengeRow(id int32, left int64, period string) string {
	row := `{"MHx05sXt":"` + itoa(id) + `","C1vG0iKh":"1"`
	if left > 0 {
		row += `,"qY49LBjw":"` + itoa(left) + `"`
	}
	if period != "" {
		row += `,"s2gM3deu":` + period
	}
	return row + "}"
}
