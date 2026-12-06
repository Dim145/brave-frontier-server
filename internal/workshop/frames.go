package workshop

// The frames of a unit's artwork (batch AT5): the rule of batch 109
// (a working file outside the repository, docs/public-sources.md § "Artwork frames"),
// ported to Go. The client places the whole artwork (unit_ills_full_<id>.png) through five
// frames of the unit_mst row, screen by screen; it scales the image to the frame size. An
// artwork that is not the template's (uploaded, made by AI, from another source) gets
// recomputed frames:
//
//   - the character is measured (pixels with alpha > 16, on the image reduced to 512 pixels
//     per side at most, as Pillow reduces it): its box and its centre of mass;
//   - detail page, Brave Burst cut-in, summon, confirmation: the character fits in the
//     median box of the global game's units on that screen (uniform scale), its centre of
//     mass at their median position; on the detail page, it is at most 600 pixels wide and
//     its right edge stays at 630 at most; the flag (fifth value) is the template's;
//   - squad crop (in image pixels): 0.603 times the character's height,
//     0.366 wide for 1 high, centred on the centre of mass shifted by the medians.
//
// The medians come from the batch 109 reference (a third of the global units, 780 images;
// recomputed on 2026-11-21 by the first half of corrige2.py): they are written here.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strconv"
	"strings"
)

// Frame columns (internal/packets, UnitMst).
const (
	colFrameHome    = "1W9CxaFK" // home: the crop shown in the squad (image pixels)
	colFrameDetail  = "6z54rgb3" // detail page
	colFrameCut     = "7hLR6pDN" // Brave Burst cut-in
	colFrameSummon  = "KC3Jk8Br" // summon (flag)
	colFrameConfirm = "MYK1fq6c" // confirmation (flag)
)

// frameRule holds the medians of the global units on a screen: the character's box (dw, dh)
// and its centre of mass (mx, my), in pixels of the 640-wide screen.
type frameRule struct{ dw, dh, mx, my float64 }

// frameRules is the batch 109 reference, in the order of corrige2.py.
var frameRules = []struct {
	col  string
	rule frameRule
}{
	{colFrameDetail, frameRule{942.154296875, 768.1640625, 451.09761233884296, 474.5008474637857}},
	{colFrameCut, frameRule{952.280615234375, 773.939453125, 489.5809006356307, 227.7078879379876}},
	{colFrameSummon, frameRule{487.1328125, 398.162049845791, 324.29033440264004, 449.2854659163908}},
	{colFrameConfirm, frameRule{472.5224609375, 380.7685546875, 325.6113103591838, 456.07271703869384}},
}

// The squad crop: height relative to the character, width relative to the height,
// offset of the centre from the centre of mass (relative to the character's box).
const (
	homeKH    = 0.6030718166450609
	homeRatio = 0.3663157894736842
	homeDX    = -0.031988869436012535
	homeDY    = -0.05916271193436139
	// The detail page: character width and right edge at most (640-wide screen).
	detailWidth, detailEdge = 600.0, 630.0
)

// figure is the character of an artwork: the image size, its box and its centre of
// mass, in image pixels.
type figure struct {
	w, h           float64
	x0, y0, x1, y1 float64
	mx, my         float64
}

