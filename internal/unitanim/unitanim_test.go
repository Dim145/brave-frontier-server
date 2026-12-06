package unitanim

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// Test sprite sheet, 8 x 8:
//
//	(0,0) 3 x 2   R G B      (4,0) 2 x 2 white      (6,0) 2 x 2 green
//	              Y C M      (4,2) 2 x 2 black      (6,2) 2 x 2 red
//	(0,4) 2 x 2 half-transparent red (alpha 128)
var (
	cR = color.NRGBA{255, 0, 0, 255}
	cG = color.NRGBA{0, 255, 0, 255}
	cB = color.NRGBA{0, 0, 255, 255}
	cY = color.NRGBA{255, 255, 0, 255}
	cC = color.NRGBA{0, 255, 255, 255}
	cM = color.NRGBA{255, 0, 255, 255}
	cW = color.NRGBA{255, 255, 255, 255}
	cK = color.NRGBA{0, 0, 0, 255}
	c0 = color.NRGBA{}
)

func testSheetImage() *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i, c := range []color.NRGBA{cR, cG, cB, cY, cC, cM} {
		m.SetNRGBA(i%3, i/3, c)
	}
	fill := func(x, y int, c color.NRGBA) {
		for dy := 0; dy < 2; dy++ {
			for dx := 0; dx < 2; dx++ {
				m.SetNRGBA(x+dx, y+dy, c)
			}
		}
	}
	fill(4, 0, cW)
	fill(4, 2, cK)
	fill(6, 0, cG)
	fill(6, 2, cR)
	fill(0, 4, color.NRGBA{255, 0, 0, 128})
	return m
}

