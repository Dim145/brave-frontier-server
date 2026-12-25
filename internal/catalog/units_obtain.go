package catalog

// "Where to get it", outside gates and Bazaar (batch W12, docs/web/public-site.md): the units
// a mission lets you capture, and those the game gives as a reward (first clear of a mission,
// login campaign, Brave Points bundles).
//
// One index per snapshot, built on the first question and never per page:
//
//   - captures: for each mission of the quest map or the Vortex that has a battle, what
//     MissionStart would serve, replayed with the game's functions on a copy (battle from
//     the archive or handmade, enemies the slots can draw, capture floor, boss capture,
//     overlay capture rules). No draw: the game's randomness is not consumed;
//   - rewards: the tables already loaded (clear_rewards of mission_mst,
//     login_campaign.json, daily_task_prize_mst).
//
// What the game hides, the index hides: a mission without a battle (the game does not show
// its tile), off the map and the Vortex (Frontier Hunter, Frontier Gate, laboratory, Grand
// Quest, raids: not covered), the tutorial; and, at the moment of the question, a mission
// that a rules.json window closes. Chest Mimics are not listed: their chance depends on the
// chest drawn.
//
// The index follows what changes live: its stamp (tuning.json, capture.json) is reloaded
// at most every 30 seconds; a server that serves handmade battles (server/missions)
// rebuilds it every ten minutes. Nothing is written, no game response changes.

import (
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme/events"
	"bfserver/internal/packets"
)

// Kinds of reward that give a unit.
const (
	RewardFirstClear = "clear"  // first clear of a mission (Presents box)
	RewardLogin      = "login"  // a day of the login campaign
	RewardPoints     = "points" // a Brave Points bundle
)

// Capture is a unit that a mission lets you capture.
type Capture struct {
	Unit int32
	// Percent is the chance per encounter, the best among the enemies that give it.
	Percent int32
	// First: certain (Percent is 100) until the player's first clear of the mission (X39);
	// After is the chance per encounter from then on, 0: never again.
	First bool
	After int32
}

// UnitReward is a unit given as a reward.
type UnitReward struct {
	Kind      string // RewardFirstClear, RewardLogin, RewardPoints
	Unit      int32
	Count     int32
	Mission   int32  // RewardFirstClear: the mission
	Day       int32  // RewardLogin: the day of the campaign
	Cost      int32  // RewardPoints: Brave Points spent, or a tier's threshold
	Milestone bool   // RewardPoints: tier, nothing is spent
	Title     string // RewardPoints: the bundle's name
}

// ObtainTables is what the index reads from the server.
type ObtainTables struct {
	// Captures prepares the replay (what changes live is read once) and returns the function
	// that gives a mission's captures; nil: no capture.
	Captures func() func(mission int32) []Capture
	// Rewards returns the units given as rewards; nil: none.
	Rewards func() []UnitReward
	// Stamp returns the comparable stamp of what changes live in the captures; the index
	// is rebuilt when it changes. nil: never.
	Stamp func() any
	// Live holds the rules in service (windows), the Vortex, the time zone, the battles
	// present and the handmade ones.
	Live MissionLive
	// Closed returns, for an instant, the function that tells whether a window closes a
	// mission; nil: the windows of Live's rules (forge.RulesSnapshot.QuestRefusal).
	Closed func(now int64) func(mission int32) bool
}

// captureStamp is what the served captures depend on, apart from the archive.
type captureStamp struct {
	floor uint32
	boss  [9]int64 // -1: the value from boss_drops.json
	rules *forge.CaptureRules
}

// ServerObtainTables returns the tables and functions of the running server.
func ServerObtainTables() ObtainTables {
	if cache.Instance() == nil {
		return ObtainTables{}
	}
	return ObtainTables{Captures: serverCaptures, Rewards: serverRewards, Live: ServerMissionLive(),
		Stamp: func() any {
			t := forge.GetTuning()
			st := captureStamp{floor: t.CaptureFloorPct, rules: forge.GetCaptureRules()}
			for i, p := range t.BossDropPct {
				st.boss[i] = -1
				if p != nil {
					st.boss[i] = int64(*p)
				}
			}
			return st
		}}
}

