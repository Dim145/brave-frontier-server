// Package unitguide helps repaint the sprite sheet of a model unit (batch UN6, docs/web/workshop.md
// § UN6; track 3 of a private study, proven by
// a working file outside the repository and checked on the emulator).
//
// The model's frame layout (CGG) and animations (CGS) are kept; only the inside of the sheet
// rectangles that the layout uses is repainted: a recolouring, an armour variant. The package
// provides:
//
//   - the layout's rectangles (Rects), numbered in reading order (top to bottom, then left to
//     right), with the number of parts that use each one and whether they are only drawn with
//     additive blending (an effect);
//   - the guide (Guide): the sheet enlarged on a checkerboard, each rectangle outlined and
//     numbered; and the layer (Layer): the rectangles alone, at the sheet's size, to put on top of
//     the sheet in a drawing program;
//   - the repaint check (Check): same size, no rectangle emptied, something repainted; whatever is
//     painted outside the rectangles is put back as in the model's sheet (the game never shows it,
//     but the client smooths the sheet when halving it: a pixel next to a rectangle would bleed
//     into its part).
//
// The package reads no file: bytes in, bytes out. Refusal messages are written for the
// administrator: i18n messages, put in the language of the admin page.
package unitguide

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"

	"bfserver/internal/i18n"
	"bfserver/internal/unitanim"
)

// Limits.
const (
	// MaxSide: the side of a sheet (the game's: 2,080 at most; the atelier's: 4,096).
	MaxSide = 4096
	// visibleAlpha: a pixel counts as visible from this opacity on.
	visibleAlpha = 8
	// near: the distance (in pixels) within which a pixel painted outside is said to overflow a
	// rectangle.
	near = 12
)

// Rect is a sheet rectangle that the layout uses.
type Rect struct {
	// N is its number, from 1, in reading order.
	N int
	// R is its place in the sheet (clipped to the sheet).
	R image.Rectangle
	// Uses counts the layout parts that use it; Effect: all of them are additive.
	Uses   int
	Effect bool
}

// ErrOutside: the layout takes parts from outside the sheet (seven units of the game do).
var ErrOutside = errors.New("unitguide: layout reaches outside the sheet")

// Rects returns the rectangles of layout cgg in a w × h sheet (page 0, visible parts), numbered in
// reading order. ErrOutside: a rectangle overflows the sheet (the rectangles are still returned).
func Rects(cgg []byte, w, h int) ([]Rect, error) {
	frames, err := unitanim.ParseCGG(cgg)
	if err != nil {
		return nil, err
	}
	type acc struct{ uses, add int }
	seen := map[image.Rectangle]*acc{}
	var order []image.Rectangle
	sheet := image.Rect(0, 0, w, h)
	outside := false
	for _, f := range frames {
		for _, p := range f.Parts {
			if p.Page != 0 || p.Src.Empty() {
				continue
			}
			if !p.Src.In(sheet) {
				outside = true
			}
			a := seen[p.Src]
			if a == nil {
				a = &acc{}
				seen[p.Src] = a
				order = append(order, p.Src)
			}
			a.uses++
			if p.Blend == unitanim.BlendAdd {
				a.add++
			}
		}
	}
	slices.SortStableFunc(order, func(a, b image.Rectangle) int {
		if a.Min.Y != b.Min.Y {
			return a.Min.Y - b.Min.Y
		}
		if a.Min.X != b.Min.X {
			return a.Min.X - b.Min.X
		}
		return a.Dx()*a.Dy() - b.Dx()*b.Dy()
	})
	out := make([]Rect, 0, len(order))
	for i, r := range order {
		a := seen[r]
		out = append(out, Rect{N: i + 1, R: r.Intersect(sheet), Uses: a.uses, Effect: a.add == a.uses})
	}
	if outside {
		return out, ErrOutside
	}
	return out, nil
}

