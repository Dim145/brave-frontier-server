// Package unitsprite makes a unit's battle animation from a single still image, its sprite
// (batch UN5, docs/web/workshop.md § UN5; track 1 of a private study, of which
// a working file outside the repository is the proof, seen on the emulator).
//
// The sprite, a PNG on a transparent background (drawn or made by AI), is cropped, flipped if it
// faces right (the game's units face left, toward the enemy), then scaled to the wanted height.
// It is cut into whole body, top and bottom (the waist at 62% of the height, with an overlap),
// and the package draws the effects: the shadow, the silhouette for the flash, a hit arc, a
// lightning bolt and a spark, in the chosen color. Everything is packed into a sprite sheet, and
// the package writes the frame layout (CGG) and one sequence (CGS) per animation:
//
//   - idle: breathing, the upper body moving down and back up;
//   - move: small jumps (the shadow fades), or a glide leaning forward;
//   - attack: the wind-up, then at each hit of the template (6Aou5M9r of unit_mst) the flash in
//     additive blending, the arc, the lightning bolt striking in front of the unit at the hit
//     itself, the spark, and the forward rush, leaning by free rotation; then the return to
//     rest, until the end of the template's attack.
//
// Free rotation (maintainer decision 3, 2026-11-28; the preview renders it like the client since
// batch UN3): an angle that is not a quarter turn places the piece by its center, at (x, y). The
// package reads no file: it receives bytes and returns bytes, composed by internal/unitanim
// before being returned.
package unitsprite

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/unitanim"
)

// Ways of walking.
const (
	WalkHop   = "hop"
	WalkGlide = "glide"
)

// legacyKeys and legacyWalks are the setting keys and walks written before 2026-12-06 (French),
// still read: a unit draft keeps its settings as text (docs/web/workshop.md).
var (
	legacyKeys = map[string]string{"taille": "size", "retourner": "flip", "respiration": "breath", "marche": "walk",
		"ruee": "rush", "penche": "lean", "couleur": "color", "intensite": "intensity"}
	legacyWalks = map[string]string{"saut": WalkHop, "glissement": WalkGlide}
)

// Bounds of the settings and of the sprite.
const (
	// MinHeight, MaxHeight: the character's height in the sprite sheet (the game shows it at
	// half size: a game unit is 100 to 200 pixels high).
	MinHeight = 16
	MaxHeight = 512
	// MaxWidth: the character's width, once at its height.
	MaxWidth = 1024
	// MaxBreath: breathing, in percent of the height.
	MaxBreath = 6
	// MaxRush: the rush, in percent of the height.
	MaxRush = 60
	// MaxLean: the lean, in degrees.
	MaxLean = 30
	// MaxSide, MaxPixels : le PNG envoyé.
	MaxSide   = 4096
	MaxPixels = 16 << 20
	// DefaultHit: the hit instant when the template gives none (sixtieths).
	DefaultHit = 24
	// SafeSheet, MaxSheet: the packed sprite sheet (decision 2 of 2026-11-28).
	SafeSheet = 2048
	MaxSheet  = 4096
	// gap: the margin around each piece of the sprite sheet (the client smooths when scaling down
	// by half: a neighboring pixel must not bleed over).
	gap = 2
	// alphaCut: below it, a pixel does not count when cropping the sprite (the noise of a cutout).
	alphaCut = 5
)

// Params is the generation settings, those of the page ("sprite_<clé>").
type Params struct {
	// Height: the character's height in the sprite sheet, in pixels; 0: proposed (AutoHeight).
	Height int
	// Flip: the sprite faces right; it is flipped.
	Flip bool
	// Breath: breathing, in percent of the height (0: still).
	Breath int
	// Walk : WalkHop ou WalkGlide.
	Walk string
	// Rush: the attack's rush, in percent of the height.
	Rush int
	// Lean: the lean of the rush and of the glide, in degrees (free rotation; 0: none).
	Lean int
	// Color: the color of the lightning bolt and of the arc.
	Color color.NRGBA
	// Intensity: the intensity of the effects, in percent (0: no flash, no arc, no lightning bolt).
	Intensity int
}

// Defaults returns the default settings (those of the proof, the blue lightning bolt of
// gen_sprite.py).
func Defaults() Params {
	return Params{Breath: 2, Walk: WalkHop, Rush: 12, Lean: 6, Color: color.NRGBA{0x78, 0xaa, 0xff, 0xff}, Intensity: 80}
}

