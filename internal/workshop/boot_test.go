package workshop

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/content"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/storage"
)

// TestPublishLikeBoot (batches AT1 and AT2): a token created in the workshop on the oracle's
// data, its icons copied from the template token, published; then a real startup: the row is
// in event_token_mst of the cache, the workshop root is added last to the content roots, and
// the icon is served under /content/ (not the placeholder image). Skips without the data
// (data/, outside git).
func TestPublishLikeBoot(t *testing.T) {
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
	balance := filepath.Join(dir, "balance")
	gameRoot := filepath.Join(dir, "game_content")

	d := testDB(t)
	ov := overlay.New(overlay.Config{Root: balance, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet})
	s := New(Config{DB: d, Overlay: ov, GameRoots: []string{gameRoot}, Log: quiet})
	actor := Actor{ID: 1, Login: "admin", IP: "127.0.0.1"}

	// Without a publication: no root added.
	if _, added := ContentRoots([]string{gameRoot}, balance); added {
		t.Fatal("workshop root added without publication")
	}

	form, err := s.NewForm(ctx, "token", "")
	if err != nil || form.Get("id") != "9000" {
		t.Fatalf("new form: %v %v", form, err)
	}
	form["name"] = "Atelier Token"
	dr, err := s.Create(ctx, actor, "token", form)
	if err != nil {
		t.Fatal(err)
	}
	var model []byte
	for _, sl := range (tokenKind{}).Slots(s.env(ctx), dr.Form) {
		if sl.Model == "" {
			t.Fatalf("slot %s without a template", sl.Name)
		}
		if _, err := s.CopyGameFile(ctx, actor, dr.ID, sl.Name, sl.Model); err != nil {
			t.Fatalf("copy of %s: %v", sl.Model, err)
		}
		if sl.Name == "item_icon" {
			p, _ := s.gamePath(sl.Model)
			model, _ = storage.ReadFile(p)
		}
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.ToWrite()) != 5 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, err := s.Publish(ctx, actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
	})
	c := cache.New()
	if err := c.Setup(cf.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	forge.FinishMstLoads()
	found := false
	for _, tok := range c.EventTokenMst() {
		if int32(tok.TokenID) == 9000 {
			found = tok.Name == "Atelier Token"
		}
	}
	if !found {
		t.Fatal("token 9000 is not in the cache's event_token_mst, or without its name")
	}
	if st, ok := forge.GetMstStatus("event_token_mst.json"); !ok || !st.Applied {
		t.Fatalf("event_token_mst override: %+v %v", st, ok)
	}
	if v := ov.VerdictNow("server/mst/event_token_mst.json"); v.Refused() {
		t.Fatalf("dry-run verdict: %+v", v)
	}

	roots, added := ContentRoots([]string{gameRoot}, balance)
	if !added || roots[len(roots)-1] != ContentRoot(balance) {
		t.Fatalf("roots: %v %v", roots, added)
	}
	cs, err := content.New(roots, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/content/mytown_top/event_token_9000_item_icon.png", "/content/mytown_top/event_token_9000_small_icon.png",
		"/content/mytown_top/event_token_9000_icon.png", "/content/mytown_top/event_exchange_9000_label1.png",
		"/content/mytown_top/event_exchange_9000_label2.png"} {
		rec := httptest.NewRecorder()
		cs.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=86400, no-transform" {
			t.Fatalf("%s: %d %v", p, rec.Code, rec.Header())
		}
		if p == "/content/mytown_top/event_token_9000_item_icon.png" && !bytes.Equal(rec.Body.Bytes(), model) {
			t.Fatalf("%s: not the published icon (%d bytes)", p, rec.Body.Len())
		}
	}
	if !cs.Has("mytown_top/event_token_9000_item_icon.png") || !cs.HasName("event_exchange_9000_label1.png") || len(cs.SortedMisses()) != 0 {
		t.Fatalf("content: Has false or files missing %v", cs.SortedMisses())
	}
}

