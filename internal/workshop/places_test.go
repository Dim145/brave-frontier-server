package workshop

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// fakePlace (extension X20, batch AT6) is a test kind, until the "dungeon" and "mission" kinds of
// AT7b: a new Vortex dungeon and its mission, copied from dungeon 100660 "Guardians of Lore"
// (area 100001) and its mission 100660; dungeon and mission ids = the content id. withRows false:
// without a server row (fixtures without place tables).
type fakePlace struct{ withRows bool }

func (fakePlace) Info() KindInfo {
	return KindInfo{ID: "lieu", Label: plain("Place"), Plural: plain("Places"), Icon: "map", Lo: 979900, Hi: 979990,
		Fields: []Field{{Name: "id", Label: plain("Id"), Type: FieldID}, {Name: "name", Label: plain("Name"), Type: FieldText, Required: true}}}
}
func (fakePlace) New(*Env, string) (Form, error)    { return Form{"name": ""}, nil }
func (fakePlace) Check(*Env, Form) []FieldError     { return nil }
func (fakePlace) Slots(*Env, Form) []Slot           { return nil }
func (fakePlace) Used(*Env) (map[int64]bool, error) { return map[int64]bool{}, nil }
func (k fakePlace) Contribute(env *Env, f Form, b *Build) error {
	id := f.Get("id")
	if k.withRows {
		dungeons, err := env.Table("dungeon_mst.json", "MHx05sXt")
		if err != nil {
			return err
		}
		missions, err := env.Table("mission_mst.json", "j28VNcUW")
		if err != nil {
			return err
		}
		d, ok := dungeons.Row("100660")
		m, ok2 := missions.Row("100660")
		if !ok || !ok2 {
			return errNoFreeID
		}
		d, m = d.Clone(), m.Clone()
		for _, set := range [][3]any{{d, "MHx05sXt", id}, {d, "bWsLFP96", f.Get("name")}, {m, "j28VNcUW", id}, {m, "MHx05sXt", id},
			{m, "0iAIR2LP", f.Get("name") + " Lv. 1"}, {m, "A8DEK5ob", "5"}} {
			if err := set[0].(overlay.Row).Set(set[1].(string), set[2].(string)); err != nil {
				return err
			}
		}
		b.UpsertRow("dungeon_mst.json", "MHx05sXt", d)
		b.UpsertRow("mission_mst.json", "j28VNcUW", m)
	}
	b.ClientDungeon(id)
	b.ClientMission(id)
	return nil
}

