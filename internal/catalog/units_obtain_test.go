package catalog

import (
	"slices"
	"testing"
	"time"

	"bfserver/internal/packets"
)

// obtainWednesday is Wednesday 2026-11-11, 11:11 UTC (Vortex day 2).
var obtainWednesday = time.Date(2026, 11, 11, 11, 11, 0, 0, time.UTC)

// obtainFixture is a small game: the quest map (missions 10, 11, 20, and 30 without a
// battle), the tutorial (1), the Vortex (9100 on Wednesdays, 9200 with a key), the
// Frontier Hunter (9300) and another land (20100).
type obtainFixture struct {
	s        *Snapshot
	captures map[int32][]Capture
	rewards  []UnitReward
	closed   map[int32]int64 // mission -> the instant its window opens
	hand     map[int32]bool
	stamp    int
	replays  int // missions replayed
	builds   int // replay preparations (one per index build)
}

func newObtainFixture(t *testing.T) *obtainFixture {
	t.Helper()
	f := &obtainFixture{hand: map[int32]bool{}, closed: map[int32]int64{}}
	f.s = Build(Sources{
		Now: func() time.Time { return obtainWednesday },
		Units: []packets.UnitMst{
			{ID: 10017, UnitName: "Vargas", Rarity: 5, Element: 1},
			{ID: 860217, UnitName: "Vargas, Fire God", Rarity: 7, Element: 1},
			{ID: 30030, UnitName: "Mossy", Rarity: 1, Element: 3},
			{ID: 60142, UnitName: "Mimic", Rarity: 3, Element: 6},
			{ID: 20017, UnitName: "Selena", Rarity: 5, Element: 2},
		},
		Areas: []packets.AreaMst{{AreaID: 100, Name: "Mistral", LandID: 1}, {AreaID: 9900, Name: "Metal Parade", LandID: 99}},
		Dungeons: []packets.DungeonMst{
			{DungeonID: 1000, Name: "Adventurer's Prairie", AreaID: 100, LandID: 1},
			{DungeonID: 1100, Name: "Cave of Flames", AreaID: 100, LandID: 1},
			{DungeonID: 9000, Name: "Metal Parade", AreaID: 9900, LandID: 99},
			{DungeonID: 9001, Name: "Jewel Vault", LandID: 99},
			{DungeonID: 9002, Name: "Hunter Zone", LandID: 99, DungeonType: 1},
			{DungeonID: 20000, Name: "Iron District", LandID: 100, DungeonType: 7},
		},
		Missions: []packets.MissionMst{
			{ID: 1, NameKey: "Basics of Battle", LandID: 1, AreaID: 100, DungeonID: 1000},
			{ID: 10, NameKey: "Start of Adventure", LandID: 1, AreaID: 100, DungeonID: 1000, EnergyUse: 3},
			{ID: 11, NameKey: "Monsters of the Prairie", LandID: 1, AreaID: 100, DungeonID: 1000, EnergyUse: 5},
			{ID: 20, NameKey: "Cave of Dancing Flames", LandID: 1, AreaID: 100, DungeonID: 1100, EnergyUse: 3},
			{ID: 30, NameKey: "No Fight", LandID: 1, AreaID: 100, DungeonID: 1100},
			{ID: 9100, NameKey: "Metal Slimes Lv. 1", LandID: 99, AreaID: 9900, DungeonID: 9000, EnergyUse: 10},
			{ID: 9200, NameKey: "Jewel Ghosts", LandID: 99, DungeonID: 9001, EnergyUse: 0},
			{ID: 9300, NameKey: "Hunter Trial", LandID: 99, DungeonID: 9002},
			{ID: 20100, NameKey: "New First Steps", LandID: 100, DungeonID: 20000},
		},
		LoginCampaign: LoginCampaign{StartMs: obtainWednesday.Add(-48 * time.Hour).UnixMilli(), TotalDays: 25, Days: 25},
	})
	f.captures = map[int32][]Capture{
		1:     {{Unit: 30030, Percent: 100}},                             // tutorial: left out
		10:    {{Unit: 30030, Percent: 25}, {Unit: 10017, Percent: 5}},   // Mossy, and the previous form of Vargas, Fire God
		11:    {{Unit: 30030, Percent: 40}},                              // same chance as 20, more expensive
		20:    {{Unit: 30030, Percent: 40}, {Unit: 99999, Percent: 50}},  // unknown unit: left out
		30:    {{Unit: 10017, Percent: 100}},                             // no battle: left out
		9100:  {{Unit: 60142, Percent: 80}, {Unit: 30030, Percent: 250}}, // Vortex, on Wednesdays; chance capped
		9200:  {{Unit: 60142, Percent: 10}, {Unit: 20017, Percent: 0}},   // Vortex, with a key; zero chance: left out
		9300:  {{Unit: 10017, Percent: 100}},                             // Frontier Hunter: off the map
		20100: {{Unit: 10017, Percent: 100}},                             // another land
	}
	f.rewards = []UnitReward{
		{Kind: RewardFirstClear, Unit: 10017, Count: 1, Mission: 20},
		{Kind: RewardFirstClear, Unit: 10017, Count: 1, Mission: 9300}, // off the map: left out
		{Kind: RewardFirstClear, Unit: 10017, Count: 1, Mission: 30},   // no battle: left out
		{Kind: RewardLogin, Unit: 60142, Count: 2, Day: 4},
		{Kind: RewardPoints, Unit: 60142, Count: 1, Cost: 650, Milestone: true, Title: "Mimic"},
		{Kind: RewardPoints, Unit: 424242, Count: 1, Cost: 10}, // unknown unit: left out
	}
	SetObtainTables(func() ObtainTables {
		return ObtainTables{
			Captures: func() func(int32) []Capture {
				f.builds++
				return func(mission int32) []Capture {
					f.replays++
					return f.captures[mission]
				}
			},
			Rewards: func() []UnitReward { return f.rewards },
			Stamp:   func() any { return f.stamp },
			Closed: func(now int64) func(int32) bool {
				return func(mission int32) bool {
					opens, ok := f.closed[mission]
					return ok && now < opens
				}
			},
			Live: MissionLive{
				Archived: func(id int32) bool { return id != 30 },
				Handmade: func(id int32) bool { return f.hand[id] },
				Vortex: func() VortexSources {
					var src VortexSources
					src.Day[2] = []int32{9000} // Wednesday
					src.Keyed = []int32{9001}
					return src
				},
			},
		}
	})
	// The evolution line: Vargas evolves into Vargas, Fire God.
	SetUnitTables(func() UnitTables { return UnitTables{Evos: []packets.UnitEvoMst{{UnitID: 10017, EvoUnitID: 860217}}} })
	t.Cleanup(func() { SetObtainTables(nil); SetUnitTables(nil) })
	return f
}