// decode decodes a PNG into NRGBA, at the origin.
func decode(data []byte) (*image.NRGBA, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxSide || cfg.Height > MaxSide {
		return nil, fmt.Errorf("unitguide: %d x %d image, %d per side at most", cfg.Width, cfg.Height, MaxSide)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	n := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(n, n.Bounds(), img, b.Min, draw.Src)
	return n, nil
}

func encode(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Guide colours: the checkerboard, a part of the character, an effect, the digits.
var (
	checkA    = color.NRGBA{60, 60, 70, 255}
	checkB    = color.NRGBA{80, 80, 92, 255}
	bodyLine  = color.NRGBA{0, 255, 160, 255}
	fxLine    = color.NRGBA{255, 140, 30, 255}
	digitFill = color.NRGBA{255, 240, 0, 255}
	digitEdge = color.NRGBA{0, 0, 0, 255}
)

// Scale returns the enlargement of the guide of a w × h sheet: twice, except beyond 1,024 per
// side.
func Scale(w, h int) int {
	if max(w, h) > 1024 {
		return 1
	}
	return 2
}

// Guide returns sheet (a PNG) enlarged (Scale) on a checkerboard, each rectangle of rects outlined
// (green: a part of the character; orange: an effect) and numbered.
func Guide(sheet []byte, rects []Rect) ([]byte, error) {
	src, err := decode(sheet)
	if err != nil {
		return nil, err
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	k := Scale(w, h)
	out := image.NewNRGBA(image.Rect(0, 0, w*k, h*k))
	for y := 0; y < h*k; y++ {
		for x := 0; x < w*k; x++ {
			c := checkA
			if (x/16+y/16)%2 == 1 {
				c = checkB
			}
			s := src.NRGBAAt(x/k, y/k)
			a := uint32(s.A)
			blend := func(sv, bv uint8) uint8 { return uint8((uint32(sv)*a + uint32(bv)*(255-a) + 127) / 255) }
			out.SetNRGBA(x, y, color.NRGBA{blend(s.R, c.R), blend(s.G, c.G), blend(s.B, c.B), 255})
		}
	}
	drawRects(out, rects, k, true)
	return encode(out)
}

// Layer returns the rectangles' layer at the sheet's size (w × h), transparent elsewhere: to put
// above the sheet in a drawing program.
func Layer(w, h int, rects []Rect) ([]byte, error) {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	drawRects(out, rects, 1, false)
	return encode(out)
}

// drawRects outlines the rectangles (a one-pixel border, inside), enlarged k times, and writes
// their numbers (digits).
func drawRects(img *image.NRGBA, rects []Rect, k int, digits bool) {
	for _, r := range rects {
		c := bodyLine
		if r.Effect {
			c = fxLine
		}
		b := image.Rect(r.R.Min.X*k, r.R.Min.Y*k, r.R.Max.X*k, r.R.Max.Y*k)
		for x := b.Min.X; x < b.Max.X; x++ {
			img.SetNRGBA(x, b.Min.Y, c)
			img.SetNRGBA(x, b.Max.Y-1, c)
		}
		for y := b.Min.Y; y < b.Max.Y; y++ {
			img.SetNRGBA(b.Min.X, y, c)
			img.SetNRGBA(b.Max.X-1, y, c)
		}
	}
	if !digits {
		return
	}
	for _, r := range rects {
		number(img, r.N, r.R.Min.X*k+2, r.R.Min.Y*k+2, k)
	}
}

// font holds the digits, 3 × 5 pixels (one row per entry, bit 2 on the left).
var font = [10][5]uint8{
	{7, 5, 5, 5, 7}, {2, 6, 2, 2, 7}, {7, 1, 7, 4, 7}, {7, 1, 7, 1, 7}, {5, 5, 7, 1, 1},
	{7, 4, 7, 1, 7}, {7, 4, 7, 5, 7}, {7, 1, 1, 2, 2}, {7, 5, 7, 5, 7}, {7, 5, 7, 1, 7},
}

// number writes n at (x, y): 3 × 5 digits enlarged s times, edged in black.
func number(img *image.NRGBA, n, x, y, s int) {
	text := fmt.Sprint(n)
	pix := func(px, py int, c color.NRGBA) {
		if image.Pt(px, py).In(img.Rect) {
			img.SetNRGBA(px, py, c)
		}
	}
	glyph := func(fill bool) {
		for i, ch := range text {
			g := font[ch-'0']
			ox := x + i*4*s
			for row := range 5 {
				for col := range 3 {
					if g[row]&(4>>col) == 0 {
						continue
					}
					for dy := range s {
						for dx := range s {
							px, py := ox+col*s+dx, y+row*s+dy
							if fill {
								pix(px, py, digitFill)
								continue
							}
							for _, d := range []image.Point{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {-1, -1}, {1, 1}, {-1, 1}, {1, -1}} {
								pix(px+d.X, py+d.Y, digitEdge)
							}
						}
					}
				}
			}
		}
	}
	glyph(false)
	glyph(true)
}

// Report is what the repaint check saw, without refusing it.
type Report struct {
	// Outside counts the pixels painted outside the rectangles, put back as in the model's sheet;
	// Overflow lists the rectangles they overflow (within 12 pixels), by number.
	Outside  int
	Overflow []int
	// Changed lists the rectangles whose silhouette changed a lot (less than half in common): to
	// check in the preview (a moved part no longer lines up).
	Changed []int
	// Repainted counts the rectangles with at least one changed pixel.
	Repainted int
}

// Refusal is a refused repaint; Msg is the reason, written for the administrator (put in the
// language of the admin page).
type Refusal struct{ Msg i18n.Msg }

func (e *Refusal) Error() string { return e.Msg.String() }

// differs reports whether two sheet pixels differ (two transparent pixels are the same).
func differs(a, b []uint8) bool {
	if a[3] == 0 && b[3] == 0 {
		return false
	}
	d := func(x, y uint8) bool { return int(x) > int(y)+2 || int(y) > int(x)+2 }
	return d(a[0], b[0]) || d(a[1], b[1]) || d(a[2], b[2]) || d(a[3], b[3])
}

// Check checks the repainted sheet repaint against the model's sheet (model) and its rectangles:
// same size, no rectangle emptied, something repainted (otherwise a *Refusal). It returns the sheet
// to publish (outside the rectangles, put back as in the model) and what it saw.
func Check(model, repaint []byte, rects []Rect) ([]byte, Report, error) {
	var rep Report
	refuse := func(msg i18n.Msg) error { return &Refusal{msg} }
	switch {
	case len(repaint) == 0:
		return nil, rep, refuse(tr.N("the file is empty"))
	case bytes.HasPrefix(repaint, []byte("\xff\xd8\xff")):
		return nil, rep, refuse(tr.N("it is a JPEG, which loses the transparency and blurs the edges: save the sprite sheet as PNG"))
	case !bytes.HasPrefix(repaint, []byte("\x89PNG\r\n\x1a\n")):
		return nil, rep, refuse(tr.N("it is not a PNG: save the repainted sprite sheet as PNG"))
	}
	m, err := decode(model)
	if err != nil {
		return nil, rep, fmt.Errorf("unitguide: model sheet: %w", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(repaint))
	if err != nil {
		return nil, rep, refuse(tr.N("unreadable PNG"))
	}
	w, h := m.Rect.Dx(), m.Rect.Dy()
	if pw, ph := cfg.Width, cfg.Height; pw != w || ph != h {
		if k := Scale(w, h); pw == w*k && ph == h*k && k > 1 {
			return nil, rep, refuse(tr.M("the repainted sprite sheet is %d × %d pixels, the template's %d × %d: the template's frame layout would no longer fit. Repaint the template's sprite sheet itself, without enlarging, cropping or resizing it, and export it at 100%% (it is %d times the template's size: is it the guide, enlarged? The guide is for looking; the sprite sheet is what you repaint)", pw, ph, w, h, k))
		}
		return nil, rep, refuse(tr.M("the repainted sprite sheet is %d × %d pixels, the template's %d × %d: the template's frame layout would no longer fit. Repaint the template's sprite sheet itself, without enlarging, cropping or resizing it, and export it at 100%%", pw, ph, w, h))
	}
	p, err := decode(repaint)
	if err != nil {
		return nil, rep, refuse(tr.N("unreadable PNG"))
	}
	inside := make([]bool, w*h)
	for _, r := range rects {
		for y := r.R.Min.Y; y < r.R.Max.Y; y++ {
			for x := r.R.Min.X; x < r.R.Max.X; x++ {
				inside[y*w+x] = true
			}
		}
	}
	// Outside: put back as in the model; note which rectangle it overflows.
	out := image.NewNRGBA(p.Rect)
	copy(out.Pix, p.Pix)
	over := map[int]bool{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if inside[y*w+x] {
				continue
			}
			o := y*out.Stride + x*4
			if !differs(out.Pix[o:o+4], m.Pix[o:o+4]) {
				continue
			}
			copy(out.Pix[o:o+4], m.Pix[o:o+4])
			rep.Outside++
			best, bd := 0, near+1
			for _, r := range rects {
				dx := max(r.R.Min.X-x, 0, x-(r.R.Max.X-1))
				dy := max(r.R.Min.Y-y, 0, y-(r.R.Max.Y-1))
				if d := max(dx, dy); d < bd {
					best, bd = r.N, d
				}
			}
			if best > 0 {
				over[best] = true
			}
		}
	}
	for n := range over {
		rep.Overflow = append(rep.Overflow, n)
	}
	slices.Sort(rep.Overflow)
	// Inside: no rectangle emptied; the silhouettes that changed.
	var emptied []i18n.Msg
	for _, r := range rects {
		var before, after, both int
		changed := false
		for y := r.R.Min.Y; y < r.R.Max.Y; y++ {
			for x := r.R.Min.X; x < r.R.Max.X; x++ {
				o := y*w*4 + x*4
				a, b := m.Pix[o+3] >= visibleAlpha, out.Pix[o+3] >= visibleAlpha
				if a {
					before++
				}
				if b {
					after++
				}
				if a && b {
					both++
				}
				if !changed && differs(m.Pix[o:o+4], out.Pix[o:o+4]) {
					changed = true
				}
			}
		}
		if changed {
			rep.Repainted++
		}
		if before > 0 && after == 0 {
			emptied = append(emptied, tr.M("%d (%d part(s))", r.N, r.Uses))
			continue
		}
		if before >= 16 && 2*both < before+after-both {
			rep.Changed = append(rep.Changed, r.N)
		}
	}
	switch {
	case len(emptied) == 1:
		return nil, rep, refuse(tr.M("rectangle %s is empty: its part would disappear from the animation. Repaint it, or leave it as it is in the template's sprite sheet", emptied[0]))
	case len(emptied) > 1:
		return nil, rep, refuse(tr.M("rectangles %s are empty: their parts would disappear from the animation. Repaint them, or leave them as they are in the template's sprite sheet", join(emptied)))
	case rep.Repainted == 0:
		return nil, rep, refuse(tr.N("nothing is repainted inside the rectangles: it is the template's sprite sheet (to take it as it is, \"Copy from the template\" is enough)"))
	}
	data, err := encode(out)
	if err != nil {
		return nil, rep, err
	}
	return data, rep, nil
}

// join returns "3, 7 and 12" (for the refusal messages), in the language of the page.
func join(v []i18n.Msg) i18n.Msg {
	if len(v) == 1 {
		return v[0]
	}
	head := v[0]
	for _, x := range v[1 : len(v)-1] {
		head = tr.M("%s, %s", head, x)
	}
	return tr.M("%s and %s", head, v[len(v)-1])
}
