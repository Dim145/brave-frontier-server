package catalog

import (
	"runtime"
	"sort"
	"testing"
	"time"

	"bfserver/internal/forge"
)

// TestOracleObtainIndex checks the capture and reward index on the oracle's data: its
// size, its cost (time, memory), and a few known truths.
func TestOracleObtainIndex(t *testing.T) {
	useOracle(t)
	SetObtainTables(nil)
	t.Cleanup(ResetObtain)
	s := Build(ServerSources())
	at := time.Date(2026, 11, 11, 11, 11, 0, 0, time.UTC)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	st := s.ObtainStats(at)
	first := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("index: %d missions, %d (unit, mission) pairs, %d capturable units, %d rewards; built in %v (call: %v); heap kept: %d KiB; allocated during the build: %d MiB",
		st.Missions, st.Captures, st.Units, st.Rewards, st.Took.Round(time.Millisecond), first.Round(time.Millisecond),
		(int64(after.HeapAlloc)-int64(before.HeapAlloc))/1024, (after.TotalAlloc-before.TotalAlloc)>>20)
	if st.Missions < 1000 || st.Captures < 3000 || st.Units < 100 || st.Rewards < 50 {
		t.Fatalf("index too small: %+v", st)
	}
	// A second question rebuilds nothing.
	start = time.Now()
	if again := s.ObtainStats(at.Add(time.Second)); again != st {
		t.Errorf("index rebuilt: %+v", again)
	}
	if d := time.Since(start); d > 5*time.Millisecond {
		t.Errorf("second question: %v", d)
	}

	// Time of a question per unit, and the most loaded units.
	type load struct {
		id int32
		n  int
	}
	var loads []load
	start = time.Now()
	asked := 0
	for _, u := range s.Units() {
		if PlaceholderName(u.Name) {
			continue
		}
		n := 0
		for _, src := range s.UnitSources(u.ID, at) {
			if src.Kind == SourceKindCapture || src.Kind == SourceKindReward {
				n++
			}
		}
		asked++
		if n > 0 {
			loads = append(loads, load{u.ID, n})
		}
	}
	per := time.Since(start) / time.Duration(max(asked, 1))
	sort.Slice(loads, func(i, j int) bool { return loads[i].n > loads[j].n })
	t.Logf("UnitSources: %d named units, %v per unit; %d have a capture or a reward (themselves or an earlier form); the busiest: %s, %d entries",
		asked, per, len(loads), s.UnitName(loads[0].id), loads[0].n)
	if per > 2*time.Millisecond {
		t.Errorf("UnitSources too slow: %v per unit", per)
	}
	start = time.Now()
	av := s.Availability(at)
	t.Logf("Availability: %v; %d units to capture today, %d as a reward", time.Since(start).Round(time.Microsecond), len(av.Capture), len(av.Reward))

	// What the index shows is on the map or in the Vortex, outside the tutorial, with a
	// battle.
	live := ServerMissionLive()
	for _, u := range s.Units() {
		for _, src := range s.UnitSources(u.ID, at) {
			if src.Kind != SourceKindCapture && !(src.Kind == SourceKindReward && src.Reward == RewardFirstClear) {
				continue
			}
			m, ok := s.Mission(src.Mission)
			if !ok || m.ID <= 2 || !live.Archived(m.ID) || (m.Land >= vortexLand && !src.Vortex) || m.Land > vortexLand {
				t.Fatalf("source off the map: %+v (mission %+v)", src, m)
			}
			if src.Kind == SourceKindCapture && (src.Percent <= 0 || src.Percent > 100 || src.Title == "") {
				t.Fatalf("malformed capture: %+v", src)
			}
		}
	}
	// Burny can be captured in "Cave of Dancing Flames" (mission 20), on the map.
	found := false
	for _, src := range s.UnitSources(10030, at) {
		found = found || (src.Kind == SourceKindCapture && src.Mission == 20)
	}
	if !found {
		t.Errorf("Burny (10030): no capture in mission 20: %+v", s.UnitSources(10030, at))
	}

	// The rules.json windows, read by the game's functions: a closed window hides
	// mission 20; a progression lock on mission 11 hides nothing.
	SetObtainTables(func() ObtainTables {
		tables := ServerObtainTables()
		tables.Live.Rules = func() *forge.RulesSnapshot {
			p := forge.ValidateRules([]byte(`{"format": 1,
			 "schedules": [{"id": "later", "missions": [20], "open": "2099-01-01 08:00:00"}],
			 "unlocks": [{"id": "after-10", "missions": [11], "needs": [10]}]}`))
			if p.Snapshot == nil || len(p.Snapshot.Schedules) != 1 || len(p.RuleErrors) != 0 {
				t.Fatalf("rules rejected: %s %+v", p.Error, p.RuleErrors)
			}
			return p.Snapshot
		}
		return tables
	})
	t.Cleanup(func() { SetObtainTables(nil) })
	missions := func(unit int32) map[int32]bool {
		out := map[int32]bool{}
		for _, src := range s.UnitSources(unit, at) {
			if src.Kind == SourceKindCapture {
				out[src.Mission] = true
			}
		}
		return out
	}
	if got := missions(10030); got[20] || len(got) == 0 {
		t.Errorf("mission 20 closed by a window, still shown: %v", got)
	}
	shown := false
	for _, u := range s.Units() {
		shown = shown || missions(u.ID)[11]
	}
	if !shown {
		t.Error("mission 11: a progression lock hid it")
	}
}