// serverCaptures is the MissionStart replay for captures, with the floor and the rules in
// force at that instant.
func serverCaptures() func(mission int32) []Capture {
	a := archive.MissionArchiverInstance()
	floor, rules := forge.GetTuning().CaptureFloorPct, forge.GetCaptureRules()
	capturable := func(unit uint32) bool { return archive.UnitArchiverInstance().Contains(archive.UnitID(unit)) }
	return func(mission int32) []Capture {
		id := uint32(mission)
		if mission <= 0 || !a.Archived(id) {
			return nil
		}
		rec, ok := a.Lookup(id) // a copy: the handmade battle, otherwise the archive's
		if !ok {
			return nil
		}
		hand := a.HandBuilt(id)
		// serve is what the handler does to a battle before encoding it, apart from draws (the
		// capture floor, boss capture, then the overlay rules).
		serve := func(r *packets.MissionRecord) {
			a.ApplyCaptureFloor(r, floor)
			a.ApplyBossDrops(r)
			forge.ApplyCaptureRules(r, rules, capturable, hand)
		}
		best := map[int32]int32{}
		first := map[int32]bool{}
		// note keeps the capture of the enemy at (stage, slot) of a served battle.
		note := func(r *packets.MissionRecord, stage, slot int) {
			m := &r.Stages[stage].BattleMonsters[slot]
			if m.UnitDropID != 0 && m.UnitDropChance != 0 {
				unit := int32(m.UnitDropID)
				best[unit] = max(best[unit], int32(m.UnitDropChance))
			}
			// Then the same enemy for a player who has not cleared the mission (X39).
			alone := packets.MissionRecord{ID: r.ID, Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{*m}}}}
			if forge.ApplyFirstClearCaptures(&alone, rules, capturable) > 0 {
				first[int32(alone.Stages[0].BattleMonsters[0].UnitDropID)] = true
			}
		}
		// The slots that draw their enemy at random: the archive's enemy is never served
		// there as is.
		variants := a.SlotVariants(id)
		drawn := map[[2]uint32]bool{}
		for i := range variants {
			drawn[[2]uint32{variants[i].Stage, variants[i].Slot}] = true
		}
		// Each possible enemy, in its place. Outside a boss wave, an enemy's capture does not
		// depend on the others: it is replayed alone. In a boss wave (who is a boss depends on
		// the wave's HP), the other slots keep the archive's enemy.
		for i := range variants {
			v := &variants[i]
			if int(v.Stage) >= len(rec.Stages) || int(v.Slot) >= len(rec.Stages[v.Stage].BattleMonsters) {
				continue
			}
			st := &rec.Stages[v.Stage]
			one := packets.MissionRecord{ID: rec.ID, Stages: []packets.MissionStage{{IsBoss: st.IsBoss}}}
			at := 0
			if st.IsBoss {
				one.Stages[0].BattleMonsters = slices.Clone(st.BattleMonsters)
				at = int(v.Slot)
				one.Stages[0].BattleMonsters[at] = v.Monster
			} else {
				one.Stages[0].BattleMonsters = []packets.BattleMonster{v.Monster}
			}
			serve(&one)
			note(&one, 0, at)
		}
		// Then the battle itself: its fixed slots.
		serve(&rec)
		for s := range rec.Stages {
			for m := range rec.Stages[s].BattleMonsters {
				if !drawn[[2]uint32{uint32(s), uint32(m)}] {
					note(&rec, s, m)
				}
			}
		}
		out := make([]Capture, 0, len(best)+len(first))
		for unit := range first {
			out = append(out, Capture{Unit: unit, Percent: 100, First: true, After: best[unit]})
		}
		for unit, pct := range best {
			if !first[unit] {
				out = append(out, Capture{Unit: unit, Percent: pct})
			}
		}
		return out
	}
}

