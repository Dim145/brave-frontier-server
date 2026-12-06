package workshop

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func jpegOf(t *testing.T, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = c
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withPlacesTables adds the place tables (the Enhancement area 100001, the dungeon 100660 and
// its mission), their images and their music.
func withPlacesTables(t *testing.T, e *env) {
	t.Helper()
	dir := filepath.Dir(e.root)
	mst := func(name, wrapper string, rows ...map[string]string) {
		b, _ := json.Marshal(map[string]any{wrapper: rows})
		writeFile(t, filepath.Join(dir, "mst", name), b)
	}
	mst("area_mst.json", "3SG2wX0R", map[string]string{"sHMai2ZG": "0", "VjCY7rX4": "100001", "V84mzqoX": "Enhancement", "3v1qg7Uj": "1",
		"9C64Qwe0": "99", "XuJL4pc5": "4", "b5VveUd8": "area_sp.jpg", "H0UB8pqm": "sp_quest_banner_legacy1.png", "HSRhkf70": "0",
		"np4K1xtq": "", "N4XVE1uA": "0", "gq73WFmj": "", "qp37xTDh": ""})
	mst("dungeon_mst.json", "01pzrTCm", map[string]string{"MHx05sXt": "100660", "bWsLFP96": "Guardians of Lore", "9C64Qwe0": "99",
		"VjCY7rX4": "100001", "3hPeI1RV": "0", "XuJL4pc5": "1", "21VKZo0E": "sp_quest_banner_lithograph.png", "L8iA9M6c": "dungeon_battle_100800.jpg",
		"M2cv6dum": "", "SnNtTh51": "300", "M6C1aXfR": "300", "HSRhkf70": "0", "np4K1xtq": "", "sYsa10a3": "", "N4XVE1uA": "0,0",
		"0u1nvMeS": "99", "qp37xTDh": ""})
	mst("mission_mst.json", "oXeC1Ak9", map[string]string{"j28VNcUW": "100660", "0iAIR2LP": "Guardians of Lore Lv. 3", "9C64Qwe0": "99",
		"VjCY7rX4": "100001", "MHx05sXt": "100660", "XuJL4pc5": "1", "24biyLHp": "1", "69vnphig": "3", "A8DEK5ob": "25", "2hcq47Cg": "1.0",
		"d96tuT2E": "5200", "trA1wi9x": "1.0", "Rs7bCE3t": "0", "2s8NnYav": "1.0", "HTVh8a65": "0", "PKa13dH7": "1.0", "EI6HtL9A": "1.0",
		"32SaXjQx": "1.0", "SiYs27Cj": "", "S2ChOKo6": "", "wHN6nfh9": "0,0,0:0,0:0", "jeR2rN3V": "1", "Ke14gCAc": "0", "st0Ep96q": "0",
		"8f4NYKxb": "1:100800", "HSRhkf70": "0", "np4K1xtq": "", "sYsa10a3": "", "N4XVE1uA": "0,0", "L8iA9M6c": "",
		"3sRN9BPS": "bf015_map_wilds.mp3", "nDf28LtU": "bf006_btl_boss.mp3", "HeA4I2dN": "1", "1e6jxQzf": "0", "PYgkvcsy": "", "qp37xTDh": "Elgifs."})
	game := filepath.Join(dir, "game", "content")
	for _, name := range []string{"sp_quest_banner_legacy1.png", "sp_quest_banner_lithograph.png"} {
		writeFile(t, filepath.Join(game, "dungeon", name), pngOf(t, 640, 224, 4))
	}
	writeFile(t, filepath.Join(game, "dungeon", "dungeon_battle_100800.jpg"), jpegOf(t, 640, 440, 5))
	writeFile(t, filepath.Join(game, "sound", "bf015_map_wilds.mp3"), []byte("ID3"))
	writeFile(t, filepath.Join(game, "sound", "bf006_btl_boss.mp3"), []byte("ID3"))
}

// multipartFiles sends a multipart form with several files (field → bytes).
func (b *browser) multipartFiles(from, path string, fields url.Values, files map[string][]byte) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, vs := range fields {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	for name, data := range files {
		w, _ := mw.CreateFormFile(name, name+".bin")
		_, _ = w.Write(data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

// TestPlacesPages (batch AT7b) checks the sections of the three kinds; the new area and its
// uploaded plate; "New dungeon in this area" (its area set, the PNG banner and JPEG background
// uploaded, their dimensions required, the background served as JPEG); "New mission in this
// dungeon" (id in the dungeon's block, no battle field, the "Battle" section and the link to
// the wave editor); the "Publish" preview shows the places kept from a hand-imported file.
func TestPlacesPages(t *testing.T) {
	e := newEnv(t)
	withKindTables(t, e)
	withPlacesTables(t, e)
	b := e.owner()
	checkPage(t, "/workshop", b.get("/workshop"), "Vortex areas (0)", "Vortex dungeons (0)", "Vortex missions (0)",
		`href="/workshop/new?kind=zone"`, `href="/workshop/new?kind=dungeon"`, `href="/workshop/new?kind=mission"`)

	// The area.
	checkPage(t, "new area", b.get("/workshop/new?kind=zone"), `name="id" value="197000"`, `data-pick="zones:99"`,
		`name="plate" value="sp_quest_banner_legacy1.png"`, `name="plate_file" accept="image/png"`, "or upload a PNG")
	zone := url.Values{"workshop_kind": {"zone"}, "id": {"197000"}, "template": {"100001"}, "name": {"Atelier Zone"}, "plate": {"sp_quest_banner_legacy1.png"},
		"order": {"50000"}, "parent": {"0"}}
	r := b.multipartFiles("/workshop/new?kind=zone", "/workshop/new", zone, map[string][]byte{"plate_file": pngOf(t, 640, 200, 6)})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "640 × 224") || !strings.Contains(r.body, "Attach the files again") {
		t.Fatalf("banner too small: %d", r.code)
	}
	r = b.multipartFiles("/workshop/new?kind=zone", "/workshop/new", zone, map[string][]byte{"plate_file": pngOf(t, 640, 224, 6)})
	if r.code != http.StatusSeeOther || !strings.HasSuffix(r.loc, "?done=created-files") {
		t.Fatalf("area: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "area", b.get(r.loc), "Vortex area 197000", "Draft created with the uploaded files", `href="/workshop/new?kind=dungeon&amp;zone=197000"`,
		"New dungeon in this area", "Required dimensions", "640 × 224 pixels")

	// The dungeon.
	checkPage(t, "new dungeon", b.get("/workshop/new?kind=dungeon&zone=197000"), `name="id" value="970000"`, `name="zone" value="197000"`,
		`data-pick="dungeons:99"`, `name="background_file" accept="image/jpeg"`, "or upload a JPEG", `name="banner_file" accept="image/png"`)
	dun := url.Values{"workshop_kind": {"dungeon"}, "id": {"970000"}, "template": {"100660"}, "zone": {"197000"}, "name": {"Atelier Dungeon"},
		"description": {"A new dungeon."}, "banner": {"sp_quest_banner_lithograph.png"}, "background": {"dungeon_battle_100800.jpg"}, "days": {"sat,sun"}}
	r = b.multipartFiles("/workshop/new?kind=dungeon", "/workshop/new", dun,
		map[string][]byte{"banner_file": pngOf(t, 640, 224, 7), "background_file": jpegOf(t, 640, 440, 8)})
	if r.code != http.StatusSeeOther {
		t.Fatalf("dungeon: %d\n%s", r.code, r.body)
	}
	dunPage := b.get(r.loc)
	checkPage(t, "dungeon", dunPage, "Vortex dungeon 970000", `href="/workshop/new?kind=mission&amp;dungeon=970000"`,
		"New mission in this dungeon", "640 × 440 pixels", `accept="image/jpeg"`, "content/dungeon/dungeon_battle_workshop_970000_")
	id := strings.TrimPrefix(strings.Split(r.loc, "?")[0], "/workshop/")
	if f := b.get("/workshop/" + id + "/file/background-" + extractName(dunPage.body, "dungeon_battle_workshop_970000_", ".jpg")); f.code != http.StatusOK ||
		f.h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("served background: %d %s", f.code, f.h.Get("Content-Type"))
	}

	// A hand-imported client_places.json: its places are kept and shown.
	writeFile(t, filepath.Join(e.root, "server", "client_places.json"), []byte(`{"format": 1, "dungeons": ["979980"], "missions": ["979991"]}`))
	checkPage(t, "publier", b.get("/workshop/publish"), "Places kept from outside", `<span class="mono">979980</span>`,
		`<span class="mono">979991</span>`)

	// The mission.
	newMission := b.get("/workshop/new?kind=mission&dungeon=970000")
	checkPage(t, "new mission", newMission, `name="id" value="970000"`, `name="dungeon" value="970000"`, `name="template" value="100660"`,
		`data-pick="missions"`, `<select class="select" id="f-continue" name="continue" required`)
	if strings.Contains(newMission.body, `id="f-battle"`) {
		t.Fatal("the hidden battle field is rendered")
	}
	mis := url.Values{"workshop_kind": {"mission"}, "id": {"970000"}, "template": {"100660"}, "dungeon": {"970000"}, "name": {"Atelier Lv. 1"},
		"difficulty": {"1"}, "energy": {"5"}, "exp": {"5200"}, "zel": {"0"}, "karma": {"0"}, "continue": {"1"}, "rewards": {"8:0:1:0:0"},
		"prerequisite": {"0"}, "music": {"bf015_map_wilds.mp3"}, "boss_music": {"bf006_btl_boss.mp3"}}
	r = b.post("/workshop/new?kind=mission", "/workshop/new", mis)
	if r.code != http.StatusSeeOther {
		t.Fatalf("mission: %d\n%s", r.code, r.body)
	}
	checkPage(t, "mission", b.get(r.loc), "Vortex mission 970000", `id="title-battle"`, `href="/missions/battles/editor?mission=970000"`,
		"Edit in the wave editor", "The template mission 100660 has no battle")
}

// extractName returns the file name in body that starts with prefix and ends with suffix.
func extractName(body, prefix, suffix string) string {
	i := strings.Index(body, prefix)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], suffix)
	if j < 0 {
		return ""
	}
	return body[i : i+j+len(suffix)]
}
