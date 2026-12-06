package workshop

// Batch UN2: the battle portrait, the thumbnail and the squad strip taken from the artwork of a
// unit.

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// characterPNG returns a w × h character: a dark body, a light-skin head centered at (fx, fy)
// with radius r and hair above it; skin false: the head is gray (a helmet).
func characterPNG(t testing.TB, w, h, fx, fy, r int, skin bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	face := color.NRGBA{250, 222, 200, 255}
	if !skin {
		face = color.NRGBA{120, 124, 130, 255}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := float64(x-fx), float64(y-fy)
			switch {
			case dx*dx+dy*dy <= float64(r*r):
				// The eyes: two dark spots in the face.
				if math.Abs(dy) < float64(r)/6 && (math.Abs(dx-float64(r)/2.5) < float64(r)/7 || math.Abs(dx+float64(r)/2.5) < float64(r)/7) {
					img.SetNRGBA(x, y, color.NRGBA{40, 30, 60, 255})
				} else {
					img.SetNRGBA(x, y, face)
				}
			case dy < 0 && dx*dx+dy*dy <= float64((r+12)*(r+12)):
				img.SetNRGBA(x, y, color.NRGBA{90, 40, 20, 255}) // the hair
			case y > fy+r && y < h-10 && math.Abs(dx) < float64(r)*1.8:
				img.SetNRGBA(x, y, color.NRGBA{30, 50, 110, 255}) // the body
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCropParse(t *testing.T) {
	if c, ok := ParseSquare(" 10, -4 ,120 "); !ok || c != (Crop{10, -4, 120, 120}) || c.SquareText() != "10,-4,120" {
		t.Fatalf("square: %+v %v", c, ok)
	}
	for _, bad := range []string{"", "1,2", "1,2,0", "1,2,-3", "a,2,3", "1,2,3,4", "1,2,99999"} {
		if _, ok := ParseSquare(bad); ok {
			t.Fatalf("square %q accepted", bad)
		}
	}
	if b, ok := ParseBand("311,-39,174,475"); !ok || b.BandText() != "311,-39,174,475" {
		t.Fatalf("strip: %+v %v", b, ok)
	}
	if _, ok := ParseBand("1,2,?,4"); ok {
		t.Fatal("unreadable strip accepted")
	}
	// The width follows the ratio of the game's crops (174 for 475).
	if b := BandOfHeight(311, -39, 475); b.W != 174 {
		t.Fatalf("strip width: %+v", b)
	}
}

// The portrait: the square scaled to 108 × 108, the outside of the artwork on the dark
// background; the thumbnail: 102 × 102, the frame laid on top.
func TestCropScaled(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			c := color.NRGBA{220, 30, 30, 255}
			if x >= 100 {
				c = color.NRGBA{30, 30, 220, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	p := cropScaled(img, Crop{0, 0, 100, 100}, PortraitSide)
	if p.Rect.Dx() != PortraitSide || p.Rect.Dy() != PortraitSide {
		t.Fatalf("size: %v", p.Rect)
	}
	if c := p.NRGBAAt(54, 54); c.R < 200 || c.B > 60 || c.A != 255 {
		t.Fatalf("middle of the red square: %v", c)
	}
	// Overflowing on the left: the left half is the background, opaque.
	p = cropScaled(img, Crop{-50, 0, 100, 100}, PortraitSide)
	if c := p.NRGBAAt(10, 54); c != portraitBackground {
		t.Fatalf("outside: %v", c)
	}
	if c := p.NRGBAAt(100, 54); c.R < 200 {
		t.Fatalf("inside: %v", c)
	}
	// The frame: its opaque pixels cover the thumbnail, the rest lets it show.
	frame := image.NewNRGBA(image.Rect(0, 0, ThumbSide, ThumbSide))
	for i := 0; i < ThumbSide; i++ {
		frame.SetNRGBA(i, 0, color.NRGBA{250, 200, 60, 255})
	}
	outside := make([]bool, ThumbSide*ThumbSide)
	outside[0] = true // a rounded corner
	th := cropScaled(img, Crop{0, 0, 100, 100}, ThumbSide)
	overFrame(th, &thumbFrame{ring: frame, outside: outside})
	if th.NRGBAAt(50, 0) != (color.NRGBA{250, 200, 60, 255}) || th.NRGBAAt(50, 50).R < 200 || th.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("frame: %v %v %v", th.NRGBAAt(50, 0), th.NRGBAAt(50, 50), th.NRGBAAt(0, 0))
	}
}

// The rule aims at the face (the light skin patch), otherwise the study's measurement; the strip
// is taken from the square, at the game's ratio.
func TestProposeFace(t *testing.T) {
	data := characterPNG(t, 400, 600, 200, 110, 45, true)
	p, ok, err := proposeCrops(data)
	if err != nil || !ok || !p.Face {
		t.Fatalf("proposal: %+v %v %v", p, ok, err)
	}
	cx, cy := float64(p.Square.X)+float64(p.Square.W)/2, float64(p.Square.Y)+float64(p.Square.W)/2
	if math.Hypot(cx-200, cy-110) > 0.25*float64(p.Square.W) || p.Square.W < 90 || p.Square.W > 300 {
		t.Fatalf("square far from the face: %+v", p.Square)
	}
	if p.Band.H == 0 || math.Abs(float64(p.Band.W)/float64(p.Band.H)-BandRatio) > 0.01 ||
		p.Band.X > 200 || p.Band.X+p.Band.W < 200 || p.Band.Y > 110 || p.Band.Y+p.Band.H < 110 {
		t.Fatalf("strip without the face: %+v", p.Band)
	}
	// A helmet: no face, the study's measurement (the square below the top of the character).
	p, ok, _ = proposeCrops(characterPNG(t, 400, 600, 200, 110, 45, false))
	if !ok || p.Face || p.Square.W <= 0 {
		t.Fatalf("without a face: %+v %v", p, ok)
	}
	if _, ok, err := proposeCrops(pngOf(t, 64, 64, 0)); ok || err != nil {
		t.Fatalf("empty image: %v %v", ok, err)
	}
	if _, _, err := proposeCrops([]byte("not a png")); err == nil {
		t.Fatal("not a PNG")
	}
}

// A unit copied with its template's artwork takes the square of its portrait.
func TestModelSquare(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	img := image.NewNRGBA(image.Rect(0, 0, 300, 400))
	for y := 0; y < 400; y += 4 {
		for x := 0; x < 300; x += 4 {
			c := color.NRGBA{uint8(rng.IntN(256)), uint8(rng.IntN(256)), uint8(rng.IntN(256)), 255}
			for j := 0; j < 4; j++ {
				for i := 0; i < 4; i++ {
					img.SetNRGBA(x+i, y+j, c)
				}
			}
		}
	}
	want := Crop{80, 60, 120, 120}
	battle := encodePNG(cropScaled(img, want, PortraitSide))
	got, ok := modelSquare(img, battle)
	if !ok || math.Abs(float64(got.X-want.X)) > 4 || math.Abs(float64(got.Y-want.Y)) > 4 || math.Abs(float64(got.W-want.W)) > 8 {
		t.Fatalf("template square: %+v %v", got, ok)
	}
	if _, ok := modelSquare(img, pngOf(t, 108, 108, 60)); ok {
		t.Fatal("a plain portrait found")
	}
}

// The element frame: the pixels common to the thumbnails, not their inside.
func TestElementFrameOfThumbs(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	var stack []*image.NRGBA
	for n := 0; n < 10; n++ {
		img := image.NewNRGBA(image.Rect(0, 0, ThumbSide, ThumbSide))
		for y := 0; y < ThumbSide; y++ {
			for x := 0; x < ThumbSide; x++ {
				c := color.NRGBA{uint8(rng.IntN(256)), uint8(rng.IntN(256)), uint8(rng.IntN(256)), 255}
				if x < 6 || y < 6 || x >= ThumbSide-6 || y >= ThumbSide-6 {
					c = color.NRGBA{230, 70, 40, 255} // the fire ring
				}
				if x+y < 3 || (x == 50 && y == 50 && n%2 == 0) {
					c = color.NRGBA{} // a rounded corner; a hole in the middle of half of the thumbnails
				}
				img.SetNRGBA(x, y, c)
			}
		}
		stack = append(stack, img)
	}
	fr := frameOfThumbs(stack)
	if fr == nil || fr.ring.NRGBAAt(2, 50) != (color.NRGBA{230, 70, 40, 255}) || fr.ring.NRGBAAt(50, 49).A != 0 {
		t.Fatalf("frame: %v", fr)
	}
	// The outside: the corner, transparent everywhere; not the inside, nor a hole far from the
	// edge.
	if !fr.outside[0] || !fr.outside[1] || fr.outside[2*ThumbSide+2] || fr.outside[50*ThumbSide+50] || fr.outside[50*ThumbSide+49] {
		t.Fatalf("outside: %v %v %v %v", fr.outside[0], fr.outside[2*ThumbSide+2], fr.outside[50*ThumbSide+50], fr.outside[50*ThumbSide+49])
	}
	if frameOfThumbs(stack[:5]) != nil {
		t.Fatal("a frame drawn from five thumbnails")
	}
}

// TestUnitGeneratedFiles: the portrait and the thumbnail are taken from the artwork at creation,
// follow the square and the element, give way to an uploaded file, come back when chosen; the
// square is kept; the preview tries a square without saving anything; once published, they no
// longer change.
func TestUnitGeneratedFiles(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("portrait") != SourceGenerated || form.Get("thumbnail") != SourceGenerated || form.Get("square") != "" {
		t.Fatalf("new form: %v", form)
	}
	form["name"] = "Atelier Face"
	ills := characterPNG(t, 400, 600, 200, 110, 45, true)
	// The page sends neither the square nor the crop without the artwork: the kind fills them.
	delete(form, "square")
	delete(form, "frame_squad")
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{CopyModel: true,
		Files: []SentFile{{Name: "unit_ills_full_1.png", Data: ills}}})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d.Files) != 8 || !filesReady(t, f, d) {
		t.Fatalf("creation: %d files, %s", len(d.Files), d.VerdictText)
	}
	p, _, _ := proposeCrops(ills)
	if d.Form.Get("square") != p.Square.SquareText() || d.Form.Get("frame_squad") != p.Band.BandText() {
		t.Fatalf("proposed framing: %s, %s (rule %+v)", d.Form.Get("square"), d.Form.Get("frame_squad"), p)
	}
	battle, _ := d.File("ills-battle")
	thumb, _ := d.File("ills-thum")
	if battle.Source != SourceGenerated || battle.Width != PortraitSide || thumb.Source != SourceGenerated || thumb.Width != ThumbSide ||
		battle.Path != "unit/img/unit_ills_battle_"+d.Ident+".png" {
		t.Fatalf("generated: %+v %+v", battle, thumb)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.file.upload' AND after_json LIKE '%generated%';"); n != 2 {
		t.Fatalf("audit of the generated files: %d", n)
	}

	// Another square: the portrait and the thumbnail follow; the old ones leave the upload store.
	before := f.uploadCount()
	f2 := d.Form.Clone()
	f2["square"] = "150,60,100"
	d2, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, f2, Sent{})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	b2, _ := d2.File("ills-battle")
	t2, _ := d2.File("ills-thum")
	if b2.SHA == battle.SHA || t2.SHA == thumb.SHA || d2.Form.Get("square") != "150,60,100" || f.uploadCount() != before {
		t.Fatalf("square changed: %s %s, depot %d before %d", b2.SHA[:8], t2.SHA[:8], f.uploadCount(), before)
	}
	if _, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(UploadDir), battle.SHA)); !os.IsNotExist(err) {
		t.Fatalf("old portrait still in the depot: %v", err)
	}
	// Another element: only the thumbnail changes (its frame).
	f3 := d2.Form.Clone()
	f3["element"] = "2"
	d3, err := f.s.SaveWith(ctx, f.actor, d.ID, d2.Revision, f3, Sent{})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if b3, _ := d3.File("ills-battle"); b3.SHA != b2.SHA {
		t.Fatal("portrait remade for an element")
	}

	// An uploaded thumbnail: it is used, the square no longer touches it.
	own := pngOf(t, ThumbSide, ThumbSide, 77)
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "ills-thum", own, "upload"); err != nil {
		t.Fatal(err)
	}
	d4, _ := f.s.Get(ctx, d.ID)
	if d4.Form.Get("thumbnail") != SourceSent || d4.Form.Get("portrait") != SourceGenerated {
		t.Fatalf("thumbnail sent: %v", d4.Form)
	}
	f5 := d4.Form.Clone()
	f5["square"] = "140,50,120"
	d5, err := f.s.SaveWith(ctx, f.actor, d.ID, d4.Revision, f5, Sent{})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if t5, _ := d5.File("ills-thum"); t5.SHA != shaHex(own) || t5.Source != "upload" {
		t.Fatalf("sent thumbnail replaced: %+v", t5)
	}
	if b5, _ := d5.File("ills-battle"); b5.SHA == b2.SHA {
		t.Fatal("portrait not remade")
	}
	// Generated again, on demand.
	f6 := d5.Form.Clone()
	f6["thumbnail"] = SourceGenerated
	d6, err := f.s.SaveWith(ctx, f.actor, d.ID, d5.Revision, f6, Sent{})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if t6, _ := d6.File("ills-thum"); t6.Source != SourceGenerated || t6.SHA == shaHex(own) {
		t.Fatalf("thumbnail generated again: %+v", t6)
	}
	// "Copy from the template" does not copy a generated file.
	if _, err := f.s.CopyModelFiles(ctx, f.actor, d.ID); err == nil || !strings.Contains(enErr(err), "No file to copy") {
		t.Fatalf("template copy: %v", err)
	}

	// The preview of a square being tried, without saving anything.
	for what, side := range map[string]int{PreviewPortrait: PortraitSide, PreviewThumb: ThumbSide} {
		b, err := f.s.UnitCropImage(ctx, d.ID, what, "0,0,50", "9")
		if err != nil {
			t.Fatal(err)
		}
		if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width != side {
			t.Fatalf("preview %s: %v %v", what, c, err)
		}
	}
	var fe *FileError
	if _, err := f.s.UnitCropImage(ctx, d.ID, PreviewPortrait, "x", ""); !errors.As(err, &fe) {
		t.Fatalf("unreadable square: %v", err)
	}
	if _, err := f.s.UnitCropImage(ctx, d.ID, "idle", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown preview: %v", err)
	}
	if d7, _ := f.s.Get(ctx, d.ID); d7.Revision != d6.Revision {
		t.Fatal("the preview saved")
	}
	if cp, ok := f.s.UnitCrop(ctx, d6); !ok || !cp.Proposed || !cp.Proposal.Face || cp.W != 400 || cp.Frame || cp.Frozen {
		t.Fatalf("page framing: %+v %v", cp, ok)
	}

	// Published: the square and the choices no longer change; the squad crop does.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form, published_at = 1, publication_id = 1 WHERE id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
	d8, _ := f.s.Get(ctx, d.ID)
	if cp, _ := f.s.UnitCrop(ctx, d8); !cp.Frozen {
		t.Fatal("published square not frozen")
	}
	f8 := d8.Form.Clone()
	f8["square"], f8["thumbnail"] = "1,1,90", SourceSent
	_, err = f.s.SaveWith(ctx, f.actor, d.ID, d8.Revision, f8, Sent{})
	if msg := fieldErrors(err); !strings.Contains(msg, "square:") || !strings.Contains(msg, "thumbnail:") {
		t.Fatalf("published: %q", msg)
	}
	f9 := d8.Form.Clone()
	f9["frame_squad"] = "100,0,73,200"
	if _, err := f.s.SaveWith(ctx, f.actor, d.ID, d8.Revision, f9, Sent{}); err != nil {
		t.Fatalf("crop of a published unit: %v %s", err, fieldErrors(err))
	}
}

// A draft from before batch UN2 (neither "portrait" nor "thumbnail") keeps its uploaded files.
func TestUnitLegacyDraftSources(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Old"
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Files: unitSent(t, f)})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	// The files uploaded for the portrait and the thumbnail made them "envoyés".
	if d.Form.Get("portrait") != SourceSent || d.Form.Get("thumbnail") != SourceSent {
		t.Fatalf("sent: %v", d.Form)
	}
	old := d.Form.Clone()
	delete(old, "portrait")
	delete(old, "thumbnail")
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET form = $1 WHERE id = $2;", old.encode(), d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if d.Form.Get("portrait") != "" {
		t.Fatalf("old draft: %v", d.Form)
	}
	battle, _ := d.File("ills-battle")
	f2 := d.Form.Clone()
	f2["name"] = "Atelier Old 2"
	d2, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, f2, Sent{})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if b2, _ := d2.File("ills-battle"); b2.SHA != battle.SHA || b2.Source == SourceGenerated {
		t.Fatalf("portrait of an old draft remade: %+v", b2)
	}
}
