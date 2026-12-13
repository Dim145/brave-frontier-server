package forge

// Port of forge/Rules.hpp and Rules.cpp: the rules of <balance_root>/server/
// rules.json (squads, unlocks, time windows) and the snapshot's queries. Reading,
// checking and reloading: rules_load.go.
//
// Each query is a pure function of the snapshot, of the player's cleared missions and
// of the time: the handlers lock nothing.

import (
	"strconv"
	"strings"
	"time"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// HelperRule is forge::HelperRule.
type HelperRule uint8

const (
	HelperAny         HelperRule = iota
	HelperNone                   // no helper
	HelperOwnUnits               // only one of the player's units (MYUNIT cards)
	HelperFriendsOnly            // only a helper from the friend list
)

// Targets is what a rule names, as written (ids from mission_mst, dungeon_mst, area_mst
// and summon gates).
type Targets struct {
	Missions []int32
	Dungeons []int32
	Areas    []int32
	Gates    []int32
}

// SquadRule is forge::SquadRule.
type SquadRule struct {
	ID             string
	Targets        Targets
	Elements       []int32 // allowed elements, file order; empty = all
	OneElement     bool
	MaxCost        int32 // 0 = no limit (helper not counted)
	MaxUnits       int32 // 0 = no limit (helper not counted)
	Banned         util.SortedSet[int32]
	Required       []int32
	RequiredLines  []util.SortedSet[int32] // the whole evolution line of each required unit
	Helper         HelperRule
	HelperElements []int32 // empty = all
	Message        string
	Missions       util.SortedSet[int32] // expanded: each quest the rule covers
}

// UnlockRule is forge::UnlockRule.
type UnlockRule struct {
	ID       string
	Targets  Targets
	Needs    []int32
	NeedsAll bool
	Message  string
	Missions util.SortedSet[int32] // expanded quests
	Dungeons util.SortedSet[int32] // expanded dungeons (named ones, and those of the named areas)
}

// WeeklySpan is a weekly slot in minutes since Monday 00:00 UTC; From > To wraps over
// Sunday.
type WeeklySpan struct {
	From int32
	To   int32
}

// ScheduleRule is forge::ScheduleRule.
type ScheduleRule struct {
	ID      string
	Targets Targets
	Open    *int64 // inclusive, Unix seconds
	Close   *int64 // exclusive
	Weekly  []WeeklySpan
	// Calendar spans, local time (extension X33, rules_calendar.go).
	Daily   []DailySpan
	Monthly []MonthlySpan
	Yearly  []YearlySpan
	// Rotation: the entry is an item of a rotation (extension X34, rules_rotation.go).
	Rotation *RotationSlot
	Message  string
}

// Refusal says why a start or a pull is rejected, the rule id (for the log) and the
// message to the player.
type Refusal struct {
	Rule    string
	Message string
}

// Hidden is what the permit lists must not show now.
type Hidden struct {
	Missions util.SortedSet[int32]
	Dungeons util.SortedSet[int32]
	Areas    util.SortedSet[int32]
}

// Empty is Hidden::empty().
func (h *Hidden) Empty() bool { return h.Missions.Empty() && h.Dungeons.Empty() && h.Areas.Empty() }

// UnitFacts is a unit as the squad rules read it (unit_mst, balance overlay applied).
type UnitFacts struct {
	Element int32
	Cost    int32
	Name    string
	Rarity  int32 // 1-7, 8 = Omni
	MaxHp   int32 // stats at max level (those of a computer helper)
	MaxAtk  int32
	MaxDef  int32
	MaxRec  int32
}

// ruleIndex is map<int32_t, vector<size_t>>.
type ruleIndex map[int32][]int

// RulesSnapshot is forge::RulesSnapshot: an immutable snapshot of the rules.
type RulesSnapshot struct {
	Squads    []SquadRule
	Unlocks   []UnlockRule
	Schedules []ScheduleRule
	// Rotations (extension X34): each item of a pool is also an entry of Schedules.
	Rotations []RotationRule

	hidesTiles       bool
	squadsByMission  ruleIndex // expanded
	unlocksByMission ruleIndex // expanded
	unlocksByDungeon ruleIndex // expanded
	unlocksByArea    ruleIndex // as named
	gateUnlocks      ruleIndex
	missionSchedules ruleIndex // as named, one index per map level
	dungeonSchedules ruleIndex
	areaSchedules    ruleIndex
	gateSchedules    ruleIndex
	missionRotations ruleIndex // the rotation entries, a level of their own (X34)
	dungeonRotations ruleIndex
	areaRotations    ruleIndex
	gateRotations    ruleIndex
}

// Empty is RulesSnapshot::empty().
func (s *RulesSnapshot) Empty() bool {
	return len(s.Squads) == 0 && len(s.Unlocks) == 0 && len(s.Schedules) == 0
}

// HidesTiles: can a rule hide a map tile?
func (s *RulesSnapshot) HidesTiles() bool { return s.hidesTiles }

// HidesGates: can a rule hide a banner of the rail?
func (s *RulesSnapshot) HidesGates() bool {
	return len(s.gateSchedules) > 0 || len(s.gateUnlocks) > 0 || len(s.gateRotations) > 0
}

// GateUnlocks: does a banner rule depend on cleared missions?
func (s *RulesSnapshot) GateUnlocks() bool { return len(s.gateUnlocks) > 0 }

// kWeekSeconds, kEpochToMonday: 1970-01-01 was a Thursday, three more days make Monday
// 00:00 UTC the zero.
const (
	kWeekSeconds   = 7 * 86400
	kEpochToMonday = 3 * 86400
)

// floorDiv is gme::floorDiv.
func floorDiv(value, divisor int64) int64 {
	if value >= 0 {
		return value / divisor
	}
	return -((-value + divisor - 1) / divisor)
}

// posMod returns value mod divisor in [0, divisor), negatives included.
func posMod(value, divisor int64) int64 { return value - floorDiv(value, divisor)*divisor }

// weekSecond returns the seconds since the Monday 00:00 UTC that opens the week of t.
func weekSecond(t int64) int64 { return posMod(t+kEpochToMonday, kWeekSeconds) }

func quoted(missionID int32) string { return "\"" + MissionName(missionID) + "\"" }

// questList: "A", "A and B", "A, B and C", "A, B, C and 2 more quests".
func questList(ids []int32, joiner string) string {
	var names []string
	for i := 0; i < len(ids) && i < 3; i++ {
		names = append(names, quoted(ids[i]))
	}
	if len(ids) > 3 {
		more := len(ids) - 3
		if more == 1 {
			names = append(names, "1 more quest")
		} else {
			names = append(names, strconv.Itoa(more)+" more quests")
		}
	}
	var b strings.Builder
	for i, n := range names {
		if i > 0 {
			if i+1 == len(names) {
				b.WriteString(" " + joiner + " ")
			} else {
				b.WriteString(", ")
			}
		}
		b.WriteString(n)
	}
	return b.String()
}

// index is RulesSnapshot::index(): the lookup tables of the final lists.
func (s *RulesSnapshot) index() {
	s.squadsByMission, s.unlocksByMission, s.unlocksByDungeon = ruleIndex{}, ruleIndex{}, ruleIndex{}
	s.unlocksByArea, s.gateUnlocks = ruleIndex{}, ruleIndex{}
	s.missionSchedules, s.dungeonSchedules, s.areaSchedules, s.gateSchedules = ruleIndex{}, ruleIndex{}, ruleIndex{}, ruleIndex{}
	for i := range s.Squads {
		for m := range s.Squads[i].Missions.All() {
			s.squadsByMission[m] = append(s.squadsByMission[m], i)
		}
	}
	for i := range s.Unlocks {
		u := &s.Unlocks[i]
		for m := range u.Missions.All() {
			s.unlocksByMission[m] = append(s.unlocksByMission[m], i)
		}
		for d := range u.Dungeons.All() {
			s.unlocksByDungeon[d] = append(s.unlocksByDungeon[d], i)
		}
		for _, a := range u.Targets.Areas {
			s.unlocksByArea[a] = append(s.unlocksByArea[a], i)
		}
		for _, g := range u.Targets.Gates {
			s.gateUnlocks[g] = append(s.gateUnlocks[g], i)
		}
		s.hidesTiles = s.hidesTiles || !u.Missions.Empty() || !u.Dungeons.Empty() || len(u.Targets.Areas) > 0
	}
	for i := range s.Schedules {
		sc := &s.Schedules[i]
		s.hidesTiles = s.hidesTiles || len(sc.Targets.Missions) > 0 || len(sc.Targets.Dungeons) > 0 || len(sc.Targets.Areas) > 0
		if sc.Rotation != nil {
			continue // indexRotations
		}
		for _, m := range sc.Targets.Missions {
			s.missionSchedules[m] = append(s.missionSchedules[m], i)
		}
		for _, d := range sc.Targets.Dungeons {
			s.dungeonSchedules[d] = append(s.dungeonSchedules[d], i)
		}
		for _, a := range sc.Targets.Areas {
			s.areaSchedules[a] = append(s.areaSchedules[a], i)
		}
		for _, g := range sc.Targets.Gates {
			s.gateSchedules[g] = append(s.gateSchedules[g], i)
		}
	}
	s.indexRotations()
}

// questLevels returns the windows of the mission, of its dungeon and of its area, then its
// rotation levels (X34). A dungeon featured at now (X35, featured set lazily when nil)
// keeps the levels of the mission only.
func (s *RulesSnapshot) questLevels(missionID int32, now int64, featured *util.SortedSet[int32]) [][]int {
	var levels [][]int
	idx := mapIndex()
	mission, found := idx.missions[missionID]
	dungeon := int32(0)
	if found {
		dungeon = mission.dungeon
	}
	area := areaOfDungeon(dungeon)
	if area == 0 && found {
		area = mission.area
	}
	type level struct {
		index ruleIndex
		id    int32
		above bool // a level of the dungeon or of the area
	}
	all := []level{{s.missionSchedules, missionID, false}, {s.dungeonSchedules, dungeon, true}, {s.areaSchedules, area, true},
		{s.missionRotations, missionID, false}, {s.dungeonRotations, dungeon, true}, {s.areaRotations, area, true}}
	skipAbove := false
	for _, lv := range all {
		if _, ok := lv.index[lv.id]; ok && lv.above {
			if featured == nil {
				set, _ := featuredAt(now)
				featured = &set
			}
			skipAbove = featured.Contains(dungeon)
			break
		}
	}
	for _, lv := range all {
		if lv.above && skipAbove {
			continue
		}
		if list, ok := lv.index[lv.id]; ok {
			levels = append(levels, list)
		}
	}
	return levels
}

func (s *RulesSnapshot) levelsOpen(levels [][]int, now int64) bool {
	for _, level := range levels {
		open := false
		for _, i := range level {
			if IsOpen(&s.Schedules[i], now) {
				open = true
				break
			}
		}
		if !open {
			return false
		}
	}
	return true
}

func (s *RulesSnapshot) scheduleRefusal(levels [][]int, banner bool, now int64) *Refusal {
	if s.levelsOpen(levels, now) {
		return nil
	}
	// The rule that speaks: the first entry of the first closed level.
	var speaker *ScheduleRule
	for _, level := range levels {
		if !s.levelsOpen([][]int{level}, now) {
			speaker = &s.Schedules[level[0]]
			break
		}
	}
	out := &Refusal{Rule: speaker.ID, Message: speaker.Message}
	// A message may say when the target opens again with {next_opening} (X34).
	placeholder := strings.Contains(out.Message, kNextOpening)
	if out.Message != "" && !placeholder {
		return out
	}
	// When each level reopens: move to the latest of the next openings of the
	// closed levels until they all agree (or one never reopens).
	var when *int64
	t := now
	for round := 0; round < 64 && when == nil; round++ {
		latest := t
		allOpen := true
		never := false
		for _, level := range levels {
			if s.levelsOpen([][]int{level}, t) {
				continue
			}
			allOpen = false
			var best *int64
			for _, i := range level {
				if next, ok := NextOpening(&s.Schedules[i], t); ok && (best == nil || next < *best) {
					n := next
					best = &n
				}
			}
			if best == nil {
				never = true
				break
			}
			latest = max(latest, *best)
		}
		if never {
			break
		}
		if allOpen {
			at := t
			when = &at
		}
		t = latest
	}
	if placeholder {
		text := "a later date"
		if when != nil {
			text = OpeningText(*when)
		}
		out.Message = strings.ReplaceAll(out.Message, kNextOpening, text)
		return out
	}
	what := "This quest"
	if banner {
		what = "This banner"
	}
	if when != nil {
		out.Message = what + " is closed right now. It opens again on " + OpeningText(*when) + "."
	} else {
		out.Message = what + " has ended."
	}
	return out
}

// kNextOpening, in a window's message, is replaced by when the target opens again.
const kNextOpening = "{next_opening}"

func (s *RulesSnapshot) unlockMet(rule int, cleared *util.SortedSet[int32]) bool {
	u := &s.Unlocks[rule]
	if u.NeedsAll {
		for _, id := range u.Needs {
			if !clearedHas(cleared, id) {
				return false
			}
		}
		return true
	}
	for _, id := range u.Needs {
		if clearedHas(cleared, id) {
			return true
		}
	}
	return false
}

func clearedHas(cleared *util.SortedSet[int32], id int32) bool {
	return cleared != nil && cleared.Contains(id)
}

func (s *RulesSnapshot) unlockRefusal(rules []int, cleared *util.SortedSet[int32], banner bool) *Refusal {
	for _, i := range rules {
		if s.unlockMet(i, cleared) {
			continue
		}
		u := &s.Unlocks[i]
		out := &Refusal{Rule: u.ID, Message: u.Message}
		if out.Message == "" {
			var missing []int32
			for _, need := range u.Needs {
				if !u.NeedsAll || !clearedHas(cleared, need) {
					missing = append(missing, need)
				}
			}
			joiner := "or"
			if u.NeedsAll {
				joiner = "and"
			}
			list := questList(missing, joiner)
			if banner {
				out.Message = "This banner opens when you clear " + list + "."
			} else {
				out.Message = "This quest is locked. Clear " + list + " first."
			}
		}
		return out
	}
	return nil
}

// QuestRefusal is RulesSnapshot::questRefusal: window, then unlock; why the quest
// cannot start now, or nil.
func (s *RulesSnapshot) QuestRefusal(missionID int32, cleared *util.SortedSet[int32], now int64) *Refusal {
	return s.questRefusal(missionID, cleared, now, nil)
}

func (s *RulesSnapshot) questRefusal(missionID int32, cleared *util.SortedSet[int32], now int64, featured *util.SortedSet[int32]) *Refusal {
	if closed := s.scheduleRefusal(s.questLevels(missionID, now, featured), false, now); closed != nil {
		return closed
	}
	if list, ok := s.unlocksByMission[missionID]; ok {
		return s.unlockRefusal(list, cleared, false)
	}
	return nil
}

// GateRefusal is RulesSnapshot::gateRefusal: why the banner cannot be pulled now, or
// nil.
func (s *RulesSnapshot) GateRefusal(gateID int32, cleared *util.SortedSet[int32], now int64) *Refusal {
	var levels [][]int
	for _, index := range []ruleIndex{s.gateSchedules, s.gateRotations} {
		if list, ok := index[gateID]; ok {
			levels = append(levels, list)
		}
	}
	if len(levels) > 0 {
		if closed := s.scheduleRefusal(levels, true, now); closed != nil {
			return closed
		}
	}
	if list, ok := s.gateUnlocks[gateID]; ok {
		return s.unlockRefusal(list, cleared, true)
	}
	return nil
}

// SquadRulesFor is RulesSnapshot::squadRulesFor: the squad rules that apply to a
// mission (named, or through its dungeon or area), file order.
func (s *RulesSnapshot) SquadRulesFor(missionID int32) []*SquadRule {
	var out []*SquadRule
	for _, i := range s.squadsByMission[missionID] {
		out = append(out, &s.Squads[i])
	}
	return out
}

// HiddenFor is RulesSnapshot::hiddenFor: each quest, dungeon and area closed or locked
// for this player now, expanded downwards then upwards on the map.
func (s *RulesSnapshot) HiddenFor(cleared *util.SortedSet[int32], now int64) Hidden {
	var out Hidden
	if !s.hidesTiles {
		return out
	}
	idx := mapIndex()
	featured, _ := featuredAt(now) // X35
	closed := func(level []int) bool { return !s.levelsOpen([][]int{level}, now) }
	locked := func(rules []int) bool {
		for _, i := range rules {
			if !s.unlockMet(i, cleared) {
				return true
			}
		}
		return false
	}

	// Downwards: closed or locked areas and dungeons, and each quest that a
	// rule reaches.
	candidates := util.NewSortedSet[int32]()
	for _, index := range []ruleIndex{s.missionSchedules, s.missionRotations} {
		for m := range index {
			candidates.Insert(m)
		}
	}
	for m := range s.unlocksByMission {
		candidates.Insert(m)
	}
	for _, index := range []ruleIndex{s.areaSchedules, s.areaRotations} {
		for area, level := range index {
			if !closed(level) {
				continue
			}
			keep := false // a featured dungeon keeps its area open (X35)
			for _, d := range idx.dungeonsByArea[area] {
				if featured.Contains(d) {
					keep = true
					continue
				}
				out.Dungeons.Insert(d)
			}
			if !keep {
				out.Areas.Insert(area)
			}
		}
	}
	for _, index := range []ruleIndex{s.dungeonSchedules, s.dungeonRotations} {
		for dungeon, level := range index {
			if closed(level) && !featured.Contains(dungeon) {
				out.Dungeons.Insert(dungeon)
			}
		}
	}
	for dungeon, rules := range s.unlocksByDungeon {
		if locked(rules) {
			out.Dungeons.Insert(dungeon)
		}
	}
	for area, rules := range s.unlocksByArea {
		if locked(rules) {
			out.Areas.Insert(area)
		}
	}
	for dungeon := range out.Dungeons.All() {
		if list, ok := missionsOf(dungeon); ok {
			for _, m := range list {
				candidates.Insert(m)
			}
		}
	}
	for m := range candidates.All() {
		if s.questRefusal(m, cleared, now, &featured) != nil {
			out.Missions.Insert(m)
		}
	}

	// Upwards: a dungeon whose every quest is hidden, then an area whose every
	// dungeon is.
	touched := util.NewSortedSet[int32]()
	for m := range out.Missions.All() {
		if mf, ok := idx.missions[m]; ok {
			touched.Insert(mf.dungeon)
		}
	}
	for dungeon := range touched.All() {
		list, ok := missionsOf(dungeon)
		if !ok || len(list) == 0 {
			continue
		}
		all := true
		for _, m := range list {
			if !out.Missions.Contains(m) {
				all = false
				break
			}
		}
		if all {
			out.Dungeons.Insert(dungeon)
		}
	}
	areas := util.NewSortedSet[int32]()
	for dungeon := range out.Dungeons.All() {
		areas.Insert(areaOfDungeon(dungeon))
	}
	for area := range areas.All() {
		list, ok := idx.dungeonsByArea[area]
		if !ok || len(list) == 0 {
			continue
		}
		all := true
		for _, d := range list {
			if !out.Dungeons.Contains(d) {
				all = false
				break
			}
		}
		if all {
			out.Areas.Insert(area)
		}
	}

	// Then up the categories: one whose every sub-area is hidden has no tile left to open
	// (a category cannot take a rule itself). Its own dungeons, if any, do not keep it: the
	// client lists the areas of a category or its dungeons, never both, so a category with
	// areas never showed them; left without areas it would list them, and they are the
	// dungeons nobody could reach (emulator, 2026-12-13: Seasonal Events and its Winter
	// Paradise 80013401).
	pending := append([]int32(nil), out.Areas.Values()...)
	for len(pending) > 0 {
		area := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		parent, ok := idx.areaParent[area]
		if !ok || out.Areas.Contains(parent) {
			continue
		}
		all := true
		for _, child := range idx.childAreas[parent] {
			if !out.Areas.Contains(child) {
				all = false
				break
			}
		}
		if all {
			out.Areas.Insert(parent)
			pending = append(pending, parent)
		}
	}
	return out
}

// HiddenGates is RulesSnapshot::hiddenGates: each banner closed or locked for this
// player now.
func (s *RulesSnapshot) HiddenGates(cleared *util.SortedSet[int32], now int64) util.SortedSet[int32] {
	gates := util.NewSortedSet[int32]()
	for _, index := range []ruleIndex{s.gateSchedules, s.gateRotations} {
		for g := range index {
			gates.Insert(g)
		}
	}
	for g := range s.gateUnlocks {
		gates.Insert(g)
	}
	out := util.NewSortedSet[int32]()
	for g := range gates.All() {
		if s.GateRefusal(g, cleared, now) != nil {
			out.Insert(g)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Pure functions.

// IsOpen is forge::isOpen: is a window entry open at now?
func IsOpen(rule *ScheduleRule, now int64) bool {
	if rule.Open != nil && now < *rule.Open {
		return false
	}
	if rule.Close != nil && now >= *rule.Close {
		return false
	}
	if HasCalendar(rule) && !calendarOpen(rule, now) {
		return false
	}
	if rule.Rotation != nil && !rule.Rotation.openAt(now) {
		return false
	}
	if len(rule.Weekly) == 0 {
		return true
	}
	s := weekSecond(now)
	for _, span := range rule.Weekly {
		from, to := int64(span.From)*60, int64(span.To)*60
		if from < to {
			if s >= from && s < to {
				return true
			}
		} else if s >= from || s < to {
			return true
		}
	}
	return false
}

// NextOpening is forge::nextOpening: when the entry opens again (now if it is open);
// false if never again.
func NextOpening(rule *ScheduleRule, now int64) (int64, bool) {
	if Walked(rule) {
		return calendarNextOpening(rule, now)
	}
	if rule.Close != nil && now >= *rule.Close {
		return 0, false
	}
	t := now
	if rule.Open != nil && t < *rule.Open {
		t = *rule.Open
	}
	if len(rule.Weekly) > 0 && !IsOpen(rule, t) {
		s := weekSecond(t)
		var best *int64
		for _, span := range rule.Weekly {
			delta := posMod(int64(span.From)*60-s, kWeekSeconds)
			if best == nil || t+delta < *best {
				b := t + delta
				best = &b
			}
		}
		t = *best
	}
	if rule.Close != nil && t >= *rule.Close {
		return 0, false
	}
	return t, true
}

// OpeningText is forge::openingText: "Sat 1 Nov at 09:00 CET", in the server's time zone
// (time.Local, set from TZ at startup) followed by its abbreviation.
//
// Intended deviation E44 (server time): the C++ server writes the UTC time and "UTC". The
// slots of rules.json stay written in UTC.
func OpeningText(when int64) string {
	days := [...]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	months := [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	tm := time.Unix(when, 0).In(time.Local)
	abbr, _ := util.ZoneAbbrev(tm)
	clock := twoDigits(tm.Hour()) + ":" + twoDigits(tm.Minute())
	return days[tm.Weekday()] + " " + strconv.Itoa(tm.Day()) + " " + months[tm.Month()-1] + " at " + clock + " " + abbr
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// DropHiddenAreas removes the hidden areas from the area table that UserInfo sends. Under a
// category the client draws every sub-area of that table, whether PermitPlace permits it or
// not (emulator, 2026-12-12): a closed area kept a tile that led back to the Vortex root, a
// closed category an empty slot. The table is sent at every login, so an area that closes
// while the player is in the game goes at the next login. The table is reused when nothing
// is hidden.
func DropHiddenAreas(areas []packets.AreaMst, hidden *Hidden) []packets.AreaMst {
	if hidden.Areas.Empty() {
		return areas
	}
	kept := make([]packets.AreaMst, 0, len(areas))
	for _, area := range areas {
		if !hidden.Areas.Contains(int32(area.AreaID)) {
			kept = append(kept, area)
		}
	}
	return kept
}

// DropHiddenPermitRows is forge::dropHiddenPermitRows: removes the permit rows
// (`{"<clé>":"<id>",...},{...}`) whose first pair names a hidden area (VjCY7rX4),
// dungeon (MHx05sXt) or mission (j28VNcUW).
func DropHiddenPermitRows(rows *string, hidden *Hidden) {
	if hidden.Empty() || *rows == "" {
		return
	}
	hiddenRow := func(row string) bool {
		for _, kv := range []struct {
			key string
			ids *util.SortedSet[int32]
		}{{`{"VjCY7rX4":"`, &hidden.Areas}, {`{"MHx05sXt":"`, &hidden.Dungeons}, {`{"j28VNcUW":"`, &hidden.Missions}} {
			if !strings.HasPrefix(row, kv.key) {
				continue
			}
			row = row[len(kv.key):]
			id, n, ec := util.FromCharsInt32(row)
			return ec == util.FromCharsOK && n < len(row) && row[n] == '"' && kv.ids.Contains(id)
		}
		return false
	}
	text := *rows
	var kept strings.Builder
	pos := 0
	for pos < len(text) {
		split := strings.Index(text[pos:], "},{")
		end := len(text)
		if split >= 0 {
			split += pos
			end = split + 1
		}
		row := text[pos:end]
		if !hiddenRow(row) {
			if kept.Len() > 0 {
				kept.WriteByte(',')
			}
			kept.WriteString(row)
		}
		if split < 0 {
			pos = len(text)
		} else {
			pos = split + 2
		}
	}
	*rows = kept.String()
}

// DropHiddenGates is forge::dropHiddenGates: removes the hidden gates from a
// comma-separated list (3rCmq58M); true if one was removed.
func DropHiddenGates(list *string, hiddenGates *util.SortedSet[int32]) bool {
	if hiddenGates == nil || hiddenGates.Empty() || *list == "" {
		return false
	}
	var kept strings.Builder
	dropped := false
	rest := *list
	for {
		comma := strings.IndexByte(rest, ',')
		item := rest
		if comma >= 0 {
			item = rest[:comma]
		}
		id, n, ec := util.FromCharsInt32(item)
		if item != "" && ec == util.FromCharsOK && n == len(item) && hiddenGates.Contains(id) {
			dropped = true
		} else {
			if kept.Len() > 0 {
				kept.WriteByte(',')
			}
			kept.WriteString(item)
		}
		if comma < 0 {
			break
		}
		rest = rest[comma+1:]
	}
	if dropped {
		*list = kept.String()
	}
	return dropped
}

// FilterRail is forge::filterRail: removes the hidden gates from the list of each rail
// tile (3rCmq58M) and the tiles that have none left. disp_order is kept: the client
// sorts by it.
func FilterRail(categories *[]packets.GachaCategory, hiddenGates *util.SortedSet[int32]) {
	if hiddenGates == nil || hiddenGates.Empty() {
		return
	}
	kept := make([]packets.GachaCategory, 0, len(*categories))
	for _, category := range *categories {
		DropHiddenGates(&category.GachaIDList, hiddenGates)
		if category.GachaIDList != "" {
			kept = append(kept, category)
		}
	}
	*categories = kept
}
