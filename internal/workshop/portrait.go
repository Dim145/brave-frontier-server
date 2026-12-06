package workshop

// The battle portrait, the thumbnail and the squad crop taken from the full artwork of a unit
// (batch UN2, docs/web/workshop.md § "UN2"; a private study § 4 and
// a working file outside the repository).
//
//   - The framing, in artwork pixels: a square, from which the battle portrait (unit_ills_battle,
//     108 × 108: the unit's card in battle) and the thumbnail (unit_ills_thum, 102 × 102: the
//     lists and the squads) are taken; a strip, the squad crop of the home screen (column
//     1W9CxaFK of unit_mst, 0.366 wide for 1 high).
//   - The rule proposes them on the face (faceGuess: the largest skin patch at the top of the
//     character), otherwise by the study's measurement (the median square of the game's
//     portraits, relative to the character's box); the admin validates or adjusts them in the
//     page (maintainer's decision 4, 2026-11-28).
//   - The portrait is opaque (a neutral dark background under the artwork), like the game's;
//     the thumbnail also carries the frame of its element, taken from the game's thumbnails
//     (portrait_files.go).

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

// The small images of a unit.
const (
	PortraitSide = 108 // unit_ills_battle: 3 176 game portraits out of 3 178
	ThumbSide    = 102 // unit_ills_thum: 3 386 game thumbnails out of 3 394
)

// portraitBackground is the background of the small images, under the artwork (illus.py): the
// game's portraits are opaque.
var portraitBackground = color.NRGBA{38, 40, 52, 255}

// The study's measurement (outils/illus.py regle, 52 game portraits kept): the portrait's square,
// relative to the character's height h (pixels with alpha > 16): side 0.28 h, center 0.026 h left
// of the center of mass and 0.444 h below the top. Too scattered for a rule on its own (standard
// deviations 0.077, 0.12, 0.096): it is only used when no face is found.
const (
	ruleSide = 0.280514941495543
	ruleCX   = -0.025792490232208087
	ruleCY   = 0.44431740879333503
)

// The square taken from the face (faceGuess): side, and offset of the center, relative to the
// face size; and the squad strip taken from the square. Measured on the game's portraits and
// crops (TestPortraitRuleGame, BF_UNITANIM_DATA).
const (
	faceSide = 5.07
	faceDX   = 0.03
	faceDY   = -0.467
	// The strip: width relative to the side of the square, center offset (relative to the side),
	// top of the strip above the top of the square (relative to the side). The height follows the
	// game's ratio.
	bandWidth = 0.821
	bandDX    = -0.011
	bandTop   = 0.296
	// faceSigma is the allowed distance between a skin patch and the expected center (relative to
	// the character's height): beyond it, a patch counts less and less.
	faceSigma = 0.2
	// faceMin, faceMax are the size of a face, relative to the character's height.
	faceMin, faceMax = 0.015, 0.2
)

// Crop is a rectangle of the artwork, in pixels (a square: W == H). It may overflow the image:
// the outside is transparent.
type Crop struct{ X, Y, W, H int }

// Empty reports whether the rectangle has no area.
func (c Crop) Empty() bool { return c.W <= 0 || c.H <= 0 }

// SquareText returns "x,y,side", the format of the square field.
func (c Crop) SquareText() string { return fmt.Sprintf("%d,%d,%d", c.X, c.Y, c.W) }

// BandText returns "x,y,width,height", the format of column 1W9CxaFK.
func (c Crop) BandText() string { return fmt.Sprintf("%d,%d,%d,%d", c.X, c.Y, c.W, c.H) }

// maxCropSide is the maximum side of a framing (twice the largest image).
const maxCropSide = 2 * maxSide

// ParseSquare parses "x,y,side"; false: unreadable, or a side that is zero or too large.
func ParseSquare(v string) (Crop, bool) {
	n, ok := cropInts(v, 3)
	if !ok || n[2] < 1 || n[2] > maxCropSide {
		return Crop{}, false
	}
	return Crop{n[0], n[1], n[2], n[2]}, true
}

