package workshop

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"strings"
	"testing"
)

// framesGIF is an idle of three frames (a 20 × 40 character breathing) as a GIF.
func framesGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.NRGBA{}, color.NRGBA{200, 40, 40, 255}}
	g := &gif.GIF{}
	for _, top := range []int{20, 21, 22} {
		pm := image.NewPaletted(image.Rect(0, 0, 40, 60), pal)
		for y := top; y < 60; y++ {
			for x := 10; x < 30; x++ {
				pm.SetColorIndex(x, y, 1)
			}
		}
		g.Image, g.Delay, g.Disposal = append(g.Image, pm), append(g.Delay, 10), append(g.Disposal, gif.DisposalBackground)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestFramesPages (batch UN4) checks the "Frame by frame" way of a unit: on the new form, the
// template's hits and one row per animation; an unknown format, rejected at its field, nothing
// saved; creation with a GIF (idle) and a PNG (attack), the GIF warning; on the draft, the
// preview of each animation and its anchor, then an adjustment of the anchor and durations; a
// reader sees without adjusting.
func TestFramesPages(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `<li class="at-way at-frames" id="frame-by-frame">`, `<h4 class="at-frames-title" id="f-frame_by_frame" tabindex="-1">Frame by frame`,
		"at <strong>26</strong> sixtieths from the start of the animation (its attack lasts 5 sixtieths, 0.08 s)",
		`name="images_idle" multiple`, `name="images_move" multiple`, `name="images_atk" multiple`, `name="durations_idle"`, `name="label_atk"`,
		`<select class="select" id="f-scale" name="scale"`, "Import and create the draft", `<details class="at-fold at-frames-import" open>`)
	form := browserForm(page.body)
	form.Set("workshop_kind", "unit")
	form.Set("name", "Atelier Images")
	form.Set("copy_template", "1")
	nothing := func(label string) {
		t.Helper()
		if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;"); n != 0 {
			t.Fatalf("%s: %d draft(s)", label, n)
		}
	}
	r := b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, sentPart{"images_idle", "idle.bmp", []byte("BM------")})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-images_idle">Idle: &#34;idle.bmp&#34;: unknown format`) ||
		!strings.Contains(r.body, `id="f-images_idle" name="images_idle" multiple accept="image/gif,image/png,image/apng,.apng,.json,application/json" aria-describedby="images-help f-images_idle-err" aria-invalid="true"`) ||
		!strings.Contains(r.body, "Attach the files again") {
		t.Fatalf("unknown format: %d\n%s", r.code, r.body)
	}
	nothing("format inconnu")

	atk := pngOf(t, 30, 50, 120)
	r = b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, sentPart{"images_idle", "attente.gif", framesGIF(t)},
		sentPart{"images_atk", "hit.png", atk})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=created-imported-gif" {
		t.Fatalf("imported creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = 1 AND source LIKE 'imported%';"); n != 5 {
		t.Fatalf("imported files: %d", n)
	}
	created := b.get(r.loc)
	checkPage(t, "imported unit", created, "with a warning for the GIF", `imported</span>`, `<li class="at-anchor" data-anchor>`,
		`<image href="/workshop/1/preview/idle" width="20" height="40"/>`, `name="setting_idle_x" value="10" data-anchor-in="x"`,
		`name="setting_idle_y" value="40" data-anchor-in="y"`, `name="setting_idle_durations" value="6, 6, 6"`, "Imported from a GIF",
		"<strong>Attack</strong>: still PNG, 1 image(s), 6 sixtieths", "imported frame by frame", "Import other images")
	if strings.Contains(created.body, `<details class="at-fold at-frames-import" open>`) {
		t.Fatal("the import stays unfolded once done")
	}

	// Adjustment: the idle anchor 2 pixels lower, its frames at 9 sixtieths.
	saved := browserForm(created.body)
	saved.Set("revision", revisionRe.FindStringSubmatch(created.body)[1])
	saved.Set("setting_idle_x", "10") // (browserForm does not read the numeric fields)
	saved.Set("setting_idle_y", "42")
	saved.Set("setting_idle_durations", "9")
	r = b.multipartParts("/workshop/1", "/workshop/1", saved)
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=rule" {
		t.Fatalf("setting: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "set", b.get(r.loc), "Animation settings saved", `name="setting_idle_y" value="42"`, `value="9, 9, 9"`)
	// An unreadable duration: rejected at its field.
	saved.Set("setting_idle_durations", "zero")
	r = b.multipartParts("/workshop/1", "/workshop/1", saved)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-setting_idle_durations">Idle, durations: &#34;zero&#34; is not a duration`) ||
		!strings.Contains(r.body, `value="zero"`) {
		t.Fatalf("unreadable duration: %d\n%s", r.code, r.body)
	}

	// The reader: the preview and the values, with no file field or adjustment.
	v := e.viewer()
	got := v.get("/workshop/1")
	if got.code != http.StatusOK || strings.Contains(got.body, `name="images_idle"`) || !strings.Contains(got.body, `data-anchor-in="x" readonly`) {
		t.Fatalf("viewer: %d", got.code)
	}
}