// serverRewards returns the units given by the tables loaded at startup.
func serverRewards() []UnitReward {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	var out []UnitReward
	clear := c.MissionClearRewards()
	for _, mission := range clear.Keys() {
		raw, _ := clear.Get(mission)
		for _, r := range forge.ParseClearRewards(raw) {
			if unit, err := strconv.Atoi(r.ID); r.Type == 6 && err == nil && unit > 0 {
				out = append(out, UnitReward{Kind: RewardFirstClear, Unit: int32(unit), Count: r.Amount, Mission: mission})
			}
		}
	}
	for _, d := range events.LoginCampaignDays() {
		for _, r := range d.Rewards {
			if r.Kind == "unit" && r.ID > 0 {
				out = append(out, UnitReward{Kind: RewardLogin, Unit: r.ID, Count: r.Count, Day: d.Day})
			}
		}
	}
	for _, p := range c.InitializeResp().DailyTaskPrizes {
		if int32(p.PresentType) == 6 && p.RewardID > 0 {
			out = append(out, UnitReward{Kind: RewardPoints, Unit: int32(p.RewardID), Count: int32(p.RewardCount),
				Cost: int32(p.BravePointsCost), Milestone: bool(p.MilestonePrize), Title: p.Title})
		}
	}
	return out
}

var obtainTablesFunc atomic.Pointer[func() ObtainTables]

// SetObtainTables sets where the index comes from (nil: ServerObtainTables). The index
// already built is forgotten.
func SetObtainTables(f func() ObtainTables) {
	if f == nil {
		obtainTablesFunc.Store(nil)
	} else {
		obtainTablesFunc.Store(&f)
	}
	ResetObtain()
}

func obtainTables() ObtainTables {
	if f := obtainTablesFunc.Load(); f != nil {
		return (*f)()
	}
	return ServerObtainTables()
}

// ResetObtain forgets the index: the next question rebuilds it (a missions file
// replaced, "Clear the site cache").
func ResetObtain() {
	obtainMu.Lock()
	obtainOf = nil
	obtainMu.Unlock()
}

// missionFacts is what locates an indexed mission.
type missionFacts struct {
	vortex bool
	keyed  bool // in the Vortex, opened by a key
	always bool // in the Vortex, every day
	days   [7]bool
}

// captureRef is a mission where a unit can be captured.
type captureRef struct {
	mission int32
	percent int32
	first   bool  // certain until the first clear, then after (Capture.First)
	after   int32 // the chance after the first clear
}

// ObtainStats is the size and cost of the index.
type ObtainStats struct {
	Missions int           // indexed missions: quest map and Vortex, with a battle
	Captures int           // (unit, mission) pairs
	Units    int           // units that a mission lets you capture
	Rewards  int           // rewards that give a unit
	Took     time.Duration // build time
}

type obtainIndex struct {
	snap    *Snapshot
	stamp   any
	built   time.Time
	checked time.Time
	hand    int // indexed missions served by a handmade battle
	live    MissionLive
	closed  func(now int64) func(mission int32) bool

	missions map[int32]missionFacts
	captures map[int32][]captureRef // unit -> missions, best chance first
	rewards  map[int32][]UnitReward // unit -> rewards, in table order
	stats    ObtainStats
}

const (
	// obtainCheck is how often, at most, the capture stamp is reloaded (one file stat, or
	// one request to the bucket, per reload).
	obtainCheck = 30 * time.Second
	// obtainMaxAge is the age beyond which the index is rebuilt when the server serves
	// handmade battles, which nothing reports to the catalog.
	obtainMaxAge = 10 * time.Minute
	// tutorialLast marks the tutorial missions (1 and 2), which neither the floor nor the
	// capture rules touch: they are not a place to capture.
	tutorialLast = 2
)

var (
	obtainMu sync.Mutex
	obtainOf *obtainIndex // the one of the last snapshot queried
)

// obtainIndexAt returns this snapshot's index at instant t, built on the first question
// and rebuilt when what it depends on has changed. Only one is kept.
func (s *Snapshot) obtainIndexAt(t time.Time) *obtainIndex {
	obtainMu.Lock()
	defer obtainMu.Unlock()
	x := obtainOf
	if x != nil && x.snap == s && !t.Before(x.checked) && t.Sub(x.checked) < obtainCheck {
		return x
	}
	tables := obtainTables()
	var stamp any
	if tables.Stamp != nil {
		stamp = tables.Stamp()
	}
	if x != nil && x.snap == s && x.stamp == stamp && !(x.hand > 0 && t.Sub(x.built) >= obtainMaxAge) && !x.handChanged(tables.Live) {
		x.checked = t
		return x
	}
	obtainOf = buildObtainIndex(s, tables, stamp, t)
	return obtainOf
}

