package summon

// The dry-run validation of summon_rotation.json (validate.go) and the real loading at
// startup (LoadSummonRotation) agree, on the oracle's data.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
)

func TestValidateRotationLikeBoot(t *testing.T) {
	useOracle(t)
	base, err := os.ReadFile(filepath.Join(archiveDir, "summon_rotation.json"))
	if err != nil {
		t.Skip("summon_rotation.json absent")
	}
	balance := t.TempDir()
	forge.SetBalanceRoot(balance)
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		LoadSummonRotation(archiveDir)
	})
	edit := func(from, to string) string { return strings.Replace(string(base), from, to, 1) }
	cases := []string{
		string(base),
		edit(`"first_week": "2026-10-26"`, `"first_week": "2026-10-27"`),
		edit(`"grace_seconds": 900`, `"grace_seconds": 90000`),
		edit(`{ "gate": 18530,`, `{ "gate": 8020,`),
		edit(`{ "gate": 18530,`, `{ "gate": 1,`),
		edit(`"slot_tiles": [21, 22, 23]`, `"slot_tiles": []`),
		edit(`"slot_tiles": [21, 22, 23]`, `"slot_tiles": [1, 22, 23]`),
		edit(`"after_tile": 3`, `"after_tile": 424242`),
		edit(`"default_art"`, `"default_art_x"`),
		edit(`"pool": [`, `"pool": 3, "x": [`),
		`{"first_week": "2026-10-26"}`,
		`[]`,
		`{"about":"","first_week":"2026-10-26","grace_seconds":0,"default_art":"","after_tile":3,"slot_tiles":[21,22],"pool":[{"gate":8020,"art":""}]}`,
	}
	path := filepath.Join(balance, "server", "archive", "summon_rotation.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, text := range cases {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		logs := captureLogs(t)
		LoadSummonRotation(archiveDir)
		_ = logs
		real, ok := forge.GetArchiveStatus("summon_rotation.json")
		if !ok || real.Sha256 != forge.Sha256Hex([]byte(text)) {
			t.Fatalf("case %d: summary missing %+v", i, real)
		}
		got := ValidateRotationOverlay([]byte(text), RotationLookups{})
		if real.Applied != (got == "") || real.Error != got {
			t.Errorf("case %d: loaded %v %q, dry run %q", i, real.Applied, real.Error, got)
		}
	}
	// The calendar of a written rotation: that of FeaturedGates when it is served.
	if err := os.WriteFile(path, base, 0o644); err != nil {
		t.Fatal(err)
	}
	LoadSummonRotation(archiveDir)
	week := gme.GameWeekAt(gme.UnixNow())
	rows, ok := OverlayRotationSchedule(base, week-2, 6)
	if !ok || len(rows) != 6 {
		t.Fatalf("calendar: %v %v", rows, ok)
	}
	for _, row := range rows {
		if !slices.Equal(row.Gates, FeaturedGates(row.Week)) || row.Start != gme.GameWeekStart(row.Week) {
			t.Errorf("week %d: %v, in service %v", row.Week, row.Gates, FeaturedGates(row.Week))
		}
	}
	// Data of the proposed state: a gate known only to them.
	lk := RotationLookups{GachaKnown: func(g uint32) bool { return g == 1 || g == 8020 },
		StaticTiles: func() []int32 { return []int32{3} }}
	two := `{"about":"","first_week":"2026-10-26","grace_seconds":0,"default_art":"","after_tile":3,"slot_tiles":[21],"pool":[{"gate":1,"art":""}]}`
	if why := ValidateRotationOverlay([]byte(two), lk); why != "" {
		t.Errorf("proposed state: %q", why)
	}
	if why := ValidateRotationOverlay([]byte(two), RotationLookups{}); why != "Banner 1 is not in gacha.json, so it cannot rotate." {
		t.Errorf("live data: %q", why)
	}
}
