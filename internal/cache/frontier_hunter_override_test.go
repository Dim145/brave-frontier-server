package cache_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
)

// TestHunterEventOverride checks extension X7 (docs/intended-deviations.md), on the oracle's data. A
// hook that names an event puts its row in service instead of the last one: dates open from 2015
// to 2038, active id, permits of its dungeon; the table leaves whole and the other rows, the last
// one included, keep their dates. A hook that names an id absent from the table changes nothing:
// the last row, as without a hook.
func TestHunterEventOverride(t *testing.T) {
	ref := cachetest.Load(t)
	served := ref.Cache.InitializeResp().Challenge
	n := len(served)
	if n < 3 {
		t.Skip("challenge_mst too short")
	}
	last, wanted := int32(served[n-1].ID), int32(served[n-3].ID)
	if ref.Cache.ActiveChallengeID() != last {
		t.Fatalf("without hook: event %d in service, last row %d", ref.Cache.ActiveChallengeID(), last)
	}
	boot := func(hook func(cache.HunterEventTables) (int32, bool)) (*cache.ServerCache, []string) {
		t.Helper()
		var logs cachetest.Logs
		c := cache.New()
		if err := c.Setup(ref.File.Server(), cache.Options{BaseDir: ref.File.Dir, BindHostname: ref.File.BindHostname(), Log: logs.Logger(),
			Now: func() time.Time { return cachetest.OracleBoot }, Forge: cache.ForgeHooks{HunterEvent: hook}}); err != nil {
			t.Fatal(err)
		}
		return c, logs.Messages()
	}
	const opened, closes = packets.Datetime(1420070400 * 1000), packets.Datetime(2145916800 * 1000)
	open := func(r *packets.ChallengeMst) bool {
		return r.StartData == opened && r.EndData == closes && r.CntStartData == opened && r.CntEndData == closes &&
			r.RankStartData == opened && r.RankEndData == closes
	}

	// 1. The hook names the third-to-last event. It sees the merged table before any date is
	// forced, the quests and missions as they will be loaded, and the archive.
	var raw []packets.ChallengeMst
	var quests []packets.ChallengeMisMst
	var missions []packets.MissionMst
	var archiveDir string
	c, logs := boot(func(tables cache.HunterEventTables) (int32, bool) {
		raw = slices.Clone(tables.Events)
		var err error
		if quests, err = tables.Quests(); err != nil {
			t.Errorf("quests: %v", err)
		}
		if missions, err = tables.Missions(); err != nil {
			t.Errorf("missions : %v", err)
		}
		archiveDir = tables.ArchiveDir
		return wanted, true
	})
	if len(raw) != n || open(&raw[n-1]) || open(&raw[n-3]) {
		t.Fatalf("table shown to the hook: %d row(s), dates already forced", len(raw))
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "mission.json")); err != nil {
		t.Errorf("archive shown to the hook (%q): %v", archiveDir, err)
	}
	if !reflect.DeepEqual(quests, c.InitializeResp().ChallengeMis) || len(quests) == 0 {
		t.Errorf("quests shown to the hook: %d, loaded afterwards: %d", len(quests), len(c.InitializeResp().ChallengeMis))
	}
	if c.ActiveChallengeID() != wanted {
		t.Fatalf("event in service %d, wanted %d", c.ActiveChallengeID(), wanted)
	}
	rows := c.InitializeResp().Challenge
	if len(rows) != n {
		t.Fatalf("%d row(s) in Initialize, %d in the table", len(rows), n)
	}
	for i := range rows {
		if int32(rows[i].ID) == wanted {
			want := raw[i]
			want.StartData, want.EndData, want.CntStartData, want.CntEndData, want.RankStartData, want.RankEndData =
				opened, closes, opened, closes, opened, closes
			if !open(&rows[i]) || !reflect.DeepEqual(rows[i], want) {
				t.Errorf("the chosen row (%d): %+v", wanted, rows[i])
			}
			continue
		}
		if !reflect.DeepEqual(rows[i], raw[i]) {
			t.Errorf("row %d (event %d) changed", i, int32(rows[i].ID))
		}
	}
	if want := fmt.Sprintf("ServerCache: Frontier Hunter event %d advertised as running (all 97 rows expired by 2022)", wanted); !slices.Contains(logs, want) {
		t.Errorf("journal : %q absent", want)
	}
	permits, origin := c.ChallengePermits(), ref.Cache.ChallengePermits()
	if dungeon := int32(served[n-3].DungeonID); !permits.Dungeons.Contains(dungeon) || permits.Dungeons.Len() != 1 || permits.Missions.Len() == 0 {
		t.Errorf("permits: dungeon %d expected alone, %d dungeon(s), %d mission(s)", dungeon, permits.Dungeons.Len(), permits.Missions.Len())
	}
	if dungeon := int32(served[n-1].DungeonID); !origin.Dungeons.Contains(dungeon) || permits.Dungeons.Contains(dungeon) {
		t.Errorf("dungeon %d of the last row should have left the permits", dungeon)
	}
	for _, q := range quests {
		if int32(q.ID) == wanted && !permits.Missions.Contains(int32(q.MissionID)) {
			t.Errorf("quest %d of event %d is not permitted", int32(q.MissionID), wanted)
		}
	}
	// The missions shown to the hook are those from which the cache takes the permits: the
	// missions of the event's dungeon, no more, no less.
	var inDungeon []int32
	for i := range missions {
		if int32(missions[i].DungeonID) == int32(served[n-3].DungeonID) {
			inDungeon = append(inDungeon, int32(missions[i].ID))
		}
	}
	slices.Sort(inDungeon)
	if got := permits.Missions.Values(); len(inDungeon) == 0 || !slices.Equal(got, slices.Compact(inDungeon)) {
		t.Errorf("dungeon missions shown to the hook: %v, permits: %v", inDungeon, got)
	}

	// 2. An id the table does not have: the last row, exactly as without a hook.
	c, _ = boot(func(cache.HunterEventTables) (int32, bool) { return 2_000_000_000, true })
	if c.ActiveChallengeID() != last || !reflect.DeepEqual(c.InitializeResp().Challenge, served) {
		t.Fatalf("missing id: event %d in service, last row %d", c.ActiveChallengeID(), last)
	}
	if !reflect.DeepEqual(c.ChallengePermits().Missions.Values(), origin.Missions.Values()) {
		t.Error("missing id: the permits are not the original ones")
	}
}
