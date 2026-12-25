package unitsprite

// The colors of poses drawn by AI, brought to the game's (batch IG7): hard edges, a dark outline
// one pixel wide, a little more light and color, one palette of few colors for all the poses.

import (
	"image"
	"math"
	"slices"
)

// tone gives the poses, already at the game's size, the look of the game's sprites. light, in
// percent, is the light asked for (100: the rule's); outline, in percent, how much the outline
// is darkened.
func tone(imgs []*image.NRGBA, light, outline int) {
	var hist [256]float64
	count := 0.0
	for _, img := range imgs {
		harden(img, 1-float64(outline)/100)
		eachSolid(img, func(p []uint8) {
			hist[mean(p)]++
			count++
		})
	}
	if count == 0 {
		return
	}
	// The mean light aimed at: a dark character gets a third of the way to the game's usual 110.
	now := 0.0
	for v, n := range hist {
		now += float64(v) * n / count
	}
	aim := now
	if now < 110 {
		aim += (110 - now) / 3
	}
	aim = math.Min(math.Max(aim*float64(light)/100, 8), 247)
	lo, hi := 0.2, 5.0
	for range 30 {
		g := (lo + hi) / 2
		m := 0.0
		for v, n := range hist {
			m += 255 * math.Pow(float64(v)/255, g) * n / count
		}
		if m > aim {
			lo = g
		} else {
			hi = g
		}
	}
	var curve [256]float64
	for v := range curve {
		c := 255 * math.Pow(float64(v)/255, (lo+hi)/2)
		curve[v] = (c-aim)*1.08 + aim // a little more contrast, around the mean
	}
	for _, img := range imgs {
		eachSolid(img, func(p []uint8) {
			l := (float64(p[0]) + float64(p[1]) + float64(p[2])) / 3
			for i := range 3 {
				v := math.Min(math.Max(l+(float64(p[i])-l)*1.12, 0), 255)
				p[i] = uint8(math.Min(math.Max(math.Round(curve[uint8(v+0.5)]), 0), 255))
			}
		})
	}
	quantize(imgs, paletteSize)
}

func mean(p []uint8) int { return (int(p[0]) + int(p[1]) + int(p[2])) / 3 }

// eachSolid calls f on each visible pixel of img.
func eachSolid(img *image.NRGBA, f func(p []uint8)) {
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if img.Pix[i+3] > 0 {
			f(img.Pix[i : i+4])
		}
	}
}

// harden makes each pixel of img solid or empty, and multiplies those of its outline (a solid
// pixel with an empty neighbor) by edge.
func harden(img *image.NRGBA, edge float64) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	solid := make([]bool, w*h)
	for y := range h {
		for x := range w {
			p := img.Pix[y*img.Stride+x*4:]
			if p[3] >= bodyAlpha {
				solid[y*w+x], p[3] = true, 255
			} else {
				p[0], p[1], p[2], p[3] = 0, 0, 0, 0
			}
		}
	}
	at := func(x, y int) bool { return x >= 0 && y >= 0 && x < w && y < h && solid[y*w+x] }
	for y := range h {
		for x := range w {
			if at(x, y) && !(at(x-1, y) && at(x+1, y) && at(x, y-1) && at(x, y+1)) {
				p := img.Pix[y*img.Stride+x*4:]
				for i := range 3 {
					p[i] = uint8(float64(p[i])*edge + 0.5)
				}
			}
		}
	}
}

// quantize reduces the solid pixels of all the images to n colors at most, shared: a median cut,
// then three rounds of nearest means.
func quantize(imgs []*image.NRGBA, n int) {
	type entry struct {
		c [3]uint8
		n int
	}
	counts := map[[3]uint8]int{}
	for _, img := range imgs {
		eachSolid(img, func(p []uint8) { counts[[3]uint8{p[0], p[1], p[2]}]++ })
	}
	if len(counts) <= n {
		return
	}
	colors := make([]entry, 0, len(counts))
	for c, k := range counts {
		colors = append(colors, entry{c, k})
	}
	slices.SortFunc(colors, func(a, b entry) int { return slices.Compare(a.c[:], b.c[:]) }) // the same result each time
	// box: a range of colors, its widest channel and its weight.
	type box struct {
		list   []entry
		ch     int
		spread int
	}
	measure := func(list []entry) box {
		b := box{list: list}
		for ch := range 3 {
			lo, hi := 255, 0
			for _, e := range list {
				lo, hi = min(lo, int(e.c[ch])), max(hi, int(e.c[ch]))
			}
			if hi-lo > b.spread {
				b.ch, b.spread = ch, hi-lo
			}
		}
		return b
	}
	weight := func(list []entry) int {
		k := 0
		for _, e := range list {
			k += e.n
		}
		return k
	}
	boxes := []box{measure(colors)}
	for len(boxes) < n {
		pick, best := -1, 0.0
		for i, b := range boxes {
			if s := float64(b.spread) * math.Sqrt(float64(weight(b.list))); len(b.list) > 1 && s > best {
				pick, best = i, s
			}
		}
		if pick < 0 {
			break
		}
		b := boxes[pick]
		slices.SortStableFunc(b.list, func(x, y entry) int { return int(x.c[b.ch]) - int(y.c[b.ch]) })
		half, k, at := weight(b.list)/2, 0, 1
		for i, e := range b.list {
			if k += e.n; k >= half {
				at = min(max(1, i+1), len(b.list)-1)
				break
			}
		}
		boxes[pick] = measure(b.list[:at])
		boxes = append(boxes, measure(b.list[at:]))
	}
	palette := make([][3]float64, len(boxes))
	for i, b := range boxes {
		k := float64(weight(b.list))
		for _, e := range b.list {
			for ch := range 3 {
				palette[i][ch] += float64(e.c[ch]) * float64(e.n) / k
			}
		}
	}
	nearest := func(c [3]uint8) int {
		best, bestD := 0, math.Inf(1)
		for i, q := range palette {
			r, g, b := float64(c[0])-q[0], float64(c[1])-q[1], float64(c[2])-q[2]
			if d := r*r + g*g + b*b; d < bestD {
				best, bestD = i, d
			}
		}
		return best
	}
	for range 3 {
		sums := make([][4]float64, len(palette))
		for _, e := range colors {
			i := nearest(e.c)
			for ch := range 3 {
				sums[i][ch] += float64(e.c[ch]) * float64(e.n)
			}
			sums[i][3] += float64(e.n)
		}
		for i, s := range sums {
			if s[3] > 0 {
				palette[i] = [3]float64{s[0] / s[3], s[1] / s[3], s[2] / s[3]}
			}
		}
	}
	to := make(map[[3]uint8][3]uint8, len(colors))
	for _, e := range colors {
		q := palette[nearest(e.c)]
		to[e.c] = [3]uint8{uint8(q[0] + 0.5), uint8(q[1] + 0.5), uint8(q[2] + 0.5)}
	}
	for _, img := range imgs {
		eachSolid(img, func(p []uint8) {
			q := to[[3]uint8{p[0], p[1], p[2]}]
			p[0], p[1], p[2] = q[0], q[1], q[2]
		})
	}
}