// ParseBand parses "x,y,width,height" (integers); false: unreadable, or empty.
func ParseBand(v string) (Crop, bool) {
	n, ok := cropInts(v, 4)
	if !ok || n[2] < 1 || n[3] < 1 || n[2] > maxCropSide || n[3] > maxCropSide {
		return Crop{}, false
	}
	return Crop{n[0], n[1], n[2], n[3]}, true
}

// cropInts parses count comma-separated integers, bounded to ±maxCropSide.
func cropInts(v string, count int) ([]int, bool) {
	parts := strings.Split(strings.TrimSpace(v), ",")
	if len(parts) != count {
		return nil, false
	}
	out := make([]int, count)
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < -maxCropSide || n > maxCropSide {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}

// ---- the image ----

// decodeNRGBA decodes a PNG to NRGBA (straight colors).
func decodeNRGBA(data []byte) (*image.NRGBA, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return toNRGBA(img), nil
}

// toNRGBA returns img as NRGBA, at origin (0, 0).
func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	if n, ok := img.(*image.NRGBA); ok && b.Min == (image.Point{}) {
		return n
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	switch m := img.(type) {
	case *image.Paletted:
		pal := make([]color.NRGBA, 256)
		for i, c := range m.Palette {
			if i < len(pal) {
				pal[i] = color.NRGBAModel.Convert(c).(color.NRGBA)
			}
		}
		for y := 0; y < b.Dy(); y++ {
			row := m.Pix[y*m.Stride:]
			dst := out.Pix[y*out.Stride:]
			for x := 0; x < b.Dx(); x++ {
				c := pal[row[x]]
				dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = c.R, c.G, c.B, c.A
			}
		}
	default:
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				out.SetNRGBA(x, y, color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA))
			}
		}
	}
	return out
}

// ---- the analysis: the character and its face ----

// grid is the artwork reduced for analysis (average of blocks of k × k pixels): the alpha and
// the straight colors.
type grid struct {
	w, h int
	k    int // artwork pixels per grid pixel
	a    []uint8
	rgb  []uint8
}

// analysisSide is the maximum side of the analysis grid.
const analysisSide = 320

func newGrid(img *image.NRGBA) *grid {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	k := max(1, (max(W, H)+analysisSide-1)/analysisSide)
	g := &grid{w: (W + k - 1) / k, h: (H + k - 1) / k, k: k}
	g.a = make([]uint8, g.w*g.h)
	g.rgb = make([]uint8, g.w*g.h*3)
	for gy := 0; gy < g.h; gy++ {
		for gx := 0; gx < g.w; gx++ {
			var sr, sg, sb, sa, n int
			for y := gy * k; y < min(H, (gy+1)*k); y++ {
				row := img.Pix[y*img.Stride:]
				for x := gx * k; x < min(W, (gx+1)*k); x++ {
					p := row[x*4:]
					a := int(p[3])
					sr += int(p[0]) * a
					sg += int(p[1]) * a
					sb += int(p[2]) * a
					sa += a
					n++
				}
			}
			i := gy*g.w + gx
			if n > 0 {
				g.a[i] = uint8(sa / n)
			}
			if sa > 0 {
				g.rgb[i*3], g.rgb[i*3+1], g.rgb[i*3+2] = uint8(sr/sa), uint8(sg/sa), uint8(sb/sa)
			}
		}
	}
	return g
}

// illusFigure returns the box and the center of mass of the character (alpha > 16), in artwork
// pixels (the illus.py measurement, made on the grid).
func (g *grid) figure(W, H int) (figure, bool) {
	x0, y0, x1, y1 := g.w, g.h, -1, -1
	var sx, sy, n float64
	for y := 0; y < g.h; y++ {
		for x := 0; x < g.w; x++ {
			if g.a[y*g.w+x] > 16 {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
				sx += float64(x) + 0.5
				sy += float64(y) + 0.5
				n++
			}
		}
	}
	if n == 0 {
		return figure{}, false
	}
	k := float64(g.k)
	return figure{w: float64(W), h: float64(H), x0: float64(x0) * k, y0: float64(y0) * k,
		x1: math.Min(float64(x1+1)*k, float64(W)), y1: math.Min(float64(y1+1)*k, float64(H)), mx: sx / n * k, my: sy / n * k}, true
}

