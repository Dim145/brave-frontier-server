package workshop

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/handlers/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

// TestItemRecipeLikeBoot (batch AT4b): on the oracle's data, an item copied from the Cure heal
// (20000) with its recipe (Green Grass and Green Drop, 10 karma, at level 2 of Synthesis),
// validated as ready, published; a material the client does not know is rejected. Then a real
// startup: the recipe is in the cache's recipe_mst, the id in the list of level 2 of Synthesis
// after those of the game, unlocked for a player at that level and not at level 1
// (PermitRecipe), and ItemMix crafts it for them (materials and karma taken, item credited),
// not for the other one. The recipe is also published to the client (extension X20): recipes of
// server/client_places.json, F_RECIPE_MST counted by the preview, announced by MstVersions, its
// part decrypted with the row at the end. Skips without the data.
func TestItemRecipeLikeBoot(t *testing.T) {
	o := newOracleWorkshop(t, nil)
	s := o.s
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
	form, err := s.NewForm(ctx, "item", "20000")
	if err != nil || form.Get("id") != "900001" || form.Get("icon") != "item_thum_20000.png" {
		t.Fatalf("new item: %v %v", form, err)
	}
	form["name"], form["short_name"] = "Atelier Cure", "Atelier Cure"
	for k, v := range map[string]string{"recipe_material1": "10000", "recipe_quantity1": "1", "recipe_material2": "10300",
		"recipe_quantity2": "1", "recipe_karma": "10", "recipe_building": "2", "recipe_level": "2"} {
		form[k] = v
	}
	// 700042: a server material the client does not know (E41).
	bad := form.Clone()
	bad["recipe_material2"] = "700042"
	if _, err := s.Create(ctx, o.actor, "item", bad); !strings.Contains(fieldErrors(err), "recipe_material2: Material 2: the client does not know the item 700042") {
		t.Fatalf("material unknown to the client: %q", fieldErrors(err))
	}
	d, err := s.Create(ctx, o.actor, "item", form)
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != VerdictReady {
		t.Fatalf("judged item: %s %s", d.Verdict, d.VerdictText)
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	var paths []string
	for _, c := range plan.Changes {
		paths = append(paths, c.Path)
	}
	slices.Sort(paths)
	if strings.Join(paths, " ") != "server/client_places.json server/client_units_workshop.json server/mst/recipe_mst.json server/mst/town_facility_lv_mst.json" {
		t.Fatalf("overlay files: %v", paths)
	}
	recipeTable := false
	for _, tb := range plan.Tables {
		if tb.ID == "F_RECIPE_MST" {
			recipeTable = tb.RowsAdded == 1 && tb.NewlyPublished && !tb.Place && tb.Bytes > 0
		}
	}
	if !recipeTable || !plan.PlacesWarning().IsZero() {
		t.Fatalf("preview: F_RECIPE_MST %v; tables %+v; warning %q", recipeTable, plan.Tables, plan.PlacesWarning())
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
		gmeboot.SetDirs("", "")
	})
	c := cache.New()
	if err := c.Setup(o.cf.Server(), cache.Options{BaseDir: o.dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	forge.FinishMstLoads()
	cache.SetInstance(c)
	for _, table := range []string{"recipe_mst.json", "town_facility_lv_mst.json"} {
		if st, ok := forge.GetMstStatus(table); !ok || !st.Applied {
			t.Fatalf("override of %s: %+v %v", table, st, ok)
		}
	}
	ini := c.InitializeResp()
	found := false
	for _, r := range ini.Receipe {
		if int32(r.ID) == 900001 {
			found = int32(r.ItemID) == 900001 && r.Materials == "10000:1,10300:1" && int32(r.Karma) == 10 &&
				int32(r.RequiredMaterialAmount) == -1 && int32(r.ItemCount) == 1
		}
	}
	if !found {
		t.Fatal("recipe 900001 is not in the cache's recipe_mst, or not as published")
	}
	// Extension X20: F_RECIPE_MST published to the client, announced, the plain row at the end.
	st := forge.GetClientPlacesStatus()
	if !st.Applied || !slices.Equal(st.Recipes, []string{"900001"}) || len(st.Tables) != 1 || st.Tables[0].ID != "F_RECIPE_MST" {
		t.Fatalf("X20: %+v", st)
	}
	gmeboot.SetDirs(filepath.Join(o.dir, "game_content"), o.dir)
	announced := false
	for _, r := range gmeboot.MstVersions() {
		announced = announced || (r.ID == "F_RECIPE_MST" && int32(r.Version) == st.Tables[0].Version)
	}
	if !announced || forge.ClientPartSource(st.Tables[0].PartName(1)) != forge.PathClientPlaces {
		t.Fatalf("MstVersions does not announce F_RECIPE_MST v%d", st.Tables[0].Version)
	}
	if r := clientRow(t, "F_RECIPE_MST", "na7Wb8u1", "4HqhTf3a", "900001"); r == nil || r["kixHbe54"] != "900001" ||
		r["75YV2q1i"] != "10000:1,10300:1" || r["HTVh8a65"] != "10" || len(r) != 10 {
		t.Fatalf("F_RECIPE_MST: %v", r)
	}
	for _, lv := range ini.TownFacilityLv {
		if int32(lv.ID) != 2 {
			continue
		}
		has := slices.Contains(lv.ReleaseReceipe, 900001)
		switch int32(lv.Lv) {
		case 2:
			if !has || len(lv.ReleaseReceipe) < 2 || lv.ReleaseReceipe[len(lv.ReleaseReceipe)-1] != 900001 {
				t.Fatalf("Synthesis level 2: %v", lv.ReleaseReceipe)
			}
		default:
			if has {
				t.Fatalf("Synthesis level %d: %v", lv.Lv, lv.ReleaseReceipe)
			}
		}
	}

	// The game: two players, one at level 2 of Synthesis, the other at level 1.
	gd, err := db.Open(filepath.Join(t.TempDir(), "jeu.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gd.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	c.FillMigrationEnv(env)
	if err := gd.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := gme.LoadDayShifts(ctx, gd); err != nil {
		t.Fatal(err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(gd)
	gme.SetDb(gd)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	exec := func(sql string, args ...any) db.Result {
		t.Helper()
		res, err := gd.Exec(ctx, sql, args...)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	for _, p := range []struct {
		id string
		lv int
	}{{"u1", 2}, {"u2", 1}} {
		exec("INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", "g-"+p.id, account.Sha256Hex("tok-"+p.id))
		exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, karma, gems)"+
			" VALUES ($1, $2, '', 'x', 1, 1, 100, 10);", p.id, "g-"+p.id)
		exec("INSERT INTO user_town_facilities (user_id, facility_id, lv) VALUES ($1, 2, $2);", p.id, p.lv)
		exec("INSERT INTO user_items (user_id, item_id, item_num) VALUES ($1, 10000, 3), ($1, 10300, 3);", p.id)
	}
	permitted := func(user string) bool {
		t.Helper()
		list, err := gme.Town.PermittedRecipes(ctx, gd, gme.UserIdentity{GumiUserID: "g-" + user, UserID: user}, util.SortedSet[int32]{})
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(list, func(p packets.PermitReceipe) bool { return int32(p.RecipeID) == 900001 })
	}
	if !permitted("u1") || permitted("u2") {
		t.Fatalf("PermitRecipe: level 2 %v, level 1 %v", permitted("u1"), permitted("u2"))
	}
	mix := func(user string) {
		t.Helper()
		body := `{"IKqx1Cn9":[{"h7eY3sAK":"` + user + `","iN7buP2h":"g-` + user + `","iN7buP1i":"tok-` + user + `"}],` +
			`"JTf2jY5o":[{"4HqhTf3a":"900001:2"}]}`
		var res handlers.HandleResult
		if err := handlers.Catch(func() error {
			var err error
			res, err = inventory.ItemMix(ctx, handlers.NewSession("test"), body)
			return err
		}); err != nil || res.IsError() {
			t.Fatalf("ItemMix of %s: %+v %v", user, res, err)
		}
	}
	stock := func(user string, item int32) int64 {
		rows := exec("SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;", user, item)
		if rows.Empty() {
			return -1
		}
		return rows.At(0).Int64("item_num")
	}
	mix("u1")
	mix("u2")
	for _, w := range []struct {
		user  string
		item  int32
		count int64
	}{{"u1", 900001, 2}, {"u1", 10000, 1}, {"u1", 10300, 1}, {"u2", 900001, -1}, {"u2", 10000, 3}} {
		if got := stock(w.user, w.item); got != w.count {
			t.Errorf("%s, item %d: %d, want %d", w.user, w.item, got, w.count)
		}
	}
	if k := exec("SELECT karma FROM user_info WHERE id = 'u1';").At(0).Int64("karma"); k != 80 {
		t.Fatalf("karma of u1: %d, want 80", k)
	}
}
