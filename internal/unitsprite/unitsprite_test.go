package unitsprite

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/i18n"
	"bfserver/internal/unitanim"
)

// figure returns a w × h character (a red rectangle, the head lighter, the sword on the left) in
// the middle of a transparent (w + 2m) × (h + 2m) image.
func figure(w, h, m int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w+2*m, h+2*m))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{200, 40, 40, 255}
			if y < h/4 {
				c = color.NRGBA{240, 200, 170, 255}
			}
			if x < w/5 && y > h/3 && y < h/2 {
				c = color.NRGBA{220, 220, 230, 255}
			}
			img.SetNRGBA(m+x, m+y, c)
		}
	}
	return img
}

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestParams checks the default settings, their text, parsing and its rejections.
func TestParams(t *testing.T) {
	d := Defaults()
	if d.String() != "size:0|flip:0|breath:2|walk:hop|rush:12|lean:6|color:#78aaff|intensity:80" {
		t.Fatalf("defaults: %s", d)
	}
	// The keys and walks written before 2026-12-06 (French) are still read.
	p, errs := Parse("taille:120|retourner:1|respiration:4|marche:glissement|ruee:30|penche:12|couleur:FF8800|intensite:55")
	if len(errs) > 0 || p.Height != 120 || !p.Flip || p.Breath != 4 || p.Walk != WalkGlide || p.Rush != 30 || p.Lean != 12 ||
		p.Color != (color.NRGBA{255, 136, 0, 255}) || p.Intensity != 55 {
		t.Fatalf("parsing: %+v %v", p, errs)
	}
	if p2, errs := Parse("size:120|flip:1|breath:4|walk:glide|rush:30|lean:12|color:FF8800|intensity:55"); len(errs) > 0 || p2 != p {
		t.Fatalf("parsing (English keys): %+v %v", p2, errs)
	}
	if again, _ := Parse(p.String()); again != p {
		t.Fatalf("round trip: %+v", again)
	}
	if p, errs := Parse("size:auto|color:#123456"); len(errs) > 0 || p.Height != 0 || p.Hex() != "#123456" || p.Breath != 2 {
		t.Fatalf("auto: %+v %v", p, errs)
	}
	_, errs = Parse("size:8|breath:9|walk:vol|rush:-1|lean:45|color:bleu|intensity:101|flip:peut-être|vitesse:3")
	var keys []string
	for _, e := range errs {
		keys = append(keys, e.Key)
	}
	if strings.Join(keys, ",") != "size,breath,walk,rush,lean,color,intensity,flip," {
		t.Fatalf("rejections: %v", errs)
	}
	if !strings.Contains(errs[0].Msg.In("en"), "Size: an integer from 16 to 512") {
		t.Fatalf("message: %q", errs[0].Msg)
	}
	// The French catalog localizes the setting's name given as an argument.
	if !strings.Contains(errs[0].Msg.In("fr"), "Taille : un nombre entier de 16 à 512") {
		t.Fatalf("French message: %q", errs[0].Msg.In("fr"))
	}
}