// measureFigure is the measurement of corrige2.py (mesure): the alpha channel reduced to 512
// pixels per side at most (Pillow's "box" filter, two passes rounded to 8 bits), thresholded
// at 16, its box and the centre of mass of its columns and rows (rounded averages, as Pillow
// returns them). ok false: no visible pixel.
func measureFigure(data []byte) (figure, bool, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return figure{}, false, err
	}
	b := img.Bounds()
	W, H := b.Dx(), b.Dy()
	alpha := alphaOf(img)
	k := 1.0
	if m := max(W, H); m > 512 {
		k = float64(m) / 512.0
	}
	aw, ah := W, H
	if k > 1 {
		aw, ah = max(1, int(float64(W)/k)), max(1, int(float64(H)/k))
		alpha = pillowBox(alpha, W, H, aw, ah)
	}
	x0, y0, x1, y1 := aw, ah, -1, -1
	for y := 0; y < ah; y++ {
		for x := 0; x < aw; x++ {
			if alpha[y*aw+x] > 16 {
				alpha[y*aw+x] = 255
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			} else {
				alpha[y*aw+x] = 0
			}
		}
	}
	if x1 < 0 {
		return figure{}, false, nil
	}
	cw, ch := x1-x0+1, y1-y0+1
	crop := make([]uint8, cw*ch)
	for y := 0; y < ch; y++ {
		copy(crop[y*cw:(y+1)*cw], alpha[(y0+y)*aw+x0:(y0+y)*aw+x0+cw])
	}
	cols := pillowBox(crop, cw, ch, cw, 1) // one row: the average of each column
	rows := pillowBox(crop, cw, ch, 1, ch) // one column: the average of each row
	center := func(v []uint8, start, end int) float64 {
		sum, w := 0.0, 0.0
		for i, c := range v {
			sum += (float64(i) + 0.5) * float64(c)
			w += float64(c)
		}
		if w == 0 {
			return float64(start+end+1) / 2
		}
		return float64(start) + sum/w
	}
	f := figure{w: float64(W), h: float64(H), x0: float64(x0) * k, y0: float64(y0) * k, x1: float64(x1+1) * k, y1: float64(y1+1) * k,
		mx: center(cols, x0, x1) * k, my: center(rows, y0, y1) * k}
	return f, true, nil
}

// alphaOf returns the alpha channel of img (8 bits, straight), row by row.
func alphaOf(img image.Image) []uint8 {
	b := img.Bounds()
	W, H := b.Dx(), b.Dy()
	alpha := make([]uint8, W*H)
	switch m := img.(type) {
	case *image.NRGBA:
		for y := 0; y < H; y++ {
			row := m.Pix[y*m.Stride:]
			for x := 0; x < W; x++ {
				alpha[y*W+x] = row[x*4+3]
			}
		}
	case *image.RGBA:
		for y := 0; y < H; y++ {
			row := m.Pix[y*m.Stride:]
			for x := 0; x < W; x++ {
				alpha[y*W+x] = row[x*4+3]
			}
		}
	case *image.Paletted:
		var pal [256]uint8
		for i, c := range m.Palette {
			if i < len(pal) {
				pal[i] = color.NRGBAModel.Convert(c).(color.NRGBA).A
			}
		}
		for y := 0; y < H; y++ {
			row := m.Pix[y*m.Stride:]
			for x := 0; x < W; x++ {
				alpha[y*W+x] = pal[row[x]]
			}
		}
	default:
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				alpha[y*W+x] = color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA).A
			}
		}
	}
	return alpha
}

// pillowPrecision is the precision of Pillow's coefficients (PRECISION_BITS, 8-bit images).
const pillowPrecision = 32 - 8 - 2

// pillowCoeffs returns the coefficients of Pillow's "box" filter (precompute_coeffs then
// normalize_coeffs_8bpc) to go from in to out pixels: for each output pixel, the first
// pixel read and the fixed-point weights.
func pillowCoeffs(in, out int) ([]int, [][]int32) {
	scale := float64(in) / float64(out)
	filterscale := max(scale, 1.0)
	support := 0.5 * filterscale
	starts := make([]int, out)
	weights := make([][]int32, out)
	for xx := 0; xx < out; xx++ {
		center := (float64(xx) + 0.5) * scale
		ss := 1.0 / filterscale
		xmin := int(center - support + 0.5)
		if xmin < 0 {
			xmin = 0
		}
		xmax := int(center + support + 0.5)
		if xmax > in {
			xmax = in
		}
		xmax -= xmin
		ws := make([]float64, max(xmax, 0))
		ww := 0.0
		for x := range ws {
			v := (float64(x+xmin) - center + 0.5) * ss
			if v > -0.5 && v <= 0.5 {
				ws[x] = 1
				ww++
			}
		}
		kk := make([]int32, len(ws))
		for x, w := range ws {
			if ww != 0 {
				w /= ww
			}
			if w < 0 {
				kk[x] = int32(-0.5 + w*(1<<pillowPrecision))
			} else {
				kk[x] = int32(0.5 + w*(1<<pillowPrecision))
			}
		}
		starts[xx], weights[xx] = xmin, kk
	}
	return starts, weights
}

