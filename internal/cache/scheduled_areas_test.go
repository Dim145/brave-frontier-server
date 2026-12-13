package cache_test

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
)

// TestScheduledAreasNotDuplicates checks extension E59 (docs/intended-deviations.md), on the
// oracle's data: a Vortex area that rules.json names is not hidden as a duplicate (its banners
// already another area's); empty and untranslated areas stay hidden.
func TestScheduledAreasNotDuplicates(t *testing.T) {
	ref := cachetest.Load(t)
	hidden := ref.Cache.VortexHiddenAreas()
	named := map[int32]bool{}
	for _, a := range hidden.Values() {
		named[a] = true
	}
	var logs cachetest.Logs
	c := cache.New()
	if err := c.Setup(ref.File.Server(), cache.Options{BaseDir: ref.File.Dir, BindHostname: ref.File.BindHostname(), Log: logs.Logger(),
		Now:   func() time.Time { return cachetest.OracleBoot },
		Forge: cache.ForgeHooks{ScheduledAreas: func() map[int32]bool { return named }}}); err != nil {
		t.Fatal(err)
	}
	const kDuplicates = 21 // oracleBootLogs: "21 duplicate"
	if got, want := c.VortexHiddenAreas().Len(), hidden.Len()-kDuplicates; got != want {
		t.Errorf("%d hidden area(s) with every hidden area named, want %d", got, want)
	}
	var tiles, kept bool
	for _, m := range logs.Messages() {
		tiles = tiles || strings.Contains(m, ", 0 duplicate,")
		kept = kept || m == "ServerCache: 21 Vortex area(s) kept although their banners are another area's: rules.json names them"
	}
	if !tiles || !kept {
		t.Errorf("logs: 0 duplicate %v, kept line %v:\n%q", tiles, kept, logs.Messages())
	}
	for _, a := range c.VortexHiddenAreas().Values() {
		if !hidden.Contains(a) {
			t.Errorf("area %d hidden only with the hook", a)
		}
	}
}