// Keys are the setting keys, in String's order (the page's "sprite_<clé>" fields).
var Keys = []string{"size", "flip", "breath", "walk", "rush", "lean", "color", "intensity"}

// String returns the settings as Parse reads them ("taille:120|retourner:0|…").
func (p Params) String() string {
	flip := 0
	if p.Flip {
		flip = 1
	}
	return fmt.Sprintf("size:%d|flip:%d|breath:%d|walk:%s|rush:%d|lean:%d|color:%s|intensity:%d",
		p.Height, flip, p.Breath, p.Walk, p.Rush, p.Lean, p.Hex(), p.Intensity)
}

// Hex returns the color, "#78aaff".
func (p Params) Hex() string {
	return fmt.Sprintf("#%02x%02x%02x", p.Color.R, p.Color.G, p.Color.B)
}

// ParamError is a rejected setting, its key (Keys) and the reason: Msg, a sentence; Clause, the
// same starting with a lowercase letter, to follow a prefix ("Sprite, size: …").
type ParamError struct {
	Key         string
	Msg, Clause i18n.Msg
}

// Parse reads settings ("key:value" separated by "|"); a missing key keeps its default value
// (Defaults). The rejections name each setting.
func Parse(s string) (Params, []ParamError) {
	p := Defaults()
	var errs []ParamError
	num := func(key, v string, label, lower i18n.Msg, lo, hi int, unit i18n.Msg) int {
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			errs = append(errs, ParamError{key, tr.M("%s: an integer from %d to %d %s.", label, lo, hi, unit),
				tr.M("%s: an integer from %d to %d %s.", lower, lo, hi, unit)})
			return 0
		}
		return n
	}
	for _, item := range strings.Split(s, "|") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key, v, _ := strings.Cut(item, ":")
		key, v = strings.TrimSpace(key), strings.TrimSpace(v)
		if n, ok := legacyKeys[key]; ok {
			key = n
		}
		switch key {
		case "size":
			if v == "" || v == "0" || strings.EqualFold(v, "auto") {
				p.Height = 0
				continue
			}
			p.Height = num(key, v, tr.N("Size"), tr.N("size"), MinHeight, MaxHeight, tr.N("pixels high (empty: suggested from the sprite)"))
		case "flip": // "oui" and "non": settings written before 2026-12-06 (stored data, kept)
			switch strings.ToLower(v) {
			case "", "0", "no", "non", "off", "false":
				p.Flip = false
			case "1", "yes", "oui", "on", "true":
				p.Flip = true
			default:
				errs = append(errs, ParamError{key, tr.N("Flip: yes or no."), tr.N("flip: yes or no.")})
			}
		case "breath":
			p.Breath = num(key, v, tr.N("Breathing"), tr.N("breathing"), 0, MaxBreath, tr.N("percent of the height"))
		case "walk":
			v = strings.ToLower(v)
			if n, ok := legacyWalks[v]; ok {
				v = n
			}
			switch v {
			case WalkHop, "":
				p.Walk = WalkHop
			case WalkGlide:
				p.Walk = WalkGlide
			default:
				errs = append(errs, ParamError{key, tr.N("Walk: \"hop\" or \"glide\"."),
					tr.N("walk: \"hop\" or \"glide\".")})
			}
		case "rush":
			p.Rush = num(key, v, tr.N("Rush"), tr.N("rush"), 0, MaxRush, tr.N("percent of the height"))
		case "lean":
			p.Lean = num(key, v, tr.N("Lean"), tr.N("lean"), 0, MaxLean, tr.N("degrees"))
		case "color":
			c, ok := parseHex(v)
			if !ok {
				errs = append(errs, ParamError{key, tr.N("Lightning color: six hexadecimal digits (#78aaff)."),
					tr.N("lightning color: six hexadecimal digits (#78aaff).")})
				continue
			}
			p.Color = c
		case "intensity":
			p.Intensity = num(key, v, tr.N("Effect intensity"), tr.N("effect intensity"), 0, 100, tr.N("percent"))
		default:
			errs = append(errs, ParamError{"", tr.M("Unknown setting: \"%s\".", key), tr.M("unknown setting: \"%s\".", key)})
		}
	}
	return p, errs
}

