package workshop

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

// figurePNG returns a transparent w × h image with an opaque rectangle (x0, y0, x1, y1).
func figurePNG(t testing.TB, w, h, x0, y0, x1, y1 int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetNRGBA(x, y, color.NRGBA{200, 100, 50, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestIllustrationFrames (batch AT5) checks the batch 109 rule on a hand-made image: a
// character in the centre of a 1024 × 1024 image; the template's flags kept, an unreadable
// template frame kept as is, the detail page's right edge at 630 at most, the squad crop
// in the game's ratio; an image without a visible pixel gives nothing.
func TestIllustrationFrames(t *testing.T) {
	model := map[string]string{colFrameDetail: "-34,146,808,630", colFrameCut: "52,-53,808,630", colFrameSummon: "128,356,337,263.5,1",
		colFrameConfirm: "128,356,337,263,0", colFrameHome: "311,-39,174,475"}
	data := figurePNG(t, 1024, 1024, 312, 200, 712, 1000)
	got, ok, err := illustrationFrames(data, model)
	if err != nil || !ok {
		t.Fatalf("rule: %v %v", ok, err)
	}
	again, _, _ := illustrationFrames(data, model)
	for _, col := range []string{colFrameDetail, colFrameCut, colFrameSummon, colFrameConfirm, colFrameHome} {
		if got[col] == "" || got[col] != again[col] {
			t.Fatalf("%s: %q then %q", col, got[col], again[col])
		}
	}
	if !strings.HasSuffix(got[colFrameSummon], ",1") || !strings.HasSuffix(got[colFrameConfirm], ",0") || strings.Count(got[colFrameDetail], ",") != 3 {
		t.Fatalf("flags: %v", got)
	}
	// Detail page: 600 wide at most for the character (400 pixels out of 1024: scale 1.5 at
	// most), right edge at 630 at most.
	d := frameNumbers(got[colFrameDetail])
	if s := d[2] / 1024; s > 1.5+1e-9 || d[0]+712*s > 630.5 {
		t.Fatalf("sheet: %v", d)
	}
	// Crop: 0.366 wide for 1 high, 0.603 of the character's height (800).
	h := frameNumbers(got[colFrameHome])
	if h[3] != 482 || h[2] != 177 {
		t.Fatalf("crop: %v", h)
	}
	// An unreadable template frame stays the template's.
	bad := map[string]string{colFrameDetail: "x", colFrameHome: "311,-39,174,475"}
	got, _, _ = illustrationFrames(data, bad)
	if got[colFrameDetail] != "x" || got[colFrameCut] != "" {
		t.Fatalf("unreadable frame: %v", got)
	}
	if _, ok, err := illustrationFrames(figurePNG(t, 64, 64, 0, 0, 0, 0), model); ok || err != nil {
		t.Fatalf("empty image: %v %v", ok, err)
	}
	if _, _, err := illustrationFrames([]byte("not a png"), model); err == nil {
		t.Fatal("a file that is not a PNG passes")
	}
}

// TestIllustrationFramesBatch109 (batch AT5) checks that the rule ported to Go gives back
// exactly the frames that corrige2.py (Pillow) computed for batch 109 (cadres.tsv of batch
// unites-2026-11-14b), on a sample of its units: the artwork taken from the first layer
// that has it, the "before" frames as the template. Skips without the data.
func TestIllustrationFramesBatch109(t *testing.T) {
	tsv, err := os.Open(cachetest.Layer("unites-2026-11-14b/cadres.tsv"))
	if err != nil {
		t.Skip(err)
	}
	defer tsv.Close()
	layers := []string{"community-2026-11-12", "bflegacy-2026-11-12", "obtention-2026-11-13", "community-2026-11-14", "community-crea-2026-11-14", "tuiles-2026-11-14"}
	cols := map[string]string{"detail": colFrameDetail, "cut": colFrameCut, "summon": colFrameSummon, "confirmation": colFrameConfirm, "home": colFrameHome}
	type unit struct{ before, after map[string]string }
	units := map[string]*unit{}
	var order []string
	sc := bufio.NewScanner(tsv)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 5 || cols[f[2]] == "" {
			continue
		}
		u := units[f[0]]
		if u == nil {
			u = &unit{map[string]string{}, map[string]string{}}
			units[f[0]] = u
			order = append(order, f[0])
		}
		u.before[cols[f[2]]], u.after[cols[f[2]]] = f[3], f[4]
	}
	checked, frames := 0, 0
	for i, id := range order {
		if i%16 != 0 {
			continue
		}
		var data []byte
		for _, l := range layers {
			if b, err := os.ReadFile(cachetest.Layer(l + "/content/unit/img/unit_ills_full_" + id + ".png")); err == nil {
				data = b
				break
			}
		}
		if data == nil {
			continue
		}
		u := units[id]
		got, ok, err := illustrationFrames(data, u.before)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", id, ok, err)
		}
		for col, want := range u.after {
			frames++
			g, w := frameNumbers(got[col]), frameNumbers(want)
			if len(g) != len(w) {
				t.Fatalf("%s %s: %q, corrige2.py %q", id, col, got[col], want)
			}
			for j := range w {
				if diff := g[j] - w[j]; diff != 0 {
					t.Fatalf("%s %s: %q, corrige2.py %q", id, col, got[col], want)
				}
			}
		}
		checked++
	}
	if checked == 0 {
		t.Skip("no artwork in the layers")
	}
	t.Logf("%d units, %d frames like corrige2.py", checked, frames)
}