// TestClientPlacesWorkshopFile (extension X20) checks that the workshop regenerates
// server/client_places.json entirely from all its contents (published and pending), removes it
// when none feeds it and does not rewrite an identical file; the warning of the preview.
func TestClientPlacesWorkshopFile(t *testing.T) {
	f := newFixture(t, tokenKind{}, fakePlace{})
	a, err := f.s.Create(ctx, f.actor, "lieu", Form{"id": "979980", "name": "First"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.s.Create(ctx, f.actor, "lieu", Form{"id": "979970", "name": "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = $1;", a.ID); err != nil {
		t.Fatal(err)
	}
	drafts, _ := f.s.List(ctx)
	changes, err := f.s.changes(f.s.env(ctx), drafts, map[int64]bool{b.ID: true})
	if err != nil || len(changes) != 1 || changes[0].Path != overlay.PathClientPlaces || changes[0].Delete {
		t.Fatalf("changes: %+v %v", changes, err)
	}
	want := "{\n  \"format\": 1,\n  \"dungeons\": [\n    \"979970\",\n    \"979980\"\n  ],\n  \"missions\": [\n    \"979970\",\n    \"979980\"\n  ]\n}\n"
	if string(changes[0].Content) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", changes[0].Content, want)
	}
	writeFile(t, filepath.Join(f.root, filepath.FromSlash(overlay.PathClientPlaces)), changes[0].Content)
	if changes, err = f.s.changes(f.s.env(ctx), drafts, map[int64]bool{b.ID: true}); err != nil || len(changes) != 0 {
		t.Fatalf("identical file: %+v %v", changes, err)
	}
	// Batch AT7b: without workshop content that provides them, the places of the file are kept as
	// they are (a file imported by hand); it is neither rewritten nor removed.
	f.s.kinds = []Kind{tokenKind{}}
	changes, kept, err := f.s.changesKept(f.s.env(ctx), nil, nil)
	if err != nil || len(changes) != 0 || !slices.Equal(kept.Dungeons, []string{"979970", "979980"}) {
		t.Fatalf("without content: %+v %+v %v", changes, kept, err)
	}

	// The warning: only when a place table changes.
	p := &Plan{Tables: []TableDownload{{ID: "F_ITEM_MST", Bytes: 900_000}}}
	if !p.PlacesWarning().IsZero() {
		t.Fatal("warning without the places table")
	}
	p.Tables = append(p.Tables, TableDownload{ID: "F_MISSION_MST", Bytes: 3_467_000, Place: true},
		TableDownload{ID: "F_DUNGEON_MST", Bytes: 731_352, Place: true})
	if w := en(p.PlacesWarning()); !strings.Contains(w, "about 4.2 MB") || !strings.Contains(w, "in batches, rarely") || p.TablesBytes() != 5_098_352 {
		t.Fatalf("warning: %q, %d", w, p.TablesBytes())
	}
}

// TestClientPlacesPublishLikeBoot (extension X20, batch AT6): on the oracle data, a new dungeon
// and its mission (test kind) published by the workshop: the publication writes the server rows
// and server/client_places.json in one go, its preview names the two client tables that change,
// their weight and the warning; the ids taken on the client side are read through
// forge.ClientTableKeys; a real startup publishes F_DUNGEON_MST and F_MISSION_MST.
func TestClientPlacesPublishLikeBoot(t *testing.T) {
	o := newOracleWorkshop(t, nil)
	o.s.kinds = []Kind{fakePlace{withRows: true}}
	s := o.s
	env := s.env(ctx)
	if keys := env.clientTableKeys("mission_mst.json"); !keys["100660"] || keys["979980"] || len(keys) != 3433 {
		t.Fatalf("client missions: %d", len(keys))
	}
	if keys := env.clientTableKeys("dungeon_mst.json"); !keys["100660"] || len(keys) != 1532 {
		t.Fatalf("client dungeons: %d", len(keys))
	}
	dr, err := s.Create(ctx, o.actor, "lieu", Form{"id": "979980", "name": "Atelier Dungeon"})
	if err != nil {
		t.Fatal(err)
	}
	if j, err := s.Judge(ctx, dr); err != nil || j.Status != VerdictReady {
		t.Fatalf("judgement: %+v %v", j, err)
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
	if !slices.Equal(paths, []string{overlay.PathClientPlaces, "server/mst/dungeon_mst.json", "server/mst/mission_mst.json"}) {
		t.Fatalf("changes: %v", paths)
	}
	var ids []string
	for _, tb := range plan.Tables {
		ids = append(ids, tb.ID)
		if !tb.Place || !tb.NewlyPublished || tb.RowsAdded != 1 || tb.Bytes < 500_000 {
			t.Errorf("%+v", tb)
		}
	}
	if !slices.Equal(ids, []string{"F_DUNGEON_MST", "F_MISSION_MST"}) || !strings.Contains(en(plan.PlacesWarning()), "MB") {
		t.Fatalf("tables: %v; %q", ids, plan.PlacesWarning())
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}
	b, present, err := o.ov.ReadFile(overlay.PathClientPlaces)
	if err != nil || !present || !strings.Contains(string(b), `"979980"`) {
		t.Fatalf("client_places.json: %s %v", b, err)
	}

	// The startup.
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
	})
	c := cache.New()
	if err := c.Setup(o.cf.Server(), cache.Options{BaseDir: o.dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	forge.FinishMstLoads()
	st := forge.GetClientPlacesStatus()
	if !st.Applied || len(st.Tables) != 2 || st.Tables[0].Version != plan.Tables[0].After || st.Tables[1].Version != plan.Tables[1].After {
		t.Fatalf("startup: %+v; preview %+v", st, plan.Tables)
	}
	found := false
	for _, m := range c.MissionMst() {
		found = found || strconv.Itoa(int(int32(m.ID))) == "979980" && int32(m.EnergyUse) == 5
	}
	if !found {
		t.Fatal("979980 missing from the cache's mission_mst")
	}
	var file struct {
		Dungeons []string `json:"dungeons"`
	}
	if json.Unmarshal(b, &file) != nil || !slices.Equal(file.Dungeons, []string{"979980"}) {
		t.Fatalf("file: %s", b)
	}
}
