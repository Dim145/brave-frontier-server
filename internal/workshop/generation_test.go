package workshop

// Batches IG3 and IG6 (generation.go): the fit of a generated image, the slots and references
// a draft offers to AI generation, and "use in the draft" into a unit's artwork (UN2 files
// redone) and into an alternate artwork (AA4 and AA5: alternate files and frames redone).

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// decodePNG decodes a PNG of a test.
func decodePNG(t *testing.T, data []byte) *image.NRGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return toNRGBA(img)
}

// opaquePNG returns a w × h image without any transparent pixel.
func opaquePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 230, 230, 230, 255
	}
	img.SetNRGBA(w/2, h/2, color.NRGBA{10, 20, 30, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// visibleBox returns the box of the pixels at or above trimAlpha.
func visibleBox(img *image.NRGBA) image.Rectangle {
	var box image.Rectangle
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			if img.NRGBAAt(x, y).A >= trimAlpha {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box
}

// TestFitArtwork checks the fit: margins trimmed, scaled down only, centred, bottom on the
// floor; an opaque image refused unless kept with its background; an empty image refused.
func TestFitArtwork(t *testing.T) {
	// A 400 × 600 figure in a 1000 × 800 image, fitted to 300 × 200: trimmed, scaled by 1/3.
	data := figurePNG(t, 1000, 800, 100, 50, 500, 650)
	out, fit, err := FitArtwork(data, 300, 200, false)
	if err != nil {
		t.Fatal(err)
	}
	img := decodePNG(t, out)
	if img.Rect.Dx() != 300 || img.Rect.Dy() != 200 || !fit.Trimmed || fit.Opaque || fit.ImageW != 133 || fit.ImageH != 200 ||
		fit.Scale > 0.34 || fit.Scale < 0.33 {
		t.Fatalf("scaled: %v %+v", img.Rect, fit)
	}
	box := visibleBox(img)
	if box.Max.Y != 200 || box.Min.Y != 0 || box.Min.X < 82 || box.Min.X > 85 || 300-box.Max.X < 82 || 300-box.Max.X > 85 {
		t.Fatalf("centred, on the floor: %v", box)
	}

	// Small enough: never enlarged, pixels kept as they are, bottom-centred.
	data = figurePNG(t, 200, 200, 20, 10, 70, 90)
	out, fit, err = FitArtwork(data, 1300, 1100, false)
	if err != nil || fit.Scale != 1 || fit.ImageW != 50 || fit.ImageH != 80 {
		t.Fatalf("not enlarged: %+v %v", fit, err)
	}
	img = decodePNG(t, out)
	if box := visibleBox(img); box != image.Rect(625, 1020, 675, 1100) {
		t.Fatalf("placed: %v", box)
	}
	if c := img.NRGBAAt(640, 1050); c != (color.NRGBA{200, 100, 50, 255}) {
		t.Fatalf("pixels copied: %v", c)
	}

	// Opaque: refused, unless kept with its background (then fitted whole).
	data = opaquePNG(t, 600, 400)
	if _, _, err := FitArtwork(data, 300, 300, false); !errors.Is(err, ErrOpaque) {
		t.Fatalf("opaque: %v", err)
	}
	out, fit, err = FitArtwork(data, 300, 300, true)
	if err != nil || !fit.Opaque || fit.Trimmed || fit.ImageW != 300 || fit.ImageH != 200 {
		t.Fatalf("kept with its background: %+v %v", fit, err)
	}
	if box := visibleBox(decodePNG(t, out)); box != image.Rect(0, 100, 300, 300) {
		t.Fatalf("opaque placed: %v", box)
	}

	// Empty, not a PNG, bad canvas.
	if _, _, err := FitArtwork(pngOfAlpha(t, 50, 50, 0), 100, 100, true); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}
	if _, _, err := FitArtwork([]byte("no"), 100, 100, false); err == nil {
		t.Fatal("not a PNG accepted")
	}
	if _, _, err := FitArtwork(data, 0, 100, false); err == nil {
		t.Fatal("bad canvas accepted")
	}
}

// pngOfAlpha returns a w × h image of one color with opacity a.
func pngOfAlpha(t *testing.T, w, h int, a uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+3] = 100, a
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// refKeys returns the keys of references.
func refKeys(refs []GenReference) string {
	var out []string
	for _, r := range refs {
		out = append(out, r.Key)
	}
	return strings.Join(out, " ")
}

// TestGenerationUnit (IG3, IG6 on AA4) checks a unit draft: its artwork slot and, once the
// alternate artwork is on, that one; the references proposed for each; the refusals; "use" into
// the artwork (the UN2 square, portrait and thumbnail redone, the source recorded) and into the
// alternate artwork (its frames, square, portrait and thumbnail redone).
func TestGenerationUnit(t *testing.T) {
	f := altFixture(t)
	img := filepath.Join(f.game, "content", "unit", "img")
	writeFile(t, filepath.Join(img, "unit_ills_full_10012.png"), figurePNG(t, 320, 256, 64, 32, 192, 240))
	writeFile(t, filepath.Join(img, "unit_ills_full_10012_2.png"), figurePNG(t, 320, 256, 64, 32, 192, 240))
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	art, alt := "unit/img/unit_ills_full_"+d.Ident+".png", "unit/img/unit_ills_full_"+d.Ident+"_2.png"
	g, err := f.s.GenerationDraft(ctx, d.ID)
	if err != nil || g.Kind != "unit" || g.Unit != d.Ident || g.Template != "10011" || g.Element.ID != "Fire" || !g.AltOff ||
		g.AltPath != alt || len(g.Targets) != 4 || g.Targets[0].Slot.Name != "ills-full" || g.Targets[0].W != 256 ||
		g.Targets[0].RefPath != "unit/img/unit_ills_full_10011.png" {
		t.Fatalf("draft: %+v %v", g, err)
	}
	refs, err := f.s.GenerationReferences(ctx, d.ID, art)
	if err != nil || refKeys(refs) != "game:unit/img/unit_ills_full_10011.png game:unit/img/unit_ills_full_10012.png" ||
		refs[0].Source != "unit:10011" || refs[0].Preview != "/content/unit/img/unit_ills_full_10011.png" {
		t.Fatalf("artwork references: %+v %v", refs, err)
	}
	if b, err := f.s.GenerationReferenceData(ctx, d.ID, refs[1].Key); err != nil || len(b) == 0 {
		t.Fatalf("reference data: %v", err)
	}
	for _, key := range []string{"game:unit/img/../x.png", "game:item/x.png", "other"} {
		if _, err := f.s.GenerationReferenceData(ctx, d.ID, key); err == nil {
			t.Fatalf("%s read", key)
		}
	}

	// The refusals.
	for _, c := range []struct{ slot, want string }{
		{alt, "The alternate artwork of this unit is off"},
		{"unit/img/unit_ills_battle_" + d.Ident + ".png", "This draft has no slot content/unit/img/unit_ills_battle_"},
	} {
		if _, _, err := f.s.GenerationTarget(ctx, d.ID, c.slot); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.slot, err)
		}
	}
	if _, _, err := f.s.GenerationTarget(ctx, 9999, art); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing draft: %v", err)
	}
	if _, err := f.s.UseGenerated(ctx, f.actor, d.ID, art, opaquePNG(t, 300, 300), strings.Repeat("a", 64), false); !errors.Is(err, ErrOpaque) {
		t.Fatalf("opaque used: %v", err)
	}

	// Used as the artwork: fitted to the template's 256 × 256, UN2 redone, source recorded.
	before, _ := f.s.Get(ctx, d.ID)
	oldBattle, _ := before.File("ills-battle")
	cand := figurePNG(t, 900, 1200, 200, 100, 700, 1150)
	sha := shaHex(cand)
	res, err := f.s.UseGenerated(ctx, f.actor, d.ID, art, cand, sha, false)
	if err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	full, _ := d.File("ills-full")
	battle, okB := d.File("ills-battle")
	thumb, okT := d.File("ills-thum")
	if full.AICandidate() != sha || full.Width != 256 || full.Height != 256 || full.SHA != res.SHA || res.Fit.ImageH != 256 {
		t.Fatalf("artwork file: %+v %+v", full, res)
	}
	if !okB || !okT || battle.Source != SourceGenerated || thumb.Source != SourceGenerated || battle.SHA == oldBattle.SHA {
		t.Fatalf("portrait and thumbnail redone: %+v %+v (before %s)", battle, thumb, oldBattle.SHA)
	}
	if d.Form.Get("square") == before.Form.Get("square") && before.Form.Get("square") != "" {
		t.Fatalf("square redone: %s", d.Form.Get("square"))
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.file.upload' AND target_id = $1;", "content/"+art); n != 1 {
		t.Fatalf("upload audited: %d", n)
	}
	refs, _ = f.s.GenerationReferences(ctx, d.ID, art)
	if !strings.HasPrefix(refKeys(refs), "draft:ills-full game:unit/img/unit_ills_full_10011.png") || refs[0].Source != "draft:"+strconv.FormatInt(d.ID, 10)+":ills-full" {
		t.Fatalf("the draft's artwork first: %s", refKeys(refs))
	}

	// AA4: the alternate artwork turned on; its canvas is the unit's artwork (the draft's).
	on := d.Form.Clone()
	on["alt_art"] = altOn
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, on); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	_, tgt, err := f.s.GenerationTarget(ctx, d.ID, alt)
	if err != nil || !tgt.Alt || tgt.W != 256 || tgt.RefPath != "draft:ills-full" {
		t.Fatalf("alternate target: %+v %v", tgt, err)
	}
	refs, _ = f.s.GenerationReferences(ctx, d.ID, alt)
	if refKeys(refs) != "draft:ills-full game:unit/img/unit_ills_full_10012.png game:unit/img/unit_ills_full_10011.png game:unit/img/unit_ills_full_10012_2.png" ||
		refs[3].Source != "unit:10012:2" {
		t.Fatalf("alternate references: %s", refKeys(refs))
	}
	if _, err := f.s.UseGenerated(ctx, f.actor, d.ID, alt, figurePNG(t, 500, 400, 100, 20, 400, 390), strings.Repeat("b", 64), false); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	altFull, _ := d.File("alt-full")
	altBattle, okB := d.File("alt-battle")
	altThumb, okT := d.File("alt-thum")
	if altFull.AICandidate() != strings.Repeat("b", 64) || altFull.Width != 256 || !okB || !okT || altBattle.Source != SourceGenerated ||
		altThumb.Source != SourceGenerated || d.Form.Get("alt_square") == "" || d.Form.Get("alt_frame_sheet") == d.Form.Get("frame_sheet") {
		t.Fatalf("alternate files and frames redone: %+v %+v %v", altFull, altBattle, d.Form)
	}

	// A published file is never replaced.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 5 WHERE draft_id = $1 AND slot = 'ills-full';", d.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.GenerationTarget(ctx, d.ID, art); err == nil || !strings.Contains(err.Error(), "is published") {
		t.Fatalf("frozen: %v", err)
	}
	if g, _ := f.s.GenerationDraft(ctx, d.ID); !g.Targets[0].Frozen || g.Targets[1].Frozen {
		t.Fatalf("frozen flags: %+v", g.Targets)
	}
}

