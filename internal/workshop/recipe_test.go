package workshop

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// recipeFixture is kindFixture, plus recipe_mst (1009: the heal 20000, art 20000; 2005: the
// sphere 30000), town_facility_lv_mst (buildings 1 and 2, levels 1 and 2) and, written in the
// overlay (expert mode), a recipe 900001 and the list of level 2 of Synthesis (777).
func recipeFixture(t *testing.T) *fixture {
	t.Helper()
	f := kindFixture(t)
	writeFile(t, filepath.Join(f.dir, "mst", "recipe_mst.json"), []byte(`{"8f0bCciN":[`+
		`{"4HqhTf3a":"1009","kixHbe54":"20000","wgV86x1q":"1","HTVh8a65":"0","75YV2q1i":"10000:1,10300:1","7dEB1Kwj":"","H6k1LIxC":"-1","XuJL4pc5":"20000","qA7M9EjP":"0000-00-00 00:00:00","SzV0Nps7":"9999-12-31 23:59:59"},`+
		`{"4HqhTf3a":"2005","kixHbe54":"30000","wgV86x1q":"1","HTVh8a65":"500","75YV2q1i":"10400:5","7dEB1Kwj":"10400","H6k1LIxC":"-1","XuJL4pc5":"1010010","qA7M9EjP":"0000-00-00 00:00:00","SzV0Nps7":"9999-12-31 23:59:59"}]}`))
	writeFile(t, filepath.Join(f.dir, "mst", "town_facility_lv_mst.json"), []byte(`{"d0EkJ4TB":[`+
		`{"y9ET7Aub":"1","D9wXQI2V":"1","HTVh8a65":"0","rGoJ6Ty9":"2005,2010"},`+
		`{"y9ET7Aub":"1","D9wXQI2V":"2","HTVh8a65":"1000","rGoJ6Ty9":"2025"},`+
		`{"y9ET7Aub":"2","D9wXQI2V":"1","HTVh8a65":"0","rGoJ6Ty9":"1009,8229"},`+
		`{"y9ET7Aub":"2","D9wXQI2V":"2","HTVh8a65":"100","rGoJ6Ty9":""}]}`))
	writeFile(t, filepath.Join(f.root, "server", "mst", "recipe_mst.json"), []byte(`{"format":1,"table":"recipe_mst.json","key":["4HqhTf3a"],"rows":[`+
		`{"4HqhTf3a":"900001","kixHbe54":"20000","wgV86x1q":"1","HTVh8a65":"0","75YV2q1i":"10000:9","7dEB1Kwj":"","H6k1LIxC":"-1","XuJL4pc5":"1","qA7M9EjP":"0000-00-00 00:00:00","SzV0Nps7":"9999-12-31 23:59:59"}]}`))
	writeFile(t, filepath.Join(f.root, "server", "mst", "town_facility_lv_mst.json"), []byte(`{"format":1,"table":"town_facility_lv_mst.json","key":["y9ET7Aub","D9wXQI2V"],"rows":[`+
		`{"y9ET7Aub":"2","D9wXQI2V":"2","HTVh8a65":"100","rGoJ6Ty9":"777"}]}`))
	return f
}

// mstFile is a written (or proposed) override in rows mode.
type mstFile struct {
	Key    []string         `json:"key"`
	Rows   []map[string]any `json:"rows"`
	Delete []any            `json:"delete"`
}

func changeOf(t *testing.T, changes []overlay.Change, path string) (*mstFile, bool) {
	t.Helper()
	for _, c := range changes {
		if c.Path == path {
			if c.Delete {
				return nil, true
			}
			var f mstFile
			if err := json.Unmarshal(c.Content, &f); err != nil {
				t.Fatalf("%s: %v\n%s", path, err, c.Content)
			}
			return &f, true
		}
	}
	return nil, false
}

// listOf returns the release_receipe list of the (building, level) row of an override.
func listOf(t *testing.T, f *mstFile, facility, level string) (string, bool) {
	t.Helper()
	for _, r := range f.Rows {
		if r["y9ET7Aub"] == facility && r["D9wXQI2V"] == level {
			return r["rGoJ6Ty9"].(string), true
		}
	}
	return "", false
}

