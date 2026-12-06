package missions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

// TestFightEditorWorkshop (batch AT7b) checks that, on a real startup of the oracle data, a
// workshop mission (area, dungeon and mission in draft, not yet in mission_mst) opens in
// the wave editor in workshop mode: start "the draft's fight" (the copy of the one of the
// template 100660, weights brought down), the draft's name and energy; "Validate as a dry
// run" validates the fight against the draft's mission; a loader rejection goes on its
// field; "Save to draft" keeps it in the draft (nothing is written to the overlay) and
// returns to the mission page; start again from the template. A game mission keeps the
// previous editor.
func TestFightEditorWorkshop(t *testing.T) {
	dir, f := bootLayout(t, nil)
	c := bootGame(t, dir, f, true)
	d := testDB(t)
	now := func() time.Time { return testNow }
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, auth: auth, db: d, root: filepath.Join(dir, "balance"), pw: gen}
	e.cat = catalog.Build(catalog.Sources{Areas: c.AreaMst(), Dungeons: c.DungeonMst(), Missions: c.MissionMst(), Units: c.UnitMst()})
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now})
	at := workshop.New(workshop.Config{DB: d, Overlay: e.svc, GameRoots: []string{filepath.Join(dir, "game_content")}, Log: quiet, Now: now})
	mod := Module(Config{Engine: eng, Service: e.svc, Catalog: func() *catalog.Snapshot { return e.cat }, Log: quiet, Now: now,
		Workshop: func() *workshop.Service { return at }})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(srv)
	t.Cleanup(e.srv.Close)
	be := &bootEnv{env: e, dir: dir, cfg: f, archives: true}

	actor := workshop.Actor{ID: 1, Login: "admin"}
	if _, err := at.Create(ctx, actor, "zone", workshop.Form{"id": "197000", "template": "100001", "name": "Workshop Zone",
		"plate": "sp_quest_banner_legacy1.png", "order": "50000", "parent": "0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := at.Create(ctx, actor, "dungeon", workshop.Form{"id": "970000", "template": "100660", "zone": "197000", "name": "Workshop Dungeon",
		"banner": "sp_quest_banner_teles_2.png", "background": "dungeon_battle_100800.jpg"}); err != nil {
		t.Fatal(err)
	}
	form, err := at.NewFormWith(ctx, "mission", "100660", workshop.Form{"dungeon": "970000"})
	if err != nil {
		t.Fatal(err)
	}
	form["name"], form["energy"] = "Workshop Lv. 1", "5"
	m, err := at.Create(ctx, actor, "mission", form)
	if err != nil {
		t.Fatal(err)
	}

	b := e.owner()
	page := editorPath + "?mission=970000"
	r := b.get(page)
	checkPage(t, "editor (workshop)", r, 200, "workshop content", `href="/workshop/`+strconv.FormatInt(m.ID, 10)+`"`,
		"Start: the draft&#39;s battle (the archive battle of mission 100660)", "The draft's battle (workshop)",
		"Save in the draft", `name="revision" value="`+strconv.FormatInt(m.Revision, 10)+`"`)
	v := formValues(t, r.body, "editor")
	if v.Get("name") != "Workshop Lv. 1" || v.Get("energy") != "5" || v.Get("v1-e1-hp") == "" {
		t.Fatalf("form: name %q, energy %q", v.Get("name"), v.Get("energy"))
	}
	checkPage(t, "dry-run validation", b.submit(v, "check"), 200, "The loader of handmade battles would take this battle for mission 970000")
	bad := cloneValues(v)
	bad.Set("v1-e1-unit", "999999999")
	if r := b.submit(bad, "check"); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown unit: %d", r.code)
	}
	v.Set("v1-e1-hp", "777777")
	r = b.submit(v, "save")
	if r.code != http.StatusSeeOther || r.loc != "/workshop/"+strconv.FormatInt(m.ID, 10)+"?done=battle#combat" {
		t.Fatalf("save: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	noFight(t, be, 970000, "saved in the draft")
	got, err := at.Get(ctx, m.ID)
	if err != nil || got.Revision != m.Revision+1 || !strings.Contains(got.Form.Get("battle"), `"hp":777777`) {
		t.Fatalf("draft: %v %s", err, got.Form.Get("battle"))
	}
	// A stale revision: nothing is saved.
	if r := b.submit(v, "save"); r.code != http.StatusConflict {
		t.Fatalf("stale revision: %d", r.code)
	}
	// Start again from the template.
	checkPage(t, "start again from the template", b.get(page+"&start=archive"), 200, "Start: the archive battle of mission 100660 (the template)")
	// The Hand-built fights page: the fight of a workshop mission (written here as by a
	// publication) can be neither replaced nor removed; the page points to the workshop.
	fight := filepath.Join(e.root, "server", "missions", "970000.json")
	if err := os.MkdirAll(filepath.Dir(fight), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fight, []byte(got.Form.Get("battle")), 0o644); err != nil {
		t.Fatal(err)
	}
	draft := `href="/workshop/` + strconv.FormatInt(m.ID, 10) + `"`
	list := b.get("/missions/battles")
	checkPage(t, "handmade battles", list, 200, draft, "workshop content: its battle is composed in its draft")
	if strings.Contains(list.body, `<input type="hidden" name="mission" value="970000">`) ||
		strings.Contains(list.body, `href="/missions/battles?mission=970000#upload"`) {
		t.Fatal("the list offers to replace or remove the workshop battle")
	}
	checkPage(t, "form", b.get("/missions/battles?mission=970000"), 200, "is workshop content: its battle is composed in its draft (wave editor in workshop mode)", draft)
	r = b.upload("/missions/battles", "/missions/battles", map[string]string{"mission": "970000", "text": got.Form.Get("battle"), "op": "save",
		"prepared": "970000"}, nil)
	if r.code != http.StatusConflict || !strings.Contains(r.body, "It is neither uploaded nor removed here") {
		t.Fatalf("upload: %d", r.code)
	}
	r = b.post("/missions/battles", "/missions/battles/remove", url.Values{"mission": {"970000"}})
	if r.code != http.StatusConflict || !strings.Contains(r.body, "Open the mission in the workshop") {
		t.Fatalf("removal: %d", r.code)
	}
	if _, err := os.Stat(fight); err != nil {
		t.Fatalf("the battle was removed: %v", err)
	}

	// A game mission: the previous editor.
	r = b.get(editorPath + "?mission=100660")
	if strings.Contains(r.body, "workshop content") || !strings.Contains(r.body, "Write") {
		t.Fatalf("game mission in workshop mode: %d", r.code)
	}
}
