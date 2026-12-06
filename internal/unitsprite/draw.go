package unitsprite

// The drawing of the effects (shadow, silhouette, arc, lightning bolt, spark), the scaling of the
// sprite and the packing of the sprite sheet. The shapes are drawn by their distance to the
// pixel, edges smoothed over one pixel: what gen_sprite.py drew with Pillow (ellipse, arc,
// blurred line).

import (
	"image"
	"image/color"
	"math"
	"slices"
)

var white = color.NRGBA{255, 255, 255, 255}

// mix : a vers b, de t (0 : a, 1 : b).
func mix(a, b color.NRGBA, t float64) color.NRGBA {
	m := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.NRGBA{m(a.R, b.R), m(a.G, b.G), m(a.B, b.B), 255}
}

// over lays color c (opaque) on pixel (x, y) of img with coverage cov (0 to 1), straight colors.
func over(img *image.NRGBA, x, y int, c color.NRGBA, cov float64) {
	if cov <= 0 {
		return
	}
	cov = min(cov, 1)
	p := img.Pix[img.PixOffset(x, y):]
	da := float64(p[3]) / 255
	oa := cov + da*(1-cov)
	if oa <= 0 {
		return
	}
	blend := func(s uint8, d uint8) uint8 {
		return uint8(math.Round((float64(s)*cov + float64(d)*da*(1-cov)) / oa))
	}
	p[0], p[1], p[2], p[3] = blend(c.R, p[0]), blend(c.G, p[1]), blend(c.B, p[2]), uint8(math.Round(oa*255))
}

// coverage returns the coverage of a pixel whose center is at signed distance d (negative
// inside) from the edge of a shape: edge smoothed over one pixel.
func coverage(d float64) float64 { return math.Max(0, math.Min(1, 0.5-d)) }

// ellipse returns the shadow, a solid black ellipse of w × h.
func ellipse(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rx, ry := float64(w)/2, float64(h)/2
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := (float64(x)+0.5-rx)/rx, (float64(y)+0.5-ry)/ry
			d := (math.Hypot(dx, dy) - 1) * math.Min(rx, ry)
			over(img, x, y, color.NRGBA{0, 0, 0, 255}, coverage(d))
		}
	}
	return img
}

// silhouette returns character fig painted in color c, its alpha kept (the flash, in additive
// blending).
func silhouette(fig *image.NRGBA, c color.NRGBA) *image.NRGBA {
	out := image.NewNRGBA(fig.Rect)
	for i := 0; i+3 < len(fig.Pix); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = c.R, c.G, c.B, fig.Pix[i+3]
	}
	return out
}

// smooth : la rampe douce de 0 (x ≤ a) à 1 (x ≥ b).
func smooth(a, b, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-a)/(b-a)))
	return t * t * (3 - 2*t)
}

// arc returns the hit arc, a crescent facing left (toward the enemy) in a square of side size:
// three concentric strokes, from color c toward white, tapered at the ends (from 110° to 250°,
// counted as Pillow does: from the right, clockwise).
func arc(size int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	center := float64(size) / 2
	cols := []color.NRGBA{c, mix(c, white, 0.6), white}
	for i, col := range cols {
		outer := center - 4 - float64(3*i)
		width := math.Max(2, float64(size)/18-float64(2*i))
		inner := outer - width
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				dx, dy := float64(x)+0.5-center, float64(y)+0.5-center
				deg := math.Atan2(dy, dx) * 180 / math.Pi
				if deg < 0 {
					deg += 360
				}
				if deg < 110 || deg > 250 {
					continue
				}
				r := math.Hypot(dx, dy)
				cov := coverage(math.Max(inner-r, r-outer)) * smooth(0, 14, math.Min(deg-110, 250-deg))
				over(img, x, y, col, cov)
			}
		}
	}
	return img
}

// segDist returns the distance from point p to segment ab.
func segDist(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	t := 0.0
	if l := vx*vx + vy*vy; l > 0 {
		t = math.Max(0, math.Min(1, ((px-ax)*vx+(py-ay)*vy)/l))
	}
	return math.Hypot(px-ax-t*vx, py-ay-t*vy)
}

// polyDist returns the distance from point p to polyline pts.
func polyDist(px, py float64, pts [][2]float64) float64 {
	d := math.Inf(1)
	for i := 1; i < len(pts); i++ {
		d = math.Min(d, segDist(px, py, pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1]))
	}
	return d
}

// bolt returns the lightning bolt, of w × h: a zigzag line from top to bottom, a halo of color
// c and a nearly white core.
func bolt(w, h int, c color.NRGBA) *image.NRGBA {
	W, H := float64(w), float64(h)
	pts := [][2]float64{}
	x, y := W*0.55, 0.0
	for y < H {
		pts = append(pts, [2]float64{x, y})
		y += H / 7
		x = W * 0.75
		if len(pts)%2 == 1 {
			x = W * 0.25
		}
	}
	pts = append(pts, [2]float64{W * 0.5, H - 1})
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	glow := math.Max(3, W/8)     // the halo's half-width
	sigma := math.Max(1.5, W/14) // son flou
	core := math.Max(1, W/24)    // the core's half-width
	hot := color.NRGBA{255, 255, 220, 255}
	for py := 0; py < h; py++ {
		for px := 0; px < w; px++ {
			d := polyDist(float64(px)+0.5, float64(py)+0.5, pts)
			e := math.Max(0, d-glow/2)
			over(img, px, py, c, math.Exp(-e*e/(2*sigma*sigma)))
			over(img, px, py, hot, coverage(d-core))
		}
	}
	return img
}

