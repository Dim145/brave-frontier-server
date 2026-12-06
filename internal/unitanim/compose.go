package unitanim

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// maxSheet is the side of a sprite sheet (the largest in the game are 2048 x 2080).
const maxSheet = 4096

// sheet is the sprite sheet of parts, in 8-bit straight (non-premultiplied) colours.
type sheet struct {
	w, h   int
	stride int
	idx    []uint8       // palette sheet: one index per pixel
	pal    [256][4]uint8 // its palette
	pix    []uint8       // otherwise: four bytes per pixel
}

// decodeSheet decodes the sprite sheet (a palette PNG most often, sometimes RGBA).
func decodeSheet(data []byte) (*sheet, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("%v: sprite sheet: %v", ErrFormat, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxSheet || cfg.Height > maxSheet {
		return nil, tr.Errorf("%v: sprite sheet of %d x %d", ErrTooLarge, cfg.Width, cfg.Height)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("%v: sprite sheet: %v", ErrFormat, err)
	}
	b := img.Bounds()
	s := &sheet{w: b.Dx(), h: b.Dy()}
	switch m := img.(type) {
	case *image.Paletted:
		s.idx, s.stride = m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride
		for i, c := range m.Palette {
			if i >= len(s.pal) {
				break
			}
			n := color.NRGBAModel.Convert(c).(color.NRGBA)
			s.pal[i] = [4]uint8{n.R, n.G, n.B, n.A}
		}
	case *image.NRGBA:
		s.pix, s.stride = m.Pix[m.PixOffset(b.Min.X, b.Min.Y):], m.Stride
	default:
		n := image.NewNRGBA(image.Rect(0, 0, s.w, s.h))
		draw.Draw(n, n.Bounds(), img, b.Min, draw.Src)
		s.pix, s.stride = n.Pix, n.Stride
	}
	return s, nil
}

// at returns the pixel (x, y) of the sprite sheet; transparent outside the sheet.
func (s *sheet) at(x, y int) (r, g, b, a uint32) {
	if x < 0 || y < 0 || x >= s.w || y >= s.h {
		return 0, 0, 0, 0
	}
	if s.idx != nil {
		c := &s.pal[s.idx[y*s.stride+x]]
		return uint32(c[0]), uint32(c[1]), uint32(c[2]), uint32(c[3])
	}
	p := s.pix[y*s.stride+x*4:]
	return uint32(p[0]), uint32(p[1]), uint32(p[2]), uint32(p[3])
}

// canvas is the box being composed, premultiplied RGBA on 16 bits per channel (enough for
// opacity and overlaps not to shift any colour).
type canvas struct {
	w, h int
	pix  []uint16
}

func newCanvas(w, h int) *canvas { return &canvas{w: w, h: h, pix: make([]uint16, w*h*4)} }

func (c *canvas) clear() { clear(c.pix) }

const full = 0xffff

// draw places the part p of the sprite sheet s, the frame's anchor being at (ox, oy) in the box.
func (c *canvas) draw(s *sheet, p *Part, ox, oy int) {
	box := p.box()
	x0, y0 := ox+box.Min.X, oy+box.Min.Y
	dw, dh := box.Dx(), box.Dy()
	opacity := uint32(min(p.Opacity, 100))
	add := p.Blend == BlendAdd
	free := p.free()
	var t turn
	if free {
		t = p.turn()
	}
	for v := 0; v < dh; v++ {
		y := y0 + v
		if y < 0 || y >= c.h {
			continue
		}
		for u := 0; u < dw; u++ {
			x := x0 + u
			if x < 0 || x >= c.w {
				continue
			}
			var i, j int
			if free {
				var in bool
				if i, j, in = t.source(box.Min.X+u, box.Min.Y+v); !in {
					continue
				}
			} else {
				i, j = p.source(u, v)
			}
			r, g, b, a := s.at(p.Src.Min.X+i, p.Src.Min.Y+j)
			if a == 0 {
				continue
			}
			a = (a*257*opacity + 50) / 100
			r, g, b = (r*a+127)/255, (g*a+127)/255, (b*a+127)/255
			d := c.pix[(y*c.w+x)*4:][:4]
			if add {
				// Additive blending: the colour is added to what is underneath. On a
				// transparent background, the pixel only becomes as opaque as it is bright: a
				// halo on a black background stays a halo.
				dr, dg, db := min(uint32(d[0])+r, full), min(uint32(d[1])+g, full), min(uint32(d[2])+b, full)
				d[0], d[1], d[2] = uint16(dr), uint16(dg), uint16(db)
				d[3] = uint16(max(uint32(d[3]), dr, dg, db))
				continue
			}
			if a >= full {
				d[0], d[1], d[2], d[3] = uint16(r), uint16(g), uint16(b), full
				continue
			}
			k := full - a
			d[0] = uint16(r + (uint32(d[0])*k+full/2)/full)
			d[1] = uint16(g + (uint32(d[1])*k+full/2)/full)
			d[2] = uint16(b + (uint32(d[2])*k+full/2)/full)
			d[3] = uint16(a + (uint32(d[3])*k+full/2)/full)
		}
	}
}

// export writes the box into dst, in 8-bit straight colours; a transparent pixel is all zero.
func (c *canvas) export(dst *image.NRGBA) {
	for i, o := 0, 0; i < len(c.pix); i, o = i+4, o+4 {
		a := uint32(c.pix[i+3])
		a8 := (a + 128) / 257
		if a8 == 0 {
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = 0, 0, 0, 0
			continue
		}
		dst.Pix[o] = uint8(min((uint32(c.pix[i])*255+a/2)/a, 255))
		dst.Pix[o+1] = uint8(min((uint32(c.pix[i+1])*255+a/2)/a, 255))
		dst.Pix[o+2] = uint8(min((uint32(c.pix[i+2])*255+a/2)/a, 255))
		dst.Pix[o+3] = uint8(a8)
	}
}

// Sprite is a unit ready to compose (sprite sheet decoded, frames read).
type Sprite struct {
	sheet  *sheet
	frames []Frame
}

// New decodes the sprite sheet (PNG) and reads the composition (CGG).
func New(sheetPNG, cgg []byte) (*Sprite, error) {
	frames, err := ParseCGG(cgg)
	if err != nil {
		return nil, err
	}
	s, err := decodeSheet(sheetPNG)
	if err != nil {
		return nil, err
	}
	return &Sprite{sheet: s, frames: frames}, nil
}

// Sequence is a sequence of a unit, ready to render.
type Sequence struct {
	sprite *Sprite
	steps  []Step
	Layout Layout
}

// Sequence reads the sequence cgs and computes its common box.
func (s *Sprite) Sequence(cgs []byte) (*Sequence, error) {
	steps, err := ParseCGS(cgs)
	if err != nil {
		return nil, err
	}
	steps = usable(s.frames, steps)
	l, err := layout(s.frames, steps)
	if err != nil {
		return nil, err
	}
	return &Sequence{sprite: s, steps: steps, Layout: l}, nil
}

// Len returns the number of rendered steps.
func (q *Sequence) Len() int { return len(q.steps) }

// Ticks returns the duration of step i, in sixtieths of a second.
func (q *Sequence) Ticks(i int) int { return q.steps[i].Ticks }

// Pause lengthens the last step by ticks sixtieths of a second. The game plays an attack once;
// replayed in a loop without respite, it reads poorly: a pause separates it from the next one.
// A still frame (Layout.Ticks zero) stays one.
func (q *Sequence) Pause(ticks int) {
	if ticks > 0 && q.Layout.Ticks > 0 {
		q.steps[len(q.steps)-1].Ticks += ticks
		q.Layout.Ticks += ticks
	}
}

// compose draws step i into c (cleared first): from the last listed part to the first.
func (q *Sequence) compose(c *canvas, i int) {
	c.clear()
	st := q.steps[i]
	f := &q.sprite.frames[st.Frame]
	for k := len(f.Parts) - 1; k >= 0; k-- {
		p := &f.Parts[k]
		if !p.drawn() {
			continue
		}
		c.draw(q.sprite.sheet, p, st.DX+q.Layout.Origin.X, st.DY+q.Layout.Origin.Y)
	}
}

// Frame renders step i on the common box.
func (q *Sequence) Frame(i int) *image.NRGBA {
	c := newCanvas(q.Layout.W, q.Layout.H)
	q.compose(c, i)
	img := image.NewNRGBA(image.Rect(0, 0, c.w, c.h))
	c.export(img)
	return img
}

// APNG renders the sequence as an animated PNG, played in a loop. A sequence of a single step
// gives an ordinary PNG.
func (q *Sequence) APNG() []byte {
	w, h := q.Layout.W, q.Layout.H
	c := newCanvas(w, h)
	cur, prev := image.NewNRGBA(image.Rect(0, 0, w, h)), image.NewNRGBA(image.Rect(0, 0, w, h))
	e := newEncoder(w, h, len(q.steps))
	for i := range q.steps {
		q.compose(c, i)
		c.export(cur)
		e.frame(cur, prev, q.steps[i].Ticks)
		cur, prev = prev, cur
	}
	return e.finish()
}

// Still renders the still frame of the sequence: its first step, on the common box.
func (q *Sequence) Still() []byte {
	img := q.Frame(0)
	e := newEncoder(q.Layout.W, q.Layout.H, 1)
	e.frame(img, nil, q.steps[0].Ticks)
	return e.finish()
}