// obtained returns a unit's captures and rewards, in plain form.
func obtained(s *Snapshot, unit int32, at time.Time) (captures []int32, rewards []string) {
	for _, src := range s.UnitSources(unit, at) {
		switch src.Kind {
		case SourceKindCapture:
			captures = append(captures, src.Mission)
		case SourceKindReward:
			rewards = append(rewards, src.Reward)
		}
	}
	return captures, rewards
}

func TestObtainIndex(t *testing.T) {
	f := newObtainFixture(t)
	s, at := f.s, obtainWednesday

	st := s.ObtainStats(at)
	// Indexed: 10, 11, 20 (map), 9100 and 9200 (Vortex); not the tutorial, the mission
	// without a battle, the Frontier Hunter, the other land.
	if st.Missions != 5 || st.Captures != 7 || st.Units != 3 || st.Rewards != 3 {
		t.Fatalf("index: %+v", st)
	}
	if f.builds != 1 || f.replays != 5 {
		t.Fatalf("replay: %d preparation(s), %d mission(s)", f.builds, f.replays)
	}

	// Mossy: best chance first (9100 capped at 100), then at equal chance the cheapest
	// mission (20 before 11), then 10.
	src := s.UnitSources(30030, at)
	if len(src) != 4 {
		t.Fatalf("Mossy: %+v", src)
	}
	var got []int32
	for _, x := range src {
		got = append(got, x.Mission)
	}
	if !slices.Equal(got, []int32{9100, 20, 11, 10}) {
		t.Fatalf("order of the captures: %v", got)
	}
	if x := src[0]; x.Percent != 100 || !x.Vortex || x.OffDay || x.Title != "Metal Slimes Lv. 1" || x.Place != "Metal Parade" || x.Energy != 10 || !x.Now() {
		t.Errorf("capture in the Vortex: %+v", x)
	}
	if x := src[1]; x.Percent != 40 || x.Vortex || x.Title != "Cave of Dancing Flames" || x.Place != "Mistral · Cave of Flames" || x.Energy != 3 || x.Unit != 30030 {
		t.Errorf("capture on the map: %+v", x)
	}

	// Vargas, Fire God: nothing of its own; its previous form is captured (10) and won (20).
	caps, rew := obtained(s, 860217, at)
	if !slices.Equal(caps, []int32{10}) || !slices.Equal(rew, []string{RewardFirstClear}) {
		t.Fatalf("Vargas, Fire God: captures %v, rewards %v", caps, rew)
	}
	for _, x := range s.UnitSources(860217, at) {
		if x.Unit != 10017 {
			t.Errorf("form obtained: %+v", x)
		}
	}
	// Mimic: the Vortex (9100 today, 9200 with a key), the login campaign, a tier.
	caps, rew = obtained(s, 60142, at)
	if !slices.Equal(caps, []int32{9100, 9200}) || !slices.Equal(rew, []string{RewardLogin, RewardPoints}) {
		t.Fatalf("Mimic: captures %v, rewards %v", caps, rew)
	}
	for _, x := range s.UnitSources(60142, at) {
		switch {
		case x.Mission == 9200 && (!x.Keyed || x.OffDay || !x.Now()):
			t.Errorf("key dungeon: %+v", x)
		case x.Reward == RewardLogin && (x.Day != 4 || x.Count != 2):
			t.Errorf("campaign: %+v", x)
		case x.Reward == RewardPoints && (x.Price != 650 || !x.Milestone || x.Title != "Mimic"):
			t.Errorf("tier: %+v", x)
		}
	}
	// Selena: zero chance, no source.
	if src := s.UnitSources(20017, at); len(src) != 0 {
		t.Fatalf("Selena: %+v", src)
	}

	// Thursday: the Wednesday dungeon is not open; it comes after what is.
	thursday := at.Add(24 * time.Hour)
	src = s.UnitSources(60142, thursday)
	if len(src) != 4 || src[len(src)-1].Mission != 9100 || !src[len(src)-1].OffDay || src[len(src)-1].Now() || src[0].Mission != 9200 {
		t.Fatalf("Mimic on Thursday: %+v", src)
	}
	av := s.Availability(thursday)
	if !av.Capture[60142] || !av.Capture[30030] || !av.Capture[10017] || av.Capture[860217] || av.Capture[20017] || len(av.Capture) != 3 {
		t.Errorf("to capture on Thursday: %v", av.Capture)
	}
	if !av.Reward[10017] || !av.Reward[60142] || len(av.Reward) != 2 {
		t.Errorf("as a reward: %v", av.Reward)
	}
	if f.builds != 1 {
		t.Fatalf("index rebuilt: %d", f.builds)
	}
}

