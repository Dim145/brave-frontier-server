package overlay

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	"bfserver/internal/gme/events"
)

// TestClientUnitsItemsLikeBoot (extension X9, 2026-11-14, batch 106) runs a real startup on the
// oracle's data with the batch of 750257 and an item that neither the server nor the client has
// (a sphere of the image copied under id 700003, added by rows.item_mst.json): the item is in
// the server's item_mst (sphere kind and category, read by ItemSphereEqp and the item storage),
// F_ITEM_MST is published with it, and a Bazaar offer (server/archive/event_exchange.json) that
// names it is taken at startup as in the dry run; the one that names a missing item is set
// aside. Skips without the data (data/, outside git).
func TestClientUnitsItemsLikeBoot(t *testing.T) {
	root := cachetest.Root()
	batch, err := os.ReadFile(cachetest.Layer("unites-2026-11-12/lot-1-unite-750257.json"))
	if err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "data/game/mst-json/item_mst.json"))
	if err != nil {
		t.Skip(err)
	}
	var table map[string][]map[string]string
	if err := json.Unmarshal(b, &table); err != nil {
		t.Fatal(err)
	}
	var sphere map[string]string
	for _, r := range table["2C7LDzYk"] {
		if r["h0K7wjeH"] == "3" && r["92udyUrJ"] != "0" && strings.Contains(r["hjAy9St3"], "@") {
			sphere = maps.Clone(r)
			break
		}
	}
	if sphere == nil {
		t.Skip("no sphere in item_mst")
	}
	sphere["kixHbe54"], sphere["c7Z6xDB2"], sphere["kP3zJ9Ra"] = "700003", "Jack's Soul", "Jack's Soul"
	var doc map[string]any
	if err := json.Unmarshal(batch, &doc); err != nil {
		t.Fatal(err)
	}
	doc["items"] = []string{"700003"}
	doc["rows"].(map[string]any)["item_mst.json"] = []map[string]string{sphere}
	file, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	dir, f := oracleLayout(t, map[string]string{PathClientUnits: string(file)})
	archiveDir := filepath.Join(dir, "archive")
	prev := cache.Instance()
	// Last cleanup run: the image's rotation and Bazaar, without an overlay.
	t.Cleanup(func() {
		events.LoadLoginCampaignArchive(archiveDir)
		_ = events.LoadEventRotation(archiveDir)
		_ = events.LoadExchangeArchive(archiveDir)
	})
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		cache.SetInstance(prev)
	})
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	c := bootOracle(t, dir, f)
	bootEvents(t, archiveDir)

	st := forge.GetClientUnitsStatus()
	if !st.Applied || st.Error != "" || len(st.Items) != 1 || st.ItemsAdded != 1 {
		t.Fatalf("report: %+v", st)
	}
	var items forge.ClientTableInfo
	for _, tb := range st.Tables {
		if tb.ID == "F_ITEM_MST" {
			items = tb
		}
	}
	if items.Added != 1 || items.Base != 1027 || publishedRow(t, items, "houmK14R", "kixHbe54", "700003") == nil {
		t.Fatalf("F_ITEM_MST: %+v", items)
	}
	found := false
	for _, it := range c.ItemMst() {
		if int32(it.ID) == 700003 {
			found = int32(it.ItemType) == 3 && strconv.Itoa(int(int32(it.SphereType))) == sphere["92udyUrJ"]
		}
	}
	if !found {
		t.Fatal("700003 missing from the server's item_mst, or without its sphere kind and category")
	}

	// The Bazaar: an offer of the added item, one of a missing item.
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: archiveDir,
		DB: testDB(t), Log: quiet})
	bz, err := s.Bazaar()
	if err != nil {
		t.Fatal(err)
	}
	var offer EventOffer
	for _, o := range bz.Offers {
		if o.RewardType != 6 {
			offer = o.EventOffer
			break
		}
	}
	if offer.ID == "" {
		t.Skip("image's Bazaar without an item offer")
	}
	sold, missing := offer, offer
	sold.ID, sold.Name, sold.RewardType, sold.TargetID = "x9-objet", "Jack's Soul", 7, 700003
	missing.ID, missing.Name, missing.RewardType, missing.TargetID = "x9-absent", "Absent", 7, 700099
	ch, err := s.BazaarChange(BazaarEdit{Upsert: []EventOffer{sold, missing}}, bz.SHA)
	if err != nil {
		t.Fatal(err)
	}
	exchange := filepath.Join(dir, "balance", PathEventExchange)
	if err := os.MkdirAll(filepath.Dir(exchange), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exchange, ch.Content, 0o644); err != nil {
		t.Fatal(err)
	}
	bootEvents(t, archiveDir)
	sameEventVerdict(t, s, "item added by X9")
	v := s.VerdictNow(PathEventExchange)
	if v.Status != VerdictPartial || len(v.Rejected) != 1 || v.Rejected[0].ID != "x9-absent" ||
		!strings.Contains(v.Rejected[0].Reason, "gives item 700099, which is not in the item table") {
		t.Fatalf("Bazaar verdict: %+v", v)
	}
	served := false
	for _, o := range events.EventExchangeCatalog() {
		served = served || o.ID == "x9-objet" && o.TargetID == 700003
	}
	if !served {
		t.Fatal("the offer of 700003 is not served")
	}
}

