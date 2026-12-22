package search

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
)

// workshopFake holds workshop entries for each equivalent kind, and the requests received
// (kind, excluded entry).
type workshopFake struct {
	entries map[string][]WorkshopEntry
	asked   []string
	except  []int64
	fail    bool
}

func (f *workshopFake) get(_ context.Context, kind string, except int64) ([]WorkshopEntry, error) {
	f.asked = append(f.asked, kind)
	f.except = append(f.except, except)
	if f.fail {
		return nil, errors.New("database unavailable")
	}
	return f.entries[kind], nil
}

const pending, published = "pending \"Publish\"", "published, in service at the next startup"

func newWorkshopFake() *workshopFake {
	return &workshopFake{entries: map[string][]WorkshopEntry{
		"zones": {{ID: "197000", Name: "Atelier Zone", State: pending, Detail: "Vortex", Href: "/workshop/1", Type: 99},
			{ID: "197010", Name: "Atelier Zone B", State: published, Published: true, Detail: "Vortex", Href: "/workshop/2", Type: 99},
			// In service: it is the game's area.
			{ID: "100001", Name: "Atelier Enhancement", State: published, Published: true, Type: 99}},
		"dungeons": {{ID: "970000", Name: "Atelier Dungeon", State: pending, Detail: "Vortex › Atelier Zone", Href: "/workshop/3", Type: 99}},
		"missions": {{ID: "970000", Name: "Atelier Lv. 1", State: pending, Detail: "Atelier Dungeon · 5 energy", Href: "/workshop/4"}},
		"units": {{ID: "920021", Name: "Atelier Selena", State: pending, Element: "water", Rarity: 5, Href: "/workshop/5",
			GameThumb: "unit/img/unit_ills_thum_10014.png"},
			{ID: "910011", Name: "Atelier Vargas (brouillon)", State: published, Published: true, Element: "fire", Rarity: 2}},
		"items": {{ID: "900002", Name: "Atelier Cure", State: pending, Type: 1, Detail: "battle item · rarity 1", Href: "/workshop/6",
			Thumb: "/workshop/6/file/icone-item_thum_900002_ab.png"},
			{ID: "900003", Name: "Atelier Gem", State: pending, Type: 3, Href: "/workshop/7"}},
		"tokens":      {{ID: "9000", Name: "Atelier Token", State: pending, Href: "/workshop/8"}},
		"tickets":     {{ID: "9000", Name: "Atelier Ticket", State: pending, Detail: "gate 3000", Href: "/workshop/9"}},
		"raid_quests": {{ID: "89000", Name: "Atelier Raid", State: pending, Detail: "class 1 · Atelier Map", Href: "/workshop/10"}},
		"raid_bosses": {{ID: "890000", Name: "Atelier Boss", State: pending, Href: "/workshop/11"}},
		"raid_maps":   {{ID: "8900", Name: "Atelier Map", State: published, Published: true, Href: "/workshop/12"}},
		// A kind without equivalent: never requested with entries (the factory returns nothing),
		// ignored if it returned some.
	}}
}

// workshopCatalog returns the test catalog, plus places and unit 910011 in service.
func workshopCatalog() *catalog.Snapshot {
	return catalog.Build(catalog.Sources{
		Units: []packets.UnitMst{{ID: 10011, UnitName: "Fencer Vargas", Rarity: 2, Element: 1, Cost: 2},
			{ID: 10014, UnitName: "Fire God Vargas", Rarity: 5, Element: 1, Cost: 10},
			{ID: 910011, UnitName: "Atelier Vargas", Rarity: 2, Element: 1, Cost: 2}},
		Items: []packets.ItemMst{{ID: 20000, Name: "Cure", Thumbnail: "item_thum_1.png", ItemType: 1},
			{ID: 20002, Name: "Fire Blade", ItemType: 3}},
		Tokens:   []packets.EventTokenInfo{{TokenID: 50, Name: "Beach Ball"}},
		Areas:    []packets.AreaMst{{AreaID: 100001, LandID: 99, Name: "Enhancement"}, {AreaID: 1, LandID: 1, Name: "Mistral"}},
		Dungeons: []packets.DungeonMst{{DungeonID: 100660, AreaID: 100001, LandID: 99, Name: "Guardians of Lore"}},
		Missions: []packets.MissionMst{{ID: 100660, NameKey: "Guardians of Lore Lv. 3", DungeonID: 100660, AreaID: 100001, LandID: 99, EnergyUse: 25}},
	})
}