// isSkin matches the light skin of the game's faces, the clearest of what distinguishes the
// middle of a portrait from the rest of the character (surveyed on 147 portraits,
// TestPortraitRuleGame): very light (value ≥ 0.85), low saturation (0.08 to 0.42), hue from 5°
// to 40°. The skin's shadows look too much like fabrics and petals to be of use.
func isSkin(r, g, b uint8) bool {
	R, G, B := int(r), int(g), int(b)
	mx, mn := max(R, G, B), min(R, G, B)
	if mx < 217 || mx != R || mx == mn {
		return false
	}
	sat := float64(mx-mn) / float64(mx)
	if sat < 0.08 || sat > 0.42 {
		return false
	}
	var h float64
	if G >= B {
		h = float64(G-B) / float64(mx-mn) * 60
	} else {
		h = 360 + float64(G-B)/float64(mx-mn)*60
	}
	return h >= 5 && h <= 40
}

// faceBox is the face found, in artwork pixels: its center and its size.
type faceBox struct{ cx, cy, size float64 }

// findFace returns the largest skin patch at the top of the character (8-connectivity on the
// grid), reduced to its top (a square of its area: the bare neck and chest are not part of it).
func (g *grid) findFace(fig figure) (faceBox, bool) {
	n := g.w * g.h
	skin := make([]bool, n)
	for i := 0; i < n; i++ {
		if g.a[i] > 200 && isSkin(g.rgb[i*3], g.rgb[i*3+1], g.rgb[i*3+2]) {
			skin[i] = true
		}
	}
	k := float64(g.k)
	fh := (fig.y1 - fig.y0) / k
	// The expected center (the study's measurement), in grid pixels: the face is rarely far from
	// it.
	rx, ry := (fig.mx+ruleCX*fh*k)/k, (fig.y0+ruleCY*fh*k)/k
	minArea := max(6, int(fh*fh*0.0003))
	label := make([]int32, n)
	var best faceBox
	bestScore := 0.0
	var stack []int
	var cur int32
	for start := 0; start < n; start++ {
		if !skin[start] || label[start] != 0 {
			continue
		}
		cur++
		label[start] = cur
		stack = append(stack[:0], start)
		var pix []int
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			pix = append(pix, i)
			x, y := i%g.w, i/g.w
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx < 0 || ny < 0 || nx >= g.w || ny >= g.h {
						continue
					}
					j := ny*g.w + nx
					if skin[j] && label[j] == 0 {
						label[j] = cur
						stack = append(stack, j)
					}
				}
			}
		}
		if len(pix) < minArea {
			continue
		}
		top := g.h
		for _, i := range pix {
			top = min(top, i/g.w)
		}
		// The top of the patch: the rows of a square of the same area, tightened twice.
		s := math.Sqrt(float64(len(pix)))
		var cx, cy, area float64
		for range 3 {
			cx, cy, area = 0, 0, 0
			for _, i := range pix {
				if y := i / g.w; float64(y-top) < s {
					cx += float64(i%g.w) + 0.5
					cy += float64(y) + 0.5
					area++
				}
			}
			s = math.Max(3, math.Sqrt(area)*1.15)
		}
		// A face has the size of a face: a patch much smaller or much larger than the one the
		// character expects (0.055 of its height; a factor of 1.35 apart) is not one (a
		// reflection, a monster's eye, a light fabric).
		if area == 0 || s < faceMin*fh || s > faceMax*fh {
			continue
		}
		cx, cy = cx/area, cy/area
		dx, dy := (cx-rx)/math.Max(fh, 1)/faceSigma, (cy-ry)/math.Max(fh, 1)/faceSigma
		score := math.Sqrt(area) * math.Exp(-(dx*dx+dy*dy)/2)
		if score > bestScore {
			bestScore = score
			best = faceBox{cx: cx * k, cy: cy * k, size: s * k}
		}
	}
	return best, bestScore > 0
}

