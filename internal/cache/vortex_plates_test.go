package cache

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// banner draws a 640×224 image whose frame area is filled by paint(x, y).
func banner(t *testing.T, w, h int, paint func(x, y int) uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := paint(x, y)
			img.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v / 2, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// E57: an empty bar (vertical gradient) passes; a label (letters across the bar) or another
// size does not.
func TestEmptyPlate(t *testing.T) {
	bar := func(x, y int) uint8 { return uint8(120 + 4*(y%30)) }
	if !emptyPlate(banner(t, 640, 224, bar)) {
		t.Fatal("empty bar not recognised")
	}
	label := func(x, y int) uint8 {
		if (x/3)%2 == 0 {
			return 40
		}
		return 220
	}
	if emptyPlate(banner(t, 640, 224, label)) {
		t.Fatal("bar with a label taken for empty")
	}
	if emptyPlate(banner(t, 320, 112, bar)) {
		t.Fatal("other size taken for a banner")
	}
	if emptyPlate([]byte("not a png")) {
		t.Fatal("broken file taken for a banner")
	}
}