// parseHex reads "#78aaff" or "78aaff".
func parseHex(v string) (color.NRGBA, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "#")
	if len(v) != 6 {
		return color.NRGBA{}, false
	}
	n, err := strconv.ParseUint(v, 16, 32)
	if err != nil {
		return color.NRGBA{}, false
	}
	return color.NRGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 0xff}, true
}

// ---- le sprite ----

// Decode reads the uploaded sprite: a PNG, on a transparent background; it returns it cropped to
// what is visible. The rejections are written for the administrator.
func Decode(data []byte) (*image.NRGBA, error) {
	switch {
	case len(data) == 0:
		return nil, tr.Errorf("the file is empty")
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return nil, tr.Errorf("this is a JPEG, which has no transparency: send a PNG of the character on a transparent background")
	case bytes.HasPrefix(data, []byte("GIF8")):
		return nil, tr.Errorf("this is a GIF: send a PNG of the character on a transparent background (an animated GIF goes to \"Frame by frame\")")
	case !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return nil, tr.Errorf("this is not a PNG: send the character as a PNG, on a transparent background")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("unreadable PNG (%v)", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width*cfg.Height > MaxPixels {
		return nil, tr.Errorf("the image is %d × %d pixels: %d per side at most", cfg.Width, cfg.Height, MaxSide)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("unreadable PNG (%v)", err)
	}
	n := toNRGBA(img)
	w, h := n.Rect.Dx(), n.Rect.Dy()
	opaque := 0
	for _, c := range []image.Point{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
		if n.NRGBAAt(c.X, c.Y).A >= 250 {
			opaque++
		}
	}
	if opaque == 4 && w > 8 && h > 8 {
		return nil, tr.Errorf("the sprite has no transparent background (its four corners are opaque): cut out the character, then send it again as a PNG")
	}
	box := visible(n)
	if box.Empty() {
		return nil, tr.Errorf("nothing visible: the image is entirely transparent")
	}
	return crop(n, box), nil
}

// toNRGBA returns img as NRGBA (straight colors), at the origin.
func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	if n, ok := img.(*image.NRGBA); ok && b.Min == (image.Point{}) {
		return n
	}
	n := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(n, n.Bounds(), img, b.Min, draw.Src)
	return n
}

// visible : le rectangle des pixels assez opaques.
func visible(img *image.NRGBA) image.Rectangle {
	r := image.Rectangle{}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			if row[x*4+3] >= alphaCut {
				r = r.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return r
}

// crop : le rectangle r de img, copié.
func crop(img *image.NRGBA, r image.Rectangle) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		copy(out.Pix[y*out.Stride:][:r.Dx()*4], img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):][:r.Dx()*4])
	}
	return out
}

// AutoHeight returns the proposed height for a sprite h pixels high: a small drawing (pixel art)
// enlarged a whole number of times, up to 4, toward 112 pixels; a large image (made by AI, most
// often) reduced to 160; otherwise its own.
func AutoHeight(h int) int {
	switch {
	case h < 48:
		return h * min(4, max(1, (112+h-1)/h))
	case h > 256:
		return 160
	}
	return max(h, MinHeight)
}

// Prepare returns the decoded character fig (Decode), flipped, scaled to the settings' height;
// and the resolved settings (the proposed height written). An enlargement by a whole number of
// times keeps the pixels (pixel art); otherwise, each pixel is the average of what it covers.
func Prepare(fig *image.NRGBA, p Params) (*image.NRGBA, Params, error) {
	w, h := fig.Rect.Dx(), fig.Rect.Dy()
	if p.Height == 0 {
		p.Height = AutoHeight(h)
	}
	H := p.Height
	W := max(1, int(math.Round(float64(w)*float64(H)/float64(h))))
	if W > MaxWidth {
		return nil, p, tr.Errorf("at %d pixels high, the character would be %d wide: %d at most. Reduce the size, or crop the sprite", H, W, MaxWidth)
	}
	out := resize(fig, W, H)
	if p.Flip {
		flipH(out)
	}
	return out, p, nil
}

// flipH flips img from left to right.
func flipH(img *image.NRGBA) {
	w := img.Rect.Dx()
	for y := 0; y < img.Rect.Dy(); y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < w/2; x++ {
			a, b := row[x*4:x*4+4], row[(w-1-x)*4:(w-x)*4]
			for i := range 4 {
				a[i], b[i] = b[i], a[i]
			}
		}
	}
}

