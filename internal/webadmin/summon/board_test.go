package summon

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html"
	img "image"
	"image/png"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// withImage changes the files of the fixture for one test.
func withImage(t *testing.T, files map[string]string) {
	t.Helper()
	old := maps.Clone(image)
	maps.Copy(image, files)
	t.Cleanup(func() { image = old })
}

// TestBoard: the board answers for the owner and for a viewer, who is offered no change.
func TestBoard(t *testing.T) {
	e := newEnv(t)
	o, v := e.owner(), e.viewer()
	checkPage(t, "owner", o.get("/rotation"), "This week", "Next week", "Fire", "Water", "Swap this week", "/content/gacha/def.png", `aria-current="page"`)
	r := v.get("/rotation?gate=3000")
	checkPage(t, "viewer", r, "This week", "Fire", "not change it")
	if strings.Contains(r.body, "/rotation/plan") || strings.Contains(r.body, "Swap this week") {
		t.Error("a viewer is offered a change")
	}
	checkPage(t, "gate", o.get("/rotation?gate=3000#edit"), "Put another gate in its place", "Move it to another week", `<option value="4000">Water</option>`)
	for _, p := range []string{"/rotation?gate=abc", "/rotation?gate=99", "/rotation?week=nope", "/rotation?more=1", "/rotation/pool"} {
		if r := v.get(p); r.code != http.StatusOK {
			t.Errorf("%s: %d", p, r.code)
		}
	}
	if r := v.get("/rotation/plan?change=swap_gates&gate=3000&with=4000"); r.code != http.StatusForbidden {
		t.Errorf("a viewer prepares a change: %d", r.code)
	}
}

var hiddenRe = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)

func hidden(body string) url.Values {
	out := url.Values{}
	for _, m := range hiddenRe.FindAllStringSubmatch(body, -1) {
		if m[1] != "csrf" {
			out.Set(m[1], html.UnescapeString(m[2]))
		}
	}
	return out
}

// TestPlan: a change is read back, written, undone; a stale one and an impossible one are refused.
func TestPlan(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	ask := "/rotation/plan?change=swap_gates&gate=3000&with=4000"
	page := b.get(ask)
	checkPage(t, "plan", page, "Read this before you confirm", "the featured tiles are", "leaves the front that week", "The weeks that change")
	if e.read(overlay.PathRotation) != "" {
		t.Fatal("reading back wrote")
	}
	f := hidden(page.body)
	r := b.post(ask, "/rotation/plan", f)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/rotation?done=plan") {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got := e.read(overlay.PathRotation); strings.Index(got, "4000") > strings.Index(got, "3000") {
		t.Errorf("rotation:\n%s", got)
	}
	receipt := b.get(r.loc)
	checkPage(t, "receipt", receipt, "The rotation is changed", "/rotation/undo")
	if again := b.post(ask, "/rotation/plan", f); again.code != http.StatusConflict {
		t.Errorf("stale change: %d", again.code)
	}
	undo := url.Values{"token": {hidden(receipt.body).Get("token")}}
	if u := b.post("/rotation", "/rotation/undo", undo); u.code != http.StatusSeeOther || u.loc != "/rotation?done=undone" {
		t.Fatalf("undo: %d %s\n%s", u.code, u.loc, u.body)
	}
	if got := e.read(overlay.PathRotation); got != "" {
		t.Errorf("the overlay keeps the rotation:\n%s", got)
	}
	if u := b.post("/rotation", "/rotation/undo", undo); u.code != http.StatusGone {
		t.Errorf("second undo: %d", u.code)
	}
	if r := b.get("/rotation/plan?change=swap_gates&gate=3000&with=3000"); r.code != http.StatusUnprocessableEntity {
		t.Errorf("same gate: %d", r.code)
	}
	if r := b.get("/rotation/plan?change=image&gate=3000&image=none.png"); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "none.png") {
		t.Errorf("missing image: %d", r.code)
	}
}

