package workshop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// Batch UN6: repainting the model's sheet.

// repaintedSheet returns the test game's sheet of 10011 (64 × 64, all at 200), repainted: the
// layout's rectangle (0, 0, 32, 32) recoloured and, with stain, a spot next to it, outside it (34
// to 36).
func repaintedSheet(t *testing.T, inside color.NRGBA, stain bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetNRGBA(x, y, inside)
		}
	}
	if stain {
		for y := 10; y < 12; y++ {
			for x := 34; x < 36; x++ {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
			}
		}
	}
	return encodePNGBytes(t, img)
}

// TestUnitRepaint: a new unit (model 10011) with the model's sheet repainted: the repainted sheet
// (outside the rectangles put back as in the model), the model's layout and animations, the
// illustrations copied, in the same write; ready; what the check saw. The model's guide, layer
// and sheet. Then the refusals.
func TestUnitRepaint(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Repeint"
	green := color.NRGBA{40, 200, 60, 255}
	rp := &RepaintSent{Name: "sheet.png", Data: repaintedSheet(t, green, true)}
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Repaint: rp, CopyModel: true})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d.Files) != 8 || !filesReady(t, f, d) {
		t.Fatalf("created: %d files, %s (%s)", len(d.Files), d.Verdict, d.VerdictText)
	}
	for slot, want := range map[string]string{"anime": "repainted", "cgg": "copy:unit/cgg/unit_cgg_10011.csv", "cgs-atk": "copy:unit/cgs/unit_atk_cgs_10011.csv",
		"ills-full": "copy:unit/img/unit_ills_full_10011.png"} {
		if file, _ := d.File(slot); file.Source != want {
			t.Errorf("%s: source %q, want %q", slot, file.Source, want)
		}
	}
	if rp.Report == nil || rp.Report.Outside != 4 || len(rp.Report.Overflow) != 1 || rp.Report.Overflow[0] != 1 || rp.Report.Repainted != 1 {
		t.Fatalf("report: %+v", rp.Report)
	}
	data, _, err := f.s.FileData(ctx, d.ID, "anime")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(img.At(5, 5)).(color.NRGBA); c != green {
		t.Fatalf("inside: %v", c)
	}
	if c := color.NRGBAModel.Convert(img.At(34, 10)).(color.NRGBA); c != (color.NRGBA{200, 200, 200, 200}) {
		t.Fatalf("outside put back as in the model: %v", c)
	}
	if b, err := f.s.UnitPreview(ctx, d.ID, "idle"); err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Fatalf("preview: %v", err)
	}
	st, ok := f.s.UnitRepaint(ctx, d, nil)
	if !ok || !st.Active || st.Locked || !st.Why.IsZero() || st.W != 64 || st.Rects != 1 || st.Model != "10011" {
		t.Fatalf("state: %+v", st)
	}

	// The guide, the layer, the sheet; an unknown file or model.
	for what, side := range map[string]int{GuideImage: 128, GuideLayer: 64, GuideSheet: 64} {
		b, err := f.s.UnitGuide(ctx, "10011", what)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if w, h, _ := imageSize(b); w != side || h != side {
			t.Fatalf("%s: %d × %d", what, w, h)
		}
	}
	if _, err := f.s.UnitGuide(ctx, "10011", "autre"); err != ErrNotFound {
		t.Fatalf("unknown file: %v", err)
	}
	if _, err := f.s.UnitGuide(ctx, "99999", GuideImage); err != ErrNotFound {
		t.Fatalf("unknown model: %v", err)
	}

	// The refusals, each on the repaint field; nothing is written.
	save := func(sent Sent) string {
		t.Helper()
		_, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, d.Form, sent)
		return fieldErrors(err)
	}
	wrong := encodePNGBytes(t, charImage(128, 128, image.Rect(0, 0, 10, 10), cRed))
	empty := repaintedSheet(t, color.NRGBA{}, false)
	same := repaintedSheet(t, color.NRGBA{200, 200, 200, 200}, false)
	for name, c := range map[string]struct {
		sent Sent
		want string
	}{
		"size":       {Sent{Repaint: &RepaintSent{Data: wrong}}, "repaint: Repaint rejected: the repainted sprite sheet is 128 × 128 pixels, the template's 64 × 64"},
		"guide":      {Sent{Repaint: &RepaintSent{Data: wrong}}, "is it the guide, enlarged?"},
		"emptied":    {Sent{Repaint: &RepaintSent{Data: empty}}, "rectangle 1 (1 part(s)) is empty"},
		"unchanged":  {Sent{Repaint: &RepaintSent{Data: same}}, "nothing is repainted inside the rectangles"},
		"frames":     {Sent{Repaint: rp, Frames: framesOf(t)}, "The repainted sprite sheet and the frame-by-frame import"},
		"sprite":     {Sent{Repaint: rp, Sprite: &SpriteSent{Generate: true}}, "The repainted sprite sheet and the sprite"},
		"sheet":      {Sent{Repaint: rp, Files: []SentFile{{Name: "unit_cgg_10011.csv", Data: []byte(testCGG)}}}, "which the repaint already makes"},
		"jpeg":       {Sent{Repaint: &RepaintSent{Data: []byte("\xff\xd8\xff\xe0")}}, "it is a JPEG"},
		"unreadable": {Sent{Repaint: &RepaintSent{Data: []byte("\x89PNG\r\n\x1a\nnothing")}}, "unreadable PNG"},
	} {
		if msg := save(c.sent); !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q", name, msg)
		}
	}
	// Once published, the sheet is never replaced.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1 AND slot = 'anime';", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if msg := save(Sent{Repaint: &RepaintSent{Data: repaintedSheet(t, cBlue, false)}}); !strings.Contains(msg, "Repaint rejected: \"Sprite sheet\" is published") {
		t.Fatalf("published: %q", msg)
	}
	if st, _ := f.s.UnitRepaint(ctx, d, nil); !st.Locked {
		t.Fatal("locked state")
	}
	// A model without a sheet in the game cannot be repainted; the reason is given.
	other := form.Clone()
	other["id"], other["template"] = "910051", "10012"
	if st, ok := f.s.UnitRepaint(ctx, nil, other); !ok || !strings.Contains(en(st.Why), "are not in the game files") {
		t.Fatalf("model without a sheet: %+v %v", st, ok)
	}
}