// ---- the rule ----

// Proposal is what the rule proposes for an artwork: the square, the strip, and whether the
// face was found (otherwise, the study's measurement, relative to the character).
type Proposal struct {
	Square, Band Crop
	Face         bool
	W, H         int // the dimensions of the artwork
}

// proposeCrops applies the rule to the artwork data; false: no visible pixel.
func proposeCrops(data []byte) (Proposal, bool, error) {
	img, err := decodeNRGBA(data)
	if err != nil {
		return Proposal{}, false, err
	}
	p, ok := proposeOn(img)
	return p, ok, nil
}

func proposeOn(img *image.NRGBA) (Proposal, bool) {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	g := newGrid(img)
	fig, ok := g.figure(W, H)
	if !ok {
		return Proposal{W: W, H: H}, false
	}
	fh := fig.y1 - fig.y0
	side := ruleSide * fh
	cx, cy := fig.mx+ruleCX*fh, fig.y0+ruleCY*fh
	face, found := g.findFace(fig)
	if found {
		// The side: the geometric mean of the one the face gives and the one the character gives
		// (each too scattered on its own).
		side = math.Sqrt(faceSide * face.size * side)
		cx, cy = face.cx+faceDX*face.size, face.cy+faceDY*face.size
	}
	side = math.Max(8, math.Min(side, float64(max(W, H))))
	sq := Crop{X: int(math.Round(cx - side/2)), Y: int(math.Round(cy - side/2)), W: int(math.Round(side)), H: int(math.Round(side))}
	return Proposal{Square: sq, Band: bandFromSquare(sq), Face: found, W: W, H: H}, true
}

// bandFromSquare returns the squad crop taken from the portrait square: centered on it, its
// top close to the square's, 0.366 wide for 1 high (the ratio of the game's crops, homeRatio).
func bandFromSquare(sq Crop) Crop {
	s := float64(sq.W)
	b := BandOfHeight(0, int(math.Round(float64(sq.Y)-bandTop*s)), int(math.Round(bandWidth*s/homeRatio)))
	b.X = int(math.Round(float64(sq.X) + s/2 + bandDX*s - float64(b.W)/2))
	return b
}

// ---- the generation ----

// cropScaled returns the rectangle c of img (the outside transparent), scaled to side × side by
// a Lanczos filter (three lobes, premultiplied colors), laid on the portrait background.
func cropScaled(img *image.NRGBA, c Crop, side int) *image.NRGBA {
	out := resampleCrop(img, c, side, side)
	// The dark background under the artwork: the image becomes opaque.
	bg := portraitBackground
	for i := 0; i < len(out.Pix); i += 4 {
		a := int(out.Pix[i+3])
		out.Pix[i] = uint8((int(out.Pix[i])*a + int(bg.R)*(255-a) + 127) / 255)
		out.Pix[i+1] = uint8((int(out.Pix[i+1])*a + int(bg.G)*(255-a) + 127) / 255)
		out.Pix[i+2] = uint8((int(out.Pix[i+2])*a + int(bg.B)*(255-a) + 127) / 255)
		out.Pix[i+3] = 255
	}
	return out
}

// lanczos3 is the three-lobe Lanczos kernel.
func lanczos3(x float64) float64 {
	x = math.Abs(x)
	if x < 1e-9 {
		return 1
	}
	if x >= 3 {
		return 0
	}
	px := math.Pi * x
	return 3 * math.Sin(px) * math.Sin(px/3) / (px * px)
}

