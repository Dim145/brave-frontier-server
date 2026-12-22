package summon

// Defects found by the review of the admin redesign.

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	img "image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/overlay"
)

// oncePlan returns the address of a replacement of one week.
func oncePlan(t *testing.T, b *browser) string {
	t.Helper()
	m := regexp.MustCompile(`href="/rotation\?gate=3000&amp;week=([0-9-]+)#edit"`).FindStringSubmatch(b.get("/rotation").body)
	if m == nil {
		t.Fatal("no week of gate 3000")
	}
	return "/rotation/plan?change=replace&once=1&gate=3000&with=2000&week=" + m[1]
}

// TestPlanOnceRestart: the return of a gate of one week restarts the server only on behalf of an
// account that may restart it, its password entered again.
func TestPlanOnceRestart(t *testing.T) {
	restart = func() error { return nil }
	t.Cleanup(func() { restart = nil })
	planned := func(e *env) []overlay.ScheduledChange {
		pending, _, err := e.svc.ScheduledChanges(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return pending
	}

	e := newEnv(t)
	e.owner()
	editor := e.as("writer", adminauth.RoleEditor)
	ask := oncePlan(t, editor)
	page := editor.get(ask)
	checkPage(t, "plan of an editor", page, "without a restart: ask an owner to restart the server that day")
	if r := editor.post(ask, "/rotation/plan", hidden(page.body)); r.code != http.StatusSeeOther {
		t.Fatalf("editor: %d\n%s", r.code, r.body)
	}
	if got := planned(e); len(got) != 1 || got[0].Restart {
		t.Errorf("an editor plans a restart: %+v", got)
	}

	e = newEnv(t)
	owner := e.owner()
	ask = oncePlan(t, owner)
	page = owner.get(ask)
	checkPage(t, "plan of an owner", page, "the server restarts by itself that day")
	if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = 0;"); err != nil {
		t.Fatal(err)
	}
	if r := owner.post(ask, "/rotation/plan", hidden(page.body)); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Errorf("owner without the password: %d %s", r.code, r.loc)
	}
	if len(planned(e)) != 0 || e.read(overlay.PathRotation) != "" {
		t.Error("written without the password")
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = $1;", int64(1_800_000_000)); err != nil {
		t.Fatal(err)
	}
	if r := owner.post(ask, "/rotation/plan", hidden(owner.get(ask).body)); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/rotation?") {
		t.Fatalf("owner: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got := planned(e); len(got) != 1 || !got[0].Restart {
		t.Errorf("return planned by an owner: %+v", got)
	}
}

// TestUploadHugeImage: the size declared by an image is checked before its pixels are decoded.
func TestUploadHugeImage(t *testing.T) {
	saveImage = func(string, []byte) error { t.Error("stored"); return nil }
	t.Cleanup(func() { saveImage = nil })
	b := newEnv(t).owner()
	var pic bytes.Buffer
	_ = png.Encode(&pic, img.NewNRGBA(img.Rect(0, 0, 1, 1)))
	data := pic.Bytes() // signature (8), then the header: length (4), "IHDR", width, height, 5 bytes, CRC
	binary.BigEndian.PutUint32(data[16:], 30000)
	binary.BigEndian.PutUint32(data[20:], 400)
	binary.BigEndian.PutUint32(data[29:], crc32.ChecksumIEEE(data[12:29]))
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("csrf", b.csrf("/gates/tiles"))
	_ = w.WriteField("name", "winter")
	part, _ := w.CreateFormFile("file", "x.png")
	_, _ = part.Write(data)
	_ = w.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+"/gates/images", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if r := b.send(req); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "30000 × 400") {
		t.Errorf("huge image: %d, decoded before its size is checked", r.code)
	}
}

// TestTileRemovedAfterCheck: a tile ticked to be removed stays so on the page shown again.
func TestTileRemovedAfterCheck(t *testing.T) {
	withImage(t, map[string]string{"mst/gacha_category_mst.json": strings.Replace(image["mst/gacha_category_mst.json"], "]}",
		`,{"vx9uyQVQ":"7","In7lGGLn":"t1.png","2r4EoNt4":3,"3rCmq58M":"1000","qA7M9EjP":0,"SzV0Nps7":2147483647}]}`, 1)})
	e := newEnv(t)
	b := e.owner()
	form := func(op string) url.Values {
		return url.Values{"op": {op}, "tile_id": {"1", "3", "7"}, "tile_image": {"t1.png", "t3.png", "t1.png"}, "tile_gates": {"2000", "1000", "1000"},
			"tile_order": {"1", "2", "3"}, "removed": {"7"}}
	}
	for _, op := range []string{"check", "down:1"} {
		checkPage(t, op, b.post("/gates/tiles", "/gates/tiles", form(op)), `name="tile_id" value="7"`, `name="removed" value="7" checked`)
	}
	if r := b.post("/gates/tiles", "/gates/tiles", form("save")); r.code != http.StatusSeeOther || !strings.HasSuffix(r.loc, "done=saved") {
		t.Fatalf("save: %d %s\n%s", r.code, r.loc, r.body)
	}
	if strings.Contains(b.get("/gates/tiles").body, `name="tile_id" value="7"`) {
		t.Error("the tile is still there")
	}
}

// TestLeadingZeros: "04100" is gate 4100, which has a row already.
func TestLeadingZeros(t *testing.T) {
	withArchive(t)
	withImage(t, map[string]string{"mst/gacha_mst.json": strings.Replace(image["mst/gacha_mst.json"], "]}", ","+gachaRow("4100", "Alone", "5", "0")+"]}", 1)})
	e := newEnv(t)
	b := e.owner()
	f := poolForm("save", []string{"10"}, []string{"1"})
	f.Set("template", "2000")
	f.Set("id", "04100")
	if r := b.post("/gates/new", "/gates/new", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "already has a") {
		t.Errorf("gate 04100: %d %s\n%s", r.code, r.loc, e.read(overlay.PathGachaMst))
	}
}

// TestPoolBounded: a form with more units than a pool can hold is refused, not walked through.
func TestPoolBounded(t *testing.T) {
	b := newEnv(t).owner()
	f := guided("find", "units", strings.Repeat("x,", maxPool+1))
	r := b.post("/gates/2000", "/gates/2000/pool", f)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "5,000 units at most") {
		t.Errorf("%d", r.code)
	}
}

// TestImportPriority: an import that only changes the priority of a gate can be applied.
func TestImportPriority(t *testing.T) {
	withArchive(t)
	b := newEnv(t).owner()
	text := b.get("/gates/2000/export").body
	changed := strings.Replace(text, `"priority": 2`, `"priority": 9`, 1)
	if changed == text {
		t.Fatalf("no priority in the export:\n%s", text)
	}
	r := b.upload("/gates/import", "/gates/import", map[string]string{"text": changed})
	checkPage(t, "priority", r, "1 changed", "its settings change", "Apply the import")
}
