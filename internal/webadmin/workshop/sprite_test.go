package workshop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

// spriteFig returns a 24 × 48 character on a 32 × 56 transparent background, as PNG.
func spriteFig(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 32, 56))
	for y := 4; y < 52; y++ {
		for x := 4; x < 28; x++ {
			img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestSpritePages (batch UN5) checks a unit's "From a sprite" mode: on the new form, the sprite,
// its settings, the template's hits and their ruler; creation with a sprite ("Generate and
// create the draft"); on the draft, the preview of the generated animations, which follows the
// tried settings without writing anything; a rejected setting on its field; a changed setting
// that redoes the animation; a reader sees without setting.
func TestSpritePages(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `<li class="at-way at-sprite" id="from-a-sprite">`, `name="sprite_image" accept="image/png"`,
		`id="f-sprite_size" name="sprite_size" value="" placeholder="auto"`, `name="sprite_breath" value="2"`, `name="sprite_walk" value="hop" checked`,
		`name="sprite_color" value="#78aaff"`, `name="sprite_intensity" value="80"`, "the bolt strikes at <strong>26</strong> sixtieths",
		`<svg class="at-sprite-ruler" viewBox="0 0 600 24" role="img"`, `name="sprite_generate" value="1"`, "Generate and create the draft")
	if strings.Contains(page.body, "(UN5)") || strings.Contains(page.body, "data-sprite>") {
		t.Fatal("the way announced as coming, or a preview without a sprite")
	}
	form := browserForm(page.body)
	form.Set("workshop_kind", "unit")
	form.Set("name", "Atelier Sprite")
	form.Set("copy_template", "1")
	for k, v := range map[string]string{"sprite_size": "", "sprite_breath": "3", "sprite_walk": "hop", "sprite_rush": "20", "sprite_lean": "8",
		"sprite_color": "#ff8800", "sprite_intensity": "90", "sprite_generate": "1"} {
		form.Set(k, v)
	}
	r := b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, sentPart{"sprite_image", "hero.png", spriteFig(t)})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=created-sprite" {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = 1 AND source = 'generated:sprite';"); n != 5 {
		t.Fatalf("generated files: %d", n)
	}
	created := b.get(r.loc)
	checkPage(t, "draft", created, "Draft created, its battle animation generated from the sprite", `<li class="at-way at-sprite" id="from-a-sprite" data-sprite>`,
		`generated</span>`, `src="/workshop/1/preview/sprite"`, `data-sprite-img="/workshop/1/preview/sprite-atk"`, `src="/workshop/1/preview/sprite-idle"`,
		`name="sprite_size" value="48"`, `name="sprite_breath" value="3"`, `name="sprite_color" value="#ff8800"`, "generated from the sprite",
		"proposed from the sprite (48 for this one, of 48 pixels)", "Replace the sprite", "Generate and save")

	// The preview: the kept sprite; an animation with other settings, nothing written.
	files := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files;")
	for _, path := range []string{"/workshop/1/preview/sprite", "/workshop/1/preview/sprite-atk?sprite_size=96&sprite_walk=glide&sprite_intensity=0"} {
		got := b.get(path)
		if got.code != http.StatusOK || !strings.HasPrefix(got.body, "\x89PNG") {
			t.Fatalf("%s: %d", path, got.code)
		}
	}
	if got := b.get("/workshop/1/preview/sprite-idle?sprite_rush=500"); got.code != http.StatusNotFound {
		t.Fatalf("preview rejected: %d", got.code)
	}
	if e.count("SELECT COUNT(*) AS n FROM admin_workshop_files;") != files {
		t.Fatal("the preview wrote")
	}

	// A rejected setting: on its field, the sent value kept.
	saved := browserForm(created.body)
	saved.Set("revision", revisionRe.FindStringSubmatch(created.body)[1])
	for k, v := range map[string]string{"sprite_size": "48", "sprite_breath": "3", "sprite_walk": "hop", "sprite_rush": "500", "sprite_lean": "8",
		"sprite_color": "#ff8800", "sprite_intensity": "90"} {
		saved.Set(k, v)
	}
	r = b.multipartParts("/workshop/1", "/workshop/1", saved)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-sprite_rush">Sprite, rush: an integer from 0 to 60`) ||
		!strings.Contains(r.body, `name="sprite_rush" value="500" aria-describedby="f-sprite_rush-help f-sprite_rush-err" aria-invalid="true"`) {
		t.Fatalf("setting rejected: %d\n%s", r.code, r.body)
	}
	// The size doubled: the animation redone.
	saved.Set("sprite_rush", "20")
	saved.Set("sprite_size", "96")
	r = b.multipartParts("/workshop/1", "/workshop/1", saved)
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=sprite" {
		t.Fatalf("size: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "remade", b.get(r.loc), "Animation generated from the sprite", `name="sprite_size" value="96"`)
	// The same settings: nothing to save.
	again := b.get("/workshop/1")
	saved.Set("revision", revisionRe.FindStringSubmatch(again.body)[1])
	if r = b.multipartParts("/workshop/1", "/workshop/1", saved); r.loc != "/workshop/1?done=unchanged" {
		t.Fatalf("same settings: %d %s", r.code, r.loc)
	}

	// The reader: the sprite and its previews, without fields or settings script.
	v := e.viewer()
	got := v.get("/workshop/1")
	if got.code != http.StatusOK || strings.Contains(got.body, `name="sprite_image"`) || strings.Contains(got.body, "data-sprite>") ||
		!strings.Contains(got.body, `src="/workshop/1/preview/sprite-move"`) {
		t.Fatalf("viewer: %d", got.code)
	}
}