// What the game hides: a mission that a window closes is no longer a source, nor is its
// first-clear reward.
// X39: a capture guaranteed until the first clear counts as certain, and says what follows.
func TestObtainFirstClearCapture(t *testing.T) {
	f := newObtainFixture(t)
	f.captures[11] = []Capture{{Unit: 30030, Percent: 100, First: true}}
	f.captures[10] = []Capture{{Unit: 30030, Percent: 100, First: true, After: 25}}
	got := map[int32]UnitSource{}
	for _, src := range f.s.UnitSources(30030, obtainWednesday) {
		if src.Kind == SourceKindCapture {
			got[src.Mission] = src
		}
	}
	if x := got[11]; !x.First || x.Percent != 100 || x.After != 0 {
		t.Errorf("then never again: %+v", x)
	}
	if x := got[10]; !x.First || x.Percent != 100 || x.After != 25 {
		t.Errorf("then 25%%: %+v", x)
	}
	if x := got[20]; x.First || x.Percent != 40 {
		t.Errorf("normal capture: %+v", x)
	}
	info, ok := f.s.MissionInfo(11, obtainWednesday)
	if !ok || len(info.Captures) != 1 || !info.Captures[0].First || info.Captures[0].Percent != 100 || info.Captures[0].After != 0 {
		t.Errorf("mission page: %+v", info.Captures)
	}
}

