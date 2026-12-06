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

// repaintedPNG returns the test model's sheet (64 × 64, all at 200) with its rectangle (0, 0,
// 32, 32) recoloured and, with stain, a spot painted outside it.
func repaintedPNG(t *testing.T, stain bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetNRGBA(x, y, color.NRGBA{40, 200, 60, 255})
		}
	}
	if stain {
		for y := 10; y < 12; y++ {
			for x := 34; x < 36; x++ {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestRepaintPages (batch UN6): the "Repaint the template" way of a unit: on the new form, the
// numbered guide, the three downloads and the steps; the guide files served; a wrong size refused
// on its field, nothing saved; the creation with a repainted sheet, the message saying what was put
// back; the draft page; a reader sees the guide without the field.
func TestRepaintPages(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `<li class="at-way at-repaint" id="repaint-template">`, `src="/workshop/guide/guide_10011.png" width="128" height="128"`,
		`href="/workshop/guide/sheet_10011.png" download`, `href="/workshop/guide/layer_10011.png" download`, "1 rectangle(s): in green, 1 part(s) of the character",
		`<input class="input" type="file" id="f-repaint" name="repaint" accept="image/png"`, "Check and create the draft", "the template's sprite sheet (64 × 64 pixels)")
	if strings.Contains(page.body, "(UN6)") {
		t.Fatal("the way is still announced as coming")
	}
	for path, side := range map[string]int{"/workshop/guide/guide_10011.png": 128, "/workshop/guide/layer_10011.png": 64, "/workshop/guide/sheet_10011.png": 64,
		"/workshop/guide/calque_10011.png": 64, "/workshop/guide/planche_10011.png": 64} { // calque_, planche_: former names, one release
		got := b.get(path)
		cfg, err := png.DecodeConfig(strings.NewReader(got.body))
		if got.code != http.StatusOK || err != nil || cfg.Width != side {
			t.Fatalf("%s: %d %v %d", path, got.code, err, cfg.Width)
		}
	}
	for _, path := range []string{"/workshop/guide/guide_99999.png", "/workshop/guide/other_10011.png", "/workshop/guide/guide_10011.gif"} {
		if got := b.get(path); got.code != http.StatusNotFound {
			t.Fatalf("%s: %d", path, got.code)
		}
	}

	form := browserForm(page.body)
	form.Set("workshop_kind", "unit")
	form.Set("name", "Atelier Repaint")
	form.Set("copy_template", "1")
	wrong := new(bytes.Buffer)
	_ = png.Encode(wrong, image.NewNRGBA(image.Rect(0, 0, 128, 128)))
	r := b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, sentPart{"repaint", "guide.png", wrong.Bytes()})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-repaint">Repaint rejected: the repainted sprite sheet is 128 × 128 pixels`) ||
		!strings.Contains(r.body, "is it the guide, enlarged?") || !strings.Contains(r.body, `aria-describedby="f-repaint-help f-repaint-err" aria-invalid="true"`) ||
		!strings.Contains(r.body, "Attach the files again") {
		t.Fatalf("wrong size: %d\n%s", r.code, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;"); n != 0 {
		t.Fatalf("refused: %d draft(s)", n)
	}

	r = b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, sentPart{"repaint", "sheet.png", repaintedPNG(t, true)})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/workshop/1?done=created-repaint&") || !strings.Contains(r.loc, "out=4") || !strings.Contains(r.loc, "overflow=1") {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = 1 AND source = 'repainted';"); n != 1 {
		t.Fatalf("repainted sheet: %d", n)
	}
	created := b.get(r.loc)
	checkPage(t, "draft", created, "Draft created with the template&#39;s sprite sheet repainted", "4 pixel(s) painted outside the rectangles (rectangle 1 overflows) were put back",
		`repainted</span>`, "template's sprite sheet repainted", "Check and save", "8 of 8")

	// A reader: the guide and the downloads, no field.
	v := e.viewer()
	got := v.get("/workshop/1")
	if got.code != http.StatusOK || strings.Contains(got.body, `name="repaint"`) || !strings.Contains(got.body, `src="/workshop/guide/guide_10011.png"`) {
		t.Fatalf("reader: %d", got.code)
	}
	if g := v.get("/workshop/guide/guide_10011.png"); g.code != http.StatusOK {
		t.Fatalf("reader, guide: %d", g.code)
	}
}