// TestPlanOnce: a gate put in for one week plans the return of the rotation; undoing cancels it.
func TestPlanOnce(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	m := regexp.MustCompile(`href="/rotation\?gate=3000&amp;week=([0-9-]+)#edit"`).FindStringSubmatch(b.get("/rotation").body)
	if m == nil {
		t.Fatal("no week of gate 3000")
	}
	ask := "/rotation/plan?change=replace&once=1&gate=3000&with=2000&week=" + m[1]
	page := b.get(ask)
	checkPage(t, "plan", page, "goes back to what it is today", "The return on")
	r := b.post(ask, "/rotation/plan", hidden(page.body))
	if r.code != http.StatusSeeOther {
		t.Fatalf("write: %d\n%s", r.code, r.body)
	}
	count := func() int {
		pending, _, err := e.svc.ScheduledChanges(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(pending)
	}
	receipt := b.get(r.loc)
	checkPage(t, "receipt", receipt, "return is planned on")
	if !strings.Contains(e.read(overlay.PathRotation), "2000") || count() != 1 {
		t.Errorf("planned returns: %d\n%s", count(), e.read(overlay.PathRotation))
	}
	if u := b.post("/rotation", "/rotation/undo", url.Values{"token": {hidden(receipt.body).Get("token")}}); u.code != http.StatusSeeOther {
		t.Fatalf("undo: %d", u.code)
	}
	if count() != 0 {
		t.Error("the return stays planned after the undo")
	}
}

// TestPageBudget: the pages of the largest gates stay under 60 KiB compressed (docs/web.md).
func TestPageBudget(t *testing.T) {
	const units = 700 // the largest gate known has 624
	type pull struct {
		ID     int    `json:"unit_id"`
		Weight int    `json:"weight"`
		Name   string `json:"name"`
	}
	var pool []pull
	for i := range units {
		pool = append(pool, pull{100000 + i*37, 100 + i, fmt.Sprintf("Unit %x of the legends", i*7919)})
	}
	text, _ := json.Marshal(pool)
	withImage(t, map[string]string{"archive/gacha.json": strings.Replace(image["archive/gacha.json"], `[{"unit_id":10,"weight":50,"name":"A"},{"unit_id":20,"weight":50,"name":"B"}]`, string(text), 1)})
	b := newEnv(t).owner()
	for _, p := range []string{"/gates/2000", "/gates/2000/weights", "/gates/new?template=2000"} {
		r := b.get(p)
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d", p, r.code)
		}
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		_, _ = w.Write([]byte(r.body))
		_ = w.Close()
		t.Logf("%s: %d bytes compressed", p, buf.Len())
		if buf.Len() > 60<<10 {
			t.Errorf("%s: %d bytes compressed, more than 60 KiB", p, buf.Len())
		}
	}
	// Units without a picture: an icon and a name, never an empty box.
	if r := b.get("/gates/2000"); strings.Contains(r.body, `<img src=""`) {
		t.Error("empty picture")
	}
}

// TestJourney: a gate created step by step, with its place in the rotation, then removed.
func TestJourney(t *testing.T) {
	withArchive(t)
	e := newEnv(t)
	b := e.owner()
	page := b.get("/gates/new?template=2000")
	f := hidden(page.body)
	for k, v := range map[string]string{"op": "to:units", "id": "4010", "name": "Winter Gate", "gems": "3", "honor": "0", "priority": "2",
		"legend": "<center>[<color=255:255:0>Rare Summon</color>]", "detail": "old"} {
		f.Set(k, v)
	}
	bad := url.Values{}
	for k, v := range f {
		bad[k] = v
	}
	bad.Set("name", "")
	if r := b.post("/gates/new", "/gates/new", bad); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `id="name-err"`) {
		t.Errorf("no name: %d", r.code)
	}
	page = b.post("/gates/new", "/gates/new", f)
	checkPage(t, "units", page, `name="carry"`, `name="step" value="units"`, "Winter Gate")
	f = guided("to:when")
	h := hidden(page.body)
	f.Set("carry", h.Get("carry"))
	f.Set("step", "units")
	page = b.post("/gates/new", "/gates/new", f)
	checkPage(t, "when", page, "its first week starts on", `name="step" value="when"`)
	f = hidden(page.body)
	f.Set("place", "rotation")
	f.Set("op", "to:check")
	page = b.post("/gates/new", "/gates/new", f)
	checkPage(t, "check", page, "Winter Gate gives one of 2 units", "Players find it at the front for one week from", "Create the gate")
	if e.read(overlay.PathGachaMst) != "" {
		t.Fatal("written before the last step")
	}
	f = hidden(page.body)
	f.Set("op", "save")
	r := b.post("/gates/new", "/gates/new", f)
	if r.code != http.StatusSeeOther || r.loc != "/gates/4010/created" {
		t.Fatalf("create: %d %s\n%s", r.code, r.loc, r.body)
	}
	if !strings.Contains(e.read(overlay.PathGacha), "[<color=255:255:0>Winter Gate</color>]") {
		t.Errorf("the caption keeps the name of its model:\n%s", e.read(overlay.PathGacha))
	}
	created := b.get(r.loc)
	checkPage(t, "created", created, "Winter Gate is created", "And now?", "/rotation?gate=4010#edit", "/news/announce?category=event&amp;model=gate&amp;")
	r = b.post("/gates/4010/created", "/gates/4010", hidden(created.body))
	if r.code != http.StatusSeeOther || r.loc != "/gates?done=removed" {
		t.Fatalf("undo: %d %s\n%s", r.code, r.loc, r.body)
	}
	if strings.Contains(e.read(overlay.PathGacha)+e.read(overlay.PathGachaMst)+e.read(overlay.PathRotation), "4010") {
		t.Error("the removed gate stays somewhere")
	}
}

