package catalog

// The mission tree and its state at an instant (batch W6, docs/web/missions.md): lands,
// areas, dungeons, missions; for each mission, what the game does with it now (battle
// present, window closed or rules.json condition, Vortex day). The answers come from the
// game's functions (forge.Rules, the mission archive, the Vortex permits): nothing is
// recomputed on the side, nothing is written.

import (
	"sort"
	"strings"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// vortexLand is the land of the Vortex, the Frontier Hunter, the Frontier Gate and the Grand Quest.
const vortexLand = 99

// MissionLive is the game state that mission reads consult at the time of the question.
// ServerMissionLive outside tests; a missing function means "nothing".
type MissionLive struct {
	Rules     func() *forge.RulesSnapshot // rules in service (reloaded live)
	Archived  func(id int32) bool         // a battle exists (archive or handmade)
	Handmade  func(id int32) bool         // a handmade battle is served
	InArchive func(id int32) bool         // the archive (mission.json) has a battle, excluding handmade ones
	Vortex    func() VortexSources        // Vortex days (fixed after startup)
	// Needs: the story prerequisites of the mission (need_mission_id of mission_mst): the
	// missions to clear before the game offers it.
	Needs func(id int32) []int32
	Zone  func() *time.Location // time zone of the process (Vortex day)
	// Record: the battle served at MissionStart (handmade, otherwise archive); Clears: the
	// body of forgeClears.php (difficulty statistics).
	Record func(id int32) (packets.MissionRecord, bool)
	Clears func() string
}

// ServerMissionLive returns the state of the server in service.
func ServerMissionLive() MissionLive {
	return MissionLive{
		Rules:    forge.Rules,
		Archived: func(id int32) bool { return id > 0 && archive.MissionArchiverInstance().Archived(uint32(id)) },
		Handmade: func(id int32) bool { return id > 0 && archive.MissionArchiverInstance().OverlayServes(uint32(id)) },
		InArchive: func(id int32) bool {
			if id <= 0 {
				return false
			}
			_, ok := archive.MissionArchiverInstance().ArchivedMission(uint32(id))
			return ok
		},
		Vortex: ServerVortexSources,
		Needs: func(id int32) []int32 {
			c := cache.Instance()
			if c == nil {
				return nil
			}
			need, _ := c.MissionNeeds().Get(id)
			return need
		},
		Zone: gme.LocalZone,
		Record: func(id int32) (packets.MissionRecord, bool) {
			a := archive.MissionArchiverInstance()
			if id <= 0 || !a.Archived(uint32(id)) {
				return packets.MissionRecord{}, false
			}
			return a.Lookup(uint32(id))
		},
		Clears: forge.ClearsAggregatesJSON,
	}
}

// VortexSources is the Vortex permits as the game built them at startup.
type VortexSources struct {
	Always      []int32    // dungeons open every day
	AlwaysGated []int32    // same, all of whose missions wait for a prerequisite
	Day         [7][]int32 // dungeons of the day (0 = Monday)
	DayGated    [7][]int32 // same, waiting for a prerequisite
	Keyed       []int32    // dungeons opened by a key (dungeon_key_mst)
	Forced      []int32    // always open: BF_VORTEX_ALWAYS_OPEN_DUNGEONS and vortex.json
	WeekendAll  bool       // weekend effect: BF_VORTEX_WEEKEND_OPENS_ALL or vortex.json
	// What startup took from server/vortex.json (extension X6): days per dungeon (mask,
	// bit 0 = Monday), always-open dungeons, weekend effect (nil: the one from the
	// configuration).
	FileDays    map[int32]uint8
	FileAlways  []int32
	FileWeekend *bool
	Banners     map[int32]string // room_asset of the dungeon (the day comes from its name)
}

// ServerVortexSources returns the permits of the cache in service.
func ServerVortexSources() VortexSources {
	var src VortexSources
	c := cache.Instance()
	if c == nil {
		return src
	}
	src.Always = c.VortexPermits().Dungeons.Values()
	src.AlwaysGated = c.VortexPermits().GatedDungeons.Keys()
	for d := 0; d < 7; d++ {
		src.Day[d] = c.VortexDayPermits(d).Dungeons.Values()
		src.DayGated[d] = c.VortexDayPermits(d).GatedDungeons.Keys()
	}
	for _, k := range c.DungeonKeyMst() {
		src.Keyed = append(src.Keyed, int32(k.DungeonID))
	}
	src.Forced = c.ServerConfig().VortexAlwaysOpenDungeons.Values()
	src.WeekendAll = c.ServerConfig().VortexWeekendOpensAll
	if a := forge.VortexApplied(); a != nil {
		src.FileDays, src.FileAlways, src.FileWeekend = a.Days, a.AlwaysOpen, a.WeekendOpensAll
	}
	src.Banners = map[int32]string{}
	for _, d := range c.DungeonMst() {
		if d.RoomAsset != "" {
			src.Banners[int32(d.DungeonID)] = d.RoomAsset
		}
	}
	return src
}

// VortexDungeon is a Vortex dungeon and its days.
type VortexDungeon struct {
	Dungeon
	AreaName string
	HasArea  bool // the catalog holds its area: the missions tree can show it
	Banner   string
	Days     [7]bool // open on that day (0 = Monday)
	Weekend  [7]bool // open on that day only through the weekend effect
	Always   bool    // outside the rotation: every day
	Forced   bool    // always open through BF_VORTEX_ALWAYS_OPEN_DUNGEONS or vortex.json
	FromFile bool    // its days in service come from server/vortex.json
	Keyed    bool    // opened by a dungeon key, not by the day
	Gated    bool    // all its missions wait for a prerequisite
}

// OpenOn reports whether the dungeon is offered on that day (0 = Monday).
func (d VortexDungeon) OpenOn(day int) bool { return d.Always || (day >= 0 && day < 7 && d.Days[day]) }

// VortexTable is the Vortex matrix.
type VortexTable struct {
	Rotation   []VortexDungeon // dungeons with days, by first day then id
	Always     []VortexDungeon // open every day
	Keyed      []VortexDungeon // keyed
	WeekendAll bool
	byID       map[int32]VortexDungeon
}

// Dungeon returns a Vortex dungeon by its id.
func (t *VortexTable) Dungeon(id int32) (VortexDungeon, bool) {
	d, ok := t.byID[id]
	return d, ok
}

// VortexTable builds the matrix from the permits src and the catalog's names.
func (s *Snapshot) VortexTable(src VortexSources) *VortexTable {
	t := &VortexTable{WeekendAll: src.WeekendAll, byID: map[int32]VortexDungeon{}}
	get := func(id int32) VortexDungeon {
		if d, ok := t.byID[id]; ok {
			return d
		}
		d := VortexDungeon{Banner: src.Banners[id]}
		d.Dungeon, _ = s.Dungeon(id)
		d.ID = id
		if d.Name == "" {
			d.Name = s.DungeonName(id)
		}
		if a, ok := s.Area(d.Area); ok {
			d.AreaName, d.HasArea = a.Name, true
		}
		for _, f := range src.Forced {
			d.Forced = d.Forced || f == id
		}
		_, d.FromFile = src.FileDays[id]
		for _, f := range src.FileAlways {
			d.FromFile = d.FromFile || f == id
		}
		return d
	}
	for day := 0; day < 7; day++ {
		for gated, list := range [][]int32{src.Day[day], src.DayGated[day]} {
			for _, id := range list {
				d := get(id)
				d.Days[day] = true
				d.Gated = d.Gated || gated == 1
				t.byID[id] = d
			}
		}
	}
	for gated, list := range [][]int32{src.Always, src.AlwaysGated} {
		for _, id := range list {
			d := get(id)
			d.Always = true
			d.Gated = d.Gated || gated == 1
			t.byID[id] = d
		}
	}
	for _, id := range src.Keyed {
		d := get(id)
		d.Keyed = true
		t.byID[id] = d
	}
	for id, d := range t.byID {
		weekday := d.Days[0] || d.Days[1] || d.Days[2] || d.Days[3] || d.Days[4]
		for day := 5; day < 7; day++ {
			d.Weekend[day] = src.WeekendAll && d.Days[day] && weekday
		}
		t.byID[id] = d
		switch {
		case d.Always:
			t.Always = append(t.Always, d)
		case d.Keyed && !d.anyDay():
			t.Keyed = append(t.Keyed, d)
		default:
			t.Rotation = append(t.Rotation, d)
		}
	}
	byID := func(list []VortexDungeon) {
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	}
	byID(t.Always)
	byID(t.Keyed)
	sort.Slice(t.Rotation, func(i, j int) bool {
		a, b := t.Rotation[i].firstDay(), t.Rotation[j].firstDay()
		if a != b {
			return a < b
		}
		return t.Rotation[i].ID < t.Rotation[j].ID
	})
	return t
}

func (d VortexDungeon) anyDay() bool { return d.firstDay() < 7 }

// firstDay returns the dungeon's first own day (excluding the weekend effect), 7 without a day.
func (d VortexDungeon) firstDay() int {
	for day := 0; day < 7; day++ {
		if d.Days[day] && !d.Weekend[day] {
			return day
		}
	}
	return 7
}

// ---- Tree ----------------------------------------------------------------------------------

// Land is a land and its areas.
type Land struct {
	ID       int32
	Name     i18n.Msg // up to three of its area names, or a name made by the catalog
	Areas    []Area
	Dungeons int
	Missions int
}

// Lands returns the lands (land_id), in id order, with their areas.
func (s *Snapshot) Lands() []Land {
	idx := map[int32]int{}
	var out []Land
	land := func(id int32) *Land {
		i, ok := idx[id]
		if !ok {
			i = len(out)
			idx[id] = i
			out = append(out, Land{ID: id})
		}
		return &out[i]
	}
	for _, a := range s.areas {
		l := land(a.Land)
		l.Areas = append(l.Areas, a)
	}
	for _, d := range s.dungeons {
		l := land(d.Land)
		l.Dungeons++
		l.Missions += len(d.Missions)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	for i := range out {
		out[i].Name = landName(out[i])
	}
	return out
}

func landName(l Land) i18n.Msg {
	if l.ID == vortexLand {
		return tr.N("Vortex and special modes")
	}
	var names []string
	for _, a := range l.Areas {
		if a.Name != "" && len(names) < 3 {
			names = append(names, a.Name)
		}
	}
	if len(names) == 0 {
		return tr.N("Land without a named area")
	}
	name := strings.Join(names, ", ")
	if len(l.Areas) > len(names) {
		name += "…"
	}
	return plain(name)
}

// DungeonsOf returns the dungeons of an area, in dungeon_mst order.
func (s *Snapshot) DungeonsOf(area int32) []Dungeon {
	var out []Dungeon
	for _, d := range s.dungeons {
		if d.Area == area {
			out = append(out, d)
		}
	}
	return out
}

// States of a mission (MissionState.Kind).
const (
	MissionOpen    = "open"
	MissionNoFight = "no-battle"
	MissionClosed  = "closed"
	MissionOffDay  = "off-day"
	MissionKeyed   = "keyed"
	MissionLocked  = "condition"
	MissionPrereq  = "prerequisite"
)

// MissionState is a mission at an instant.
type MissionState struct {
	Mission
	Archived bool // a battle exists: without it, the game does not show the tile
	Handmade bool // the served battle is handmade (server/missions/<id>.json)
	// ClosedBy: the rules.json window that closes it; LockedBy: the condition that keeps it
	// closed for a player who has cleared nothing; Message: what the player reads.
	ClosedBy string
	LockedBy string
	Message  string
	Squads   []string // squad rules that apply
	// Needs: story prerequisites (need_mission_id): the game offers the mission only to a
	// player who has cleared these missions. UnknownNeeds: those mission_mst does not hold (the
	// game data names such a number for "never"): a page writes them without a link.
	Needs        []int32
	UnknownNeeds []int32
	// InVortex: its dungeon is in the Vortex; OffDay: it is not its day; Keyed: a dungeon
	// key opens it.
	InVortex bool
	OffDay   bool
	Keyed    bool
	Days     VortexDungeon
}

// NeedKnown reports whether the prerequisite id is a mission of mission_mst.
func (st MissionState) NeedKnown(id int32) bool {
	for _, n := range st.UnknownNeeds {
		if n == id {
			return false
		}
	}
	return true
}

// ClosedByRotation reports whether what closes the mission is the item of a rotation, which has
// no page of its own, and not a window.
func (st MissionState) ClosedByRotation() bool { return forge.IsRotationItem(st.ClosedBy) }

// Kind returns the state in one word (MissionOpen…), from most to least blocking.
func (st MissionState) Kind() string {
	switch {
	case !st.Archived:
		return MissionNoFight
	case st.ClosedBy != "":
		return MissionClosed
	case st.OffDay:
		return MissionOffDay
	case st.Keyed:
		return MissionKeyed
	case st.LockedBy != "":
		return MissionLocked
	case len(st.Needs) > 0:
		return MissionPrereq
	}
	return MissionOpen
}

// MissionEval is the evaluation of the missions at an instant (rules and Vortex read once).
type MissionEval struct {
	s       *Snapshot
	live    MissionLive
	rules   *forge.RulesSnapshot
	windows map[string]bool
	vortex  *VortexTable
	Now     int64
	Weekday int // Vortex day at that instant (0 = Monday), in the process's time zone
}

// MissionEval prepares the evaluation at instant t.
func (s *Snapshot) MissionEval(live MissionLive, t time.Time) *MissionEval {
	e := &MissionEval{s: s, live: live, Now: t.Unix(), windows: map[string]bool{}}
	if live.Rules != nil {
		e.rules = live.Rules()
	}
	if e.rules != nil {
		for _, r := range e.rules.Schedules {
			e.windows[r.ID] = true
		}
	}
	var src VortexSources
	if live.Vortex != nil {
		src = live.Vortex()
	}
	e.vortex = s.VortexTable(src)
	zone := time.UTC
	if live.Zone != nil {
		if z := live.Zone(); z != nil {
			zone = z
		}
	}
	e.Weekday = (int(t.In(zone).Weekday()) + 6) % 7
	return e
}

// Vortex returns the Vortex matrix.
func (e *MissionEval) Vortex() *VortexTable { return e.vortex }

// State returns the state of mission id (false if it is unknown).
func (e *MissionEval) State(id int32) (MissionState, bool) {
	m, ok := e.s.Mission(id)
	if !ok {
		return MissionState{}, false
	}
	st := MissionState{Mission: m}
	if e.live.Archived != nil {
		st.Archived = e.live.Archived(id)
	}
	if e.live.Handmade != nil {
		st.Handmade = e.live.Handmade(id)
	}
	if e.rules != nil {
		if ref := e.rules.QuestRefusal(id, nil, e.Now); ref != nil {
			st.Message = ref.Message
			if e.windows[ref.Rule] {
				st.ClosedBy = ref.Rule
			} else {
				st.LockedBy = ref.Rule
			}
		}
		for _, r := range e.rules.SquadRulesFor(id) {
			st.Squads = append(st.Squads, r.ID)
		}
	}
	if e.live.Needs != nil {
		st.Needs = e.live.Needs(id)
		for _, n := range st.Needs {
			if _, ok := e.s.Mission(n); !ok {
				st.UnknownNeeds = append(st.UnknownNeeds, n)
			}
		}
	}
	if d, ok := e.vortex.Dungeon(m.Dungeon); ok {
		st.InVortex, st.Days = true, d
		st.Keyed = d.Keyed && !d.Always && !d.anyDay()
		st.OffDay = !st.Keyed && !d.OpenOn(e.Weekday)
	}
	return st, true
}

// MissionCounts is the missions of a dungeon, an area or a land, by state.
type MissionCounts struct {
	Missions int
	Open     int
	NoFight  int
	Closed   int
	OffDay   int
	Locked   int
	Prereq   int // under story prerequisites (need_mission_id)
	Handmade int
}

// Count returns the count of missions ids by state.
func (e *MissionEval) Count(ids []int32) MissionCounts {
	var c MissionCounts
	for _, id := range ids {
		st, ok := e.State(id)
		if !ok {
			continue
		}
		c.Missions++
		if st.Handmade {
			c.Handmade++
		}
		switch st.Kind() {
		case MissionNoFight:
			c.NoFight++
		case MissionClosed:
			c.Closed++
		case MissionOffDay:
			c.OffDay++
		case MissionLocked:
			c.Locked++
		case MissionPrereq:
			c.Prereq++
		default:
			c.Open++
		}
	}
	return c
}
