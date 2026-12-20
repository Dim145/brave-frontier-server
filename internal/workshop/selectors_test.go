package workshop

import (
	"testing"
)

// putDraft writes a workshop content as is in the database (without checks or validation: only
// the selectors read it); published: its published form (nil: never), published at at.
func putDraft(t *testing.T, f *fixture, kind, ident string, form, published Form, at int64) int64 {
	t.Helper()
	pub := ""
	if published != nil {
		pub = published.encode()
	}
	if _, err := f.db.Exec(ctx, "INSERT INTO admin_workshop_drafts (kind, ident, form, published_form, created_at, created_by, updated_at, updated_by, published_at)"+
		" VALUES ($1, $2, $3, $4, 1, 1, 1, 1, $5);", kind, ident, form.encode(), pub, at); err != nil {
		t.Fatal(err)
	}
	res, err := f.db.Exec(ctx, "SELECT id FROM admin_workshop_drafts WHERE kind = $1 AND ident = $2;", kind, ident)
	if err != nil || res.Empty() {
		t.Fatal(err)
	}
	return res.At(0).Int64("id")
}

// TestPickWorkshop checks what each field's selector offers from the workshop; every selector
// also takes drafts, except the template: published contents for kinds whose template is read
// from the server tables, nothing for the item and the unit (X17), nor for the alternate artwork
// (a unit of the game).
func TestPickWorkshop(t *testing.T) {
	want := map[string]map[string]string{
		"zone":       {"template": PickWorkshopPublished, "parent": PickWorkshopAll},
		"dungeon":    {"template": PickWorkshopPublished, "zone": PickWorkshopAll},
		"mission":    {"template": PickWorkshopPublished, "dungeon": PickWorkshopAll},
		"token":      {"template": PickWorkshopPublished},
		"ticket":     {"template": PickWorkshopPublished, "gate": PickWorkshopAll},
		"item":       {"template": "", "recipe_material1": PickWorkshopAll},
		"unit":       {"template": "", "evo_to": PickWorkshopAll, "bb": PickWorkshopAll},
		"altart":     {"template": "", "name": ""},
		"raid_quest": {"template": PickWorkshopPublished, "map": PickWorkshopAll, "boss": "", "name": ""},
		"raid_boss":  {"template": PickWorkshopPublished},
		"raid_map":   {"template": PickWorkshopPublished, "name": ""},
	}
	for _, k := range DefaultKinds() {
		info := k.Info()
		fields := want[info.ID]
		if fields == nil {
			t.Errorf("sort %s not checked", info.ID)
			continue
		}
		seen := 0
		for _, fl := range info.Fields {
			w, ok := fields[fl.Name]
			if !ok {
				continue
			}
			seen++
			if got := PickWorkshop(info, fl); got != w {
				t.Errorf("%s.%s: %q, want %q", info.ID, fl.Name, got, w)
			}
		}
		if seen != len(fields) {
			t.Errorf("%s: %d fields seen out of %d", info.ID, seen, len(fields))
		}
	}
}