// handChanged reports whether the number of handmade battles among the indexed missions
// has changed (a file added to or removed from server/missions).
func (x *obtainIndex) handChanged(live MissionLive) bool {
	if live.Handmade == nil {
		return false
	}
	n := 0
	for id := range x.missions {
		if live.Handmade(id) {
			n++
		}
	}
	return n != x.hand
}

func buildObtainIndex(s *Snapshot, t ObtainTables, stamp any, now time.Time) *obtainIndex {
	start := time.Now()
	x := &obtainIndex{snap: s, stamp: stamp, built: now, checked: now, live: t.Live, closed: t.Closed,
		missions: map[int32]missionFacts{}, captures: map[int32][]captureRef{}, rewards: map[int32][]UnitReward{}}
	var src VortexSources
	if t.Live.Vortex != nil {
		src = t.Live.Vortex()
	}
	vortex := s.VortexTable(src)
	var replay func(int32) []Capture
	if t.Captures != nil {
		replay = t.Captures()
	}
	for _, m := range s.missions {
		f, ok := factsOf(m, vortex)
		if !ok || t.Live.Archived == nil || !t.Live.Archived(m.ID) {
			continue // off the map and the Vortex, or without a battle: the game does not show it
		}
		x.missions[m.ID] = f
		if t.Live.Handmade != nil && t.Live.Handmade(m.ID) {
			x.hand++
		}
		if replay == nil {
			continue
		}
		for _, c := range replay(m.ID) {
			if _, known := s.unitIdx[c.Unit]; known && c.Percent > 0 {
				x.captures[c.Unit] = append(x.captures[c.Unit], captureRef{mission: m.ID, percent: min(c.Percent, 100),
					first: c.First, after: min(c.After, 100)})
				x.stats.Captures++
			}
		}
	}
	// Best chance first, then the cheapest mission, then the game's order.
	for _, list := range x.captures {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.percent != b.percent {
				return a.percent > b.percent
			}
			ma, mb := s.missions[s.missionIdx[a.mission]], s.missions[s.missionIdx[b.mission]]
			if ma.Energy != mb.Energy {
				return ma.Energy < mb.Energy
			}
			return a.mission < b.mission
		})
	}
	if t.Rewards != nil {
		for _, r := range t.Rewards() {
			if _, known := s.unitIdx[r.Unit]; !known {
				continue
			}
			if _, shown := x.missions[r.Mission]; r.Kind == RewardFirstClear && !shown {
				continue
			}
			x.rewards[r.Unit] = append(x.rewards[r.Unit], r)
			x.stats.Rewards++
		}
	}
	x.stats.Missions, x.stats.Units, x.stats.Took = len(x.missions), len(x.captures), time.Since(start)
	return x
}

// factsOf reports whether the mission is on the quest map or in the Vortex. The tutorial
// and the other modes (Frontier Hunter, Frontier Gate, laboratory, Grand Quest) are not.
func factsOf(m Mission, vortex *VortexTable) (missionFacts, bool) {
	switch {
	case m.ID <= tutorialLast:
		return missionFacts{}, false
	case m.Land > 0 && m.Land < vortexLand:
		return missionFacts{}, true
	case m.Land == vortexLand:
		if d, ok := vortex.Dungeon(m.Dungeon); ok {
			return missionFacts{vortex: true, always: d.Always, days: d.Days, keyed: d.Keyed && !d.Always && !d.anyDay()}, true
		}
	}
	return missionFacts{}, false
}

// ObtainStats returns the size of the capture and reward index at instant t, and what
// building it cost.
func (s *Snapshot) ObtainStats(t time.Time) ObtainStats { return s.obtainIndexAt(t).stats }

// obtainEval is the index seen at one instant: rules.json windows and Vortex day, read
// once.
type obtainEval struct {
	x       *obtainIndex
	now     int64
	weekday int                      // Vortex day (0 = Monday), in the process's time zone
	closed  func(mission int32) bool // nil: no window
}

// closedByRules returns the missions that a rules window closes at instant now; nil
// without a window. A progression lock (unlocks) closes nothing: it depends on the player.
func closedByRules(r *forge.RulesSnapshot, now int64) func(mission int32) bool {
	if r == nil || len(r.Schedules) == 0 {
		return nil
	}
	windows := map[string]bool{}
	for _, rule := range r.Schedules {
		windows[rule.ID] = true
	}
	return func(mission int32) bool {
		ref := r.QuestRefusal(mission, nil, now)
		return ref != nil && windows[ref.Rule]
	}
}

