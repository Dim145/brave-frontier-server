package workshop

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/search"
	core "bfserver/internal/workshop"
)

// withSearch puts the Search module next to the workshop, its selectors wired to it
// (SearchEntries, like cmd/bfserver); the game in service only has the area 100001
// "Enhancement", the dungeon 100660 and its mission, two items, a unit, a token, a ticket and
// a raid.
func withSearch(started time.Time) func(eng *web.Engine, svc *core.Service) []webadmin.Module {
	return func(eng *web.Engine, svc *core.Service) []webadmin.Module {
		snap := catalog.Build(catalog.Sources{
			Units:    []packets.UnitMst{{ID: 10011, UnitName: "Fencer Vargas", Rarity: 2, Element: 1, Cost: 2}},
			Items:    []packets.ItemMst{{ID: 20000, Name: "Cure", ItemType: 1}, {ID: 30000, Name: "Famous Blade", ItemType: 3}},
			Tokens:   []packets.EventTokenInfo{{TokenID: 8112, Name: "Rift Memorial"}},
			Areas:    []packets.AreaMst{{AreaID: 100001, LandID: 99, Name: "Enhancement"}},
			Dungeons: []packets.DungeonMst{{DungeonID: 100660, AreaID: 100001, LandID: 99, Name: "Guardians of Lore"}},
			Missions: []packets.MissionMst{{ID: 100660, NameKey: "Guardians of Lore Lv. 3", DungeonID: 100660, AreaID: 100001, LandID: 99}},
		})
		refs := &search.Refs{TicketsV2: []search.Ref{{ID: "1000", Name: "Summer Ticket"}},
			RaidQuests: []search.Ref{{ID: "2000", Name: "Fire Eater"}}, RaidBosses: []search.Ref{{ID: "10000", Name: "Edelma"}},
			RaidMaps: []search.Ref{{ID: "1", Name: "Moize Plains Lv. 1"}}}
		names := func(kind, id string) string {
			switch kind + ":" + id {
			case "zone:100001":
				return "Enhancement"
			case "dungeon:100660":
				return "Guardians of Lore"
			case "raid_map:1":
				return "Moize Plains Lv. 1"
			}
			return ""
		}
		cfg := search.Config{Engine: eng, Catalog: func() *catalog.Snapshot { return snap }, Refs: func() *search.Refs { return refs }, Log: quiet,
			WorkshopEntries: SearchEntries(func() *core.Service { return svc }, started, names)}
		return []webadmin.Module{search.Module(cfg)}
	}
}

// pickJSON returns the JSON response of a selector (status 200 required).
func pickJSON(t *testing.T, b *browser, path string) []search.Item {
	t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	r := b.get(path + sep + "format=json")
	if r.code != http.StatusOK {
		t.Fatalf("%s: %d\n%s", path, r.code, r.body)
	}
	var out []search.Item
	if err := json.Unmarshal([]byte(r.body), &out); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, r.body)
	}
	return out
}

// draftIDOf returns the content number of an address /workshop/<n>?….
func draftIDOf(loc string) string {
	return strings.TrimPrefix(strings.Split(loc, "?")[0], "/workshop/")
}