// ---- the generation ----

// Timing is the attack timing: the instants of the hits (sixtieths since its start, those of
// the template), and its duration (that of the template's attack; 0: the last hit plus 40).
type Timing struct {
	Hits []int
	End  int
	// Stays: the unit attacks from its place (casters, archers); otherwise it first goes next to
	// the enemy. BuildPoses places the effects on the enemy accordingly.
	Stays bool
}

// score returns the hits in order, without repeats (none: DefaultHit), and the end of the attack
// (unknown: the last hit plus 40).
func (t Timing) score() (hits []int, end int) {
	for _, h := range t.Hits {
		if h >= 0 && h <= 6000 {
			hits = append(hits, h)
		}
	}
	slices.Sort(hits)
	hits = slices.Compact(hits)
	if len(hits) == 0 {
		hits = []int{DefaultHit}
	}
	if end = t.End; end <= 0 {
		end = hits[len(hits)-1] + 40
	}
	return hits, end
}

// Result : les fichiers faits.
type Result struct {
	Sheet []byte // la planche (PNG)
	W, H  int    // ses dimensions
	CGG   []byte
	CGS   map[string][]byte // per sequence
	// Fig: the character's size in the sprite sheet; Params: the resolved settings.
	Fig    image.Point
	Params Params
	// Impacts: the instants when the lightning bolt strikes (those of the hits).
	Impacts []int
}

// Make : Decode, Prepare, Build.
func Make(data []byte, p Params, t Timing, seqs []string) (*Result, error) {
	fig, err := Decode(data)
	if err != nil {
		return nil, err
	}
	return MakeFrom(fig, p, t, seqs)
}

// MakeFrom runs Prepare, then Build, on the already decoded character fig.
func MakeFrom(fig *image.NRGBA, p Params, t Timing, seqs []string) (*Result, error) {
	img, p, err := Prepare(fig, p)
	if err != nil {
		return nil, err
	}
	return Build(img, p, t, seqs)
}

// part is a piece placed in a frame of the frame layout.
type part struct {
	piece                              int
	x, y, flip, blend, opacity, rotate int
}

// step is a step of a sequence.
type step struct{ frame, ticks int }