// TestPickEntries checks the contents of each kind as the selectors offer them: name, state,
// details (the workshop or game place they name), filters, thumbnail (workshop or game file);
// the open content left out; nothing for another kind.
func TestPickEntries(t *testing.T) {
	f := newFixture(t)
	zone := putDraft(t, f, "zone", "197000", Form{"id": "197000", "template": "100001", "name": "Atelier Zone"}, nil, 0)
	putDraft(t, f, "dungeon", "970000", Form{"id": "970000", "template": "100660", "zone": "197000", "name": "Atelier Dungeon"}, nil, 0)
	dg := Form{"id": "970010", "template": "100660", "zone": "100001", "name": "Atelier Dungeon 2"}
	putDraft(t, f, "dungeon", "970010", dg, dg, 1_800_000_500)
	putDraft(t, f, "mission", "970000", Form{"id": "970000", "dungeon": "970000", "name": "Atelier Lv. 1", "energy": "5"}, nil, 0)
	putDraft(t, f, "mission", "970020", Form{"id": "970020", "dungeon": "100660", "name": "Atelier Lv. 2", "energy": "6"}, nil, 0)
	item := putDraft(t, f, "item", "900001", Form{"id": "900001", "kind": "3", "name": "Atelier Blade", "rarity": "5", "icon": "item_thum_900001_ab.png"}, nil, 0)
	if _, err := f.db.Exec(ctx, "INSERT INTO admin_workshop_files (draft_id, slot, path, sha256, size, source, created_at, created_by)"+
		" VALUES ($1, 'icon-item_thum_900001_ab.png', 'item/item_thum_900001_ab.png', 'ab', 10, 'upload', 1, 1);", item); err != nil {
		t.Fatal(err)
	}
	putDraft(t, f, "item", "900002", Form{"id": "900002", "kind": "1", "name": "Atelier Cure", "rarity": "1", "icon": "item_thum_1.png"}, nil, 0)
	putDraft(t, f, "ticket", "9000", Form{"id": "9000", "name": "Atelier Ticket", "gate": "3000", "icon": "summer_icon.png"}, nil, 0)
	tok := Form{"id": "9001", "name": "Atelier Token"}
	putDraft(t, f, "token", "9001", Form{"id": "9001", "name": "Atelier Token 2"}, tok, 1_800_000_000)
	putDraft(t, f, "unit", "920011", Form{"id": "920011", "name": "Atelier Selena", "rarity": "8", "element": "2", "cost": "30"}, nil, 0)
	putDraft(t, f, "raid_map", "8900", Form{"id": "8900", "name": "Atelier Map", "points": "Camp | River | Woods"}, nil, 0)
	putDraft(t, f, "raid_boss", "890000", Form{"id": "890000", "name": "Atelier Boss", "hp": "77777"}, nil, 0)
	putDraft(t, f, "raid_quest", "89000", Form{"id": "89000", "name": "Atelier Raid", "class": "1", "map": "8900"}, nil, 0)
	putDraft(t, f, "raid_quest", "89010", Form{"id": "89010", "name": "Atelier Raid 2", "class": "3", "map": "1"}, nil, 0)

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
	get := func(kind string, except int64) map[string]PickEntry {
		t.Helper()
		all, err := f.s.PickEntries(ctx, kind, except, names)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]PickEntry{}
		for _, e := range all {
			if e.Kind != kind {
				t.Errorf("%s: content of another sort %+v", kind, e)
			}
			out[e.Ident] = e
		}
		return out
	}
	check := func(what string, got PickEntry, name, state, detail string, typ int) {
		t.Helper()
		if got.Name != name || got.State != state || en(got.Detail) != detail || got.Type != typ {
			t.Errorf("%s: %+v; want %q %q %q %d", what, got, name, state, detail, typ)
		}
	}
	z := get("zone", 0)
	check("area", z["197000"], "Atelier Zone", StatePending, "Vortex", 99)
	if z["197000"].DraftID != zone || len(z) != 1 {
		t.Errorf("zones: %+v", z)
	}
	if len(get("zone", zone)) != 0 {
		t.Error("the open content is not left out")
	}
	d := get("dungeon", 0)
	check("dungeon in a workshop area", d["970000"], "Atelier Dungeon", StatePending, "Vortex › Atelier Zone", 99)
	check("published dungeon in a game area", d["970010"], "Atelier Dungeon 2", StatePublished, "Vortex › Enhancement", 99)
	if d["970010"].PublishedAt != 1_800_000_500 {
		t.Errorf("publication date: %+v", d["970010"])
	}
	m := get("mission", 0)
	check("mission of a workshop dungeon", m["970000"], "Atelier Lv. 1", StatePending, "Atelier Dungeon · 5 energy", 99)
	check("mission of a game dungeon", m["970020"], "Atelier Lv. 2", StatePending, "Guardians of Lore · 6 energy", 99)
	o := get("item", 0)
	check("sphere", o["900001"], "Atelier Blade", StatePending, "sphere · rarity 5", 3)
	if e := o["900001"]; e.Icon != "item/item_thum_900001_ab.png" || e.IconSlot != "icon-item_thum_900001_ab.png" {
		t.Errorf("icon sent: %+v", e)
	}
	if e := o["900002"]; e.Type != 1 || e.Icon != "item/item_thum_1.png" || e.IconSlot != "" {
		t.Errorf("game icon: %+v", e)
	}
	tk := get("ticket", 0)
	check("ticket", tk["9000"], "Atelier Ticket", StatePending, "gate 3000", 0)
	if tk["9000"].Icon != "summon_ticket_v2/summer_icon.png" {
		t.Errorf("ticket icon: %+v", tk["9000"])
	}
	j := get("token", 0)
	check("token published then changed", j["9001"], "Atelier Token 2", StateModified, "", 0)
	if j["9001"].Icon != "mytown_top/event_token_9001_item_icon.png" {
		t.Errorf("token icon: %+v", j["9001"])
	}
	u := get("unit", 0)
	check("unit", u["920011"], "Atelier Selena", StatePending, "Omni · water · cost 30", 0)
	if e := u["920011"]; e.Element != "water" || e.Rarity != 8 || e.Icon != "unit/img/unit_ills_thum_920011.png" {
		t.Errorf("unit: %+v", e)
	}
	check("map", get("raid_map", 0)["8900"], "Atelier Map", StatePending, "3 point(s)", 0)
	check("boss", get("raid_boss", 0)["890000"], "Atelier Boss", StatePending, "HP 77777", 0)
	q := get("raid_quest", 0)
	check("quest on a workshop map", q["89000"], "Atelier Raid", StatePending, "class 1 · Atelier Map", 0)
	check("quest on a game map", q["89010"], "Atelier Raid 2", StatePending, "class 3 · Moize Plains Lv. 1", 0)
	if got, err := f.s.PickEntries(ctx, "unknown", 0, nil); err != nil || got != nil {
		t.Errorf("unknown sort: %+v %v", got, err)
	}
	// Without game names: the place's id.
	if got, _ := f.s.PickEntries(ctx, "mission", 0, nil); len(got) != 2 || en(got[1].Detail) != "100660 · 6 energy" {
		t.Errorf("without names: %+v", got)
	}
}
