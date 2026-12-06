package summon

import (
	"slices"
	"testing"

	"bfserver/internal/gme"
)

// Batch W2: summonRotation.php and summonUnits.php, derived from the typed views, are byte for
// byte identical to the previous text (summon_rotation_ref_test.go), week after week around
// the oracle dump, rollovers and grace period included.
func TestSummonPagesByteIdentical(t *testing.T) {
	useOracle(t)
	week := gme.GameWeekAt(oracleGachaListAt)
	var instants []int64
	for w := week - 20; w <= week+40; w++ {
		start := gme.GameWeekStart(w)
		instants = append(instants, start-1, start, start+899, start+900, start+3*86400+12345)
	}
	for _, now := range instants {
		if got, want := SummonRotationJSON(now), refSummonRotationJSON(now); got != want {
			t.Fatalf("summonRotation.php at %d:\n%s\nexpected:\n%s", now, got, want)
		}
	}
	// summonUnits.php is heavier: one week out of three, rollover included.
	for i, now := range instants {
		if i%15 > 2 {
			continue
		}
		if got, want := SummonUnitsJSON(now), refSummonUnitsJSON(now); got != want {
			t.Fatalf("summonUnits.php at %d: %d bytes, expected %d", now, len(got), len(want))
		}
	}
}

// Without a loaded rotation (nor data): same texts, empty views.
func TestSummonPagesWithoutRotation(t *testing.T) {
	prev, prevPool, prevFirst := gRotation, gPoolGates, gFirstWeek
	gRotation, gPoolGates, gFirstWeek = rotationFile{}, map[uint32]bool{}, 0
	t.Cleanup(func() { gRotation, gPoolGates, gFirstWeek = prev, prevPool, prevFirst })
	useCache(t, nil)
	now := oracleGachaListAt
	if got, want := SummonRotationJSON(now), refSummonRotationJSON(now); got != want {
		t.Fatalf("summonRotation.php:\n%s\n%s", got, want)
	}
	if got, want := SummonUnitsJSON(now), refSummonUnitsJSON(now); got != want {
		t.Fatalf("summonUnits.php:\n%s\n%s", got, want)
	}
	v := SummonRotationAt(now)
	if len(v.Featured) != 0 || len(v.Next) != 0 || v.Ends-v.Starts != 7*86400 {
		t.Errorf("view without rotation: %+v", v)
	}
	if cfg := SummonRotation(); len(cfg.Pool) != 0 || cfg.FirstWeek != "" {
		t.Errorf("configuration without rotation: %+v", cfg)
	}
}

// The typed views carry what the pages write: featured gates of the dump week, a unit's
// chances, pool configuration.
func TestSummonViews(t *testing.T) {
	useOracle(t)
	v := SummonRotationAt(oracleGachaListAt)
	var gates []uint32
	for _, g := range v.Featured {
		gates = append(gates, g.Gate)
	}
	if !slices.Equal(gates, []uint32{16920, 11300, 15800}) || v.Featured[0].Art != "top_banner_TG_2_trimmed.png" ||
		v.Featured[0].Title == "" || len(v.Next) != 3 {
		t.Errorf("rotation: %+v", v)
	}
	cfg := SummonRotation()
	if cfg.FirstWeek != "2026-10-26" || len(cfg.Pool) != 15 || len(cfg.SlotTiles) != 3 || cfg.GraceSeconds != 900 ||
		cfg.FirstWeekNum != gFirstWeek {
		t.Errorf("configuration: %+v", cfg)
	}
	if GateArt(16920) != "top_banner_TG_2_trimmed.png" {
		t.Errorf("GateArt = %q", GateArt(16920))
	}

	u := SummonUnitsAt(oracleGachaListAt)
	if u.Week != v.Week || len(u.Gates) == 0 || len(u.Units) == 0 {
		t.Fatalf("units: week %d, %d gates, %d units", u.Week, len(u.Gates), len(u.Units))
	}
	sums := map[uint32]float64{}
	for _, unit := range u.Units {
		for _, share := range unit.In {
			sums[share.Gate] += share.Percent
		}
	}
	for gate, sum := range sums {
		if sum < 99.999 || sum > 100.001 {
			t.Errorf("portail %d: chances totales %.4f %%", gate, sum)
		}
	}
}
