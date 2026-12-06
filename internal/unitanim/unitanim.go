// Package unitanim composes the battle animation of a unit from the game files, which contain
// no ready-made image of it:
//
//	unit/img/unit_anime_<id>.png       the sprite sheet of parts
//	unit/cgg/unit_cgg_<id>.csv         the composition of each frame (CGG)
//	unit/cgs/unit_<seq>_cgs_<id>.csv   a sequence: idle, atk, move (CGS)
//
// CGG: one line per frame, integers separated by commas (trailing comma, CRLF line endings):
//
//	anchor, number of parts, then 11 fields per part:
//	x, y, flip, blend, opacity, rotation, x, y, width, height in the sprite sheet, page
//
// x, y: relative to the frame's anchor (y downwards); the anchor is on the ground, under the
// unit. Flip: 0 none, 1 horizontal, 2 vertical, 3 both; it applies to the part as it is in the
// sprite sheet, before the rotation. Rotation: whole degrees, counter-clockwise. For the
// quarter turns the client handles separately (0, ±90, ±180, ±270), (x, y) is the top-left
// corner of the rectangle the part occupies once turned; for any other angle (30, 45, but also
// 360 or 450), the client places the part by its centre, at (x, y), and turns it by the exact
// angle (EdgeAnimeCggPart::getSprite; seen on the emulator, a private study
// § 3). The game only has quarter turns; a free angle is rendered to the nearest pixel, where
// the client smooths. Blend: 0 normal, 1 additive; 2 (rare, 0.1 % of the parts: shadows and
// dark halos) is not identified and renders like normal. Opacity: percent. The last listed
// part is drawn first (it is at the back). Page: 0 for the unit's sprite sheet; the parts of
// another page (avatars on two sheets) are not rendered. The anchor (first field) is always 0.
//
// These rules were checked on the rendering of real units (docs/web/public-site.md).
//
// CGS: one line per step: frame number (CGG line, from 0), x offset, y offset, duration in
// sixtieths of a second. A step of zero duration is skipped; a sequence where no step lasts
// (the walk of 10011: "12,0,0,0") is a still frame, its first step, which the game also shows.
//
// The package reads no file: it receives the bytes and renders an animated PNG (APNG, 8-bit
// RGBA) or the still frame of the first step. All the frames of a sequence share one box: the
// union of the rectangles of their parts, offsets included.
package unitanim

import (
	"bytes"
	"image"
	"math"
	"strconv"
	"strings"
)

// Flips of a part (field 3): bit 0 horizontal, bit 1 vertical.
const (
	FlipNone = 0
	FlipH    = 1
	FlipV    = 2
	FlipBoth = 3
)

// Blends of a part (field 4).
const (
	BlendNormal = 0
	BlendAdd    = 1
)

// Reading bounds: beyond them, the file is rejected.
const (
	maxFrames = 4096 // frames of a CGG
	maxParts  = 1024 // parts of a frame
	maxSteps  = 1024 // steps of a sequence
	// maxSide, maxArea: the box of a sequence.
	maxSide = 2048
	maxArea = 1 << 21
	// The bounds on the computation time of a sequence: maxWork, pixels encoded (box x steps);
	// maxPaint, pixels drawn (area of the parts of all the steps). The game content reaches at
	// most 24 and 34 million.
	maxWork  = 96 << 20
	maxPaint = 512 << 20
	// TicksPerSecond is the unit of the durations of a CGS.
	TicksPerSecond = 60
)

// Errors.
var (
	ErrFormat   = tr.Errorf("unitanim: unreadable file")
	ErrEmpty    = tr.Errorf("unitanim: empty sequence")
	ErrTooLarge = tr.Errorf("unitanim: sequence too large")
)

// Part is a part of a frame.
type Part struct {
	X, Y    int             // top-left corner of the placed part, relative to the anchor
	Flip    int             // FlipNone, FlipH, FlipV, FlipBoth
	Blend   int             // BlendNormal, BlendAdd
	Opacity int             // percent
	Rotate  int             // degrees, counter-clockwise
	Src     image.Rectangle // in the sprite sheet
	Page    int
}

