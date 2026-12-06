package workshop

// The square from which the game took a unit's portrait, found in its artwork (batch UN2):
// normalized correlation of the reduced portrait, at several scales, first coarse then fine (the
// measurement of outils/illus.py regle, ported to Go). A unit copied with its template's artwork
// thus takes the framing of the template's portrait; TestPortraitRuleGame derives from it the
// ground truth of the game's units.

import (
	"image"
	"math"
	"sort"
)

// grayOf returns the luminance of img laid on black (alpha included), from 0 to 1 (illus.py gray).
func grayOf(img *image.NRGBA) []float64 {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	out := make([]float64, W*H)
	for y := 0; y < H; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < W; x++ {
			p := row[x*4:]
			out[y*W+x] = (0.299*float64(p[0]) + 0.587*float64(p[1]) + 0.114*float64(p[2])) / 255 * float64(p[3]) / 255
		}
	}
	return out
}

// boxResize returns src (w × h) scaled to ow × oh by exact average of the covered areas.
func boxResize(src []float64, w, h, ow, oh int) []float64 {
	pass := func(in []float64, n, other, on int, horizontal bool) []float64 {
		out := make([]float64, on*other)
		scale := float64(n) / float64(on)
		for o := 0; o < on; o++ {
			a, b := float64(o)*scale, float64(o+1)*scale
			for i := int(a); i < n && float64(i) < b; i++ {
				cov := math.Min(b, float64(i+1)) - math.Max(a, float64(i))
				if cov <= 0 {
					continue
				}
				cov /= scale
				for j := 0; j < other; j++ {
					if horizontal {
						out[j*on+o] += in[j*n+i] * cov
					} else {
						out[o*other+j] += in[i*other+j] * cov
					}
				}
			}
		}
		return out
	}
	tmp := pass(src, w, h, ow, true)
	return pass(tmp, h, ow, oh, false)
}

// portraitMatch is a position of the portrait in the artwork: the correlation score, the corner
// and the side of the square, in artwork pixels.
type portraitMatch struct {
	score   float64
	x, y, s float64
}

// nccSearch returns the best position of template t (n × n, centered) in f (fw × fh), among the
// corners from (x0, y0) to (x1, y1): its normalized correlation score and its position.
func nccSearch(f []float64, fw, fh int, t []float64, n int, x0, y0, x1, y1 int) (float64, int, int) {
	norm := 0.0
	for _, v := range t {
		norm += v * v
	}
	if norm == 0 {
		norm = 1
	}
	// Cumulative sums of f and of f².
	iw := fw + 1
	s1 := make([]float64, iw*(fh+1))
	s2 := make([]float64, iw*(fh+1))
	for y := 0; y < fh; y++ {
		var r1, r2 float64
		for x := 0; x < fw; x++ {
			v := f[y*fw+x]
			r1 += v
			r2 += v * v
			s1[(y+1)*iw+x+1] = s1[y*iw+x+1] + r1
			s2[(y+1)*iw+x+1] = s2[y*iw+x+1] + r2
		}
	}
	x0, y0 = max(0, x0), max(0, y0)
	x1, y1 = min(fw-n, x1), min(fh-n, y1)
	best, bx, by := -2.0, 0, 0
	nn := float64(n * n)
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			a := s1[(y+n)*iw+x+n] - s1[y*iw+x+n] - s1[(y+n)*iw+x] + s1[y*iw+x]
			b := s2[(y+n)*iw+x+n] - s2[y*iw+x+n] - s2[(y+n)*iw+x] + s2[y*iw+x]
			v := b - a*a/nn
			if v < 1e-6 {
				continue
			}
			c := 0.0
			for j := 0; j < n; j++ {
				fr := f[(y+j)*fw+x:]
				tr := t[j*n:]
				for i := 0; i < n; i++ {
					c += fr[i] * tr[i]
				}
			}
			if sc := c / math.Sqrt(v*norm); sc > best {
				best, bx, by = sc, x, y
			}
		}
	}
	return best, bx, by
}

// portraitTemplate returns the portrait in gray, reduced to n × n, centered.
func portraitTemplate(battle []float64, n int) []float64 {
	t := boxResize(battle, PortraitSide, PortraitSide, n, n)
	mean := 0.0
	for _, v := range t {
		mean += v
	}
	mean /= float64(len(t))
	for i := range t {
		t[i] -= mean
	}
	return t
}

// findPortrait returns the square of full the portrait battle comes from (coarse, then fine).
func findPortrait(full []float64, W, H int, battle []float64, fh float64) portraitMatch {
	const nc, nf = 18, 54
	tc, tf := portraitTemplate(battle, nc), portraitTemplate(battle, nf)
	var cands []portraitMatch
	for i := 0; i < 28; i++ {
		S := fh * 0.12 * math.Pow(0.7/0.12, float64(i)/27)
		k := nc / S
		fw, fhh := int(math.Round(float64(W)*k)), int(math.Round(float64(H)*k))
		if fw < nc || fhh < nc {
			continue
		}
		f := boxResize(full, W, H, fw, fhh)
		sc, x, y := nccSearch(f, fw, fhh, tc, nc, 0, 0, fw, fhh)
		cands = append(cands, portraitMatch{sc, float64(x) / k, float64(y) / k, S})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	best := portraitMatch{score: -2}
	for _, c := range cands[:min(3, len(cands))] {
		for _, r := range []float64{0.92, 0.96, 1, 1.04, 1.08} {
			S := c.s * r
			k := nf / S
			fw, fhh := int(math.Round(float64(W)*k)), int(math.Round(float64(H)*k))
			if fw < nf || fhh < nf {
				continue
			}
			f := boxResize(full, W, H, fw, fhh)
			cx, cy := int(c.x*k), int(c.y*k)
			sc, x, y := nccSearch(f, fw, fhh, tf, nf, cx-8, cy-8, cx+8, cy+8)
			if sc > best.score {
				best = portraitMatch{sc, float64(x) / k, float64(y) / k, S}
			}
		}
	}
	return best
}

// modelSquare returns the square of the artwork full the portrait battle comes from (a PNG of
// 108 × 108); false: it is not there (correlation below 0.8, like the study's measurement).
func modelSquare(full *image.NRGBA, battleData []byte) (Crop, bool) {
	battle, err := decodeNRGBA(battleData)
	if err != nil || battle.Rect.Dx() != PortraitSide || battle.Rect.Dy() != PortraitSide {
		return Crop{}, false
	}
	W, H := full.Rect.Dx(), full.Rect.Dy()
	fig, ok := newGrid(full).figure(W, H)
	if !ok {
		return Crop{}, false
	}
	m := findPortrait(grayOf(full), W, H, grayOf(battle), fig.y1-fig.y0)
	if m.score < 0.8 {
		return Crop{}, false
	}
	s := int(math.Round(m.s))
	return Crop{X: int(math.Round(m.x)), Y: int(math.Round(m.y)), W: s, H: s}, true
}