// publishMst writes the server table changes into the overlay (not the X17 one, which the
// fixture cannot validate) and marks the content published, like a publication.
func publishMst(t *testing.T, f *fixture, d *Draft, changes []overlay.Change) {
	t.Helper()
	var mst []overlay.Change
	for _, c := range changes {
		if strings.HasPrefix(c.Path, "server/mst/") {
			mst = append(mst, c)
		}
	}
	if len(mst) > 0 {
		if _, _, err := f.ov.Write(ctx, f.actor, overlay.OriginWorkshop, "test", mst); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
}

// TestItemRecipe (batch AT4b) checks an item's optional recipe. The id of a game recipe (here
// written in expert mode) is not proposed; the rejections; the recipe_mst row (that of the
// template's recipe: its art; id, product, materials, karma, cap, dates from the form), merged
// by key next to the expert-mode recipe; the id in the list of the chosen level (double key),
// after those already written; the recipe moved to another level (the id leaves the old list),
// removed (the row leaves recipe_mst, the id all lists); a second content does not touch the
// first one's published recipe.
func TestItemRecipe(t *testing.T) {
	f := recipeFixture(t)
	form, err := f.s.NewForm(ctx, "item", "20000")
	if err != nil || form.Get("id") != "900002" || hasRecipe(form) {
		t.Fatalf("new form (900001 is a recipe): %v %v", form, err)
	}
	recipe := form.Clone()
	for k, v := range map[string]string{"recipe_material1": "20000", "recipe_quantity1": "2", "recipe_material2": "30000",
		"recipe_quantity2": "1", "recipe_karma": "500", "recipe_cap": "1", "recipe_building": "2", "recipe_level": "2",
		"recipe_end": "2027-01-01 00:00:00"} {
		recipe[k] = v
	}
	for _, c := range []struct {
		base Form
		edit map[string]string
		want string
	}{
		{form, map[string]string{"recipe_karma": "5"}, "recipe_material1: A recipe requires at least one material"},
		{recipe, map[string]string{"recipe_quantity1": ""}, "recipe_quantity1: Quantity 1: required"},
		{recipe, map[string]string{"recipe_quantity1": "0"}, "recipe_quantity1: Quantity 1: an integer from 1 to 9999"},
		{recipe, map[string]string{"recipe_material1": "12"}, "recipe_material1: Material 1: the item 12 is neither in item_mst nor in the workshop"},
		{recipe, map[string]string{"recipe_material1": "900002"}, "recipe_material1: Material 1: the item cannot be crafted from itself"},
		{recipe, map[string]string{"recipe_material2": "20000"}, "recipe_material2: Material 2: the item 20000 is already a material"},
		{recipe, map[string]string{"recipe_material1": "x"}, "recipe_material1: Material 1: the id of an item"},
		{recipe, map[string]string{"recipe_quantity3": "4"}, "recipe_material3: Material 3: a quantity without a material"},
		{recipe, map[string]string{"recipe_cap": "0"}, "recipe_cap: Cap (-1: unlimited): an integer from 1 to 9999"},
		{recipe, map[string]string{"recipe_karma": "-3"}, "recipe_karma: Karma: an integer from 0 to 2147483647"},
		{recipe, map[string]string{"recipe_start": "2026-13-01 00:00:00"}, "recipe_start: Start: a date YYYY-MM-DD HH:MM:SS"},
		{recipe, map[string]string{"recipe_start": "2027-02-01 00:00:00"}, "recipe_end: The end comes after the start"},
		{recipe, map[string]string{"recipe_building": ""}, "recipe_building: Building that unlocks it: to choose"},
		{recipe, map[string]string{"recipe_building": "3"}, "recipe_building: Building that unlocks it: a value among 1, 2, 6"},
		{recipe, map[string]string{"recipe_level": ""}, "recipe_level: Building level: required"},
		{recipe, map[string]string{"recipe_level": "9"}, "recipe_level: The building 2 ranges from level 1 to level 2 in town_facility_lv_mst"},
		{recipe, map[string]string{"recipe_building": "6", "recipe_level": "0"}, "recipe_level: The building 6 has no level"},
	} {
		in := c.base.Clone()
		for k, v := range c.edit {
			in[k] = v
		}
		if _, err := f.s.Create(ctx, f.actor, "item", in); !strings.Contains(fieldErrors(err), c.want) {
			t.Errorf("%v: %q, want %q", c.edit, fieldErrors(err), c.want)
		}
	}

	d, err := f.s.Create(ctx, f.actor, "item", recipe)
	if err != nil {
		t.Fatal(err)
	}
	drafts, _ := f.s.List(ctx)
	changes, err := f.s.changes(f.s.env(ctx), drafts, map[int64]bool{d.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	rf, ok := changeOf(t, changes, "server/mst/recipe_mst.json")
	if !ok || rf == nil || len(rf.Rows) != 2 || rf.Rows[0]["4HqhTf3a"] != "900001" {
		t.Fatalf("recipe_mst: %+v", rf)
	}
	want := map[string]any{"4HqhTf3a": "900002", "kixHbe54": "900002", "wgV86x1q": "1", "HTVh8a65": "500", "75YV2q1i": "20000:2,30000:1",
		"7dEB1Kwj": "", "H6k1LIxC": "1", "XuJL4pc5": "20000", "qA7M9EjP": "0000-00-00 00:00:00", "SzV0Nps7": "2027-01-01 00:00:00"}
	if got := rf.Rows[1]; len(got) != len(want) {
		t.Fatalf("recipe: %v", got)
	}
	for k, v := range want {
		if rf.Rows[1][k] != v {
			t.Fatalf("recipe: %s = %v, want %v", k, rf.Rows[1][k], v)
		}
	}
	tf, ok := changeOf(t, changes, "server/mst/town_facility_lv_mst.json")
	if !ok || tf == nil || len(tf.Key) != 2 || len(tf.Rows) != 1 {
		t.Fatalf("town_facility_lv_mst: %+v", tf)
	}
	if l, _ := listOf(t, tf, "2", "2"); l != "777,900002" {
		t.Fatalf("level 2 list: %q", l)
	}
	// Extension X20: the recipe published to the client (recipes of server/client_places.json).
	if places := placesRecipes(t, changes); !slices.Equal(places, []string{"900002"}) {
		t.Fatalf("client_places.json: %v", places)
	}
	// The forge accepts both overrides (the X17 verdict, for its part, needs the unit tables).
	rep, err := f.ov.Validate(ctx, changes)
	if err != nil {
		t.Fatal(err)
	}
	for _, fr := range rep.Files {
		if strings.HasPrefix(fr.Spec.Path, "server/mst/") && (fr.Blocking || fr.After.Refused()) {
			t.Fatalf("%s rejected: %+v", fr.Spec.Path, fr.After)
		}
	}
	publishMst(t, f, d, changes)

	// Moved to level 1: the id leaves the list of level 2 (777 stays) and joins that of level 1.
	d, _ = f.s.Get(ctx, d.ID)
	moved := recipe.Clone()
	moved["recipe_level"] = "1"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, moved); err != nil {
		t.Fatal(err)
	}
	drafts, _ = f.s.List(ctx)
	changes, err = f.s.changes(f.s.env(ctx), drafts, map[int64]bool{d.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := changeOf(t, changes, "server/mst/recipe_mst.json"); ok {
		t.Fatal("recipe_mst does not change when only the level changes")
	}
	tf, _ = changeOf(t, changes, "server/mst/town_facility_lv_mst.json")
	if tf == nil || len(tf.Rows) != 2 {
		t.Fatalf("town_facility_lv_mst: %+v", tf)
	}
	if l2, _ := listOf(t, tf, "2", "2"); l2 != "777" {
		t.Fatalf("level 2: %q", l2)
	}
	if l1, _ := listOf(t, tf, "2", "1"); l1 != "1009,8229,900002" {
		t.Fatalf("level 1: %q", l1)
	}
	publishMst(t, f, d, changes)

	// A second item with its recipe at the same level: the first one's published recipe stays.
	second := recipe.Clone()
	second["id"], second["recipe_level"] = "900003", "1"
	d2, err := f.s.Create(ctx, f.actor, "item", second)
	if err != nil {
		t.Fatal(err)
	}
	drafts, _ = f.s.List(ctx)
	changes, _ = f.s.changes(f.s.env(ctx), drafts, map[int64]bool{d2.ID: true})
	tf, _ = changeOf(t, changes, "server/mst/town_facility_lv_mst.json")
	if l1, _ := listOf(t, tf, "2", "1"); l1 != "1009,8229,900002,900003" {
		t.Fatalf("level 1 with two contents: %q", l1)
	}
	if err := f.s.Delete(ctx, f.actor, d2.ID, d2.Revision); err != nil {
		t.Fatal(err)
	}

	// Removed: the row leaves recipe_mst (the expert-mode one stays), the id all lists.
	d, _ = f.s.Get(ctx, d.ID)
	none := form.Clone()
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, none); err != nil {
		t.Fatal(err)
	}
	drafts, _ = f.s.List(ctx)
	changes, err = f.s.changes(f.s.env(ctx), drafts, map[int64]bool{d.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	rf, _ = changeOf(t, changes, "server/mst/recipe_mst.json")
	if rf == nil || len(rf.Rows) != 1 || rf.Rows[0]["4HqhTf3a"] != "900001" || len(rf.Delete) != 0 {
		t.Fatalf("recipe_mst after removal: %+v", rf)
	}
	tf, _ = changeOf(t, changes, "server/mst/town_facility_lv_mst.json")
	if l1, _ := listOf(t, tf, "2", "1"); tf == nil || l1 != "1009,8229" {
		t.Fatalf("level 1 after removal: %+v", tf)
	}
	if places := placesRecipes(t, changes); places != nil {
		t.Fatalf("client_places.json after removal: %v", places)
	}
	if l2, _ := listOf(t, tf, "2", "2"); l2 != "777" {
		t.Fatalf("level 2 after removal: %q", l2)
	}
}

// placesRecipes returns recipes of server/client_places.json in changes (nil: the file does not
// change or carries none).
func placesRecipes(t *testing.T, changes []overlay.Change) []string {
	t.Helper()
	for _, c := range changes {
		if c.Path != overlay.PathClientPlaces || c.Delete {
			continue
		}
		var file struct{ Recipes []string }
		if err := json.Unmarshal(c.Content, &file); err != nil {
			t.Fatalf("client_places.json: %v", err)
		}
		return file.Recipes
	}
	return nil
}

// TestClientPlacesRecipesKept (extension X20, batch AT4b) checks recipes of
// server/client_places.json regenerated by the workshop: an id that no workshop item gives (a file
// imported by hand) is kept, in its place; the id of a workshop item that no longer has a recipe
// leaves the list; unchanged lists return the file as is.
func TestClientPlacesRecipesKept(t *testing.T) {
	cur := []byte(`{"format": 1, "missions": ["979991"], "recipes": ["555", "900002"]}`)
	b := newBuild()
	b.ClientRecipe("900003", true)
	b.ClientRecipe("900002", false)
	b.ClientMission("979991")
	out, kept, err := b.clientPlacesFile(cur, true)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Missions, Recipes []string }
	if err := json.Unmarshal(out, &file); err != nil || !slices.Equal(file.Recipes, []string{"555", "900003"}) ||
		!slices.Equal(file.Missions, []string{"979991"}) || !slices.Equal(kept.Recipes, []string{"555"}) || !kept.Any() {
		t.Fatalf("%s; kept %+v", out, kept)
	}
	if again, _, _ := b.clientPlacesFile(out, true); string(again) != string(out) {
		t.Fatalf("unchanged: %s", again)
	}
	// No recipe, no place: no file.
	b = newBuild()
	b.ClientRecipe("900002", false)
	if out, _, err := b.clientPlacesFile([]byte(`{"format": 1, "recipes": ["900002"]}`), true); err != nil || out != nil {
		t.Fatalf("empty: %s %v", out, err)
	}
}
