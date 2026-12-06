package unitguide

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"testing"
)

// The test sheet: 64 × 48, three painted rectangles (the body, the arm, an additive halo), the
// rest transparent.
var (
	rBody = image.Rect(4, 4, 24, 40)
	rArm  = image.Rect(30, 4, 40, 20)
	rHalo = image.Rect(44, 30, 60, 46)
	cgg   = "0,2,-10,-36,0,0,100,0,4,4,20,36,0,0,-20,0,0,100,0,30,4,10,16,0,\r\n" +
		"0,2,-10,-36,0,0,100,0,4,4,20,36,0,0,-30,0,1,60,0,44,30,16,16,0,\r\n" +
		"0,1,0,-30,0,1,80,0,44,30,16,16,0,\r\n"
)

func sheetImg() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	fill(img, rBody, color.NRGBA{200, 40, 40, 255})
	fill(img, rArm, color.NRGBA{40, 40, 200, 255})
	fill(img, rHalo, color.NRGBA{255, 255, 180, 200})
	return img
}

func fill(img *image.NRGBA, r image.Rectangle, c color.NRGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decoded(t *testing.T, data []byte) *image.NRGBA {
	t.Helper()
	img, err := decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// TestRects: the rectangles used, once each, numbered in reading order; the number of parts; the
// effect (all additive); a rectangle outside the sheet.
func TestRects(t *testing.T) {
	rects, err := Rects([]byte(cgg), 64, 48)
	if err != nil {
		t.Fatal(err)
	}
	want := []Rect{{1, rBody, 2, false}, {2, rArm, 1, false}, {3, rHalo, 2, true}}
	if !slices.Equal(rects, want) {
		t.Fatalf("rectangles: %+v", rects)
	}
	if _, err := Rects([]byte(cgg), 50, 48); !errors.Is(err, ErrOutside) {
		t.Fatalf("outside the sheet: %v", err)
	}
	if _, err := Rects([]byte("x"), 64, 48); err == nil {
		t.Fatal("unreadable layout accepted")
	}
}

// TestGuideAndLayer: the guide enlarged twice, the checkerboard, the green and orange borders, a
// digit; the layer at the sheet's size, transparent except the borders.
func TestGuideAndLayer(t *testing.T) {
	rects, _ := Rects([]byte(cgg), 64, 48)
	g, err := Guide(pngOf(t, sheetImg()), rects)
	if err != nil {
		t.Fatal(err)
	}
	gi := decoded(t, g)
	if gi.Rect.Dx() != 128 || gi.Rect.Dy() != 96 {
		t.Fatalf("guide: %v", gi.Rect)
	}
	if gi.NRGBAAt(8, 30) != bodyLine || gi.NRGBAAt(88, 70) != fxLine || gi.NRGBAAt(0, 0) != checkA {
		t.Fatalf("borders: %v %v %v", gi.NRGBAAt(8, 30), gi.NRGBAAt(88, 70), gi.NRGBAAt(0, 0))
	}
	// The body's "1": its vertical stroke (the font's middle column, enlarged twice).
	if gi.NRGBAAt(8+2+2, 8+2+4) != digitFill {
		t.Fatalf("digit: %v", gi.NRGBAAt(12, 14))
	}
	l, err := Layer(64, 48, rects)
	if err != nil {
		t.Fatal(err)
	}
	li := decoded(t, l)
	if li.Rect.Dx() != 64 || li.NRGBAAt(4, 10) != bodyLine || li.NRGBAAt(10, 10).A != 0 || li.NRGBAAt(62, 2).A != 0 {
		t.Fatalf("layer: %v %v", li.Rect, li.NRGBAAt(4, 10))
	}
	if Scale(1024, 512) != 2 || Scale(2048, 100) != 1 {
		t.Fatal("guide scale")
	}
}

// TestCheck: an accepted repaint (inside kept, outside put back as in the model, which rectangle it
// overflows, a changed silhouette); the refusals: size, guide sent back, JPEG, emptied rectangle,
// nothing repainted.
func TestCheck(t *testing.T) {
	rects, _ := Rects([]byte(cgg), 64, 48)
	model := pngOf(t, sheetImg())
	// The body repainted green, a stroke overflowing to the right of the arm (x 40 to 42), a stain
	// far from everything (60, 2), the arm cut down to its top half.
	p := sheetImg()
	fill(p, rBody, color.NRGBA{40, 200, 40, 255})
	fill(p, image.Rect(40, 8, 43, 12), color.NRGBA{40, 200, 40, 255})
	fill(p, image.Rect(60, 0, 62, 2), color.NRGBA{9, 9, 9, 255})
	fill(p, image.Rect(30, 9, 40, 20), color.NRGBA{})
	fixed, rep, err := Check(model, pngOf(t, p), rects)
	if err != nil {
		t.Fatal(err)
	}
	f := decoded(t, fixed)
	if f.NRGBAAt(10, 10) != (color.NRGBA{40, 200, 40, 255}) || f.NRGBAAt(41, 10).A != 0 || f.NRGBAAt(60, 0).A != 0 {
		t.Fatalf("sheet: %v %v %v", f.NRGBAAt(10, 10), f.NRGBAAt(41, 10), f.NRGBAAt(60, 0))
	}
	if rep.Outside != 3*4+2*2 || !slices.Equal(rep.Overflow, []int{2}) || !slices.Equal(rep.Changed, []int{2}) || rep.Repainted != 2 {
		t.Fatalf("report: %+v", rep)
	}
	refused := func(data []byte, want string) {
		t.Helper()
		_, _, err := Check(model, data, rects)
		var r *Refusal
		if !errors.As(err, &r) || !strings.Contains(r.Msg.In("en"), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	refused(pngOf(t, image.NewNRGBA(image.Rect(0, 0, 65, 48))), "the repainted sprite sheet is 65 × 48 pixels, the template's 64 × 48")
	refused(pngOf(t, image.NewNRGBA(image.Rect(0, 0, 128, 96))), "is it the guide, enlarged?")
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, sheetImg(), nil)
	refused(jb.Bytes(), "it is a JPEG")
	refused([]byte("nothing"), "it is not a PNG")
	empty := sheetImg()
	fill(empty, rArm, color.NRGBA{})
	fill(empty, rBody, color.NRGBA{1, 2, 3, 255})
	refused(pngOf(t, empty), "rectangle 2 (1 part(s)) is empty")
	fill(empty, rHalo, color.NRGBA{})
	refused(pngOf(t, empty), "rectangles 2 (1 part(s)) and 3 (2 part(s)) are empty")
	// The French catalog joins the rectangles and counts their parts in French.
	var fr *Refusal
	if _, _, err := Check(model, pngOf(t, empty), rects); !errors.As(err, &fr) || !strings.Contains(fr.Msg.In("fr"), "les rectangles 2 (1 morceau(x)) et 3 (2 morceau(x)) sont vides") {
		t.Errorf("French refusal: %v", err)
	}
	refused(model, "nothing is repainted inside the rectangles")
}