// resampleWeights returns, for each output pixel, the first source pixel and its weights
// (normalized), for a segment [from, from+length) of the source scaled to out pixels.
func resampleWeights(from, length, out int) ([]int, [][]float64) {
	scale := float64(length) / float64(out)
	support := 3 * math.Max(scale, 1)
	starts := make([]int, out)
	weights := make([][]float64, out)
	for o := 0; o < out; o++ {
		center := float64(from) + (float64(o)+0.5)*scale
		lo := int(math.Floor(center - support))
		hi := int(math.Ceil(center + support))
		ws := make([]float64, hi-lo+1)
		sum := 0.0
		for i := range ws {
			v := lanczos3((float64(lo+i) + 0.5 - center) / math.Max(scale, 1))
			ws[i] = v
			sum += v
		}
		if sum != 0 {
			for i := range ws {
				ws[i] /= sum
			}
		}
		starts[o], weights[o] = lo, ws
	}
	return starts, weights
}

// resampleCrop returns the rectangle c of img scaled to ow × oh (Lanczos, premultiplied; the
// outside of the image is transparent).
func resampleCrop(img *image.NRGBA, c Crop, ow, oh int) *image.NRGBA {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	xs, xw := resampleWeights(c.X, c.W, ow)
	ys, yw := resampleWeights(c.Y, c.H, oh)
	// The source rows touched, horizontal pass (premultiplied, in floats).
	y0, y1 := ys[0], ys[oh-1]+len(yw[oh-1])
	rows := make([][]float64, y1-y0)
	for y := y0; y < y1; y++ {
		row := make([]float64, ow*4)
		if y >= 0 && y < H {
			src := img.Pix[y*img.Stride:]
			for o := 0; o < ow; o++ {
				var r, g, b, a float64
				for i, w := range xw[o] {
					x := xs[o] + i
					if x < 0 || x >= W || w == 0 {
						continue
					}
					p := src[x*4:]
					pa := float64(p[3]) * w
					r += float64(p[0]) * pa
					g += float64(p[1]) * pa
					b += float64(p[2]) * pa
					a += pa
				}
				row[o*4], row[o*4+1], row[o*4+2], row[o*4+3] = r, g, b, a
			}
		}
		rows[y-y0] = row
	}
	out := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	for o := 0; o < oh; o++ {
		dst := out.Pix[o*out.Stride:]
		for x := 0; x < ow; x++ {
			var r, g, b, a float64
			for i, w := range yw[o] {
				row := rows[ys[o]+i-y0]
				r += row[x*4] * w
				g += row[x*4+1] * w
				b += row[x*4+2] * w
				a += row[x*4+3] * w
			}
			if a <= 0.5 {
				continue
			}
			dst[x*4] = clamp8(r / a)
			dst[x*4+1] = clamp8(g / a)
			dst[x*4+2] = clamp8(b / a)
			dst[x*4+3] = clamp8(a)
		}
	}
	return out
}

func clamp8(v float64) uint8 {
	switch {
	case v <= 0:
		return 0
	case v >= 255:
		return 255
	}
	return uint8(v + 0.5)
}

// overFrame lays the element frame fr on the thumbnail img (102 × 102, opaque): its ring on
// top, its outside transparent, like the game's thumbnails.
func overFrame(img *image.NRGBA, fr *thumbFrame) {
	if fr == nil || fr.ring.Rect.Dx() != img.Rect.Dx() || fr.ring.Rect.Dy() != img.Rect.Dy() || len(fr.outside)*4 != len(img.Pix) {
		return
	}
	frame := fr.ring
	for i := 0; i < len(img.Pix); i += 4 {
		if fr.outside[i/4] {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 0, 0, 0, 0
			continue
		}
		a := int(frame.Pix[i+3])
		if a == 0 {
			continue
		}
		for c := 0; c < 3; c++ {
			img.Pix[i+c] = uint8((int(frame.Pix[i+c])*a + int(img.Pix[i+c])*(255-a) + 127) / 255)
		}
	}
}

// encodePNG encodes img as PNG (default compression).
func encodePNG(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// BandRatio is the width of the squad crop for a height of 1 (that of the game's crops, up to
// rounding: 2 590 out of 2 622).
const BandRatio = homeRatio

// BandOfHeight returns the squad crop with corner (x, y) and height h, its width at the game's
// ratio.
func BandOfHeight(x, y, h int) Crop {
	return Crop{X: x, Y: y, W: int(math.Round(float64(h) * BandRatio)), H: h}
}
