// Package unitframes makes the battle animation of a unit from images made elsewhere, one per
// instant (batch UN4, docs/web/workshop.md § UN4; option 2 of
// a private study): for each animation (idle, walk, attack), a GIF, an APNG,
// a series of PNGs or an Aseprite export (sprite sheet and JSON, its tags).
//
// What it produces is in the game's format (internal/unitanim):
//
//   - the sprite sheet: each frame trimmed, identical frames kept once, arranged on shelves
//     under 2,048 pixels per side if possible (4,096 at most);
//   - the frame layout (CGG): one part per frame, placed relative to the anchor, the point on
//     the ground under the unit, adjustable per animation;
//   - one sequence (CGS) per animation: the order of the frames and their durations, in
//     sixtieths of a second.
//
// The result is composed by unitanim before being returned: what comes out composes. The
// package reads no file: it receives bytes and returns bytes.
//
// What a flattened image loses: a GIF only has all-or-nothing transparency (the edges become
// jagged), and an effect in additive blending (a halo, a flash) becomes an opaque blot,
// whatever the format.
package unitframes

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"math"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/unitanim"
)

// Source formats.
const (
	FormatGIF      = "gif"
	FormatAPNG     = "apng"
	FormatPNG      = "png" // a series of still PNGs (or a single one)
	FormatAseprite = "aseprite"
)

// Bounds and default values.
const (
	// TicksPerSecond is the unit of the durations of a CGS.
	TicksPerSecond = unitanim.TicksPerSecond
	// DefaultTicks is the duration of a frame that has none (a still PNG, a zero GIF delay):
	// 0.1 s, like browsers for a GIF.
	DefaultTicks = 6
	// MaxTicks is the duration of a frame, 10 s at most.
	MaxTicks = 600
	// MaxImages is the frames of an animation (the longest attack in the game has 87 steps).
	MaxImages = 256
	// MaxExportImages is the frames of an Aseprite export (all its animations).
	MaxExportImages = 1024
	// MaxCanvas is the side of an animation's canvas, magnification included (the box of an
	// unitanim sequence).
	MaxCanvas = 2048
	// MaxExportSheet is the side of the sprite sheet of an Aseprite export.
	MaxExportSheet = 8192
	// MaxPixels is the pixels of the trimmed frames of an import (before deduplication): 64 MiB
	// in memory at most.
	MaxPixels = 16 << 20
	// SafeSheet, MaxSheet: the arranged sprite sheet (decision 2 of 2026-11-28): 2,048 per side
	// if possible, 4,096 at most.
	SafeSheet = 2048
	MaxSheet  = 4096
	// MaxScale is the magnification (nearest neighbour, for pixel art).
	MaxScale = 4
	// gap is the margin around each part in the sprite sheet (the client smooths when halving
	// the size: a neighbouring pixel must not bleed over).
	gap = 2
)

// File is an uploaded file.
type File struct {
	Name string
	Data []byte
}

// Frame is a frame of an animation, trimmed: nil, nothing visible; At, its corner in the
// canvas; Ticks, its duration (0: to be given).
type Frame struct {
	Img   *image.NRGBA
	At    image.Point
	Ticks int
}

// Clip is an animation that was read: its canvas and its frames.
type Clip struct {
	W, H   int
	Frames []Frame
}

// Tag is an Aseprite animation tag (frameTags): the frames From to To, and the direction
// (forward, reverse, pingpong, pingpong_reverse).
type Tag struct {
	Name      string
	From, To  int
	Direction string
}

// Export is an Aseprite export that was read: all its frames, its tags.
type Export struct {
	W, H   int
	Frames []Frame
	Tags   []Tag
}

// Source holds the files of an animation, read: Clip (GIF, APNG, PNG) or Export (Aseprite).
type Source struct {
	Format string
	Clip   *Clip
	Export *Export
}

// seqNames lists the tag names recognised for each sequence of the game.
var seqNames = map[string][]string{
	"idle": {"idle", "attente", "wait", "waiting", "stand", "standby", "repos", "neutral", "breath", "respiration"},
	"move": {"move", "marche", "walk", "run", "course", "deplacement", "dash", "ruee"},
	"atk":  {"atk", "attack", "attaque", "hit", "strike", "coup", "slash"},
}

// fold makes a tag name comparable (case, accents, spaces).
func fold(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.NewReplacer("é", "e", "è", "e", "ê", "e", "ë", "e", "à", "a", "â", "a", "ç", "c", "î", "i", "ô", "o", "û", "u", "ù", "u",
		" ", "", "_", "", "-", "").Replace(s)
}

