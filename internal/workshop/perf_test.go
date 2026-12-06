package workshop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// oracleWorkshop is the workshop on the oracle data (layout of /src/deploy, empty overlay under
// dir/balance), with the client roots set. Skips without the data.
type oracleWorkshop struct {
	dir, balance, gameRoot string
	cf                     *config.File
	ov                     *overlay.Service
	s                      *Service
	actor                  Actor
}

func newOracleWorkshop(t *testing.T, before func(balance string)) *oracleWorkshop {
	t.Helper()
	src := cachetest.OracleLayout(t) // skips without data
	dir := t.TempDir()
	for _, name := range []string{"mst", "archive", "system", "game_content"} {
		target, err := os.Readlink(filepath.Join(src.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(src.Dir, "config.phase0.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.phase0.json")
	writeFile(t, cfgPath, data)
	cf, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	o := &oracleWorkshop{dir: dir, balance: filepath.Join(dir, "balance"), gameRoot: filepath.Join(dir, "game_content"), cf: cf,
		actor: Actor{ID: 1, Login: "admin", IP: "127.0.0.1"}}
	if before != nil {
		before(o.balance)
	}
	t.Cleanup(func() {
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
	})
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{o.gameRoot})
	d := testDB(t)
	o.ov = overlay.New(overlay.Config{Root: o.balance, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet})
	o.s = New(Config{DB: d, Overlay: o.ov, GameRoots: []string{o.gameRoot}, Log: quiet})
	return o
}

// TestPublishTimingLikeBoot (batch AT4b) measures the workshop's time on the oracle data with
// the batch of 328 layer units in server/client_units.json (like bf-dev): an item created, its
// icon copied, the "Publish" preview, the publication. Before AT4b, the preview and the
// publication took 31 and 35 s on the test stack (the X9 validation redone several times). The
// times are written to the test log (go test -v); the bound checked is wide (a slow machine).
// Skips without the data or without the batch.
func TestPublishTimingLikeBoot(t *testing.T) {
	batch, err := os.ReadFile(cachetest.Layer("unites-2026-11-14d/lot-7-unites.json"))
	if err != nil {
		t.Skip(err)
	}
	o := newOracleWorkshop(t, func(balance string) { writeFile(t, filepath.Join(balance, "server", "client_units.json"), batch) })
	s := o.s
	src := forge.ClientUnitsSource{MstRoot: o.ov.MstRoot(), AssetRoots: forge.ClientAssetRoots(), BalanceRoot: o.ov.Root(),
		ArchiveRoot: o.ov.ArchiveRoot()}
	step := func(name string, f func()) time.Duration {
		start := time.Now()
		f()
		d := time.Since(start)
		t.Logf("%-40s %8.3f s", name, d.Seconds())
		return d
	}
	step("X9 judgement (batch alone)", func() {
		if v := forge.ValidateClientUnits(batch, src); v.Error != "" || len(v.Units) < 300 {
			t.Fatalf("batch: %+v", v.Error)
		}
	})
	step("the same, read tables kept", func() {
		if v := forge.ValidateClientUnits(batch, src); v.Error != "" {
			t.Fatalf("batch: %+v", v.Error)
		}
	})
	step("client item ids", func() {
		if _, err := forge.ClientItemIDs(src); err != nil {
			t.Fatal(err)
		}
	})
	var item Form
	step("new form (item)", func() {
		if item, err = s.NewForm(ctx, "item", "30000"); err != nil {
			t.Fatal(err)
		}
	})
	item["name"], item["short_name"], item["icon"] = "Atelier Blade", "Atelier Blade", "atelier_item_"+item.Get("id")+".png"
	var d *Draft
	step("creation (dry-run judgement)", func() {
		if d, err = s.Create(ctx, o.actor, "item", item); err != nil {
			t.Fatal(err)
		}
	})
	step("icon copy (dry-run judgement)", func() {
		if _, err := s.CopyGameFile(ctx, o.actor, d.ID, "icon-"+item.Get("icon"), "item/sphere_thum_1_3.png"); err != nil {
			t.Fatal(err)
		}
	})
	if d, _ = s.Get(ctx, d.ID); d.Verdict != VerdictReady {
		t.Fatalf("judged item: %s %s", d.Verdict, d.VerdictText)
	}
	var plan *Plan
	tPlan := step("preview of \"Publish\"", func() {
		if plan, err = s.Plan(ctx); err != nil || plan.Blocked() || len(plan.Tables) != 1 {
			t.Fatalf("plan: %+v %v", plan, err)
		}
	})
	tPub := step("publication", func() {
		if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
			t.Fatal(err)
		}
	})

	// A second item, the preview read more than thirty seconds after the last validation (the
	// verdicts kept by the overlay forgotten, the tables read kept), then after more than two
	// minutes (everything forgotten).
	second := func(name string) {
		f, err := s.NewForm(ctx, "item", "30000")
		if err != nil {
			t.Fatal(err)
		}
		f["name"], f["short_name"] = name, name
		if _, err := s.Create(ctx, o.actor, "item", f); err != nil {
			t.Fatal(err)
		}
	}
	second("Atelier Blade 2")
	overlay.ResetClientUnitsMemoForTest()
	tPlan2 := step("preview, 30 s later", func() {
		if plan, err = s.Plan(ctx); err != nil || plan.Blocked() {
			t.Fatalf("plan: %+v %v", plan, err)
		}
	})
	overlay.ResetClientUnitsMemoForTest()
	tPub2 := step("publication, 30 s later", func() {
		if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
			t.Fatal(err)
		}
	})
	second("Atelier Blade 3")
	overlay.ResetClientUnitsMemoForTest()
	forge.ResetClientUnitsForTest()
	tPlan3 := step("preview, 2 min later", func() {
		if plan, err = s.Plan(ctx); err != nil || plan.Blocked() {
			t.Fatalf("plan: %+v %v", plan, err)
		}
	})
	overlay.ResetClientUnitsMemoForTest()
	forge.ResetClientUnitsForTest()
	tPub3 := step("publication, 2 min later", func() {
		if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
			t.Fatal(err)
		}
	})
	for _, d := range []time.Duration{tPlan, tPub, tPlan2, tPub2, tPlan3, tPub3} {
		if d > 30*time.Second {
			t.Fatalf("previews and publications: %v %v %v %v %v %v", tPlan, tPub, tPlan2, tPub2, tPlan3, tPub3)
		}
	}
}