// spark returns the spark, an eight-ray star in a square of side size.
func spark(size int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	center := float64(size) / 2
	half := math.Max(0.75, float64(size)/24)
	type ray struct{ x, y float64 }
	var rays []ray
	for a := 0; a < 360; a += 45 {
		l := float64(size) * 0.46
		if a%90 != 0 {
			l = float64(size) * 0.25
		}
		s, co := math.Sincos(float64(a) * math.Pi / 180)
		rays = append(rays, ray{center + l*co, center + l*s})
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			d := math.Inf(1)
			for _, r := range rays {
				d = math.Min(d, segDist(float64(x)+0.5, float64(y)+0.5, center, center, r.x, r.y))
			}
			over(img, x, y, c, coverage(d-half))
		}
	}
	return img
}

// ---- scaling ----

// tap : un pixel source et son poids.
type tap struct {
	i int
	w float64
}

// taps returns, for each output pixel (m in all), the source pixels (n in all) it covers and
// their share: the exact average of what it covers. An enlargement by a whole number of times
// gives a single source pixel to each (nearest neighbor, without blur).
func taps(n, m int) [][]tap {
	out := make([][]tap, m)
	for o := range m {
		a := float64(o*n) / float64(m)
		b := float64((o+1)*n) / float64(m)
		for i := int(math.Floor(a)); i < n && float64(i) < b; i++ {
			if w := math.Min(b, float64(i+1)) - math.Max(a, float64(i)); w > 1e-9 {
				out[o] = append(out[o], tap{i, w / (b - a)})
			}
		}
	}
	return out
}

// resize returns img scaled to W × H, colors premultiplied during the computation (a
// transparent edge does not darken the character).
func resize(img *image.NRGBA, W, H int) *image.NRGBA {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, W, H))
	if W == w && H == h {
		copy(out.Pix, img.Pix)
		return out
	}
	xs, ys := taps(w, W), taps(h, H)
	tmp := make([]float64, W*h*4) // horizontal pass, premultiplied
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		for x, list := range xs {
			var acc [4]float64
			for _, t := range list {
				p := row[t.i*4:]
				a := float64(p[3]) * t.w
				acc[0] += float64(p[0]) * a
				acc[1] += float64(p[1]) * a
				acc[2] += float64(p[2]) * a
				acc[3] += a
			}
			copy(tmp[(y*W+x)*4:], acc[:])
		}
	}
	for y, list := range ys {
		for x := 0; x < W; x++ {
			var acc [4]float64
			for _, t := range list {
				p := tmp[(t.i*W+x)*4:]
				for c := range 4 {
					acc[c] += p[c] * t.w
				}
			}
			q := out.Pix[y*out.Stride+x*4:]
			if acc[3] <= 0 {
				continue
			}
			for c := range 3 {
				q[c] = uint8(math.Max(0, math.Min(255, math.Round(acc[c]/acc[3]))))
			}
			q[3] = uint8(math.Max(0, math.Min(255, math.Round(acc[3]))))
		}
	}
	return out
}

// ---- la planche ----

// shelf packs rectangles of sizes sizes onto shelves within width width, from tallest to
// shortest: their places, and the sprite sheet (useful width and height).
func shelf(sizes []image.Point, width int) ([]image.Rectangle, int, int) {
	order := make([]int, len(sizes))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		if sizes[a].Y != sizes[b].Y {
			return sizes[b].Y - sizes[a].Y
		}
		return sizes[b].X - sizes[a].X
	})
	rects := make([]image.Rectangle, len(sizes))
	x, y, row, w := gap, gap, 0, 0
	for _, i := range order {
		s := sizes[i]
		if x > gap && x+s.X+gap > width {
			x, y, row = gap, y+row+gap, 0
		}
		rects[i] = image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(x+s.X, y+s.Y)}
		x += s.X + gap
		row = max(row, s.Y)
		w = max(w, x)
	}
	return rects, max(w, 1), y + row + gap
}

// pack returns the smallest roughly square sprite sheet, under SafeSheet if possible, under
// MaxSheet otherwise; an error beyond.
func pack(sizes []image.Point) ([]image.Rectangle, int, int, error) {
	area, widest := 0, 0
	for _, s := range sizes {
		area += (s.X + gap) * (s.Y + gap)
		widest = max(widest, s.X+2*gap)
	}
	for _, limit := range []int{SafeSheet, MaxSheet} {
		if widest > limit {
			continue
		}
		width := min(max(int(math.Ceil(math.Sqrt(float64(area)*1.1))), widest), limit)
		rects, w, h := shelf(sizes, width)
		if h > limit && width < limit {
			rects, w, h = shelf(sizes, limit)
		}
		if w <= limit && h <= limit {
			return rects, w, h, nil
		}
	}
	return nil, 0, 0, tr.Errorf("the parts do not fit in a sprite sheet of %d × %d pixels: reduce the size", MaxSheet, MaxSheet)
}