func pillowClip8(v int64) uint8 {
	switch {
	case v >= 1<<pillowPrecision<<8:
		return 255
	case v <= 0:
		return 0
	}
	return uint8(v >> pillowPrecision)
}

// pillowBox is Image.resize((ow, oh), Image.BOX) of a single-channel 8-bit image (w × h): the
// horizontal pass if the width changes, then the vertical one if the height changes, each
// rounded to 8 bits (ImagingResample).
func pillowBox(src []uint8, w, h, ow, oh int) []uint8 {
	cur, cw := src, w
	if ow != w {
		starts, weights := pillowCoeffs(w, ow)
		next := make([]uint8, ow*h)
		for y := 0; y < h; y++ {
			for x := 0; x < ow; x++ {
				ss := int64(1) << (pillowPrecision - 1)
				for i, k := range weights[x] {
					ss += int64(cur[y*cw+starts[x]+i]) * int64(k)
				}
				next[y*ow+x] = pillowClip8(ss)
			}
		}
		cur, cw = next, ow
	}
	if oh != h {
		starts, weights := pillowCoeffs(h, oh)
		next := make([]uint8, cw*oh)
		for y := 0; y < oh; y++ {
			for x := 0; x < cw; x++ {
				ss := int64(1) << (pillowPrecision - 1)
				for i, k := range weights[y] {
					ss += int64(cur[(starts[y]+i)*cw+x]) * int64(k)
				}
				next[y*cw+x] = pillowClip8(ss)
			}
		}
		cur = next
	}
	return cur
}

// roundHalfEven is Python's round() on a float.
func roundHalfEven(v float64) int64 { return int64(math.RoundToEven(v)) }

// frameNumbers returns the values of a frame (nil: unreadable).
func frameNumbers(v string) []float64 {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	var out []float64
	for _, p := range strings.Split(v, ",") {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil
		}
		out = append(out, f)
	}
	return out
}

// illustrationFrames returns the five frames of the artwork data by the batch 109 rule;
// model: the template's frames (column -> value), which supply the flag of the five-value
// frames and the presence of each frame (a frame the template lacks, or an unreadable one,
// stays the template's). ok false: the image has no visible pixel (the template's frames stay).
func illustrationFrames(data []byte, model map[string]string) (map[string]string, bool, error) {
	f, ok, err := measureFigure(data)
	if err != nil || !ok {
		return nil, false, err
	}
	bw, bh := f.x1-f.x0, f.y1-f.y0
	out := map[string]string{}
	for _, fr := range frameRules {
		c := frameNumbers(model[fr.col])
		if len(c) < 4 {
			out[fr.col] = model[fr.col]
			continue
		}
		g := fr.rule
		s := min(g.dw/bw, g.dh/bh)
		if fr.col == colFrameDetail {
			s = min(s, detailWidth/bw)
		}
		x, y := g.mx-f.mx*s, g.my-f.my*s
		if fr.col == colFrameDetail && x+f.x1*s > detailEdge {
			x -= x + f.x1*s - detailEdge
		}
		vals := []string{strconv.FormatInt(roundHalfEven(x), 10), strconv.FormatInt(roundHalfEven(y), 10),
			strconv.FormatInt(roundHalfEven(f.w*s), 10), strconv.FormatInt(roundHalfEven(f.h*s), 10)}
		if len(c) == 5 {
			vals = append(vals, strings.Split(model[fr.col], ",")[4])
		}
		out[fr.col] = strings.Join(vals, ",")
	}
	if a := frameNumbers(model[colFrameHome]); len(a) == 4 && a[3] > 0 {
		hh := homeKH * bh
		ww := homeRatio * hh
		cx, cy := f.mx+homeDX*bw, f.my+homeDY*bh
		out[colFrameHome] = fmt.Sprintf("%d,%d,%d,%d", roundHalfEven(cx-ww/2), roundHalfEven(cy-hh/2), roundHalfEven(ww), roundHalfEven(hh))
	} else {
		out[colFrameHome] = model[colFrameHome]
	}
	return out, true, nil
}

// imageSize returns the dimensions of a PNG (false: unreadable).
func imageSize(data []byte) (int, int, bool) {
	c, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, false
	}
	return c.Width, c.Height, true
}
