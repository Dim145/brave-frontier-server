package missions

// Hand-built fights and mission rewards, on a real startup (cache, unit and mission
// archives, forge) of the oracle data, with an overlay of its own: the verdict shown is
// the server loaders'. Without the data, the tests are skipped.

import (
	"bytes"
	"context"
	"mime/multipart"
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
	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/catalog"
	"bfserver/internal/config"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// bootLayout returns the oracle layout (mst, archive, system, game_content) with its own
// ./balance overlay, with the files files placed before startup.
func bootLayout(t *testing.T, files map[string]string) (string, *config.File) {
	t.Helper()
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
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	for p, text := range files {
		full := filepath.Join(dir, "balance", filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return dir, f
}

// bootGame performs the real game startup on dir (cache and forge; with archives, the unit
// and mission archives), in the order of cmd/bfserver; the cache becomes the running one.
func bootGame(t *testing.T, dir string, f *config.File, archives bool) *cache.ServerCache {
	t.Helper()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
	})
	c := cache.New()
	if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	if archives {
		opts := archive.Options{BaseDir: dir, Forge: forge.ArchiveHooks(), Log: quiet}
		archive.UnitArchiverInstance().Setup(f.Server(), opts)
		mctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		archive.MissionArchiverInstance().Setup(mctx, f.Server(), c, opts)
	}
	forge.FinishMstLoads()
	return c
}

// bootEnv is the admin on a real startup, which can restart (reboot).
type bootEnv struct {
	*env
	dir      string
	cfg      *config.File
	archives bool
}

// reboot restarts the server on the same overlay (new cache, forge reloaded).
func (e *bootEnv) reboot() *cache.ServerCache {
	e.t.Helper()
	return bootGame(e.t, e.dir, e.cfg, e.archives)
}

// newBootEnv returns the admin with the module on a real startup (mission archives
// included); the game state is the server's (catalog.ServerMissionLive).
func newBootEnv(t *testing.T, files map[string]string) *bootEnv {
	t.Helper()
	return newBootEnvWith(t, files, true)
}

func newBootEnvWith(t *testing.T, files map[string]string, archives bool) *bootEnv {
	t.Helper()
	dir, f := bootLayout(t, files)
	c := bootGame(t, dir, f, archives)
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
	mod := Module(Config{Engine: eng, Service: e.svc, Catalog: func() *catalog.Snapshot { return e.cat }, Log: quiet, Now: now})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(srv)
	t.Cleanup(e.srv.Close)
	return &bootEnv{env: e, dir: dir, cfg: f, archives: archives}
}

// upload sends a multipart form (CSRF token of the page from), with an optional file in
// the field "file".
func (b *browser) upload(from, path string, fields map[string]string, file []byte) resp {
	b.e.t.Helper()
	m := csrfRe.FindStringSubmatch(b.get(from).body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("csrf", m[1])
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if file != nil {
		fw, _ := mw.CreateFormFile("file", "combat.json")
		_, _ = fw.Write(file)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

func (e *env) file(p string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(e.root, filepath.FromSlash(p)))
	return string(b), err == nil
}

// replaceable returns a mission whose archive fight passes the hand-built fight loader as
// is, and its fight.
func replaceable(t *testing.T, c *cache.ServerCache) (packets.MissionRecord, int32) {
	t.Helper()
	a := archive.MissionArchiverInstance()
	seen := 0
	for _, m := range c.MissionMst() {
		id := int32(m.ID)
		if id <= 10 {
			continue
		}
		rec, ok := a.ArchivedMission(uint32(id))
		if !ok {
			continue
		}
		if a.ValidateMissionOverlay(strconv.Itoa(int(id))+".json", packets.Marshal(&rec)) == "" {
			return rec, id
		}
		if seen++; seen > 400 {
			break
		}
	}
	t.Skip("no mission of the archive passes the loader of handmade battles")
	return packets.MissionRecord{}, 0
}

// TestHandmadeFights tests a hand-built fight end to end: export of the archive fight,
// loader rejection without writing, dry-run validation, write, hot reload by the game
// (detail page and tree), export, replacement, conflict, removal.
func TestHandmadeFights(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	c := cache.Instance()
	rec, id := replaceable(t, c)
	sid := strconv.Itoa(int(id))
	path := "server/missions/" + sid + ".json"
	page := "/missions/battles"

	checkPage(t, "empty list", b.get(page), 200, "No handmade battle", "Upload a battle", "Validate as a dry run")
	checkPage(t, "record without a handmade battle", b.get("/missions/"+sid), 200, "Handmade battle", "The game serves the archive's battle.",
		"/missions/battles?mission="+sid, "source=archive")

	// The export of the archive fight is the template: it reads back as a hand-built fight.
	model := b.get("/missions/battles/export?mission=" + sid + "&source=archive")
	if model.code != 200 || !overlay.ParseFight([]byte(model.body)).Readable {
		t.Fatalf("export of the archive: %d\n%.300s", model.code, model.body)
	}
	if r := b.get("/missions/battles/export?mission=" + sid); r.code != http.StatusNotFound {
		t.Errorf("export without a handmade battle: %d", r.code)
	}

	// The loader's rejections: nothing is written, its message is shown.
	wrongEnergy := rec
	wrongEnergy.EnergyCost++
	reserved := rec
	reserved.ID = 10
	for _, c := range []struct {
		name    string
		mission string
		data    []byte
		want    string
	}{
		{"broken JSON", sid, []byte(`{"id": ` + sid + `}`), "does not parse"},
		{"energy", sid, packets.Marshal(&wrongEnergy), "mission_mst energy_use is"},
		{"id of the file", "999999999", packets.Marshal(&rec), "but the file is named 999999999.json"},
		{"reserved mission", "", packets.Marshal(&reserved), "cannot be replaced"},
	} {
		r := b.upload(page, page, map[string]string{"mission": c.mission, "op": "save", "prepared": c.mission}, c.data)
		checkPage(t, c.name, r, 422, "Nothing was written", "The server would reject this battle", c.want)
	}
	checkPage(t, "without content", b.upload(page, page, map[string]string{"mission": sid, "op": "check"}, nil), 422, "Choose a file")
	checkPage(t, "without a mission", b.upload(page, page, map[string]string{"op": "check", "text": "[]"}, nil), 422, "Give the id of the mission")
	if _, ok := e.file(path); ok {
		t.Fatal("a rejected battle was written")
	}
	if entries, _ := os.ReadDir(filepath.Join(e.root, "server", "missions")); len(entries) != 0 {
		t.Fatalf("server/missions is not empty after the rejections: %d file(s)", len(entries))
	}

	// Dry-run validation, then "Write" without preparation: the preview, no write.
	hand := rec
	hand.Name = "Hand-built W6"
	data := packets.Marshal(&hand)
	checkPage(t, "dry-run validation", b.upload(page, page, map[string]string{"op": "check"}, data), 200,
		"The server would take this change", "replaces the archive's", "Applied live", `name="prepared" value="`+sid+`"`, "Hand-built W6")
	checkPage(t, "write without preparation", b.upload(page, page, map[string]string{"mission": sid, "op": "save", "text": string(data)}, nil), 200,
		"The server would take this change")
	if _, ok := e.file(path); ok {
		t.Fatal("written without preparation")
	}
	// A viewer does not upload.
	viewer := e.viewer()
	checkPage(t, "list, viewer", viewer.get(page), 200, "No handmade battle")
	if strings.Contains(viewer.get(page).body, `name="file"`) {
		t.Error("the viewer sees the upload form")
	}
	if r := viewer.upload(page, page, map[string]string{"mission": sid, "op": "save", "prepared": sid}, data); r.code != http.StatusForbidden {
		t.Errorf("upload by a viewer: %d", r.code)
	}

	// Write: the file is the one sent, a version is kept.
	r := b.upload(page, page, map[string]string{"mission": sid, "op": "save", "prepared": sid, "base": ""}, data)
	if r.code != http.StatusSeeOther || r.loc != "/missions/battles?done=battle" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	if got, ok := e.file(path); !ok || got != string(data) {
		t.Fatalf("file written: %v %.200s", ok, got)
	}
	if vs, err := e.svc.Versions(ctx, path, 10); err != nil || len(vs) != 1 {
		t.Fatalf("versions: %v %d", err, len(vs))
	}
	// The game reloads the folder (2 s at most between two looks): the fight is served.
	deadline := time.Now().Add(8 * time.Second)
	for !archive.MissionArchiverInstance().OverlayServes(uint32(id)) {
		if time.Now().After(deadline) {
			t.Fatal("the handmade battle is not served after 8 s")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if served, ok := archive.MissionArchiverInstance().Lookup(uint32(id)); !ok || served.Name != "Hand-built W6" {
		t.Fatalf("battle served: %v %q", ok, served.Name)
	}
	checkPage(t, "list", b.get(page+"?done=battle"), 200, "Battles in place (1)", "Battle written to the overlay", "Served at MissionStart", "/missions/"+sid)
	checkPage(t, "record, handmade battle", b.get("/missions/"+sid), 200, "handmade battle", "Battle served (handmade)", "Served at MissionStart",
		"Remove the handmade battle", "Export the handmade battle")
	checkPage(t, "area, handmade battle", b.get("/missions?zone="+strconv.Itoa(int(mustMission(t, e, id).Area))), 200, "handmade battle", "handmade battle(s)")
	if got := b.get("/missions/battles/export?mission=" + sid); got.code != 200 || got.body != string(data) {
		t.Fatalf("export of the handmade battle: %d", got.code)
	}

	// The form opened on the mission carries the fight in place and its fingerprint.
	open := b.get(page + "?mission=" + sid)
	checkPage(t, "prefilled form", open, 200, "replaces the handmade battle in place", `name="prepared" value="`+sid+`"`, overlay.SHA(data))
	// Conflict: the file has changed since the form was opened.
	hand.Name = "Hand-built W6 bis"
	data2 := packets.Marshal(&hand)
	r = b.upload(page, page, map[string]string{"mission": sid, "op": "save", "prepared": sid, "base": strings.Repeat("0", 64)}, data2)
	checkPage(t, "conflict", r, 409, "Conflict")
	r = b.upload(page, page, map[string]string{"mission": sid, "op": "save", "prepared": sid, "base": overlay.SHA(data)}, data2)
	if r.code != http.StatusSeeOther {
		t.Fatalf("replacement: %d\n%s", r.code, main(r.body))
	}

	// Removal: conflict on a stale fingerprint, then the file disappears.
	if r := b.post(page, "/missions/battles/remove", url.Values{"mission": {sid}, "base": {overlay.SHA(data)}}); r.code != http.StatusConflict {
		t.Errorf("removal on a stale digest: %d", r.code)
	}
	if r := viewer.post(page, "/missions/battles/remove", url.Values{"mission": {sid}, "base": {overlay.SHA(data2)}}); r.code != http.StatusForbidden {
		t.Errorf("removal by a viewer: %d", r.code)
	}
	r = b.post(page, "/missions/battles/remove", url.Values{"mission": {sid}, "base": {overlay.SHA(data2)}})
	if r.code != http.StatusSeeOther || r.loc != "/missions/battles?done=battle-removed" {
		t.Fatalf("removal: %d %s", r.code, r.loc)
	}
	if _, ok := e.file(path); ok {
		t.Fatal("the removed battle is still there")
	}
	checkPage(t, "list after removal", b.get(r.loc), 200, "No handmade battle", "Handmade battle removed")
	if vs, _ := e.svc.Versions(ctx, path, 10); len(vs) != 3 {
		t.Errorf("versions after removal: %d instead of 3", len(vs))
	}
}

func mustMission(t *testing.T, e *bootEnv, id int32) catalog.Mission {
	t.Helper()
	m, ok := e.cat.Mission(id)
	if !ok {
		t.Fatalf("mission %d missing from the catalog", id)
	}
	return m
}

// TestMissionRewards checks the rewards of a mission: forge rejection without writing
// (type the Presents box does not pay), dry-run validation, write as an override of
// mission_mst, "waiting for restart", back to the image (empty overlay).
func TestMissionRewards(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	var ms catalog.Mission
	for _, m := range e.cat.Missions() {
		if m.Land == 1 && m.Name != "" && m.ID > 10 {
			ms = m
			break
		}
	}
	sid := strconv.Itoa(int(ms.ID))
	page := "/missions/rewards/" + sid
	const table = "server/mst/mission_mst.json"
	image, err := e.svc.MissionRewards(ms.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkPage(t, "rewards", b.get(page), 200, ms.Name, "What the game pays now", "Types that the Presents box pays", "at startup")
	checkPage(t, "record, link", b.get("/missions/"+sid), 200, page, "Edit the rewards")
	if r := b.get("/missions/rewards/424242"); r.code != http.StatusNotFound {
		t.Errorf("unknown mission: %d", r.code)
	}

	// The forge's rejections, without writing.
	for _, c := range []struct{ first, repeat, want string }{
		{"99:1:1:0:0", "", "the present box cannot pay reward type 99"},
		{"8:0:0:0:0", "", "the amount must be at least 1"},
		{"daily:3,8:0:1:0:0", "", "daily:N may only open the repeat-clear list"},
		{"", "daily:500,3:0:10:0:0", "the daily cap must be a whole number from 1 to 100"},
		{"8:0:1:0:0,", "", "has an empty entry"},
	} {
		r := b.post(page, page, url.Values{"first": {c.first}, "repeated": {c.repeat}, "op": {"save"}})
		checkPage(t, "rejection "+c.want, r, 422, "Nothing was written", "The server would reject these rewards", c.want)
	}
	if _, ok := e.file(table); ok {
		t.Fatal("a rejected list was written")
	}

	// Dry-run validation: the effects, nothing written.
	form := url.Values{"first": {"8:0:1:0:0, 4:20000:3:0:0"}, "repeated": {"daily:3,3:0:5000:0:0"}, "op": {"check"}}
	checkPage(t, "dry-run validation", b.post(page, page, form), 200, "The server would take this change",
		"Applied at the next startup", "first clear: ", "→ 8:0:1:0:0,4:20000:3:0:0", "repeated clears: ", "1 × gems", "3 clear(s) paid per day")
	if _, ok := e.file(table); ok {
		t.Fatal("the dry-run validation wrote")
	}
	viewer := e.viewer()
	if r := viewer.post(page, page, form); r.code != http.StatusForbidden {
		t.Errorf("write by a viewer: %d", r.code)
	}

	// Write: a whole row in the override, taken by the forge; the game still serves the
	// image: waiting for restart.
	form.Set("op", "save")
	r := b.post(page, page, form)
	if r.code != http.StatusSeeOther || r.loc != page+"?done=rewards" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	if v := e.svc.VerdictNow(table); v.Status != overlay.VerdictOK {
		t.Fatalf("verdict of the written override: %+v", v)
	}
	next, err := e.svc.MissionRewards(ms.ID)
	if err != nil || next.First != "8:0:1:0:0,4:20000:3:0:0" || next.Repeat != "daily:3,3:0:5000:0:0" || !next.Overridden ||
		next.ImageFirst != image.First || next.ImageRepeat != image.Repeat {
		t.Fatalf("rewards read back: %+v %v", next, err)
	}
	checkPage(t, "after the write", b.get(r.loc), 200, "Rewards written", "pending restart", "Pending restart.",
		"At the next startup", "8:0:1:0:0,4:20000:3:0:0", "Restore the rewards of the image")
	checkPage(t, "pending record", b.get("/missions/"+sid), 200, "pending restart", "8:0:1:0:0,4:20000:3:0:0")
	// A conflict: the override has changed since the form was opened.
	stale := url.Values{"first": {"8:0:2:0:0"}, "repeated": {""}, "op": {"save"}, "base": {strings.Repeat("0", 64)}}
	checkPage(t, "conflict", b.post(page, page, stale), 409, "Conflict")

	// Another mission: its row is added, the first one stays.
	var other catalog.Mission
	for _, m := range e.cat.Missions() {
		if m.Land == 1 && m.Name != "" && m.ID > ms.ID {
			other = m
			break
		}
	}
	page2 := "/missions/rewards/" + strconv.Itoa(int(other.ID))
	if r := b.post(page2, page2, url.Values{"first": {"3:0:777:0:0"}, "repeated": {""}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("second mission: %d\n%s", r.code, main(r.body))
	}
	if again, _ := e.svc.MissionRewards(ms.ID); again.First != next.First || again.Repeat != next.Repeat {
		t.Fatalf("the first mission changed: %+v", again)
	}

	// Back to the image, mission by mission: the empty override is deleted.
	for _, p := range []string{page, page2} {
		if r := b.post(p, p, url.Values{"op": {"image"}}); r.code != http.StatusSeeOther {
			t.Fatalf("back to the image of %s: %d\n%s", p, r.code, main(r.body))
		}
	}
	if _, ok := e.file(table); ok {
		t.Fatal("the empty override was not deleted")
	}
	if back, _ := e.svc.MissionRewards(ms.ID); back.Changed() || back.Overridden {
		t.Fatalf("after the return to the image: %+v", back)
	}
	// The form's types are those the forge pays.
	for _, k := range rewardKinds {
		if why, bad := forge.RewardListError(strconv.Itoa(int(k.Code))+":1:1:0:0", false); bad {
			t.Errorf("type %d (%s) rejected by the forge: %s", k.Code, k.Label, why)
		}
	}
}
