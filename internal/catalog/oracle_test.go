package catalog

import (
	"context"
	"io"
	"log/slog"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
)

var oracleOnce sync.Once

// useOracle loads the oracle's cache, archives and rotations, as at server startup (once
// per process). Skips the test without data.
func useOracle(t *testing.T) {
	t.Helper()
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	oracleOnce.Do(func() {
		quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
		gme.SetLogger(quiet)
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		archive.MissionArchiverInstance().Setup(context.Background(), server, l.Cache, opts)
		archive.GachaArchiverInstance().Setup(server, l.Cache, opts)
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		dir := l.File.Resolve(root)
		summon.LoadSelectorRotation()
		summon.LoadSummonRotation(dir)
		events.LoadLoginCampaignArchive(dir)
		if err := events.LoadEventRotation(dir); err != nil {
			t.Fatal(err)
		}
	})
}

// The oracle's data: the week of the reference GachaList dump features 16920, 11300 and
// 15800 (summon_test.go); the chances of each gate add up to 100 % and equal those of
// summonUnits.php.
func TestOracleCatalog(t *testing.T) {
	useOracle(t)
	s := Build(ServerSources())
	c := s.Counts()
	if c.Units < 1000 || c.Items < 100 || c.Missions < 1000 || c.Gates < 10 || c.Tiles == 0 || c.Dungeons == 0 {
		t.Fatalf("oracle catalog: %+v", c)
	}
	at := time.Date(2026, 11, 7, 17, 55, 43, 0, time.UTC)
	w := s.Week(at)
	var featured []int32
	for _, g := range w.Featured {
		featured = append(featured, g.ID)
		if g.Art == "" || g.Title == "" || g.Units == 0 {
			t.Errorf("featured gate without an image, title or pool: %+v", g)
		}
	}
	if !slices.Equal(featured, []int32{16920, 11300, 15800}) || len(w.Next) != 3 {
		t.Errorf("featured: %v (next %d)", featured, len(w.Next))
	}
	if len(w.Selector.Units) != 10 {
		t.Errorf("selector: %+v", w.Selector)
	}

	units := summon.SummonUnitsAt(at.Unix())
	want := map[[2]int32]float64{}
	for _, u := range units.Units {
		for _, share := range u.In {
			want[[2]int32{int32(share.Gate), int32(u.ID)}] = share.Percent
		}
	}
	checked := 0
	for _, g := range s.Gates() {
		if g.TotalWeight == 0 {
			continue
		}
		sum := 0.0
		for _, p := range g.Pool {
			sum += p.Percent
			if w, ok := want[[2]int32{g.ID, p.UnitID}]; ok {
				checked++
				if math.Abs(w-p.Percent) > 1e-9 {
					t.Errorf("gate %d, unit %d: %.6f %%, summonUnits.php %.6f %%", g.ID, p.UnitID, p.Percent, w)
				}
			}
		}
		if math.Abs(sum-100) > 1e-6 {
			t.Errorf("gate %d: total chances %.6f %%", g.ID, sum)
		}
	}
	if checked == 0 {
		t.Error("no chance compared with summonUnits.php")
	}
	m := s.At(at)
	if m.Hunter.Ends-m.Hunter.Starts != 7*86400 || m.Colosseum.ID != "202611" {
		t.Errorf("moment: %+v %+v", m.Hunter, m.Colosseum)
	}
	// The forms of Vargas, in id order (evolution line).
	hits := s.SearchUnits(ParseQuery("vargas"), 5)
	if len(hits) != 5 || hits[0].ID != 10011 || hits[1].ID != 10012 {
		t.Errorf("search \"vargas\": %+v", hits)
	}
	if hits := s.SearchUnits(ParseQuery("fire god vargas"), 5); len(hits) == 0 || hits[0].ID != 10014 {
		t.Errorf("search \"fire god vargas\": %+v", hits)
	}
}