// TestItemAndTicketLikeBoot (batches AT3 and AT4): on the oracle's data, an item (a sphere
// copied from Famous Blade, effect changed, new icon copied from the template's) and a ticket
// (template icon reused) created, validated as ready (X9 validates the item), published
// together; then a real startup: the item is in item_mst of the cache, F_ITEM_MST is published
// with its row, its icon is served, the client knows it (E41); the ticket is in
// summon_ticket_v2_mst of the cache. The server items the client does not know are the four
// listed materials (E41). Skips without the data.
func TestItemAndTicketLikeBoot(t *testing.T) {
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
	balance := filepath.Join(dir, "balance")
	gameRoot := filepath.Join(dir, "game_content")
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		cache.SetInstance(prev)
	})
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{gameRoot})

	d := testDB(t)
	ov := overlay.New(overlay.Config{Root: balance, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet})
	s := New(Config{DB: d, Overlay: ov, GameRoots: []string{gameRoot}, Log: quiet})
	actor := Actor{ID: 1, Login: "admin", IP: "127.0.0.1"}

	item, err := s.NewForm(ctx, "item", "30000")
	if err != nil || item.Get("id") != "900001" || item.Get("kind") != "3" || item.Get("icon") != "sphere_thum_1_3.png" {
		t.Fatalf("new item: %v %v", item, err)
	}
	item["name"], item["short_name"], item["parameters"], item["icon"] = "Atelier Blade", "Atelier Blade", "100,0,0,0,0", "atelier_item_900001.png"
	item["description"] = "Boosts Atk by 100%"
	di, err := s.Create(ctx, actor, "item", item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CopyGameFile(ctx, actor, di.ID, "icon-atelier_item_900001.png", "item/sphere_thum_1_3.png"); err != nil {
		t.Fatal(err)
	}
	di, _ = s.Get(ctx, di.ID)
	if di.Verdict != VerdictReady {
		t.Fatalf("judged item: %s %s", di.Verdict, di.VerdictText)
	}
	ticket, err := s.NewForm(ctx, "ticket", "")
	if err != nil || ticket.Get("id") != "9000" || ticket.Get("icon") == "" {
		t.Fatalf("new ticket: %v %v", ticket, err)
	}
	ticket["name"] = "Atelier Ticket"
	dt, err := s.Create(ctx, actor, "ticket", ticket)
	if err != nil || dt.Verdict != VerdictReady {
		t.Fatalf("ticket: %+v %v", dt, err)
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.ToWrite()) != 1 || len(plan.Tables) != 1 || plan.Tables[0].ID != "F_ITEM_MST" ||
		plan.Tables[0].RowsAdded != 1 || !plan.Tables[0].NewlyPublished {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, err := s.Publish(ctx, actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	c := cache.New()
	if err := c.Setup(cf.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	forge.FinishMstLoads()
	found := false
	for _, it := range c.ItemMst() {
		if int32(it.ID) == 900001 {
			found = it.Name == "Atelier Blade" && int32(it.ItemType) == 3 && it.PassiveSkillInfo == "100,0,0,0,0" &&
				it.Thumbnail == "atelier_item_900001.png"
		}
	}
	if !found {
		t.Fatal("item 900001 is not in the cache's item_mst, or not as published")
	}
	st := forge.GetClientUnitsStatus()
	if !st.Applied || len(st.Items) != 1 || st.Items[0] != "900001" || st.ItemsAdded != 1 {
		t.Fatalf("X9 report: %+v", st)
	}
	var items forge.ClientTableInfo
	for _, tb := range forge.ClientUnitTables() {
		if tb.ID == "F_ITEM_MST" {
			items = tb
		}
	}
	if items.Added != 1 || !publishedItem(t, items, "900001", "Atelier Blade") {
		t.Fatalf("F_ITEM_MST: %+v", items)
	}
	tickets := c.UserInfoResp().SummonTicketV2
	found = false
	for _, tk := range tickets {
		if tk.ID != nil && int32(*tk.ID) == 9000 {
			found = tk.Name != nil && *tk.Name == "Atelier Ticket" && tk.Image != nil && *tk.Image == ticket.Get("icon")
		}
	}
	if !found {
		t.Fatal("ticket 9000 is not in the cache's summon_ticket_v2_mst, or not as published")
	}

	// The E41 fix: the published item is known to the client; the server items it does not
	// know are the four listed materials.
	var lacking []int32
	for _, it := range c.ItemMst() {
		if forge.ClientLacksItem(uint32(it.ID)) {
			lacking = append(lacking, int32(it.ID))
		}
	}
	slices.Sort(lacking)
	if len(lacking) != 4 || lacking[0] != 700042 || lacking[1] != 700046 || lacking[2] != 700048 || lacking[3] != 701049 {
		t.Fatalf("items unknown to the client: %v", lacking)
	}

	// The served icon.
	roots, _ := ContentRoots([]string{gameRoot}, balance)
	cs, err := content.New(roots, quiet)
	if err != nil {
		t.Fatal(err)
	}
	model, _ := os.ReadFile(filepath.Join(gameRoot, "content", "item", "sphere_thum_1_3.png"))
	rec := httptest.NewRecorder()
	cs.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/content/item/atelier_item_900001.png", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), model) {
		t.Fatalf("icon: %d, %d bytes", rec.Code, rec.Body.Len())
	}
}

// publishedItem reports whether the row of item id is in the published F_ITEM_MST, with this
// name.
func publishedItem(t *testing.T, tb forge.ClientTableInfo, id, name string) bool {
	t.Helper()
	for i := int32(1); i <= tb.FileCount; i++ {
		data, file, ok := forge.ClientUnitPart(tb.PartName(i))
		if !ok {
			t.Fatalf("%s: part %d missing", tb.ID, i)
		}
		if file != "" {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			data = b
		}
		rows, err := forge.DecodeClientPart(data, "houmK14R")
		if err != nil {
			t.Fatalf("%s: part %d: %v", tb.ID, i, err)
		}
		for _, raw := range rows {
			var r map[string]string
			if json.Unmarshal(raw, &r) == nil && r["kixHbe54"] == id {
				return r["c7Z6xDB2"] == name && len(r) == 27
			}
		}
	}
	return false
}
