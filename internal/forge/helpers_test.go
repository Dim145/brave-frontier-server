package forge

// Shared test tools: a small handwritten game map (no game data in the
// repository) and the reset of the forge's global state (the C++ statics).

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// fakeCache is a tiny MST cache.
//
//	zone 100 (category) ⊃ zone 110: dungeons 1100 (quests 11001, 11002) and 1101 (trial, 11011)
//	zone 120: dungeon 1200 (quests 12001, 12002)
//	units: 10011 Burny (fire) -> 10012 -> 10013, 20011 Wavy (water), 30011 Rocky (earth), 50011 (light)
type fakeCache struct {
	missions  []packets.MissionMst
	dungeons  []packets.DungeonMst
	areas     []packets.AreaMst
	units     []packets.UnitMst
	evos      []packets.UnitEvoMst
	items     []packets.ItemMst
	byDungeon util.SortedMap[int32, []int32]
}

func (c *fakeCache) MissionMst() []packets.MissionMst { return c.missions }
func (c *fakeCache) DungeonMst() []packets.DungeonMst { return c.dungeons }
func (c *fakeCache) AreaMst() []packets.AreaMst       { return c.areas }
func (c *fakeCache) UnitMst() []packets.UnitMst       { return c.units }
func (c *fakeCache) UnitEvoMst() []packets.UnitEvoMst { return c.evos }
func (c *fakeCache) ItemMst() []packets.ItemMst       { return c.items }
func (c *fakeCache) MissionsByDungeon() *util.SortedMap[int32, []int32] {
	return &c.byDungeon
}

func newFakeCache() *fakeCache {
	c := &fakeCache{}
	mission := func(id, dungeon, area int32, name string) {
		c.missions = append(c.missions, packets.MissionMst{ID: packets.I32Str(id), DungeonID: packets.I32Str(dungeon),
			AreaID: packets.I32Str(area), NameKey: name})
		list, _ := c.byDungeon.Get(dungeon)
		c.byDungeon.Set(dungeon, append(list, id))
	}
	mission(11001, 1100, 110, "Forest I")
	mission(11002, 1100, 110, "Forest II")
	mission(11011, 1101, 110, "Trial A")
	mission(12001, 1200, 120, "Cave I")
	mission(12002, 1200, 120, "Cave II")
	c.dungeons = []packets.DungeonMst{
		{DungeonID: 1100, AreaID: 110, DungeonType: 1},
		{DungeonID: 1101, AreaID: 110, DungeonType: 2},
		{DungeonID: 1200, AreaID: 120, DungeonType: 1},
	}
	parent := "100"
	c.areas = []packets.AreaMst{{AreaID: 100}, {AreaID: 110, ParentAreaID: &parent}, {AreaID: 120}}
	unit := func(id, element, cost, rarity int32, name string, hp int32) {
		c.units = append(c.units, packets.UnitMst{ID: packets.I32Str(id), Element: packets.I32Str(element),
			Cost: packets.I32Str(cost), Rarity: packets.I32Str(rarity), UnitName: name, MaxHp: packets.I32Str(hp),
			MaxAtk: packets.I32Str(hp / 2), MaxDef: packets.I32Str(hp / 3), MaxRec: packets.I32Str(hp / 4)})
	}
	unit(10011, 1, 5, 2, "Burny", 1000)
	unit(10012, 1, 8, 3, "Burnoff", 2000)
	unit(10013, 1, 12, 4, "Burnout", 3000)
	unit(20011, 2, 5, 2, "Wavy", 1100)
	unit(30011, 3, 6, 3, "Rocky", 1200)
	unit(50011, 5, 20, 5, "Lumen", 6000)
	c.evos = []packets.UnitEvoMst{{UnitID: 10011, EvoUnitID: 10012}, {UnitID: 10012, EvoUnitID: 10013}}
	c.items = []packets.ItemMst{{ID: 20000}, {ID: 22400}}
	return c
}

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// resetForge resets the forge's global state and installs the test map;
// balanceRoot is the balance root ("": disabled).
func resetForge(t *testing.T, balanceRoot string) *fakeCache {
	t.Helper()
	c := newFakeCache()
	SetLogger(quietLog)
	sources.cache = func() CacheData { return c }
	sources.unitArchived = func(id uint32) bool { return id == 10011 || id == 20011 }
	sources.gachaKnown = func(id uint32) bool { return id == 3000 || id == 11960 }
	gmeHooks.Store(&GmeHooks{
		BorrowedHelper:  func(id string) bool { return id != "" && id != "0" },
		IsOwnHelperID:   func(id string) bool { return strings.HasPrefix(id, "MYUNIT") && len(id) > 6 },
		OwnHelperUnitID: testOwnHelperUnitID,
	})

	registry.mu.Lock()
	registry.mst = map[string]MstStatus{}
	registry.archive = map[string]ArchiveStatus{}
	registry.rules = RulesStatus{}
	registry.starter = StarterStatus{}
	registry.balanceRoot = ""
	registry.bootedAt = 0
	registry.mu.Unlock()

	mstState.Lock()
	mstState.balanceRoot = balanceRoot
	mstState.consumed = map[string]bool{}
	mstState.texts = map[string]*string{}
	mstState.Unlock()
	archiveState.Lock()
	archiveState.consumed = map[string]bool{}
	archiveState.Unlock()
	mapIndexOnce.Lock()
	mapIndexOnce.built = nil
	mapIndexOnce.Unlock()
	rulesState = newRulesLive()
	starterState.Lock()
	starterState.looked, starterState.seen = false, nil
	starterState.pack, starterState.status = DefaultStarterPack(), StarterStatus{}
	starterState.Unlock()
	tuningState.Lock()
	tuningState.file, tuningState.values = liveFile{}, DefaultTuning()
	tuningState.Unlock()
	captureState.Lock()
	captureState.file = liveFile{}
	captureState.rules.Store(&CaptureRules{})
	captureState.Unlock()
	clearsState.Lock()
	clearsState.open = map[string]openRun{}
	clearsState.missions = util.SortedMap[int32, *clearAggregate]{}
	clearsState.since, clearsState.records, clearsState.skippedLines = 0, 0, 0
	clearsState.cached, clearsState.dirty = "", true
	clearsState.Unlock()
	clearsPath.Lock()
	clearsPath.path, clearsPath.baseDir = "", ""
	clearsPath.Unlock()
	repeatRegistry.Lock()
	repeatRegistry.m = map[int32]*repeatEntry{}
	repeatRegistry.Unlock()
	return c
}

func testOwnHelperUnitID(id string) (int64, bool) {
	if !strings.HasPrefix(id, "MYUNIT") || len(id) == 6 {
		return 0, false
	}
	v, err := strconv.ParseInt(id[6:], 10, 64)
	return v, err == nil
}

// writeFile writes a test file (directories created).
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repoRoot returns the repository root (for data/, ignored by git).
func repoRoot() string { return filepath.Join("..", "..") }

// testDB returns a fresh SQLite database, migrated as at startup.
func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quietLog))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return time.Now().Unix() },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	return d
}