// Tag returns the tag named name (ignoring case and accents).
func (e *Export) Tag(name string) (Tag, bool) {
	for _, t := range e.Tags {
		if fold(t.Name) == fold(name) {
			return t, true
		}
	}
	return Tag{}, false
}

// TagFor returns the tag of the sequence seq ("idle", "move", "atk"): its name, or one of the
// recognised names ("attente", "walk", "attack"…).
func (e *Export) TagFor(seq string) (Tag, bool) {
	if t, ok := e.Tag(seq); ok {
		return t, true
	}
	for _, n := range seqNames[seq] {
		if t, ok := e.Tag(n); ok {
			return t, true
		}
	}
	return Tag{}, false
}

// TagNames returns the names of the tags, quoted and separated by commas, for a message.
func (e *Export) TagNames() i18n.Msg {
	var out i18n.Msg
	for i, t := range e.Tags {
		name := tr.M("\"%s\"", t.Name)
		if i == 0 {
			out = name
		} else {
			out = tr.M("%s, %s", out, name)
		}
	}
	return out
}

// Clip returns the animation of the tag t (zero Tag, without a name: all the frames), in its
// direction.
func (e *Export) Clip(t Tag) *Clip {
	from, to := 0, len(e.Frames)-1
	if t.Name != "" {
		from, to = t.From, t.To
	}
	var idx []int
	for i := from; i <= to; i++ {
		idx = append(idx, i)
	}
	switch t.Direction {
	case "reverse":
		slices.Reverse(idx)
	case "pingpong", "pingpong_reverse":
		if t.Direction == "pingpong_reverse" {
			slices.Reverse(idx)
		}
		for i := len(idx) - 2; i >= 1; i-- {
			idx = append(idx, idx[i])
		}
	}
	c := &Clip{W: e.W, H: e.H}
	for _, i := range idx {
		c.Frames = append(c.Frames, e.Frames[i])
	}
	return c
}

// Visible reports whether the animation shows something.
func (c *Clip) Visible() bool {
	for _, f := range c.Frames {
		if f.Img != nil {
			return true
		}
	}
	return false
}

// Anchor returns the proposed anchor, the point on the ground under the unit: the bottom middle
// of the first visible frame; false: none.
func (c *Clip) Anchor() (image.Point, bool) {
	for _, f := range c.Frames {
		if f.Img != nil {
			w, h := f.Img.Rect.Dx(), f.Img.Rect.Dy()
			return image.Pt(f.At.X+w/2, f.At.Y+h), true
		}
	}
	return image.Point{}, false
}

// Scaled returns the animation magnified k times, nearest neighbour (pixel art keeps its pixels).
func (c *Clip) Scaled(k int) (*Clip, error) {
	if k <= 1 {
		return c, nil
	}
	if c.W*k > MaxCanvas || c.H*k > MaxCanvas {
		return nil, tr.Errorf("magnified %d times, the frames would be %d × %d pixels: %d per side at most", k, c.W*k, c.H*k, MaxCanvas)
	}
	// The magnified frames are all allocated below: their pixels are bounded first, like
	// the decoded frames (MaxPixels).
	pixels := 0
	for _, f := range c.Frames {
		if f.Img != nil {
			pixels += f.Img.Rect.Dx() * f.Img.Rect.Dy() * k * k
			if pixels > MaxPixels {
				return nil, tr.Errorf("magnified %d times, the frames make more than %d megapixels: reduce them or the magnification", k, MaxPixels>>20)
			}
		}
	}
	out := &Clip{W: c.W * k, H: c.H * k, Frames: make([]Frame, len(c.Frames))}
	for i, f := range c.Frames {
		out.Frames[i] = Frame{At: f.At.Mul(k), Ticks: f.Ticks}
		if f.Img == nil {
			continue
		}
		w, h := f.Img.Rect.Dx(), f.Img.Rect.Dy()
		img := image.NewNRGBA(image.Rect(0, 0, w*k, h*k))
		for y := 0; y < h*k; y++ {
			src := f.Img.Pix[(y/k)*f.Img.Stride:]
			dst := img.Pix[y*img.Stride:]
			for x := 0; x < w*k; x++ {
				copy(dst[x*4:x*4+4], src[(x/k)*4:(x/k)*4+4])
			}
		}
		out.Frames[i].Img = img
	}
	return out, nil
}

// ParseTicks reads durations in sixtieths: a single one ("6"), or one per frame ("6, 6, 10";
// commas, semicolons or spaces); each from 1 to MaxTicks.
func ParseTicks(s string) ([]int, error) {
	f := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' })
	if len(f) == 0 {
		return nil, nil
	}
	if len(f) > MaxImages {
		return nil, tr.Errorf("%d durations; %d at most", len(f), MaxImages)
	}
	out := make([]int, len(f))
	for i, v := range f {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxTicks {
			return nil, tr.Errorf("\"%s\" is not a duration: an integer number of sixtieths, from 1 to %d", v, MaxTicks)
		}
		out[i] = n
	}
	return out, nil
}