func TestObtainHidesClosedMissions(t *testing.T) {
	f := newObtainFixture(t)
	s, at := f.s, obtainWednesday
	opens := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).Unix()
	f.closed[20], f.closed[9200] = opens, opens
	caps, _ := obtained(s, 30030, at)
	if !slices.Equal(caps, []int32{9100, 11, 10}) { // 20 closed
		t.Fatalf("Mossy: %v", caps)
	}
	caps, rew := obtained(s, 10017, at)
	if !slices.Equal(caps, []int32{10}) || len(rew) != 0 {
		t.Fatalf("Vargas: captures %v, rewards %v", caps, rew)
	}
	caps, _ = obtained(s, 60142, at)
	if !slices.Equal(caps, []int32{9100}) {
		t.Fatalf("Mimic: %v", caps)
	}
	if av := s.Availability(at); av.Reward[10017] || !av.Capture[10017] {
		t.Errorf("availability: %+v", av)
	}
	// The window open: everything comes back, without rebuilding the index (windows are read
	// at question time).
	later := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) // a Wednesday
	caps, rew = obtained(s, 10017, later)
	if !slices.Equal(caps, []int32{10}) || !slices.Equal(rew, []string{RewardFirstClear}) {
		t.Fatalf("Vargas after the opening: %v %v", caps, rew)
	}
	if f.builds != 1 {
		t.Fatalf("index rebuilt: %d", f.builds)
	}
	// Without a login campaign: its reward is not shown.
	s2 := Build(Sources{Units: []packets.UnitMst{{ID: 60142, UnitName: "Mimic"}}})
	if _, rew := obtained(s2, 60142, at); !slices.Equal(rew, []string{RewardPoints}) {
		t.Fatalf("no campaign: %v", rew)
	}
}

// The index is built once; it is rebuilt when its stamp changes (reloaded at most every
// 30 s), when a handmade battle appears, and every ten minutes as long as the server
// serves some.
func TestObtainIndexRefresh(t *testing.T) {
	f := newObtainFixture(t)
	s, at := f.s, obtainWednesday
	for i := 0; i < 50; i++ {
		s.UnitSources(30030, at.Add(time.Duration(i)*time.Second/2))
		s.Availability(at)
	}
	if f.builds != 1 {
		t.Fatalf("builds: %d", f.builds)
	}
	// The stamp changes (capture.json, tuning.json): seen at the next reload.
	f.stamp = 1
	f.captures[10] = []Capture{{Unit: 30030, Percent: 90}}
	if src := s.UnitSources(30030, at.Add(29*time.Second)); f.builds != 1 || src[1].Mission != 20 {
		t.Fatalf("reread too early: %d", f.builds)
	}
	src := s.UnitSources(30030, at.Add(31*time.Second))
	if f.builds != 2 || src[1].Mission != 10 || src[1].Percent != 90 {
		t.Fatalf("fingerprint changed: %d builds, %+v", f.builds, src[1])
	}
	// Ten minutes later, without a handmade battle: nothing to rebuild.
	at = at.Add(20 * time.Minute)
	if s.ObtainStats(at); f.builds != 2 {
		t.Fatalf("rebuilt for no reason: %d", f.builds)
	}
	// A handmade battle appears: rebuilt at the reload, then every ten minutes.
	f.hand[20] = true
	if s.ObtainStats(at.Add(31 * time.Second)); f.builds != 3 {
		t.Fatalf("hand-made battle: %d", f.builds)
	}
	if s.ObtainStats(at.Add(5 * time.Minute)); f.builds != 3 {
		t.Fatalf("rebuilt before ten minutes: %d", f.builds)
	}
	if s.ObtainStats(at.Add(11 * time.Minute)); f.builds != 4 {
		t.Fatalf("not rebuilt after ten minutes: %d", f.builds)
	}
	// Another snapshot, or a requested reset: a fresh index.
	ResetObtain()
	if s.ObtainStats(at.Add(11 * time.Minute)); f.builds != 5 {
		t.Fatalf("forgetting: %d", f.builds)
	}
}

// The "where to get it" filter of the list.
func TestListUnitsObtain(t *testing.T) {
	f := newObtainFixture(t)
	ids := func(source string) []int32 {
		var out []int32
		for _, u := range f.s.ListUnits(UnitFilter{Source: source}, obtainWednesday) {
			out = append(out, u.ID)
		}
		return out
	}
	if got := ids(SourceCapture); !slices.Equal(got, []int32{10017, 60142, 30030}) {
		t.Fatalf("to capture: %v", got)
	}
	if got := ids(SourceReward); !slices.Equal(got, []int32{10017, 60142}) {
		t.Fatalf("as a reward: %v", got)
	}
	if got := ids(SourceSummon); len(got) != 0 {
		t.Fatalf("summonable: %v", got)
	}
	if got := ids(SourceNow); !slices.Equal(got, []int32{10017, 60142, 30030}) {
		t.Fatalf("obtainable now: %v", got)
	}
	if !slices.Equal(UnitSourceFilters, []string{SourceNow, SourceSummon, SourceBazaar, SourceCapture, SourceReward}) {
		t.Fatalf("filters: %v", UnitSourceFilters)
	}
}