// Build makes the sprite sheet, the frame layout and the sequences seqs ("idle", "move", "atk";
// another one reuses idle) of character fig, already at its size (Prepare).
func Build(fig *image.NRGBA, p Params, t Timing, seqs []string) (*Result, error) {
	W, H := fig.Rect.Dx(), fig.Rect.Dy()
	if W < 1 || H < 1 {
		return nil, tr.Errorf("nothing visible")
	}
	effects := p.Intensity > 0
	// Les morceaux.
	var pieces []*image.NRGBA
	add := func(img *image.NRGBA) int { pieces = append(pieces, img); return len(pieces) - 1 }
	body := add(fig)
	waist := int(math.Round(float64(H) * 0.62))
	overlap := max(2, H/24)
	breath := int(math.Round(float64(p.Breath) * float64(H) / 100))
	if p.Breath > 0 {
		breath = max(1, breath)
	}
	upper, lower := -1, -1
	if breath > 0 && waist > overlap && waist < H {
		upper = add(crop(fig, image.Rect(0, 0, W, waist)))
		lower = add(crop(fig, image.Rect(0, waist-overlap, W, H)))
	}
	sw := max(24, int(math.Round(float64(W)*0.62)))
	sh := max(8, sw/4)
	shadow := add(ellipse(sw, sh))
	var flash, arcP, boltP, sparkP int
	aw := max(16, int(math.Round(float64(H)*0.8)))
	bw, bh := max(8, int(math.Round(float64(H)*0.45))), max(16, int(math.Round(float64(H)*1.25)))
	ss := max(16, H/4)
	if effects {
		flash = add(silhouette(fig, mix(white, p.Color, 0.25)))
		arcP = add(arc(aw, p.Color))
		boltP = add(bolt(bw, bh, p.Color))
		sparkP = add(spark(ss, mix(color.NRGBA{255, 255, 200, 255}, p.Color, 0.15)))
	}

	// The frames of the frame layout: the anchor on the ground, under the middle of the character.
	bx, by := -(W / 2), -H
	sx, sy := -(sw / 2), -(sh/2)-1
	rush := int(math.Round(float64(p.Rush) * float64(H) / 100))
	opacity := func(base int) int { return int(math.Round(float64(base) * float64(p.Intensity) / 100)) }
	// at returns the character (or its silhouette) offset by (dx, dy), leaning lean degrees
	// around its feet: a free angle places it by its center (the client and unitanim).
	at := func(piece, dx, dy, lean int, blend, opa int) part {
		if lean == 0 {
			return part{piece: piece, x: bx + dx, y: by + dy, blend: blend, opacity: opa}
		}
		vx, vy := float64(W)/2+float64(bx), -float64(H)/2
		s, c := math.Sincos(float64(lean) * math.Pi / 180)
		cx := float64(dx) + vx*c + vy*s
		cy := float64(dy) + vy*c - vx*s
		return part{piece: piece, x: int(math.Round(cx)), y: int(math.Round(cy)), rotate: lean, blend: blend, opacity: opa}
	}
	shade := func(dx, opa int) part { return part{piece: shadow, x: sx + dx, y: sy, opacity: opa} }
	var frames [][]part
	idx := map[string]int{}
	frame := func(name string, parts ...part) {
		var keep []part
		for _, pt := range parts {
			if pt.opacity > 0 && pt.piece >= 0 {
				keep = append(keep, pt)
			}
		}
		idx[name] = len(frames)
		frames = append(frames, keep)
	}
	// Idle: the upper body moves down from 0 to breath pixels and back up.
	var idle []step
	if upper >= 0 {
		for k, d := range []int{0, breath / 2, breath, breath / 2} {
			name := "idle" + strconv.Itoa(k)
			frame(name, part{piece: upper, x: bx, y: by + d, opacity: 100}, part{piece: lower, x: bx, y: by + waist - overlap, opacity: 100}, shade(0, 45))
			idle = append(idle, step{idx[name], 10})
		}
	} else {
		frame("idle0", at(body, 0, 0, 0, 0, 100), shade(0, 45))
		idle = append(idle, step{idx["idle0"], 40})
	}
	// Move: small jumps, or a leaning glide.
	var move []step
	if p.Walk == WalkGlide {
		s := max(1, H/100)
		for k, dx := range []int{0, -s, -2 * s, -s} {
			name := "walk" + strconv.Itoa(k)
			frame(name, at(body, dx, 0, p.Lean, 0, 100), shade(dx, 45))
			move = append(move, step{idx[name], 4})
		}
	} else {
		j := max(2, int(math.Round(float64(H)*0.04)))
		for k, hop := range []int{0, 2 * j / 3, j, j / 3} {
			name := "walk" + strconv.Itoa(k)
			frame(name, at(body, 0, -hop, 0, 0, 100), shade(0, 45-15*hop/j))
			move = append(move, step{idx[name], 4})
		}
	}
	// L'attaque.
	back := max(2, rush/3)
	front := bx - aw + int(math.Round(float64(W)*0.35))
	arcY := by + int(math.Round(float64(H)*0.05))
	boltX, boltY := bx-bw-4, -bh+4
	sparkX, sparkY := boltX+bw/2-ss/2, 3-ss/2
	fx := func(piece int) int {
		if !effects {
			return -1
		}
		return piece
	}
	frame("windup", at(body, back, 1, -p.Lean/2, 0, 100), shade(back, 45))
	frame("hit1", at(fx(flash), -rush, 0, p.Lean, 1, opacity(70)), part{piece: fx(arcP), x: front - rush, y: arcY, blend: 1, opacity: opacity(100)},
		at(body, -rush, 0, p.Lean, 0, 100), shade(-rush, 45))
	frame("hit2", part{piece: fx(boltP), x: boltX - rush, y: boltY, blend: 1, opacity: opacity(100)},
		part{piece: fx(arcP), x: front - rush, y: arcY, blend: 1, opacity: opacity(45)}, at(body, -rush, 0, p.Lean, 0, 100), shade(-rush, 45))
	frame("hit3", part{piece: fx(sparkP), x: sparkX - rush, y: sparkY, blend: 1, opacity: opacity(100)},
		part{piece: fx(boltP), x: boltX - rush, y: boltY, blend: 1, opacity: opacity(55)}, at(body, -rush+1, 0, p.Lean, 0, 100), shade(-rush+1, 45))
	frame("hold", at(body, -2*rush/3, 0, p.Lean/2, 0, 100), shade(-2*rush/3, 45))
	frame("recover", at(body, -rush/3, 0, 0, 0, 100), shade(-rush/3, 45))
	atk, impacts := attack(t, idx)

	res, err := assemble(pieces, frames, map[string][]step{"idle": idle, "move": move, "atk": atk}, seqs)
	if err != nil {
		return nil, err
	}
	res.Fig, res.Params, res.Impacts = image.Pt(W, H), p, impacts
	return res, nil
}