// TestGenerationAltArtKind (IG6 on AA5) checks a game unit's alternate artwork: its single
// slot, its references (the unit's artwork), its canvas (the unit's artwork), and "use": the
// "_2" artwork, its portrait, thumbnails ("_100" too) and frames follow; a token has no slot.
func TestGenerationAltArtKind(t *testing.T) {
	f := altKindFixture(t)
	form, err := f.s.NewForm(ctx, altArtKindID, "10017")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Create(ctx, f.actor, altArtKindID, form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	alt := "unit/img/unit_ills_full_10017_2.png"
	g, err := f.s.GenerationDraft(ctx, d.ID)
	if err != nil || g.Kind != altArtKindID || g.Name != "Ignis Halcyon Vargas" || g.Element.ID != "Fire" || len(g.Targets) != 1 ||
		!g.Targets[0].Alt || g.Targets[0].Slot.Path != alt || g.Targets[0].W != 256 || g.Targets[0].RefPath != "unit/img/unit_ills_full_10017.png" {
		t.Fatalf("draft: %+v %v", g, err)
	}
	refs, err := f.s.GenerationReferences(ctx, d.ID, alt)
	if err != nil || refKeys(refs) != "game:unit/img/unit_ills_full_10017.png" {
		t.Fatalf("references: %+v %v", refs, err)
	}
	before := d.Form.Get("alt_frame_sheet")
	if _, err := f.s.UseGenerated(ctx, f.actor, d.ID, alt, figurePNG(t, 800, 1000, 200, 100, 600, 990), strings.Repeat("c", 64), false); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	full, _ := d.File("alt-full")
	thumb100, ok100 := d.File("alt-thum100")
	battle, okB := d.File("alt-battle")
	if full.AICandidate() != strings.Repeat("c", 64) || full.Width != 256 || full.Height != 256 || !ok100 || thumb100.Source != SourceGenerated ||
		!okB || battle.Source != SourceGenerated || d.Form.Get("alt_frame_sheet") == before || d.Form.Get("alt_square") == "" {
		t.Fatalf("alternate files and frames: %+v %+v %v", full, thumb100, d.Form)
	}

	// A token: nothing to fill.
	tok := f.token("9001", "Atelier Token", false)
	if _, _, err := f.s.GenerationTarget(ctx, tok.ID, alt); err == nil || !strings.Contains(err.Error(), "no image that AI generation can fill") {
		t.Fatalf("token: %v", err)
	}
}