// TestTileOrder: the arrows change the draft only.
func TestTileOrder(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	f := url.Values{"op": {"down:1"}, "tile_id": {"1", "3"}, "tile_image": {"t1.png", "t3.png"}, "tile_gates": {"2000", "1000"}, "tile_order": {"1", "2"}}
	r := b.post("/gates/tiles", "/gates/tiles", f)
	checkPage(t, "moved", r, "The phone shows the new order")
	if strings.Index(r.body, `name="tile_id" value="3"`) > strings.Index(r.body, `name="tile_id" value="1"`) || e.read(overlay.PathGachaCategory) != "" {
		t.Error("the order did not change, or was written")
	}
}

func TestUploadImage(t *testing.T) {
	picture := func(w, h int) []byte {
		var buf bytes.Buffer
		_ = png.Encode(&buf, img.NewNRGBA(img.Rect(0, 0, w, h)))
		return buf.Bytes()
	}
	stored := map[string][]byte{}
	saveImage = func(name string, data []byte) error { stored[name] = data; return nil }
	t.Cleanup(func() { saveImage = nil })
	b := newEnv(t).owner()
	send := func(name string, data []byte) resp {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("csrf", b.csrf("/gates/tiles"))
		_ = w.WriteField("name", name)
		part, _ := w.CreateFormFile("file", "x.png")
		_, _ = part.Write(data)
		_ = w.Close()
		req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+"/gates/images", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		return b.send(req)
	}
	for _, x := range []struct {
		name string
		data []byte
		want string
	}{{"winter", picture(300, 200), "300 × 200"}, {"winter", []byte("no picture"), "Choose a PNG image"}, {"../up", picture(600, 150), "lower-case"},
		{"def", picture(600, 150), "already has this name"}} {
		if r := send(x.name, x.data); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, x.want) {
			t.Errorf("%s: %d, %q expected", x.name, r.code, x.want)
		}
	}
	if len(stored) != 0 {
		t.Errorf("stored: %d", len(stored))
	}
	if r := send("winter_festival", picture(600, 150)); r.code != http.StatusSeeOther || stored["winter_festival.png"] == nil {
		t.Errorf("upload: %d %d", r.code, len(stored))
	}
}

// TestTicketNoGate: a ticket that opens nothing is said, and is not offered as a present.
func TestTicketNoGate(t *testing.T) {
	withImage(t, map[string]string{"mst/summon_ticket_v2_mst.json": strings.Replace(image["mst/summon_ticket_v2_mst.json"], `"7Ffmi96v":"2000"`, `"7Ffmi96v":"77"`, 1)})
	r := newEnv(t).owner().get("/gates/tickets")
	checkPage(t, "tickets", r, "Opens nothing: gate #77 does not exist", "Choose its gate", "Nobody holds one")
	if strings.Contains(r.body, "ticket=1") {
		t.Error("a broken ticket is offered as a present")
	}
}

// TestImportWords: the dry run says what changes, and the page after it leads to the way back.
func TestImportWords(t *testing.T) {
	withArchive(t)
	e := newEnv(t)
	b := e.owner()
	text := b.get("/gates/2000/export").body
	r := b.upload("/gates/import", "/gates/import", map[string]string{"text": text})
	checkPage(t, "same", r, "1 already the same", "none removed", "This server already has everything")
	r = b.upload("/gates/import", "/gates/import", map[string]string{"text": strings.Replace(text, `"03UGMHxF": "5"`, `"03UGMHxF": "3"`, 1)})
	checkPage(t, "changed", r, "0 gates added, 1 changed, none removed", "its price goes from 5 gems to 3 gems", "Apply the import")
	r = b.post("/gates/import", "/gates/import/apply", url.Values{"token": {hidden(r.body).Get("token")}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/gates/import/done?") {
		t.Fatalf("apply: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "done", b.get(r.loc), "The import is written", "Rare", "/overlay/")
}

// TestFormAddresses: an address that only takes a form leads back to its page when it is opened
// (the link of a re-authentication, a page reloaded).
func TestFormAddresses(t *testing.T) {
	b := newEnv(t).owner()
	for path, to := range map[string]string{"/gates/import/apply": "/gates/import", "/gates/images": "/gates/tiles#upload", "/rotation/undo": "/rotation"} {
		if r := b.get(path); r.code != 303 || r.loc != to {
			t.Errorf("%s: %d %q", path, r.code, r.loc)
		}
	}
}