func encodePNG(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Rectangles of the test sprite sheet.
var (
	srcRGB   = image.Rect(0, 0, 3, 2)
	srcWhite = image.Rect(4, 0, 6, 2)
	srcBlack = image.Rect(4, 2, 6, 4)
	srcGreen = image.Rect(6, 0, 8, 2)
	srcRed   = image.Rect(6, 2, 8, 4)
	srcHalf  = image.Rect(0, 4, 2, 6)
)

func part(x, y int, src image.Rectangle) Part {
	return Part{X: x, Y: y, Opacity: 100, Src: src}
}

// cggText writes a CGG like the game: trailing comma, CRLF.
func cggText(frames ...[]Part) []byte {
	var b strings.Builder
	for _, parts := range frames {
		fmt.Fprintf(&b, "0,%d,", len(parts))
		for _, p := range parts {
			fmt.Fprintf(&b, "%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,", p.X, p.Y, p.Flip, p.Blend, p.Opacity, p.Rotate,
				p.Src.Min.X, p.Src.Min.Y, p.Src.Dx(), p.Src.Dy(), p.Page)
		}
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

func cgsText(steps ...Step) []byte {
	var b strings.Builder
	for _, s := range steps {
		fmt.Fprintf(&b, "%d,%d,%d,%d,\r\n", s.Frame, s.DX, s.DY, s.Ticks)
	}
	return []byte(b.String())
}

// sequence returns the sequence of the steps over the frames of the test sprite sheet.
func sequence(t *testing.T, frames [][]Part, steps ...Step) *Sequence {
	t.Helper()
	sp, err := New(encodePNG(t, testSheetImage()), cggText(frames...))
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) == 0 {
		steps = []Step{{Frame: 0, Ticks: 6}}
	}
	q, err := sp.Sequence(cgsText(steps...))
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// grid: the expected pixels, row by row.
func checkPixels(t *testing.T, name string, img *image.NRGBA, want [][]color.NRGBA) {
	t.Helper()
	if img.Rect.Dy() != len(want) || img.Rect.Dx() != len(want[0]) {
		t.Fatalf("%s: image of %d x %d, want %d x %d", name, img.Rect.Dx(), img.Rect.Dy(), len(want[0]), len(want))
	}
	for y, row := range want {
		for x, c := range row {
			if got := img.NRGBAAt(x, y); got != c {
				t.Errorf("%s: pixel (%d, %d) = %v, want %v", name, x, y, got, c)
			}
		}
	}
}

func TestParseCGG(t *testing.T) {
	frames, err := ParseCGG([]byte("\xef\xbb\xbf0,2,-24,-111,1,0,100,0,1210,220,50,40,0,5,6,3,1,80,-90,10,20,30.0,40,1,\r\n\r\n7,0,\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 || len(frames[0].Parts) != 2 || len(frames[1].Parts) != 0 || frames[1].Anchor != 7 {
		t.Fatalf("frames read: %+v", frames)
	}
	want := Part{X: -24, Y: -111, Flip: FlipH, Blend: BlendNormal, Opacity: 100, Rotate: 0, Src: image.Rect(1210, 220, 1260, 260)}
	if frames[0].Parts[0] != want {
		t.Errorf("first part: %+v, want %+v", frames[0].Parts[0], want)
	}
	want = Part{X: 5, Y: 6, Flip: FlipBoth, Blend: BlendAdd, Opacity: 80, Rotate: -90, Src: image.Rect(10, 20, 40, 60), Page: 1}
	if frames[0].Parts[1] != want {
		t.Errorf("second part: %+v, want %+v", frames[0].Parts[1], want)
	}
	for name, bad := range map[string]string{
		"empty":           "",
		"missing field":   "0,1,1,2,0,0,100,0,0,0,2,\r\n",
		"extra field":     "0,1,1,2,0,0,100,0,0,0,2,2,0,9,\r\n",
		"not a number":    "0,1,1,2,0,0,100,x,0,0,2,2,0,\r\n",
		"negative count":  "0,-1,\r\n",
		"negative size":   "0,1,1,2,0,0,100,0,0,0,-2,2,0,\r\n",
		"oversized value": "0,1,99999999,2,0,0,100,0,0,0,2,2,0,\r\n",
		"too many parts":  "0,2000,\r\n",
	} {
		if _, err := ParseCGG([]byte(bad)); err == nil {
			t.Errorf("CGG %s: accepted", name)
		}
	}
	if _, err := ParseCGG([]byte(strings.Repeat("0,0,\n", maxFrames+1))); !errors.Is(err, ErrFormat) {
		t.Errorf("CGG too long: %v", err)
	}
}

func TestParseCGS(t *testing.T) {
	steps, err := ParseCGS([]byte("0,0,0,12,\r\n3,-4,5,6,\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0] != (Step{Frame: 0, Ticks: 12}) || steps[1] != (Step{Frame: 3, DX: -4, DY: 5, Ticks: 6}) {
		t.Fatalf("steps read: %+v", steps)
	}
	for name, bad := range map[string]string{"empty": "\r\n", "three fields": "0,0,12,\r\n", "five fields": "0,0,0,12,1,\r\n", "text": "a,0,0,12,\r\n"} {
		if _, err := ParseCGS([]byte(bad)); err == nil {
			t.Errorf("CGS %s: accepted", name)
		}
	}
}

func TestFlips(t *testing.T) {
	for _, tc := range []struct {
		flip int
		want [][]color.NRGBA
	}{
		{FlipNone, [][]color.NRGBA{{cR, cG, cB}, {cY, cC, cM}}},
		{FlipH, [][]color.NRGBA{{cB, cG, cR}, {cM, cC, cY}}},
		{FlipV, [][]color.NRGBA{{cY, cC, cM}, {cR, cG, cB}}},
		{FlipBoth, [][]color.NRGBA{{cM, cC, cY}, {cB, cG, cR}}},
	} {
		p := part(0, 0, srcRGB)
		p.Flip = tc.flip
		checkPixels(t, fmt.Sprintf("flip %d", tc.flip), sequence(t, [][]Part{{p}}).Frame(0), tc.want)
	}
}

func TestRotations(t *testing.T) {
	// Counter-clockwise: the right edge of the part goes to the top.
	ccw := [][]color.NRGBA{{cB, cM}, {cG, cC}, {cR, cY}}
	cw := [][]color.NRGBA{{cY, cR}, {cC, cG}, {cM, cB}}
	half := [][]color.NRGBA{{cM, cC, cY}, {cB, cG, cR}}
	same := [][]color.NRGBA{{cR, cG, cB}, {cY, cC, cM}}
	for _, tc := range []struct {
		rot  int
		want [][]color.NRGBA
	}{{90, ccw}, {-270, ccw}, {-90, cw}, {270, cw}, {180, half}, {-180, half}, {0, same}, {360, same}, {450, ccw}} {
		// 360 and 450 are placed by their centre (TestFreePlacement); alone here, the part
		// fills the box.
		p := part(0, 0, srcRGB)
		p.Rotate = tc.rot
		q := sequence(t, [][]Part{{p}})
		checkPixels(t, fmt.Sprintf("rotation %d", tc.rot), q.Frame(0), tc.want)
	}
}

// barSheet is a 21 x 5 bar, red on the left (columns 0 to 8), white in the middle (9 to
// 11), blue on the right (12 to 20); srcBar is its rectangle.
var srcBar = image.Rect(0, 0, 21, 5)

func barSheet(t *testing.T) []byte {
	t.Helper()
	m := image.NewNRGBA(srcBar)
	for y := 0; y < 5; y++ {
		for x := 0; x < 21; x++ {
			c := cR
			if x >= 12 {
				c = cB
			} else if x >= 9 {
				c = cW
			}
			m.SetNRGBA(x, y, c)
		}
	}
	return encodePNG(t, m)
}

// A free angle (batch UN3): the client places the part by its centre, at (x, y), and turns it
// by the exact angle, counter-clockwise (seen on the emulator: arrows at 30° and 45°,
// a private study § 3). Here the bar, centred on the anchor.
func TestFreeRotation(t *testing.T) {
	for _, tc := range []struct {
		rot, flip   int
		w, h        int
		origin      image.Point
		up, down    image.Point // relative to the anchor: 8 pixels from the centre, towards the top right and the bottom right
		left        image.Point // 8 pixels from the centre, on the other side of up
		upC, downC  color.NRGBA
		leftC, midC color.NRGBA
	}{
		// 30°: the blue end rises to the right, the red one goes down to the left; nothing
		// bottom right.
		{rot: 30, w: 20, h: 14, origin: image.Pt(10, 7), up: image.Pt(6, -4), down: image.Pt(6, 4), left: image.Pt(-7, 3),
			upC: cB, downC: c0, leftC: cR, midC: cW},
		{rot: 45, w: 18, h: 18, origin: image.Pt(9, 9), up: image.Pt(5, -6), down: image.Pt(5, 5), left: image.Pt(-6, 5),
			upC: cB, downC: c0, leftC: cR, midC: cW},
		// −30°: clockwise, the blue end goes down.
		{rot: -30, w: 20, h: 14, origin: image.Pt(10, 7), up: image.Pt(6, -5), down: image.Pt(6, 3), left: image.Pt(-7, -4),
			upC: c0, downC: cB, leftC: cR, midC: cW},
		// Flipped in the sprite sheet, then turned: the red goes to the right, and rises.
		{rot: 30, flip: FlipH, w: 20, h: 14, origin: image.Pt(10, 7), up: image.Pt(6, -4), down: image.Pt(6, 4), left: image.Pt(-7, 3),
			upC: cR, downC: c0, leftC: cB, midC: cW},
	} {
		name := fmt.Sprintf("%d°, flip %d", tc.rot, tc.flip)
		p := part(0, 0, srcBar)
		p.Rotate, p.Flip = tc.rot, tc.flip
		sp, err := New(barSheet(t), cggText([]Part{p}))
		if err != nil {
			t.Fatal(err)
		}
		q, err := sp.Sequence(cgsText(Step{Frame: 0, Ticks: 6}))
		if err != nil {
			t.Fatal(err)
		}
		if q.Layout.W != tc.w || q.Layout.H != tc.h || q.Layout.Origin != tc.origin {
			t.Errorf("%s: frame %d x %d, anchor %v; want %d x %d, %v", name, q.Layout.W, q.Layout.H, q.Layout.Origin, tc.w, tc.h, tc.origin)
			continue
		}
		img := q.Frame(0)
		at := func(where string, d image.Point, want color.NRGBA) {
			t.Helper()
			if got := img.NRGBAAt(tc.origin.X+d.X, tc.origin.Y+d.Y); got != want {
				t.Errorf("%s, %s (%d, %d): %v, want %v", name, where, d.X, d.Y, got, want)
			}
		}
		at("centre", image.Point{}, tc.midC) // placed by its centre: the middle column on the anchor
		at("top", tc.up, tc.upC)
		at("bas", tc.down, tc.downC)
		at("other end", tc.left, tc.leftC)
		// The corners of the box are empty: the part is tilted, not rounded to the quarter
		// turn.
		for _, c := range []image.Point{{0, 0}, {tc.w - 1, 0}, {0, tc.h - 1}, {tc.w - 1, tc.h - 1}} {
			if got := img.NRGBAAt(c.X, c.Y); got != c0 {
				t.Errorf("%s: corner (%d, %d) painted: %v", name, c.X, c.Y, got)
			}
		}
		// No invented colour, and as many pixels as the bar has, give or take rounding.
		n := 0
		for y := 0; y < tc.h; y++ {
			for x := 0; x < tc.w; x++ {
				switch img.NRGBAAt(x, y) {
				case c0:
				case cR, cW, cB:
					n++
				default:
					t.Fatalf("%s: pixel (%d, %d) of an unexpected color %v", name, x, y, img.NRGBAAt(x, y))
				}
			}
		}
		if n < 21*5-12 || n > 21*5+12 {
			t.Errorf("%s: %d pixels painted, want about %d", name, n, 21*5)
		}
	}
}

// Quarter turns keep the corner; any other angle, even a multiple of 90, is placed by its
// centre (the client keeps the corner only for 0, ±90, ±180, ±270).
func TestFreePlacement(t *testing.T) {
	red := part(0, 0, srcRed)
	red.Rotate = 360 // centred on (0, 0): from (−1, −1) to (1, 1)
	q := sequence(t, [][]Part{{part(0, 0, srcWhite), red}})
	if q.Layout.Origin != image.Pt(1, 1) {
		t.Fatalf("anchor %v, want (1, 1)", q.Layout.Origin)
	}
	checkPixels(t, "360°", q.Frame(0), [][]color.NRGBA{{cR, cR, c0}, {cR, cW, cW}, {c0, cW, cW}})

	rgb := part(0, 0, srcRGB)
	rgb.Rotate = 450 // a quarter turn, 2 x 3, centred on (0, 0): from (−1, −2) to (1, 1)
	q = sequence(t, [][]Part{{rgb, part(0, 0, srcBlack)}})
	if q.Layout.Origin != image.Pt(1, 2) {
		t.Fatalf("450°: anchor %v, want (1, 2)", q.Layout.Origin)
	}
	checkPixels(t, "450°", q.Frame(0), [][]color.NRGBA{{cB, cM, c0}, {cG, cC, c0}, {cR, cY, cK}, {c0, cK, cK}})

	// The box of a free angle: Measure computes it like the rendering.
	p := part(-4, 3, srcBar)
	p.Rotate = 30
	frames, err := ParseCGG(cggText([]Part{p}))
	if err != nil {
		t.Fatal(err)
	}
	l, err := Measure(frames, cgsText(Step{Frame: 0, Ticks: 6}))
	if err != nil || l.W != 20 || l.H != 14 || l.Origin != image.Pt(14, 4) {
		t.Errorf("Measure: %+v %v, want 20 x 14, anchor (14, 4)", l, err)
	}
}

// A sequence where no step lasts (batch UN3): the walk of 10011, "12,0,0,0", which the game
// shows: a still frame, its first step whose frame exists.
func TestZeroDuration(t *testing.T) {
	frames := make([][]Part, 13)
	for i := range frames {
		frames[i] = []Part{part(0, 0, srcWhite)}
	}
	frames[12] = []Part{part(-1, -2, srcRGB)}
	sp, err := New(encodePNG(t, testSheetImage()), cggText(frames...))
	if err != nil {
		t.Fatal(err)
	}
	walk := []byte("12,0,0,0,\r\n") // the game file, byte for byte
	q, err := sp.Sequence(walk)
	if err != nil {
		t.Fatalf("zero-duration walk: %v", err)
	}
	if q.Len() != 1 || q.Ticks(0) != 0 || q.Layout.Ticks != 0 || q.Layout.Steps != 1 || q.Layout.W != 3 || q.Layout.H != 2 ||
		q.Layout.Origin != image.Pt(1, 2) {
		t.Fatalf("walk: %d steps, %+v", q.Len(), q.Layout)
	}
	checkPixels(t, "walk", q.Frame(0), [][]color.NRGBA{{cR, cG, cB}, {cY, cC, cM}})
	q.Pause(42) // a still frame stays one
	if q.Layout.Ticks != 0 || q.Ticks(0) != 0 {
		t.Errorf("pause on a still image: %+v", q.Layout)
	}
	types := chunkTypes(readChunks(t, q.APNG()))
	if len(types) != 3 || types[1] != "IDAT" {
		t.Errorf("walk: chunks %v, want an ordinary PNG", types)
	}
	parsed, err := ParseCGG(cggText(frames...))
	if err != nil {
		t.Fatal(err)
	}
	if l, err := Measure(parsed, walk); err != nil || l != q.Layout {
		t.Errorf("Measure: %+v %v, want %+v", l, err, q.Layout)
	}

	// The first zero-duration step whose frame exists; a step that lasts wins.
	q, err = sp.Sequence(cgsText(Step{Frame: 40, Ticks: 0}, Step{Frame: 12, DX: 1, Ticks: 0}, Step{Frame: 0, Ticks: 0}))
	if err != nil || q.Len() != 1 || q.Layout.Origin != image.Pt(0, 2) {
		t.Fatalf("still first step: %v", err)
	}
	q, err = sp.Sequence(cgsText(Step{Frame: 12, Ticks: 0}, Step{Frame: 0, Ticks: 4}))
	if err != nil || q.Len() != 1 || q.Layout.Ticks != 4 || q.Layout.W != 2 {
		t.Fatalf("a step that lasts: %v %+v", err, q.Layout)
	}
}

// The flip applies in the sprite sheet, before the rotation: a part flipped vertically then
// turned a quarter turn is the horizontal mirror of the same part turned alone (this is how
// the game makes the two halves of a breath).
func TestFlipThenRotate(t *testing.T) {
	p := part(0, 0, srcRGB)
	p.Flip, p.Rotate = FlipH, 90
	checkPixels(t, "flipped then rotated", sequence(t, [][]Part{{p}}).Frame(0), [][]color.NRGBA{{cR, cY}, {cG, cC}, {cB, cM}})
	p.Flip, p.Rotate = FlipV, -90
	checkPixels(t, "flipped vertically, -90", sequence(t, [][]Part{{p}}).Frame(0), [][]color.NRGBA{{cR, cY}, {cG, cC}, {cB, cM}})
}

// A turned part is placed by the top-left corner of the rectangle it occupies.
func TestRotatedPlacement(t *testing.T) {
	a, b := part(0, 0, srcWhite), part(2, 0, srcRGB)
	b.Rotate = 90
	q := sequence(t, [][]Part{{a, b}})
	if q.Layout.W != 4 || q.Layout.H != 3 {
		t.Fatalf("frame %d x %d, want 4 x 3", q.Layout.W, q.Layout.H)
	}
	checkPixels(t, "rotated part", q.Frame(0), [][]color.NRGBA{{cW, cW, cB, cM}, {cW, cW, cG, cC}, {c0, c0, cR, cY}})
}

func TestOpacity(t *testing.T) {
	p := part(0, 0, srcWhite)
	p.Opacity = 50
	img := sequence(t, [][]Part{{p}}).Frame(0)
	if got := img.NRGBAAt(0, 0); got != (color.NRGBA{255, 255, 255, 128}) {
		t.Errorf("white at 50 %%: %v", got)
	}
	// on an opaque background: the blend, opaque
	img = sequence(t, [][]Part{{p, part(0, 0, srcBlack)}}).Frame(0)
	if got := img.NRGBAAt(1, 1); got != (color.NRGBA{128, 128, 128, 255}) {
		t.Errorf("white at 50 %% on black: %v", got)
	}
	// a pixel already half transparent, at 50 %: a quarter
	p = part(0, 0, srcHalf)
	p.Opacity = 50
	if got := sequence(t, [][]Part{{p}}).Frame(0).NRGBAAt(0, 0); got != (color.NRGBA{255, 0, 0, 64}) {
		t.Errorf("half-transparent red at 50 %%: %v", got)
	}
	// zero opacity: the part does not count, neither in the frame nor in the box
	p = part(5, 5, srcWhite)
	p.Opacity = 0
	q := sequence(t, [][]Part{{part(0, 0, srcRed), p}})
	if q.Layout.W != 2 || q.Layout.H != 2 {
		t.Errorf("frame %d x %d with an invisible part, want 2 x 2", q.Layout.W, q.Layout.H)
	}
	// above 100: capped
	p = part(0, 0, srcHalf)
	p.Opacity = 250
	if got := sequence(t, [][]Part{{p}}).Frame(0).NRGBAAt(0, 0); got != (color.NRGBA{255, 0, 0, 128}) {
		t.Errorf("opacity of 250 %%: %v", got)
	}
}

func TestAdditive(t *testing.T) {
	add := func(src image.Rectangle, opacity int) Part {
		p := part(0, 0, src)
		p.Blend, p.Opacity = BlendAdd, opacity
		return p
	}
	// green added to red: yellow
	img := sequence(t, [][]Part{{add(srcGreen, 100), part(0, 0, srcRed)}}).Frame(0)
	if got := img.NRGBAAt(0, 0); got != cY {
		t.Errorf("green added to red: %v, want yellow", got)
	}
	// the sum is capped
	img = sequence(t, [][]Part{{add(srcWhite, 100), part(0, 0, srcRed)}}).Frame(0)
	if got := img.NRGBAAt(0, 0); got != cW {
		t.Errorf("white added to red: %v, want white", got)
	}
	// green at 50 % added to red: half the green
	img = sequence(t, [][]Part{{add(srcGreen, 50), part(0, 0, srcRed)}}).Frame(0)
	if got := img.NRGBAAt(0, 0); got != (color.NRGBA{255, 128, 0, 255}) {
		t.Errorf("green at 50 %% added to red: %v", got)
	}
	// on nothing: the pixel is only as opaque as it is bright
	img = sequence(t, [][]Part{{add(srcWhite, 50)}}).Frame(0)
	if got := img.NRGBAAt(0, 0); got != (color.NRGBA{255, 255, 255, 128}) {
		t.Errorf("white at 50 %% added to nothing: %v", got)
	}
	// added black changes nothing: it stays transparent (a halo on a black background)
	q := sequence(t, [][]Part{{add(srcBlack, 100), part(2, 0, srcRed)}})
	if got := q.Frame(0).NRGBAAt(0, 0); got != c0 {
		t.Errorf("black added to nothing: %v, want transparent", got)
	}
	// an unknown blend (2) renders like normal
	p := part(0, 0, srcGreen)
	p.Blend = 2
	if got := sequence(t, [][]Part{{p, part(0, 0, srcRed)}}).Frame(0).NRGBAAt(0, 0); got != cG {
		t.Errorf("blending 2: %v, want the green on top", got)
	}
}

// The last listed part is at the back.
func TestDrawOrder(t *testing.T) {
	img := sequence(t, [][]Part{{part(0, 0, srcRed), part(1, 0, srcGreen)}}).Frame(0)
	checkPixels(t, "ordre", img, [][]color.NRGBA{{cR, cR, cG}, {cR, cR, cG}})
}

func TestCommonFrame(t *testing.T) {
	frames := [][]Part{
		{part(-2, -2, srcRed)},   // frame 0
		{part(3, 1, srcGreen)},   // frame 1
		{part(50, 50, srcRGB)},   // frame 2: never shown, it does not widen the box
		{part(0, 0, Part{}.Src)}, // frame 3: empty
	}
	q := sequence(t, frames,
		Step{Frame: 0, Ticks: 4},
		Step{Frame: 0, Ticks: 0}, // zero duration: ignored
		Step{Frame: 9, Ticks: 5}, // missing frame: ignored
		Step{Frame: 1, Ticks: 3},
		Step{Frame: 1, Ticks: 2},                // same frame, same offset: merged into the previous one
		Step{Frame: 0, DX: 1, DY: -1, Ticks: 6}, // offset
		Step{Frame: 3, Ticks: 7},                // empty frame: rendered, transparent
	)
	l := q.Layout
	if l.W != 7 || l.H != 6 || l.Origin != image.Pt(2, 3) || l.Steps != 4 || l.Ticks != 4+5+6+7 {
		t.Fatalf("geometry: %+v", l)
	}
	if q.Len() != 4 || q.Ticks(0) != 4 || q.Ticks(1) != 5 || q.Ticks(2) != 6 || q.Ticks(3) != 7 {
		t.Fatalf("steps: %d, durations %d %d %d %d", q.Len(), q.Ticks(0), q.Ticks(1), q.Ticks(2), q.Ticks(3))
	}
	at := func(i int, c color.NRGBA, r image.Rectangle) {
		t.Helper()
		img := q.Frame(i)
		if img.Rect != image.Rect(0, 0, 7, 6) {
			t.Fatalf("step %d: frame %v", i, img.Rect)
		}
		for y := 0; y < 6; y++ {
			for x := 0; x < 7; x++ {
				want := c0
				if image.Pt(x, y).In(r) {
					want = c
				}
				if got := img.NRGBAAt(x, y); got != want {
					t.Errorf("step %d, pixel (%d, %d): %v, want %v", i, x, y, got, want)
				}
			}
		}
	}
	at(0, cR, image.Rect(0, 1, 2, 3)) // anchor at (2, 3): (-2, -2) -> (0, 1)
	at(1, cG, image.Rect(5, 4, 7, 6))
	at(2, cR, image.Rect(1, 0, 3, 2)) // offset by (1, -1)
	at(3, c0, image.Rectangle{})

	// Measure gives the same geometry without the sprite sheet.
	steps := cgsText(Step{Frame: 0, Ticks: 4}, Step{Frame: 1, Ticks: 5}, Step{Frame: 0, DX: 1, DY: -1, Ticks: 6}, Step{Frame: 3, Ticks: 7})
	parsed, err := ParseCGG(cggText(frames...))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Measure(parsed, steps); err != nil || got != l {
		t.Errorf("Measure: %+v, %v; want %+v", got, err, l)
	}
}

func TestOtherPagesAndEdges(t *testing.T) {
	other := part(10, 10, srcWhite)
	other.Page = 1
	// part that overflows the sprite sheet: transparent outside the sheet, without error
	over := part(0, 0, image.Rect(7, 7, 10, 9))
	q := sequence(t, [][]Part{{part(0, 2, srcRed), other, over}})
	if q.Layout.W != 3 || q.Layout.H != 4 {
		t.Fatalf("frame %d x %d, want 3 x 4", q.Layout.W, q.Layout.H)
	}
	img := q.Frame(0)
	if got := img.NRGBAAt(1, 0); got != c0 {
		t.Errorf("outside the sprite sheet: %v", got)
	}
	if got := img.NRGBAAt(0, 2); got != cR {
		t.Errorf("part of page 0: %v", got)
	}
}

func TestEmptyAndTooLarge(t *testing.T) {
	sheet := encodePNG(t, testSheetImage())
	sp, err := New(sheet, cggText([]Part{part(0, 0, srcRed)}, []Part{}, []Part{part(0, 0, image.Rect(0, 0, 3000, 10))},
		[]Part{part(0, 0, image.Rect(0, 0, 1500, 1500))}, []Part{part(0, 0, image.Rect(0, 0, 1200, 1200))},
		// frame 5: small, but made of a hundred stacked 150 x 100 parts
		heap(100, image.Rect(0, 0, 150, 100))))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		cgs  []byte
		want error
	}{
		"no useful step":       {cgsText(Step{Frame: 0, Ticks: -1}, Step{Frame: 7, Ticks: 0}, Step{Frame: 7, Ticks: 3}), ErrEmpty},
		"still, without parts": {cgsText(Step{Frame: 1, Ticks: 0}), ErrEmpty},
		"frame without parts":  {cgsText(Step{Frame: 1, Ticks: 3}), ErrEmpty},
		"too wide":             {cgsText(Step{Frame: 2, Ticks: 3}), ErrTooLarge},
		"too much area":        {cgsText(Step{Frame: 3, Ticks: 3}), ErrTooLarge},
		"too much work":        {cgsText(steps(80, 4)...), ErrTooLarge},
		"too much to draw":     {cgsText(steps(400, 5)...), ErrTooLarge},
	} {
		if _, err := sp.Sequence(tc.cgs); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if _, err := New([]byte("not a PNG"), cggText([]Part{part(0, 0, srcRed)})); !errors.Is(err, ErrFormat) {
		t.Errorf("unreadable sprite sheet: %v", err)
	}
	if _, err := New(encodePNG(t, image.NewGray(image.Rect(0, 0, maxSheet+1, 1))), cggText([]Part{part(0, 0, srcRed)})); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized sprite sheet: %v", err)
	}
}

// heap returns n identical parts, stacked on top of each other.
func heap(n int, src image.Rectangle) []Part {
	parts := make([]Part, n)
	for i := range parts {
		parts[i] = part(0, 0, src)
	}
	return parts
}

// steps returns n distinct steps of the frame frame.
func steps(n, frame int) []Step {
	out := make([]Step, n)
	for i := range out {
		out[i] = Step{Frame: frame, DX: i % 2, Ticks: 2}
	}
	return out
}

// A palette sprite sheet (the common case in the game) or a greyscale one is composed like an
// RGBA sprite sheet.
func TestSheetKinds(t *testing.T) {
	src := testSheetImage()
	pal := color.Palette{c0, cR, cG, cB, cY, cC, cM, cW, cK, color.NRGBA{255, 0, 0, 128}}
	paletted := image.NewPaletted(src.Rect, pal)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			paletted.Set(x, y, src.NRGBAAt(x, y))
		}
	}
	frames := cggText([]Part{part(0, 0, srcRGB), part(0, 2, srcHalf), part(2, 2, srcWhite)})
	cgs := cgsText(Step{Frame: 0, Ticks: 5})
	render := func(sheet []byte) *image.NRGBA {
		sp, err := New(sheet, frames)
		if err != nil {
			t.Fatal(err)
		}
		q, err := sp.Sequence(cgs)
		if err != nil {
			t.Fatal(err)
		}
		return q.Frame(0)
	}
	want := render(encodePNG(t, src))
	if got := render(encodePNG(t, paletted)); !bytes.Equal(got.Pix, want.Pix) {
		t.Errorf("paletted sprite sheet: rendering differs from the RGBA sprite sheet")
	}
	if got := want.NRGBAAt(0, 2); got != (color.NRGBA{255, 0, 0, 128}) {
		t.Errorf("half-transparent pixel: %v", got)
	}
	// a sprite sheet of another type goes through the general conversion
	sp, err := New(encodePNG(t, image.NewGray(src.Rect)), frames)
	if err != nil {
		t.Fatal(err)
	}
	q, err := sp.Sequence(cgs)
	if err != nil {
		t.Fatal(err)
	}
	if got := q.Frame(0).NRGBAAt(0, 0); got != cK {
		t.Errorf("grayscale sprite sheet: %v, want black", got)
	}
}
