package workshop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// facePNG is a 400 × 600 character: a light-skinned face at (200, 110), hair, a body.
func facePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 400, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 400; x++ {
			dx, dy := float64(x-200), float64(y-110)
			switch {
			case dx*dx+dy*dy <= 45*45:
				img.SetNRGBA(x, y, color.NRGBA{250, 222, 200, 255})
			case dy < 0 && dx*dx+dy*dy <= 57*57:
				img.SetNRGBA(x, y, color.NRGBA{90, 40, 20, 255})
			case y > 155 && y < 590 && math.Abs(dx) < 80:
				img.SetNRGBA(x, y, color.NRGBA{30, 50, 110, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var revisionRe = regexp.MustCompile(`name="revision" value="(\d+)"`)

// storedForm returns the saved form of content 1.
func (e *env) storedForm() string {
	e.t.Helper()
	res, err := e.db.Exec(ctx, "SELECT form FROM admin_workshop_drafts WHERE id = 1;")
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Front().String("form")
}

// TestCropPages (batch UN2) checks the crop of a unit: announced on the new form (the choice
// "generated" or "uploaded" already there); on the draft, the artwork, the square and the strip,
// their numeric fields, the previews; saving the fields (the strip's width at the game's ratio),
// a rejection sent back to its field, "Restore the rule's proposal"; the previews of a square
// being tried; a reader sees without writing.
func TestCropPages(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `id="crop"`, "After the creation, the page of the draft shows the artwork here",
		`name="portrait" value="generated" checked`, `name="thumbnail" value="generated" checked`)
	if strings.Contains(page.body, "data-crop ") || strings.Contains(page.body, `name="square_x"`) {
		t.Fatal("crop editor on the new form")
	}
	form := browserForm(page.body)
	form.Set("workshop_kind", "unit")
	form.Set("name", "Atelier Crop")
	form.Set("portrait", "generated")
	form.Set("thumbnail", "generated")
	r := b.multipartParts("/workshop/new?kind=unit&template=10011", "/workshop/new", form, sentPart{"file_ills-full", "face.png", facePNG(t)})
	if r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	page = b.get("/workshop/1")
	checkPage(t, "draft", page, `data-crop data-w="400" data-h="600"`, `viewBox="-120 -120 640 840"`, `name="square_x" value="`,
		`id="f-frame_squad" name="strip_x" value="`, `data-crop-box="square"`, `data-crop-box="strip"`, `data-crop-img="portrait"`,
		`src="/workshop/1/preview/portrait?square=`, `src="/workshop/1/preview/thumbnail?square=`, "The rule found a face",
		"Taken from the artwork by the square of the", "Upload yours", `name="crop" value="rule"`, `data-crop-help hidden`,
		`aria-live="polite" data-crop-status`, "taken from the artwork", `<path class="at-crop-dim" d="M-120 -120H520V720H-120ZM`)
	stored := e.storedForm()
	for _, want := range []string{`"portrait":"generated"`, `"thumbnail":"generated"`, `"square":"`} {
		if !strings.Contains(stored, want) {
			t.Fatalf("form: %s without %s", stored, want)
		}
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE source = 'generated';"); n != 2 {
		t.Fatalf("generated files: %d", n)
	}
	for _, p := range []string{"/workshop/1/preview/portrait?square=10,10,80", "/workshop/1/preview/thumbnail?square=10,10,80&element=3",
		"/workshop/1/preview/portrait"} {
		if r := b.get(p); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/png" || !strings.HasPrefix(r.body, "\x89PNG") {
			t.Fatalf("%s: %d %s", p, r.code, r.h.Get("Content-Type"))
		}
	}
	if r := b.get("/workshop/1/preview/portrait?square=x"); r.code != http.StatusNotFound {
		t.Fatalf("unreadable square: %d", r.code)
	}

	// The numeric fields: the square, the strip (its width follows its height).
	save := func(set map[string]string) resp {
		t.Helper()
		page := b.get("/workshop/1")
		f := browserForm(page.body)
		f.Set("revision", revisionRe.FindStringSubmatch(page.body)[1])
		f.Set("portrait", "generated")
		f.Set("thumbnail", "generated")
		for k, v := range map[string]string{"square_x": "150", "square_y": "60", "square_side": "100", "strip_x": "170", "strip_y": "20", "strip_h": "300"} {
			f.Set(k, v)
		}
		for k, v := range set {
			f.Set(k, v)
		}
		return b.post("/workshop/1", "/workshop/1", f)
	}
	if r := save(nil); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	if stored = e.storedForm(); !strings.Contains(stored, `"square":"150,60,100"`) || !strings.Contains(stored, `"frame_squad":"170,20,110,300"`) {
		t.Fatalf("saved crop: %s", stored)
	}
	checkPage(t, "saved draft", b.get("/workshop/1"), `name="square_x" value="150"`, `name="strip_h" value="300"`,
		`<output data-crop-width for="f-strip_h">110</output>`, `src="/workshop/1/preview/portrait?square=150%2C60%2C100"`,
		`viewBox="170 20 110 300"`)
	// A rejection, sent back to its field.
	r = save(map[string]string{"strip_h": "abc"})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `href="#f-frame_squad"`) ||
		!strings.Contains(r.body, `id="f-frame_squad-err"`) || !strings.Contains(r.body, `name="strip_h" value="abc"`) {
		t.Fatalf("rejection: %d\n%s", r.code, r.body)
	}
	r = save(map[string]string{"square_side": "0"})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `href="#f-square"`) || !strings.Contains(r.body, "1 point to fix") {
		t.Fatalf("square rejection: %d", r.code)
	}
	// The rule's proposal, restored.
	if r := save(map[string]string{"crop": "rule"}); r.code != http.StatusSeeOther {
		t.Fatalf("rule: %d", r.code)
	}
	if stored = e.storedForm(); strings.Contains(stored, `"square":"150,60,100"`) || strings.Contains(stored, `"frame_squad":"170,20,110,300"`) {
		t.Fatalf("proposal not taken: %s", stored)
	}
	// Uploaded: the choice goes with the form.
	if r := save(map[string]string{"thumbnail": "sent"}); r.code != http.StatusSeeOther {
		t.Fatalf("uploaded thumbnail: %d", r.code)
	}
	if stored = e.storedForm(); !strings.Contains(stored, `"thumbnail":"sent"`) {
		t.Fatalf("thumbnail choice: %s", stored)
	}
	checkPage(t, "uploaded thumbnail", b.get("/workshop/1"), "not used: the uploaded thumbnail is used", `name="thumbnail" value="sent" checked`)

	// A reader sees the crop, the previews.
	v := e.viewer()
	if r := v.get("/workshop/1"); r.code != http.StatusOK || !strings.Contains(r.body, "data-crop ") {
		t.Fatalf("viewer: %d", r.code)
	}
	if r := v.get("/workshop/1/preview/thumbnail?square=0,0,100"); r.code != http.StatusOK {
		t.Fatalf("viewer preview: %d", r.code)
	}
}