// TestSelectorsPendingZone (docs/web/workshop.md § "Selectors") checks a pending area, created
// by the page; the page of the new dungeon in this area puts the workshop scope on its "zone"
// field (and on the template, the published ones only), and the query the chip makes answers
// it: the workshop's area, "waiting for "Publish"", with the link to its page. Without the
// scope, nothing changes; the open content is left out; an item's template has no scope; a
// published area becomes "in service at the next startup"; the "view" right is enough, as for
// the workshop page.
func TestSelectorsPendingZone(t *testing.T) {
	started := time.Unix(1_800_000_000, 0)
	e := newEnvWith(t, withSearch(started))
	withKindTables(t, e)
	withPlacesTables(t, e)
	b := e.owner()
	zone := url.Values{"workshop_kind": {"zone"}, "id": {"197000"}, "template": {"100001"}, "name": {"Atelier Zone"},
		"plate": {"sp_quest_banner_legacy1.png"}, "order": {"50000"}, "parent": {"0"}}
	r := b.multipartFiles("/workshop/new?kind=zone", "/workshop/new", zone, map[string][]byte{"plate_file": pngOf(t, 640, 224, 6)})
	if r.code != http.StatusSeeOther {
		t.Fatalf("area: %d\n%s", r.code, r.body)
	}
	zoneID := draftIDOf(r.loc)

	// The page: the fields and their scope.
	checkPage(t, "new dungeon", b.get("/workshop/new?kind=dungeon&zone=197000"),
		`name="zone" value="197000" maxlength="10" data-pick="zones:99" spellcheck="false" autocomplete="off" data-pick-workshop="0" required`,
		`name="template" value="100660" maxlength="10" data-pick="dungeons:99" spellcheck="false" autocomplete="off" data-pick-workshop="0" data-pick-workshop-published required`,
		`id="m-template" name="template" value="100660" maxlength="10" data-pick="dungeons:99" spellcheck="false" autocomplete="off" data-pick-workshop="0" data-pick-workshop-published aria-describedby="m-template-help"`,
		// The optional key: its section, the template key, its files (image selector and upload).
		"Dungeon key (optional)", `name="key_template" value="" maxlength="10" data-pick="keys"`,
		`name="key_icon" value="" maxlength="100" data-pick="images:dungeon_key"`, `name="key_icon_file" accept="image/png"`,
		`name="key_closed" value="" maxlength="100" data-pick="images:dungeon"`, `name="key_closed_file" accept="image/png"`)
	// What the chip asks: the workshop's area, marked.
	got := pickJSON(t, b, "/search/zones?id=197000&workshop=0")
	if len(got) != 1 || got[0].Label != "Atelier Zone" || got[0].Workshop != "waiting for \"Publish\"" || got[0].Href != "/workshop/"+zoneID ||
		got[0].Sub != "Vortex · 197000" {
		t.Fatalf("pending area: %+v", got)
	}
	if got := pickJSON(t, b, "/search/zones?q=atelier&type=99&workshop=0"); len(got) != 1 || got[0].ID != "197000" {
		t.Errorf("area search: %+v", got)
	}
	if got := pickJSON(t, b, "/search/zones?id=197000"); len(got) != 0 {
		t.Errorf("outside the workshop: %+v", got)
	}
	if got := pickJSON(t, b, "/search/zones?id=197000&workshop=0&published=1"); len(got) != 0 {
		t.Errorf("template: a draft offered: %+v", got)
	}
	if got := pickJSON(t, b, "/search/zones?id=197000&workshop="+zoneID); len(got) != 0 {
		t.Errorf("the open content offered: %+v", got)
	}
	if got := pickJSON(t, b, "/search/zones?id=100001&workshop=0"); len(got) != 1 || got[0].Label != "Enhancement" || got[0].Workshop != "" {
		t.Errorf("game area: %+v", got)
	}

	// The dungeon created in this area: its page, and what a mission's selector says about it.
	dun := url.Values{"workshop_kind": {"dungeon"}, "id": {"970000"}, "template": {"100660"}, "zone": {"197000"}, "name": {"Atelier Dungeon"},
		"description": {"A new dungeon."}, "banner": {"sp_quest_banner_lithograph.png"}, "background": {"dungeon_battle_100800.jpg"}, "days": {""}}
	r = b.multipartFiles("/workshop/new?kind=dungeon", "/workshop/new", dun,
		map[string][]byte{"banner_file": pngOf(t, 640, 224, 7), "background_file": jpegOf(t, 640, 440, 8)})
	if r.code != http.StatusSeeOther {
		t.Fatalf("dungeon: %d\n%s", r.code, r.body)
	}
	dunID := draftIDOf(r.loc)
	checkPage(t, "dungeon", b.get("/workshop/"+dunID), `data-pick="zones:99" spellcheck="false" autocomplete="off" data-pick-workshop="`+dunID+`"`)
	if got := pickJSON(t, b, "/search/dungeons?id=970000&workshop=0"); len(got) != 1 || got[0].Sub != "Vortex › Atelier Zone · 970000" ||
		got[0].Workshop == "" {
		t.Errorf("pending dungeon: %+v", got)
	}
	checkPage(t, "new mission", b.get("/workshop/new?kind=mission&dungeon=970000"),
		`name="dungeon" value="970000" maxlength="10" data-pick="dungeons:99" spellcheck="false" autocomplete="off" data-pick-workshop="0"`,
		`data-pick="missions" spellcheck="false" autocomplete="off" data-pick-workshop="0" data-pick-workshop-published`)

	// The item: its template cannot be workshop content; its materials can.
	item := b.get("/workshop/new?kind=item&template=30000")
	checkPage(t, "new item", item, `data-pick="items" spellcheck="false" autocomplete="off" aria-describedby="m-template-help"`,
		`id="f-recipe_material1" name="recipe_material1" value="" maxlength="10" data-pick="items" spellcheck="false" autocomplete="off" data-pick-workshop="0"`)
	if strings.Contains(item.body, `data-pick="items:3" spellcheck="false" autocomplete="off" data-pick-workshop`) {
		t.Error("the template of an item offers the workshop")
	}

	// Published (form and plate) since startup: in service at the next one; before: published.
	if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form, published_at = $1 WHERE id = $2;",
		started.Unix()+60, zoneID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = $1 WHERE draft_id = $2;", started.Unix()+60, zoneID); err != nil {
		t.Fatal(err)
	}
	if got := pickJSON(t, b, "/search/zones?id=197000&workshop=0&published=1"); len(got) != 1 ||
		got[0].Workshop != "published, in service at the next startup" {
		t.Errorf("published area: %+v", got)
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_at = $1 WHERE id = $2;", started.Unix()-60, zoneID); err != nil {
		t.Fatal(err)
	}
	if got := pickJSON(t, b, "/search/zones?id=197000&workshop=0"); len(got) != 1 || got[0].Workshop != "published" {
		t.Errorf("area published before the startup: %+v", got)
	}

	// The rights: "view" is enough; without a session, nothing.
	v := e.viewer()
	if got := pickJSON(t, v, "/search/zones?id=197000&workshop=0"); len(got) != 1 || got[0].Workshop == "" {
		t.Errorf("viewer: %+v", got)
	}
	if r := e.browser().get("/search/zones?id=197000&workshop=0&format=json"); r.code == http.StatusOK {
		t.Errorf("without session: %d %s", r.code, r.body)
	}
}

