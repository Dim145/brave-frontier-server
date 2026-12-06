package cache_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/packets"
)

// TestUnitOverlays checks unit_mst_homebrew.json (additions only) and
// <balance_root>/server/unit_mst.json (replacements by id), absent from the oracle's data, on a
// copy of the deployment directory.
func TestUnitOverlays(t *testing.T) {
	ref := cachetest.Load(t)
	base := t.TempDir()

	// mst: the oracle's tables, except unit_mst_homebrew.json, rewritten.
	mst := filepath.Join(base, "mst")
	if err := os.Mkdir(mst, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(ref.File.Dir, "mst")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "unit_mst_homebrew.json" {
			continue
		}
		if err := os.Symlink(filepath.Join(src, e.Name()), filepath.Join(mst, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"system", "game_content"} {
		if err := os.Symlink(filepath.Join(ref.File.Dir, name), filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}

	shipped := ref.Cache.UnitMst()[0]
	wrap := func(rows ...packets.UnitMst) []byte {
		b := []byte(`{"2r9cNSdt":[`)
		for i := range rows {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(b, packets.Marshal(&rows[i])...)
		}
		return append(b, "]}"...)
	}
	forged := shipped
	forged.ID = 99999901
	forged.UnitName = "Forged"
	if err := os.WriteFile(filepath.Join(mst, "unit_mst_homebrew.json"), wrap(shipped, forged), 0o644); err != nil {
		t.Fatal(err)
	}
	tuned := shipped
	tuned.MinHp = 4242
	unknown := shipped
	unknown.ID = 99999902
	if err := os.MkdirAll(filepath.Join(base, "balance", "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "balance", "server", "unit_mst.json"), wrap(tuned, unknown, forged), 0o644); err != nil {
		t.Fatal(err)
	}

	var logs cachetest.Logs
	c := cache.New()
	err = c.Setup(ref.File.Server(), cache.Options{
		BaseDir: base, Log: logs.Logger(), Now: func() time.Time { return cachetest.OracleBoot },
	})
	if err != nil {
		t.Fatal(err)
	}
	msgs := logs.Messages()
	for _, w := range []string{
		"homebrew unit " + itoa(int(shipped.ID)) + " collides with a shipped unit; ignored",
		"homebrew units: 1 added, 1 ignored (./mst/unit_mst_homebrew.json)",
		"balance: unit 99999902 is not in the unit table; override ignored",
		"balance: 2 unit row(s) overridden, 1 ignored (./balance/server/unit_mst.json)",
	} {
		if !slices.Contains(msgs, w) {
			t.Errorf("expected log missing: %q\n%q", w, msgs)
		}
	}
	if n := len(c.UnitMst()); n != len(ref.Cache.UnitMst())+1 {
		t.Errorf("%d units, want %d", n, len(ref.Cache.UnitMst())+1)
	}
	if c.UnitMst()[0].MinHp != 4242 {
		t.Errorf("row not replaced: %d", c.UnitMst()[0].MinHp)
	}
	before, ok := c.UnitMstBeforeBalance().Get(int32(shipped.ID))
	if !ok || before.MinHp != shipped.MinHp || c.UnitMstBeforeBalance().Len() != 2 {
		t.Errorf("UnitMstBeforeBalance : %v %d", ok, c.UnitMstBeforeBalance().Len())
	}
	tunedRows := c.BalanceTunedUnits()
	if len(tunedRows) != 2 || tunedRows[0].ID != shipped.ID || tunedRows[0].MinHp != 4242 || tunedRows[1].ID != 99999901 {
		t.Errorf("BalanceTunedUnits : %d lignes", len(tunedRows))
	}
}

// TestSetupErrors checks that a missing table stops Setup (LoadJson throws), and so does a
// configuration value that cannot be converted.
func TestSetupErrors(t *testing.T) {
	ref := cachetest.Load(t)
	empty := t.TempDir()
	c := cache.New()
	if err := c.Setup(ref.File.Server(), cache.Options{BaseDir: empty}); err == nil {
		t.Error("missing tables: error expected")
	}
	bad, _ := config.Parse([]byte(`{"mst_root": "./mst", "fps_cap": "x"}`))
	if err := cache.New().Setup(bad, cache.Options{BaseDir: ref.File.Dir}); err == nil {
		t.Error("text fps_cap: error expected")
	}
}

func itoa(v int) string {
	return string(packets.Marshal(packets.Ptr(packets.I32Int(v))))
}