// TestDecode checks a transparent PNG cropped; a JPEG, a GIF, an opaque background, an empty or
// too large image rejected, each with its reason.
func TestDecode(t *testing.T) {
	fig, err := Decode(pngBytes(t, figure(30, 50, 7)))
	if err != nil || fig.Rect.Dx() != 30 || fig.Rect.Dy() != 50 {
		t.Fatalf("cropped: %v %v", fig.Rect, err)
	}
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, figure(10, 10, 2), nil)
	opaque := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for i := range opaque.Pix {
		opaque.Pix[i] = 255
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"jpeg":    {jb.Bytes(), "JPEG"},
		"gif":     {[]byte("GIF89a…"), "GIF"},
		"other":   {[]byte("hello"), "not a PNG"},
		"empty":   {nil, "empty"},
		"opaque":  {pngBytes(t, opaque), "four corners are opaque"},
		"nothing": {pngBytes(t, image.NewNRGBA(image.Rect(0, 0, 20, 20))), "nothing visible"},
		"large":   {pngBytes(t, image.NewNRGBA(image.Rect(0, 0, MaxSide+1, 1))), "4096 per side"},
	} {
		if _, err := Decode(c.data); err == nil || !strings.Contains(i18n.Localize("en", err), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestPrepare checks the proposed height, whole-number enlargement without blur, reduction,
// flipping, the bounded width.
func TestPrepare(t *testing.T) {
	for h, want := range map[int]int{20: 80, 30: 120, 40: 120, 47: 141, 48: 48, 100: 100, 256: 256, 300: 160, 1000: 160, 10: 40} {
		if got := AutoHeight(h); got != want {
			t.Errorf("AutoHeight(%d) = %d, want %d", h, got, want)
		}
	}
	fig, _ := Decode(pngBytes(t, figure(10, 30, 1)))
	big, p, err := Prepare(fig, Defaults())
	if err != nil || p.Height != 120 || big.Rect.Dx() != 40 || big.Rect.Dy() != 120 {
		t.Fatalf("magnified: %v %+v %v", big.Rect, p, err)
	}
	// Four times, nearest neighbor: each source pixel makes an identical 4 × 4 square.
	for y := 0; y < 120; y++ {
		for x := 0; x < 40; x++ {
			if big.NRGBAAt(x, y) != fig.NRGBAAt(x/4, y/4) {
				t.Fatalf("pixel (%d, %d): %v, want %v", x, y, big.NRGBAAt(x, y), fig.NRGBAAt(x/4, y/4))
			}
		}
	}
	small, _, _ := Prepare(fig, Params{Height: 15})
	if small.Rect.Dx() != 5 || small.Rect.Dy() != 15 || small.NRGBAAt(2, 14).A != 255 {
		t.Fatalf("reduced: %v %v", small.Rect, small.NRGBAAt(2, 14))
	}
	flipped, _, _ := Prepare(fig, Params{Height: 30, Flip: true})
	if flipped.NRGBAAt(9, 12) != fig.NRGBAAt(0, 12) || flipped.NRGBAAt(0, 12) != fig.NRGBAAt(9, 12) {
		t.Fatal("flip")
	}
	wide, _ := Decode(pngBytes(t, figure(300, 20, 1)))
	if _, _, err := Prepare(wide, Params{Height: 100}); err == nil || !strings.Contains(i18n.Localize("en", err), "1500 wide") {
		t.Fatalf("too wide: %v", err)
	}
}

// parsed returns the result's frame layout and sequences, read by unitanim.
func parsed(t *testing.T, res *Result) ([]unitanim.Frame, map[string][]unitanim.Step) {
	t.Helper()
	frames, err := unitanim.ParseCGG(res.CGG)
	if err != nil {
		t.Fatal(err)
	}
	seqs := map[string][]unitanim.Step{}
	for name, b := range res.CGS {
		if seqs[name], err = unitanim.ParseCGS(b); err != nil {
			t.Fatal(err)
		}
	}
	return frames, seqs
}

// starts returns the instant when each step of steps starts.
func starts(steps []unitanim.Step) []int {
	out, t := []int{}, 0
	for _, s := range steps {
		out = append(out, t)
		t += s.Ticks
	}
	return out
}

func total(steps []unitanim.Step) int {
	n := 0
	for _, s := range steps {
		n += s.Ticks
	}
	return n
}

// TestBuild checks the sprite sheet, the frame layout and the three animations of a sprite; the
// lightning bolt strikes at each hit of the template, the attack lasts as long as the template's;
// breathing moves the upper body; the effects are additive; the leaning rush is a free
// rotation; everything composes.
func TestBuild(t *testing.T) {
	data := pngBytes(t, figure(36, 72, 5))
	res, err := Make(data, Defaults(), Timing{Hits: []int{26, 44, 62}, End: 110}, []string{"idle", "move", "atk"})
	if err != nil {
		t.Fatal(err)
	}
	if res.W > SafeSheet || res.H > SafeSheet || res.Fig != image.Pt(36, 72) || res.Params.Height != 72 {
		t.Fatalf("sprite sheet %d × %d, character %v, %+v", res.W, res.H, res.Fig, res.Params)
	}
	frames, seqs := parsed(t, res)
	atk := seqs["atk"]
	if total(atk) != 110 {
		t.Fatalf("attack of %d sixtieths, want 110", total(atk))
	}
	// The lightning bolt (an opaque additive piece, the tallest) strikes at the instants of the
	// hits.
	var bolts []int
	at := starts(atk)
	for i, s := range atk {
		for _, p := range frames[s.Frame].Parts {
			if p.Blend == unitanim.BlendAdd && p.Src.Dy() > 72 && p.Opacity == 80 {
				bolts = append(bolts, at[i])
			}
		}
	}
	if !slices.Equal(bolts, []int{26, 44, 62}) || !slices.Equal(res.Impacts, bolts) {
		t.Fatalf("bolts at %v (hits %v), want 26, 44, 62", bolts, res.Impacts)
	}
	// The leaning rush: the body turned by 6° (free rotation), placed by its center in front of the
	// anchor.
	free := 0
	for _, s := range atk {
		for _, p := range frames[s.Frame].Parts {
			if p.Rotate == 6 {
				free++
				if p.X >= 0 || p.Y > -30 || p.Y < -45 {
					t.Fatalf("leaning body placed at %d, %d", p.X, p.Y)
				}
			}
		}
	}
	if free == 0 {
		t.Fatal("no free rotation")
	}
	// Idle: four steps of 10, the upper body moves down from 0 to 1 pixel (2% of 72); two pieces
	// and the shadow.
	idle := seqs["idle"]
	if len(idle) != 4 || total(idle) != 40 || len(frames[idle[0].Frame].Parts) != 3 {
		t.Fatalf("idle: %+v", idle)
	}
	if y0, y2 := frames[idle[0].Frame].Parts[0].Y, frames[idle[2].Frame].Parts[0].Y; y0 != -72 || y2 != -71 {
		t.Fatalf("breathing: %d then %d", y0, y2)
	}
	if move := seqs["move"]; len(move) != 4 || total(move) != 16 || frames[move[2].Frame].Parts[0].Y != -72-3 {
		t.Fatalf("walk: %+v, jump %d", move, frames[move[2].Frame].Parts[0].Y)
	}
	sp, err := unitanim.New(res.Sheet, res.CGG)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range res.CGS {
		q, err := sp.Sequence(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// The character's feet are on the anchor: the bottom of the idle frame is at the anchor
		// (the shadow goes 1 pixel below it, plus half its height).
		if name == "idle" && (q.Layout.H-q.Layout.Origin.Y > 6 || q.Layout.Origin.Y < 72) {
			t.Fatalf("idle: %+v", q.Layout)
		}
	}
}

// TestBuildVariants checks without effects or breathing, glide, flipped, another sequence;
// tight hits keep the lightning bolt at the instant of each.
func TestBuildVariants(t *testing.T) {
	data := pngBytes(t, figure(20, 40, 2))
	p := Defaults()
	p.Intensity, p.Breath, p.Walk, p.Lean = 0, 0, WalkGlide, 10
	res, err := Make(data, p, Timing{Hits: []int{0, 3, 4, 10, 40}}, []string{"idle", "atk", "stand"})
	if err != nil {
		t.Fatal(err)
	}
	frames, seqs := parsed(t, res)
	for _, f := range frames {
		for _, pt := range f.Parts {
			if pt.Blend != unitanim.BlendNormal {
				t.Fatal("an additive effect without intensity")
			}
		}
	}
	if len(seqs["idle"]) != 1 || seqs["idle"][0].Ticks != 40 || string(res.CGS["stand"]) != string(res.CGS["idle"]) {
		t.Fatalf("motionless idle: %+v", seqs["idle"])
	}
	if !slices.Equal(res.Impacts, []int{0, 3, 4, 10, 40}) || total(seqs["atk"]) != 80 {
		t.Fatalf("tight hits: %v, %d sixtieths", res.Impacts, total(seqs["atk"]))
	}
	glide := Defaults()
	glide.Walk = WalkGlide
	res, err = Make(data, glide, Timing{}, []string{"move", "atk"})
	if err != nil {
		t.Fatal(err)
	}
	frames, seqs = parsed(t, res)
	if p := frames[seqs["move"][0].Frame].Parts[0]; p.Rotate != 6 {
		t.Fatalf("leaning glide: %+v", p)
	}
	if !slices.Equal(res.Impacts, []int{DefaultHit}) || total(seqs["atk"]) != DefaultHit+40 {
		t.Fatalf("without hits: %v, %d", res.Impacts, total(seqs["atk"]))
	}
	// A lightning color: the arc carries its hues.
	red := Defaults()
	red.Color = color.NRGBA{255, 0, 0, 255}
	a := arc(64, red.Color)
	found := false
	for i := 0; i+3 < len(a.Pix); i += 4 {
		if a.Pix[i] > 200 && a.Pix[i+1] < 60 && a.Pix[i+3] > 200 {
			found = true
		}
	}
	if !found {
		t.Fatal("the arc does not have the chosen color")
	}
}

// TestPack checks pieces under 2,048 per side; beyond 4,096, a rejection.
func TestPack(t *testing.T) {
	rects, w, h, err := pack([]image.Point{{100, 50}, {30, 80}, {60, 60}})
	if err != nil || w > 200 || h > 200 {
		t.Fatalf("%v %d × %d %v", rects, w, h, err)
	}
	for i, a := range rects {
		for j, b := range rects {
			if i != j && a.Inset(-1).Overlaps(b) {
				t.Fatalf("%v and %v touch", a, b)
			}
		}
	}
	if _, _, _, err := pack([]image.Point{{5000, 10}}); err == nil {
		t.Fatal("too wide accepted")
	}
}