// TestClientUnitsLikeBoot (extension X9) runs a real startup on the oracle's data, without a
// file (nothing moves) then with the batch of unit 750257 (its rows are in the server's tables,
// the client's tables are published), and the dry-run verdict agrees with the startup. Skips
// without the data or without the batch (data/, outside git).
func TestClientUnitsLikeBoot(t *testing.T) {
	batch, err := os.ReadFile(cachetest.Layer("unites-2026-11-12/lot-1-unite-750257.json"))
	if err != nil {
		t.Skip(err)
	}
	boot := func(t *testing.T, overlay map[string]string) (*cache.ServerCache, *Service) {
		dir, f := oracleLayout(t, overlay)
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
		t.Cleanup(func() {
			forge.SetBalanceRoot("")
			forge.FinishMstLoads()
			forge.ResetClientUnitsForTest()
			forge.SetClientAssetRoots(nil)
		})
		c := cache.New()
		if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
			Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
			t.Fatal(err)
		}
		forge.FinishMstLoads()
		return c, New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"),
			ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet})
	}
	count := func(c *cache.ServerCache) (fe, links, cats int) {
		for _, r := range c.UnitFeSkillMst() {
			if int32(r.UnitID) == 750257 {
				links++
			}
		}
		for _, r := range c.UnitFeCategoryMst() {
			if int32(r.UnitID) == 750257 {
				cats++
			}
		}
		return len(c.FeSkillMst()), links, cats
	}

	// Without a file: the previous path.
	c, s := boot(t, map[string]string{"server/rules.json": `{"format": 1}`})
	base, links, cats := count(c)
	if st := forge.GetClientUnitsStatus(); st.Present || links != 0 || cats != 0 || forge.ClientUnitTables() != nil {
		t.Fatalf("without a file: %+v, %d link(s), %d category(ies)", st, links, cats)
	}
	if got := s.VerdictNow(PathClientUnits); got.Status != VerdictAbsent {
		t.Fatalf("without a file: verdict %+v", got)
	}

	// With the batch: 10 enhancements, 2 categories, 9 client tables (including its texts,
	// F_UNIT_COMMENT_MST, since 2026-11-13; 750257 has no evolution).
	c, s = boot(t, map[string]string{PathClientUnits: string(batch)})
	fe, links, cats := count(c)
	st := forge.GetClientUnitsStatus()
	if !st.Applied || st.Error != "" || len(st.Units) != 1 || st.Rows != 26 || len(st.Tables) != 9 || st.EvoLeft != 0 {
		t.Fatalf("with the batch: %+v", st)
	}
	if fe != base+10 || links != 10 || cats != 2 {
		t.Fatalf("server tables: %d enhancements (base %d), %d link(s), %d category(ies)", fe, base, links, cats)
	}
	for _, r := range c.LeaderSkillMst() {
		if int32(r.LeaderSkillID) == 750257 && (strings.HasPrefix(r.Description, "MST_") || r.Description == "") {
			t.Fatalf("leader skill text: %q", r.Description)
		}
	}
	added := map[string]int{}
	for _, tb := range st.Tables {
		added[tb.ID] = tb.Added
		data, file, ok := forge.ClientUnitPart(tb.PartName(tb.FileCount))
		if !ok || len(data) == 0 || file != "" || tb.Version == tb.Base {
			t.Errorf("%s: last part missing (%v, %q)", tb.ID, ok, file)
		}
	}
	for id, n := range map[string]int{"F_UNIT_MST": 1, "F_UNIT_CGS_MST": 1, "F_SKILL_MST": 3, "F_SKILL_LEVEL_MST": 3,
		"F_LEADER_SKILL_MST": 1, "F_FE_SKILL_MST": 10, "F_UNIT_FE_SKILL_MST": 10, "F_UNIT_FE_CATEGORY_MST": 2, "F_UNIT_COMMENT_MST": 1} {
		if added[id] != n {
			t.Errorf("%s: %d more row(s), %d expected", id, added[id], n)
		}
	}
	if got := s.VerdictNow(PathClientUnits); got.Status != VerdictOK || !strings.Contains(inEN(got.Summary), "1 unit published") {
		t.Fatalf("with the batch: verdict %+v", got)
	}
}

// TestClientUnitsRegistry (extension X9) checks the registry kind and the recognition of the
// file at import (capture.json also has "units", as an object).
func TestClientUnitsRegistry(t *testing.T) {
	spec, ok := Lookup(PathClientUnits)
	if !ok || spec.Kind.ID != KindClientUnits || spec.Kind.Apply != ApplyBoot || !spec.Writable || spec.Domain != DomainBalance {
		t.Fatalf("registry: %+v", spec)
	}
	found := false
	for _, p := range FixedPaths() {
		found = found || p == PathClientUnits
	}
	if !found || KindByID(KindClientUnits).ID != KindClientUnits {
		t.Fatal("server/client_units.json missing from the fixed paths or the kinds")
	}
	for _, c := range []struct {
		v    map[string]any
		want string
	}{
		{map[string]any{"format": 1.0, "units": []any{"750257"}, "rows": map[string]any{}}, PathClientUnits},
		{map[string]any{"format": 1.0, "units": []any{"750257"}}, PathClientUnits},
		// Extension X10: with archive records, the same file.
		{map[string]any{"format": 1.0, "units": []any{"720012"}, "archive": []any{map[string]any{"id": 720012.0}}}, PathClientUnits},
		{map[string]any{"format": 1.0, "units": []any{"720012"}, "rows": map[string]any{}, "archive": []any{}}, PathClientUnits},
		// With items published to the client (2026-11-14): the same file.
		{map[string]any{"format": 1.0, "units": []any{"720012"}, "items": []any{"700003"}, "rows": map[string]any{}}, PathClientUnits},
		{map[string]any{"units": map[string]any{"10011": map[string]any{}}}, "server/capture.json"},
		{map[string]any{"format": 1.0, "units": map[string]any{}, "missions": map[string]any{}}, "server/capture.json"},
	} {
		if p, ok := deducePath(c.v); !ok || p != c.want {
			t.Errorf("deducePath(%v) = %q, %v; want %q", c.v, p, ok, c.want)
		}
	}
}
