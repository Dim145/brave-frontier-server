package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
)

// TestClientTradesLikeBoot (extension X37): on the oracle's data, the AA3 layer (the three
// E51 keys and the 34 alternate artworks, scripts/merit_alt_arts.py). The preview says that
// the 34 offers the client lacks go to its Merit Shop; the real startup publishes
// F_ACHIEVEMENT_TRADE_MST with the same version, Initialize announces it, its last part ends
// with the 34 offers, and the overlay state says so. Skips without the data.
func TestClientTradesLikeBoot(t *testing.T) {
	layer, err := os.ReadFile(cachetest.Layer("merit-alt-arts-2026-12-13/achievement_trade_mst.json"))
	if err != nil {
		t.Skip("AA3 layer missing: ", err)
	}
	var doc struct{ Rows []map[string]string }
	if err := json.Unmarshal(layer, &doc); err != nil || len(doc.Rows) != 37 {
		t.Fatalf("layer: %d rows %v", len(doc.Rows), err)
	}
	dir, f := oracleLayout(t, nil)
	balance := filepath.Join(dir, "balance")
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		cache.SetInstance(prev)
		gmeboot.SetDirs("", "")
	})
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	bootOracle(t, dir, f)
	cfg := Config{Root: balance, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet}
	s := New(cfg)
	if forge.GetClientTradesStatus().Present || forge.ClientUnitTables() != nil {
		t.Fatal("published without an override")
	}

	path := forge.PathClientTrades
	rep, err := s.Validate(ctx, []Change{{Path: path, Content: layer}})
	if err != nil || len(rep.Files) != 1 || rep.Blocked {
		t.Fatalf("preview: %+v %v", rep, err)
	}
	sum := inEN(rep.Files[0].After.Summary)
	if !strings.HasPrefix(sum, "0 row(s) replaced, 37 added, 0 deleted; 34 offer(s) unknown to the client published to its Merit Shop at startup (F_ACHIEVEMENT_TRADE_MST, 34 more row(s))") {
		t.Fatalf("preview summary: %q", sum)
	}

	write(t, filepath.Join(balance, filepath.FromSlash(path)), string(layer))
	forge.ResetClientUnitsForTest()
	bootOracle(t, dir, f)
	s = New(cfg)
	st := forge.GetClientTradesStatus()
	if !st.Present || !st.Applied || st.Error != "" || len(st.Offers) != 34 || st.Offers[0] != "99700026" || st.Offers[33] != "99700059" {
		t.Fatalf("report: %+v", st)
	}
	tb := st.Table
	if tb.ID != "F_ACHIEVEMENT_TRADE_MST" || tb.Base != 432 || tb.FileCount != 4 || tb.RecordNum != 32534 || tb.Added != 34 || tb.Source != path {
		t.Fatalf("table: %+v", tb)
	}
	v := forge.ValidateClientTrades([]byte(mustMerged(t, cfg.MstRoot, layer)), cfg.MstRoot, forge.ClientAssetRoots(), balance)
	if v.Table.Version != tb.Version {
		t.Fatalf("dry-run version %d, startup %d", v.Table.Version, tb.Version)
	}
	data, file, ok := forge.ClientUnitPart(tb.PartName(4))
	if !ok || file != "" {
		t.Fatalf("part 4: %v %q", ok, file)
	}
	raws, err := forge.DecodeClientPart(data, "zGcIk58e")
	if err != nil || len(raws) != 8125+34 {
		t.Fatalf("part 4: %d rows %v", len(raws), err)
	}
	var last map[string]string
	if err := json.Unmarshal(raws[len(raws)-1], &last); err != nil || last["Mdgsh04u"] != "99700059" || !strings.HasPrefix(last["qBAb07rh"], "15:") {
		t.Fatalf("last offer: %v %v", last, err)
	}
	if _, file, ok := forge.ClientUnitPart(tb.PartName(1)); !ok || !strings.HasSuffix(file, "Ver432_qJBsPw38_1.dat") {
		t.Fatalf("part 1: %v %q", ok, file)
	}
	gmeboot.SetDirs(filepath.Join(dir, "game_content"), dir)
	announced := false
	for _, r := range gmeboot.MstVersions() {
		if r.ID == tb.ID && int32(r.Version) == tb.Version {
			announced = true
		}
	}
	if !announced {
		t.Fatal("MstVersions does not announce F_ACHIEVEMENT_TRADE_MST")
	}
	fs, err := s.State(ctx, path)
	if err != nil || fs.State != StateApplied ||
		inEN(fs.Detail) != "Applied at startup. Merit Shop published to the client: 34 offer(s) its table lacked (F_ACHIEVEMENT_TRADE_MST v"+strconv.Itoa(int(tb.Version))+")." {
		t.Fatalf("state: %q %v", inEN(fs.Detail), err)
	}
}

// mustMerged returns the image's achievement_trade_mst merged with the override.
func mustMerged(t *testing.T, mstRoot string, over []byte) string {
	t.Helper()
	base, err := os.ReadFile(filepath.Join(mstRoot, forge.ClientTradesTable))
	if err != nil {
		t.Fatal(err)
	}
	st, merged := forge.ValidateMstOverlay(forge.ClientTradesTable, base, nil, over, nil)
	if !st.Applied {
		t.Fatalf("merge: %s", st.Error)
	}
	return merged
}