// TicksText writes durations, as ParseTicks reads them.
func TicksText(ticks []int) string {
	parts := make([]string, len(ticks))
	for i, t := range ticks {
		parts[i] = strconv.Itoa(t)
	}
	return strings.Join(parts, ", ")
}

// Retime sets the durations of the frames: one for all, or one per frame; none: those of the
// file, DefaultTicks for a frame that has none.
func (c *Clip) Retime(ticks []int) error {
	switch {
	case len(ticks) == 0:
	case len(ticks) == 1:
		for i := range c.Frames {
			c.Frames[i].Ticks = ticks[0]
		}
	case len(ticks) != len(c.Frames):
		return tr.Errorf("%d durations for %d frames: a single one for all, or one per frame", len(ticks), len(c.Frames))
	default:
		for i := range c.Frames {
			c.Frames[i].Ticks = ticks[i]
		}
	}
	for i := range c.Frames {
		if c.Frames[i].Ticks <= 0 {
			c.Frames[i].Ticks = DefaultTicks
		}
		c.Frames[i].Ticks = min(c.Frames[i].Ticks, MaxTicks)
	}
	return nil
}

// Seq is an animation to arrange: its sequence name ("idle"), its frames, its anchor (in its
// canvas).
type Seq struct {
	Name   string
	Clip   *Clip
	Anchor image.Point
}

// Result holds the files made.
type Result struct {
	Sheet []byte // the sprite sheet (PNG)
	W, H  int    // its dimensions
	CGG   []byte
	CGS   map[string][]byte // per sequence
	// Pieces: the distinct parts of the sprite sheet; Images: the lines of the frame layout.
	Pieces, Images int
}

// SeqError is an animation that does not fit.
type SeqError struct {
	Seq string
	Err error
}

func (e *SeqError) Error() string { return e.Err.Error() }
func (e *SeqError) Unwrap() error { return e.Err }