// TestWorkshopEntries checks that in a workshop form (?workshop=), the search and the resolution
// of an id also find its entries not yet in service, marked, first when browsing, passed
// through the filters of their kind; the template field (publies=1) takes only the published
// ones; an id in service stays the game's content; without the parameter, the palette and the
// search page, nothing changes.
func TestWorkshopEntries(t *testing.T) {
	fake := newWorkshopFake()
	snap := workshopCatalog()
	e := newEnvWith(t, false, func(c *Config) {
		c.Catalog = func() *catalog.Snapshot { return snap }
		refs := c.Refs()
		refs.RaidQuests = []Ref{{ID: "2000", Name: "Fire Eater", Info: "class 1 · Moize Plains"}}
		refs.RaidBosses = []Ref{{ID: "10000", Name: "Edelma"}}
		refs.RaidMaps = []Ref{{ID: "1", Name: "Moize Plains Lv. 1"}}
		c.WorkshopEntries = fake.get
	})
	b := e.owner()

	// Each kind: resolution of the id and search by name, only in the workshop.
	for kind, list := range fake.entries {
		for _, want := range list {
			if want.ID == "100001" || want.ID == "910011" {
				continue // in service
			}
			if got := b.items("/search/" + kind + "?id=" + want.ID); len(got) != 0 {
				t.Errorf("%s %s outside the workshop: %+v", kind, want.ID, got)
			}
			got := b.items("/search/" + kind + "?id=" + want.ID + "&workshop=4")
			if len(got) != 1 || got[0].ID != want.ID || got[0].Label != want.Name || got[0].Workshop != want.State || got[0].Href != want.Href ||
				!strings.HasSuffix(got[0].Sub, want.ID) || (want.Detail != "" && !strings.HasPrefix(got[0].Sub, want.Detail+" · ")) {
				t.Errorf("%s %s: %+v", kind, want.ID, got)
			}
			found := false
			for _, it := range b.items("/search/" + kind + "?q=" + strings.ReplaceAll(want.Name, " ", "+") + "&workshop=0") {
				found = found || (it.ID == want.ID && it.Workshop != "")
			}
			if !found {
				t.Errorf("%s: \"%s\" not found by its name", kind, want.Name)
			}
		}
	}
	for _, x := range fake.except {
		if x != 4 && x != 0 {
			t.Fatalf("content left out: %v", fake.except)
		}
	}

	// An id in service: the game's content, as is.
	if got := b.items("/search/zones?id=100001&workshop=0"); len(got) != 1 || got[0].Label != "Enhancement" || got[0].Workshop != "" || got[0].Href != "" {
		t.Errorf("zone in service: %+v", got)
	}
	if got := b.items("/search/units?id=910011&workshop=0"); len(got) != 1 || got[0].Label != "Atelier Vargas" || got[0].Workshop != "" {
		t.Errorf("unit in service: %+v", got)
	}
	// When browsing, the workshop first; the next page announced.
	got, more := b.itemsMore("/search/zones?workshop=0&limit=2")
	if len(got) != 2 || got[0].ID != "197000" || got[1].ID != "197010" || !more {
		t.Errorf("browse: %+v %v", got, more)
	}
	if got := b.items("/search/zones?workshop=0&page=2&limit=2"); len(got) != 2 || got[0].ID != "100001" || got[1].ID != "1" {
		t.Errorf("browse, page 2: %+v", got)
	}
	// The Vortex (:99) and the other filters.
	if got := b.items("/search/zones?workshop=0&type=1"); len(got) != 1 || got[0].ID != "1" {
		t.Errorf("zones of land 1: %+v", got)
	}
	if got := b.items("/search/zones?workshop=0&type=99&q=atelier"); len(got) != 2 {
		t.Errorf("Vortex zones: %+v", got)
	}
	if got := b.items("/search/items?workshop=0&type=3"); len(got) != 2 || got[0].ID != "900003" || got[1].ID != "20002" {
		t.Errorf("spheres: %+v", got)
	}
	if got := b.items("/search/units?workshop=0&element=fire&q=atelier"); len(got) != 1 || got[0].ID != "910011" || got[0].Workshop != "" {
		t.Errorf("fire units: %+v", got)
	}
	if got := b.items("/search/units?workshop=0&element=water&rarity=5"); len(got) != 1 || got[0].ID != "920021" ||
		got[0].Thumb != "/content/unit/img/unit_ills_thum_10014.png" {
		t.Errorf("water units 5★: %+v", got)
	}
	if got := b.items("/search/units?workshop=0&element=water&rarity=4"); len(got) != 0 {
		t.Errorf("water units 4★: %+v", got)
	}
	if got := b.items("/search/items?id=900002&workshop=0"); len(got) != 1 || got[0].Thumb != "/workshop/6/file/icone-item_thum_900002_ab.png" {
		t.Errorf("workshop thumbnail: %+v", got)
	}
	// The template field: published ones only.
	if got := b.items("/search/zones?workshop=0&published=1&q=atelier"); len(got) != 1 || got[0].ID != "197010" {
		t.Errorf("model: %+v", got)
	}
	if got := b.items("/search/zones?id=197000&workshop=0&published=1"); len(got) != 0 {
		t.Errorf("pending model: %+v", got)
	}
	// A search by name mixes the game and the workshop, the game first at equal score.
	if got := b.items("/search/raid_maps?q=map&workshop=0"); len(got) != 1 || got[0].ID != "8900" {
		t.Errorf("maps: %+v", got)
	}

	// Without the parameter, the palette and the page: nothing from the workshop, and the
	// workshop is not read.
	asked := len(fake.asked)
	if got := b.items("/search/zones?q=atelier"); len(got) != 0 {
		t.Errorf("outside the workshop: %+v", got)
	}
	if got := b.items("/search/zones"); len(got) != 2 || got[0].ID != "100001" {
		t.Errorf("browse outside the workshop: %+v", got)
	}
	_, body, _ := b.get("/search?q=atelier&format=json&workshop=0", "")
	var groups []paletteGroup
	if err := json.Unmarshal([]byte(body), &groups); err != nil {
		t.Fatalf("palette: %v\n%s", err, body)
	}
	for _, g := range groups {
		for _, it := range g.Items {
			if it.Workshop != "" {
				t.Errorf("palette: %+v", it)
			}
		}
	}
	groups = slices.DeleteFunc(groups, func(g paletteGroup) bool { return g.Key == "do" || g.Key == "pages" || g.Key == "help" })
	if len(groups) != 1 || groups[0].Key != "units" || len(groups[0].Items) != 1 || groups[0].Items[0].ID != "910011" {
		t.Errorf("palette: %+v", groups)
	}
	if _, page, _ := b.get("/search?q=atelier&workshop=0", ""); strings.Contains(page, "Atelier Zone") || strings.Contains(page, "Atelier Token") {
		t.Error("the search page shows the workshop")
	}
	if _, body, _ := b.get("/search/zones?q=atelier", ""); strings.Contains(body, "Atelier Zone") {
		t.Error("the page of a kind shows the workshop")
	}
	if len(fake.asked) != asked {
		t.Errorf("the workshop read outside its forms: %v", fake.asked[asked:])
	}
	// A kind without equivalent: the request goes through, nothing changes.
	if got := b.items("/search/keys?q=metal&workshop=0"); len(got) != 1 || got[0].Workshop != "" {
		t.Errorf("keys: %+v", got)
	}
	// Workshop unreadable: the game's entries remain.
	fake.fail = true
	if got := b.items("/search/zones?workshop=0"); len(got) != 2 {
		t.Errorf("unreadable workshop: %+v", got)
	}
}