// TestSelectorsEachKind checks a draft of each workshop kind, searched by its name and
// resolved by its id in its kind's selector (as a chip does), marked, with what the row says
// about it; without the workshop scope, nothing.
func TestSelectorsEachKind(t *testing.T) {
	e := newEnvWith(t, withSearch(time.Unix(1_800_000_000, 0)))
	b := e.owner()
	put := func(kind, ident string, form map[string]string) string {
		t.Helper()
		form["id"] = ident
		text, _ := json.Marshal(form)
		if _, err := e.db.Exec(ctx, "INSERT INTO admin_workshop_drafts (kind, ident, form, created_at, created_by, updated_at, updated_by)"+
			" VALUES ($1, $2, $3, 1, 1, 1, 1);", kind, ident, string(text)); err != nil {
			t.Fatal(err)
		}
		res, err := e.db.Exec(ctx, "SELECT id FROM admin_workshop_drafts WHERE kind = $1 AND ident = $2;", kind, ident)
		if err != nil || res.Empty() {
			t.Fatal(err)
		}
		return strconv.FormatInt(res.At(0).Int64("id"), 10)
	}
	cases := []struct {
		pick, kind, id string
		form           map[string]string
		sub            string
	}{
		{"zones", "zone", "197000", map[string]string{"name": "Atelier Zone"}, "Vortex · 197000"},
		{"dungeons", "dungeon", "970000", map[string]string{"name": "Atelier Dungeon", "zone": "100001"}, "Vortex › Enhancement · 970000"},
		{"missions", "mission", "970010", map[string]string{"name": "Atelier Mission", "dungeon": "970000", "energy": "5"},
			"Atelier Dungeon · 5 energy · 970010"},
		{"raid_maps", "raid_map", "8900", map[string]string{"name": "Atelier Map", "points": "Camp|River"}, "2 point(s) · 8900"},
		{"raid_bosses", "raid_boss", "890000", map[string]string{"name": "Atelier Boss", "hp": "77777"}, "HP 77777 · 890000"},
		{"raid_quests", "raid_quest", "89000", map[string]string{"name": "Atelier Raid", "class": "1", "map": "1"},
			"class 1 · Moize Plains Lv. 1 · 89000"},
		{"units", "unit", "920011", map[string]string{"name": "Atelier Selena", "rarity": "5", "element": "2", "cost": "30"},
			"5★ · water · cost 30 · 920011"},
		{"items", "item", "900001", map[string]string{"name": "Atelier Blade", "kind": "3", "rarity": "5", "icon": "sphere_thum_1.png"},
			"sphere · rarity 5 · 900001"},
		{"tokens", "token", "9000", map[string]string{"name": "Atelier Token"}, "9000"},
		{"tickets", "ticket", "9000", map[string]string{"name": "Atelier Ticket", "gate": "3000"}, "gate 3000 · 9000"},
	}
	for _, c := range cases {
		n := put(c.kind, c.id, c.form)
		got := pickJSON(t, b, "/search/"+c.pick+"?id="+c.id+"&workshop=0")
		if len(got) != 1 || got[0].ID != c.id || got[0].Label != c.form["name"] || got[0].Sub != c.sub ||
			got[0].Workshop != "waiting for \"Publish\"" || got[0].Href != "/workshop/"+n {
			t.Errorf("%s %s, resolved: %+v", c.pick, c.id, got)
		}
		found := false
		for _, it := range pickJSON(t, b, "/search/"+c.pick+"?q="+url.QueryEscape(c.form["name"])+"&workshop=0") {
			found = found || (it.ID == c.id && it.Workshop != "")
		}
		if !found {
			t.Errorf("%s: \"%s\" not found by its name", c.pick, c.form["name"])
		}
		if got := pickJSON(t, b, "/search/"+c.pick+"?id="+c.id); len(got) != 0 {
			t.Errorf("%s %s outside the workshop: %+v", c.pick, c.id, got)
		}
	}
	// The filters: the item kind, the element and the rarity of a unit.
	if got := pickJSON(t, b, "/search/items?type=1&q=atelier&workshop=0"); len(got) != 0 {
		t.Errorf("battle items: %+v", got)
	}
	if got := pickJSON(t, b, "/search/units?element=water&rarity=5&workshop=0"); len(got) != 1 || got[0].ID != "920011" {
		t.Errorf("5★ water units: %+v", got)
	}
	if got := pickJSON(t, b, "/search/units?element=fire&q=atelier&workshop=0"); len(got) != 0 {
		t.Errorf("fire units: %+v", got)
	}
}