// Build arranges the animations seqs in a sprite sheet, and writes their frame layout and
// sequences. The result is composed by unitanim (an animation too large for it is rejected,
// its name in *SeqError).
func Build(seqs []Seq) (*Result, error) {
	type place struct{ piece, x, y int }
	var pieces []*image.NRGBA
	byHash := map[uint64][]int{}
	frameOf := map[place]int{}
	var frames []place // -1: the empty frame
	empty := -1
	steps := map[string][][2]int{} // frame, duration
	pixels := 0
	for _, sq := range seqs {
		if sq.Clip == nil || len(sq.Clip.Frames) == 0 {
			return nil, &SeqError{sq.Name, tr.Errorf("no frame")}
		}
		if !sq.Clip.Visible() {
			return nil, &SeqError{sq.Name, tr.Errorf("no frame shows anything (everything is transparent)")}
		}
		for _, fr := range sq.Clip.Frames {
			ticks := fr.Ticks
			if ticks <= 0 {
				ticks = DefaultTicks
			}
			if fr.Img == nil {
				if empty < 0 {
					empty = len(frames)
					frames = append(frames, place{piece: -1})
				}
				steps[sq.Name] = append(steps[sq.Name], [2]int{empty, ticks})
				continue
			}
			h := hashOf(fr.Img)
			pi := -1
			for _, j := range byHash[h] {
				if sameImage(pieces[j], fr.Img) {
					pi = j
					break
				}
			}
			if pi < 0 {
				pi = len(pieces)
				pieces = append(pieces, fr.Img)
				byHash[h] = append(byHash[h], pi)
				pixels += fr.Img.Rect.Dx() * fr.Img.Rect.Dy()
				if pixels > MaxPixels {
					return nil, tr.Errorf("the distinct frames make more than %d megapixels: reduce them or cut animations", MaxPixels>>20)
				}
			}
			p := place{pi, fr.At.X - sq.Anchor.X, fr.At.Y - sq.Anchor.Y}
			fi, ok := frameOf[p]
			if !ok {
				fi = len(frames)
				frames = append(frames, p)
				frameOf[p] = fi
			}
			steps[sq.Name] = append(steps[sq.Name], [2]int{fi, ticks})
		}
	}
	sizes := make([]image.Point, len(pieces))
	for i, p := range pieces {
		sizes[i] = p.Rect.Size()
	}
	rects, w, h, err := pack(sizes)
	if err != nil {
		return nil, err
	}
	sheet := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i, p := range pieces {
		r := rects[i]
		for y := 0; y < r.Dy(); y++ {
			copy(sheet.Pix[sheet.PixOffset(r.Min.X, r.Min.Y+y):][:r.Dx()*4], p.Pix[y*p.Stride:][:r.Dx()*4])
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, sheet); err != nil {
		return nil, err
	}
	res := &Result{Sheet: buf.Bytes(), W: w, H: h, CGS: map[string][]byte{}, Pieces: len(pieces), Images: len(frames)}
	var cgg bytes.Buffer
	for _, f := range frames {
		if f.piece < 0 {
			cgg.WriteString("0,0,\r\n")
			continue
		}
		r := rects[f.piece]
		fmt.Fprintf(&cgg, "0,1,%d,%d,0,0,100,0,%d,%d,%d,%d,0,\r\n", f.x, f.y, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
	}
	res.CGG = cgg.Bytes()
	for _, sq := range seqs {
		var b bytes.Buffer
		for _, st := range steps[sq.Name] {
			fmt.Fprintf(&b, "%d,0,0,%d,\r\n", st[0], st[1])
		}
		res.CGS[sq.Name] = b.Bytes()
	}
	// What comes out composes (the workshop checks, the preview, the public site).
	sprite, err := unitanim.New(res.Sheet, res.CGG)
	if err != nil {
		return nil, tr.Errorf("the sprite sheet and the frame layout made do not compose: %v", err)
	}
	for _, sq := range seqs {
		if _, err := sprite.Sequence(res.CGS[sq.Name]); err != nil {
			return nil, &SeqError{sq.Name, tr.Errorf("it does not compose: %v", err)}
		}
	}
	return res, nil
}

// hashOf, sameImage: the deduplication of the trimmed frames.
func hashOf(img *image.NRGBA) uint64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%dx%d:", img.Rect.Dx(), img.Rect.Dy())
	for y := 0; y < img.Rect.Dy(); y++ {
		h.Write(img.Pix[y*img.Stride:][:img.Rect.Dx()*4])
	}
	return h.Sum64()
}

func sameImage(a, b *image.NRGBA) bool {
	if a.Rect.Size() != b.Rect.Size() {
		return false
	}
	for y := 0; y < a.Rect.Dy(); y++ {
		if !bytes.Equal(a.Pix[y*a.Stride:][:a.Rect.Dx()*4], b.Pix[y*b.Stride:][:b.Rect.Dx()*4]) {
			return false
		}
	}
	return true
}

// shelf arranges rectangles of sizes sizes on shelves within a width width, from tallest to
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
	return nil, 0, 0, tr.Errorf("the frames do not fit in a sprite sheet of %d × %d pixels (the game's bound): reduce them, cut animations, or remove the magnification",
		MaxSheet, MaxSheet)
}

// ---- settings of an already made sequence (CGS) ----

// WriteCGS writes a sequence in the game's format (CRLF, trailing comma).
func WriteCGS(steps []unitanim.Step) []byte {
	var b bytes.Buffer
	for _, s := range steps {
		fmt.Fprintf(&b, "%d,%d,%d,%d,\r\n", s.Frame, s.DX, s.DY, s.Ticks)
	}
	return b.Bytes()
}

// Shift offsets each step of the sequence cgs by (dx, dy): the frame moves relative to the
// anchor. To put the anchor at P (in the composed box, where it is at O):
// Shift(cgs, O.X-P.X, O.Y-P.Y).
func Shift(cgs []byte, dx, dy int) ([]byte, error) {
	steps, err := unitanim.ParseCGS(cgs)
	if err != nil {
		return nil, err
	}
	for i := range steps {
		steps[i].DX += dx
		steps[i].DY += dy
	}
	return WriteCGS(steps), nil
}

// Retime gives the steps of the sequence cgs the durations ticks: one for all, or one per step.
func Retime(cgs []byte, ticks []int) ([]byte, error) {
	steps, err := unitanim.ParseCGS(cgs)
	if err != nil {
		return nil, err
	}
	switch {
	case len(ticks) == 1:
		for i := range steps {
			steps[i].Ticks = ticks[0]
		}
	case len(ticks) != len(steps):
		return nil, tr.Errorf("%d durations for %d frames: a single one for all, or one per frame", len(ticks), len(steps))
	default:
		for i := range steps {
			steps[i].Ticks = ticks[i]
		}
	}
	return WriteCGS(steps), nil
}

// Ticks returns the duration of each step of the sequence cgs.
func Ticks(cgs []byte) ([]int, error) {
	steps, err := unitanim.ParseCGS(cgs)
	if err != nil {
		return nil, err
	}
	out := make([]int, len(steps))
	for i, s := range steps {
		out[i] = s.Ticks
	}
	return out, nil
}