// assemble packs the pieces into a sprite sheet and writes the frame layout of frames (the first
// part of a frame is drawn on top) and the sequences seqs from their steps (a sequence without
// steps of its own reuses "idle"); the output is composed by unitanim before being returned.
func assemble(pieces []*image.NRGBA, frames [][]part, steps map[string][]step, seqs []string) (*Result, error) {
	sizes := make([]image.Point, len(pieces))
	for i, pc := range pieces {
		sizes[i] = pc.Rect.Size()
	}
	rects, w, h, err := pack(sizes)
	if err != nil {
		return nil, err
	}
	sheet := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i, pc := range pieces {
		r := rects[i]
		for y := 0; y < r.Dy(); y++ {
			copy(sheet.Pix[sheet.PixOffset(r.Min.X, r.Min.Y+y):][:r.Dx()*4], pc.Pix[y*pc.Stride:][:r.Dx()*4])
		}
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, sheet); err != nil {
		return nil, err
	}
	res := &Result{Sheet: buf.Bytes(), W: w, H: h, CGS: map[string][]byte{}}
	var cgg bytes.Buffer
	for _, parts := range frames {
		fmt.Fprintf(&cgg, "0,%d,", len(parts))
		for _, pt := range parts {
			r := rects[pt.piece]
			fmt.Fprintf(&cgg, "%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,0,", pt.x, pt.y, pt.flip, pt.blend, pt.opacity, pt.rotate, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
		}
		cgg.WriteString("\r\n")
	}
	res.CGG = cgg.Bytes()
	for _, seq := range seqs {
		list, ok := steps[seq]
		if !ok {
			list = steps["idle"]
		}
		var b bytes.Buffer
		for _, s := range list {
			fmt.Fprintf(&b, "%d,0,0,%d,\r\n", s.frame, s.ticks)
		}
		res.CGS[seq] = b.Bytes()
	}
	// The output is composed (the workshop checks, the preview, the public site).
	sp, err := unitanim.New(res.Sheet, res.CGG)
	if err != nil {
		return nil, tr.Errorf("the sprite sheet and the frame layout made do not compose: %v", err)
	}
	for _, seq := range seqs {
		if _, err := sp.Sequence(res.CGS[seq]); err != nil {
			return nil, tr.Errorf("the \"%s\" animation made does not compose: %v (reduce the size or the rush)", seq, err)
		}
	}
	return res, nil
}

// attack returns the attack steps, timed on the hits of t: the wind-up, then for each hit the
// flash ("hit1") ending at the hit itself, the lightning bolt ("hit2") striking at the instant
// of the hit, the spark ("hit3"); between two close hits, the effects get shorter, the
// lightning bolt still strikes at the instant of the hit. Then the return, and rest until the
// end of the template's attack. It also returns the instants when the lightning bolt strikes.
func attack(t Timing, idx map[string]int) ([]step, []int) {
	hits, end := t.score()
	var out []step
	var impacts []int
	now := 0
	emit := func(name string, d int) {
		if d > 0 {
			out = append(out, step{idx[name], d})
			now += d
		}
	}
	for i, h := range hits {
		lead := min(4, h-now)
		hold := "hold"
		if i == 0 {
			hold = "windup"
		}
		emit(hold, h-lead-now)
		emit("hit1", lead)
		stop := h + 8
		if i+1 < len(hits) {
			stop = min(stop, hits[i+1]-min(4, (hits[i+1]-h)/3))
		}
		span := max(1, stop-h)
		d2 := min(4, (span+1)/2)
		impacts = append(impacts, now)
		emit("hit2", d2)
		emit("hit3", min(4, span-d2))
	}
	emit("recover", 8)
	emit("idle0", max(16, end-now))
	return out, impacts
}