// Frame is a frame, its parts in file order (the last one is at the back).
type Frame struct {
	Anchor int
	Parts  []Part
}

// Step is a step of a sequence.
type Step struct {
	Frame  int // number of the frame in the CGG
	DX, DY int // offset of the frame
	Ticks  int // duration, in sixtieths of a second
}

// lines returns the non-empty lines of a game CSV file, as fields (trailing comma removed).
func lines(data []byte, max int) ([][]string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var out [][]string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimRight(line, ",")
		if line == "" {
			continue
		}
		if len(out) >= max {
			return nil, tr.Errorf("%v: more than %d lines", ErrFormat, max)
		}
		out = append(out, strings.Split(line, ","))
	}
	return out, nil
}

// num parses an integer field (a decimal number is rounded).
func num(s string) (int, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		if n < -1<<20 || n > 1<<20 {
			return 0, tr.Errorf("%v: value out of bounds %q", ErrFormat, s)
		}
		return n, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f < -1<<20 || f > 1<<20 {
		return 0, tr.Errorf("%v: field %q", ErrFormat, s)
	}
	return int(math.Round(f)), nil
}

func nums(fields []string) ([]int, error) {
	out := make([]int, len(fields))
	for i, f := range fields {
		n, err := num(f)
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	return out, nil
}

// ParseCGG reads the composition of the frames of a unit.
func ParseCGG(data []byte) ([]Frame, error) {
	rows, err := lines(data, maxFrames)
	if err != nil {
		return nil, err
	}
	frames := make([]Frame, 0, len(rows))
	for i, row := range rows {
		v, err := nums(row)
		if err != nil {
			return nil, tr.Errorf("CGG, line %d: %v", i+1, err)
		}
		if len(v) < 2 || v[1] < 0 || v[1] > maxParts || len(v) != 2+11*v[1] {
			return nil, tr.Errorf("CGG, line %d: %v: %d fields", i+1, ErrFormat, len(v))
		}
		f := Frame{Anchor: v[0], Parts: make([]Part, v[1])}
		for k := range f.Parts {
			p := v[2+11*k:]
			if p[8] < 0 || p[9] < 0 {
				return nil, tr.Errorf("CGG, line %d: %v: part %d has a negative size", i+1, ErrFormat, k)
			}
			f.Parts[k] = Part{X: p[0], Y: p[1], Flip: p[2], Blend: p[3], Opacity: p[4], Rotate: p[5],
				Src: image.Rect(p[6], p[7], p[6]+p[8], p[7]+p[9]), Page: p[10]}
		}
		frames = append(frames, f)
	}
	if len(frames) == 0 {
		return nil, tr.Errorf("CGG: %v", ErrEmpty)
	}
	return frames, nil
}

// ParseCGS reads a sequence.
func ParseCGS(data []byte) ([]Step, error) {
	rows, err := lines(data, maxSteps)
	if err != nil {
		return nil, err
	}
	steps := make([]Step, 0, len(rows))
	for i, row := range rows {
		v, err := nums(row)
		if err != nil {
			return nil, tr.Errorf("CGS, line %d: %v", i+1, err)
		}
		if len(v) != 4 {
			return nil, tr.Errorf("CGS, line %d: %v: %d fields", i+1, ErrFormat, len(v))
		}
		steps = append(steps, Step{Frame: v[0], DX: v[1], DY: v[2], Ticks: v[3]})
	}
	if len(steps) == 0 {
		return nil, tr.Errorf("CGS: %v", ErrEmpty)
	}
	return steps, nil
}

// quarter returns the rotation in counter-clockwise quarter turns (0 to 3) of a part that is
// not free.
func (p *Part) quarter() int {
	q := int(math.Round(float64(p.Rotate)/90)) % 4
	if q < 0 {
		q += 4
	}
	return q
}

// free reports whether the part is placed by its centre. The client keeps the corner for 0,
// ±90, ±180 and ±270 only.
func (p *Part) free() bool {
	switch p.Rotate {
	case 0, 90, -90, 180, -180, 270, -270:
		return false
	}
	return true
}

// drawn reports whether the part leaves a mark.
func (p *Part) drawn() bool {
	return p.Page == 0 && p.Opacity > 0 && !p.Src.Empty()
}

// box returns the rectangle the placed part occupies, relative to the anchor.
func (p *Part) box() image.Rectangle {
	if p.free() {
		return p.turn().box()
	}
	w, h := p.Src.Dx(), p.Src.Dy()
	if p.quarter()&1 == 1 {
		w, h = h, w
	}
	return image.Rect(p.X, p.Y, p.X+w, p.Y+h)
}

// source returns the pixel of the sprite sheet (relative to the part's corner) that lands at
// (u, v) of the placed rectangle. The part is flipped in the sprite sheet, then turned: so the
// rotation is undone, then the flip.
func (p *Part) source(u, v int) (i, j int) {
	sw, sh := p.Src.Dx(), p.Src.Dy()
	switch p.quarter() {
	case 1:
		i, j = sw-1-v, u
	case 2:
		i, j = sw-1-u, sh-1-v
	case 3:
		i, j = v, sh-1-u
	default:
		i, j = u, v
	}
	if p.Flip&FlipH != 0 {
		i = sw - 1 - i
	}
	if p.Flip&FlipV != 0 {
		j = sh - 1 - j
	}
	return i, j
}

// turn is a part at a free angle, placed by its centre (cx, cy) and turned by the exact angle
// (sin, cos). It is rendered to the nearest pixel: each placed pixel takes the pixel of the
// part under its centre.
type turn struct {
	cx, cy   float64 // the centre, relative to the anchor
	w, h     float64 // the part in the sprite sheet
	sin, cos float64
	sw, sh   int
	flip     int
}

// nudge: the centre of a placed pixel is read a tiny bit lower and further right. An angle
// that is a multiple of 90 (360, 450) puts edges of the part on pixel centres: the offset
// always cuts them on the same side, like the rectangle of box.
const nudge = 1.0 / 4096

func (p *Part) turn() turn {
	t := turn{cx: float64(p.X), cy: float64(p.Y), sw: p.Src.Dx(), sh: p.Src.Dy(), flip: p.Flip}
	t.w, t.h = float64(t.sw), float64(t.sh)
	// Exact multiples of 90: a cosine of 1e-16 would give a crooked edge.
	switch ((p.Rotate % 360) + 360) % 360 {
	case 0:
		t.sin, t.cos = 0, 1
	case 90:
		t.sin, t.cos = 1, 0
	case 180:
		t.sin, t.cos = 0, -1
	case 270:
		t.sin, t.cos = -1, 0
	default:
		t.sin, t.cos = math.Sincos(float64(p.Rotate) * math.Pi / 180)
	}
	return t
}

// box returns the pixels the turned part can cover, relative to the anchor: those whose
// centre (offset by nudge) falls in the rectangle that encloses it.
func (t turn) box() image.Rectangle {
	ex := (t.w*math.Abs(t.cos) + t.h*math.Abs(t.sin)) / 2
	ey := (t.w*math.Abs(t.sin) + t.h*math.Abs(t.cos)) / 2
	at := func(v float64) int { return int(math.Ceil(v - 0.5 - nudge)) }
	return image.Rect(at(t.cx-ex), at(t.cy-ey), at(t.cx+ex), at(t.cy+ey))
}

// source returns the pixel of the part (relative to its corner in the sprite sheet) under the
// placed pixel (x, y), relative to the anchor; false: outside the part. Counter-clockwise on
// screen (y downwards) turns (a, b) into (a cos + b sin, b cos − a sin); the rotation is
// undone, then the flip.
func (t turn) source(x, y int) (i, j int, ok bool) {
	dx := float64(x) + 0.5 + nudge - t.cx
	dy := float64(y) + 0.5 + nudge - t.cy
	u := dx*t.cos - dy*t.sin + t.w/2
	v := dx*t.sin + dy*t.cos + t.h/2
	if u < 0 || v < 0 || u >= t.w || v >= t.h {
		return 0, 0, false
	}
	i, j = min(int(u), t.sw-1), min(int(v), t.sh-1)
	if t.flip&FlipH != 0 {
		i = t.sw - 1 - i
	}
	if t.flip&FlipV != 0 {
		j = t.sh - 1 - j
	}
	return i, j, true
}

// usable returns the steps to render: those that last and whose frame exists; two identical
// neighbouring steps make only one. If none lasts, the first zero-duration step whose frame
// exists, alone: a still frame (the walk of 10011, "12,0,0,0", which the game shows).
func usable(frames []Frame, steps []Step) []Step {
	out := make([]Step, 0, len(steps))
	still := -1
	for k, s := range steps {
		if s.Frame < 0 || s.Frame >= len(frames) {
			continue
		}
		if s.Ticks <= 0 {
			if s.Ticks == 0 && still < 0 {
				still = k
			}
			continue
		}
		if n := len(out); n > 0 && out[n-1].Frame == s.Frame && out[n-1].DX == s.DX && out[n-1].DY == s.DY {
			out[n-1].Ticks += s.Ticks
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 && still >= 0 {
		out = append(out, steps[still])
	}
	return out
}

// bounds returns the box common to the steps, relative to the anchor.
func bounds(frames []Frame, steps []Step) (image.Rectangle, error) {
	var b image.Rectangle
	paint := 0
	for _, s := range steps {
		f := &frames[s.Frame]
		for k := range f.Parts {
			if p := &f.Parts[k]; p.drawn() {
				box := p.box()
				b = b.Union(box.Add(image.Pt(s.DX, s.DY)))
				if paint += box.Dx() * box.Dy(); paint > maxPaint {
					return b, tr.Errorf("%v: more than %d pixels to draw", ErrTooLarge, maxPaint)
				}
			}
		}
	}
	if b.Empty() {
		return b, ErrEmpty
	}
	if b.Dx() > maxSide || b.Dy() > maxSide || b.Dx()*b.Dy() > maxArea || b.Dx()*b.Dy()*len(steps) > maxWork {
		return b, tr.Errorf("%v: %d x %d, %d steps", ErrTooLarge, b.Dx(), b.Dy(), len(steps))
	}
	return b, nil
}

// Layout is the geometry of a sequence, known without decoding the sprite sheet.
type Layout struct {
	W, H   int         // the common box
	Origin image.Point // the anchor (the unit's feet) in the box
	Steps  int         // rendered steps
	// Ticks is the duration of one loop, in sixtieths of a second; 0: a still frame (no step
	// lasts).
	Ticks int
}

// Measure gives the geometry of the sequence cgs over the frames (ParseCGG), without the
// sprite sheet: that is enough to know whether an animation exists and how much room to give it.
func Measure(frames []Frame, cgs []byte) (Layout, error) {
	steps, err := ParseCGS(cgs)
	if err != nil {
		return Layout{}, err
	}
	return layout(frames, usable(frames, steps))
}

func layout(frames []Frame, steps []Step) (Layout, error) {
	if len(steps) == 0 {
		return Layout{}, ErrEmpty
	}
	b, err := bounds(frames, steps)
	if err != nil {
		return Layout{}, err
	}
	l := Layout{W: b.Dx(), H: b.Dy(), Origin: image.Pt(-b.Min.X, -b.Min.Y), Steps: len(steps)}
	for _, s := range steps {
		l.Ticks += s.Ticks
	}
	return l, nil
}