func (s *Snapshot) obtainEval(t time.Time) *obtainEval {
	e := &obtainEval{x: s.obtainIndexAt(t), now: t.Unix()}
	live := e.x.live
	switch {
	case e.x.closed != nil:
		e.closed = e.x.closed(e.now)
	case live.Rules != nil:
		e.closed = closedByRules(live.Rules(), e.now)
	}
	zone := time.UTC
	if live.Zone != nil {
		if z := live.Zone(); z != nil {
			zone = z
		}
	}
	e.weekday = (int(t.In(zone).Weekday()) + 6) % 7
	return e
}

// shown reports whether the mission is indexed and no rules.json window closes it now
// (the game then hides its tile).
func (e *obtainEval) shown(mission int32) (missionFacts, bool) {
	f, ok := e.x.missions[mission]
	if !ok {
		return f, false
	}
	if e.closed != nil && e.closed(mission) {
		return f, false
	}
	return f, true
}

// offDay reports whether a Vortex mission is outside its day.
func (e *obtainEval) offDay(f missionFacts) bool {
	return f.vortex && !f.keyed && !f.always && !f.days[e.weekday]
}

// rewardShown reports whether the reward is offered at this instant.
func (e *obtainEval) rewardShown(r UnitReward) bool {
	switch r.Kind {
	case RewardFirstClear:
		_, ok := e.shown(r.Mission)
		return ok
	case RewardLogin:
		return e.x.snap.loginCampaign.TotalDays > 0
	}
	return true
}

// place returns where the mission is ("Mistral · Adventurer's Prairie", or the Vortex
// dungeon).
func (s *Snapshot) place(m Mission) string {
	switch {
	case m.AreaName != "" && m.DungeonName != "" && m.AreaName != m.DungeonName:
		return m.AreaName + " · " + m.DungeonName
	case m.DungeonName != "":
		return m.DungeonName
	}
	return m.AreaName
}

// obtainSources returns the captures and rewards that give the form form, visible at the
// instant of e.
func (s *Snapshot) obtainSources(e *obtainEval, form int32) []UnitSource {
	var out []UnitSource
	for _, c := range e.x.captures[form] {
		f, ok := e.shown(c.mission)
		if !ok {
			continue
		}
		m, _ := s.Mission(c.mission)
		out = append(out, UnitSource{Kind: SourceKindCapture, Unit: form, Mission: c.mission, Title: m.Name, Place: s.place(m),
			Percent: float64(c.percent), First: c.first, After: float64(c.after), Energy: m.Energy, Vortex: f.vortex, Keyed: f.keyed, OffDay: e.offDay(f)})
	}
	for _, r := range e.x.rewards[form] {
		if !e.rewardShown(r) {
			continue
		}
		src := UnitSource{Kind: SourceKindReward, Unit: form, Reward: r.Kind, Count: r.Count, Day: r.Day, Price: r.Cost,
			Milestone: r.Milestone, Title: r.Title}
		if r.Kind == RewardFirstClear {
			m, _ := s.Mission(r.Mission)
			f := e.x.missions[r.Mission]
			src.Mission, src.Title, src.Place, src.Energy = r.Mission, m.Name, s.place(m), m.Energy
			src.Vortex, src.Keyed, src.OffDay = f.vortex, f.keyed, e.offDay(f)
		}
		out = append(out, src)
	}
	return out
}

// obtainable returns the units that a mission open today lets you capture, and those a
// reward gives, at the instant of e. The form itself, not its evolutions.
func (e *obtainEval) obtainable() (capture, reward map[int32]bool) {
	capture, reward = map[int32]bool{}, map[int32]bool{}
	closed := map[int32]bool{}
	open := func(mission int32) bool {
		if c, seen := closed[mission]; seen {
			return !c
		}
		f, ok := e.shown(mission)
		ok = ok && !e.offDay(f)
		closed[mission] = !ok
		return ok
	}
	for unit, list := range e.x.captures {
		for _, c := range list {
			if open(c.mission) {
				capture[unit] = true
				break
			}
		}
	}
	for unit, list := range e.x.rewards {
		for _, r := range list {
			if e.rewardShown(r) {
				reward[unit] = true
				break
			}
		}
	}
	return capture, reward
}
