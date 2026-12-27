package unitsprite

// Batch IG7 (docs/web/workshop.md § "IG7"): a unit's battle animation made from pose sheets,
// images drawn by AI in which the same character holds several poses. Three sheets:
//
//   - idle: four breathing poses, then two run poses (the last two are always the run);
//   - attack: eight successive moments of one attack, in a grid of four by two;
//   - effects (optional): eight effects on flat black, in the same grid, added as light.
//
// The sheets are cut by connected figures (a raised weapon may reach over the next column),
// reduced to the game's size by area averaging, given the game's hard edges, outline and few
// colors, then lined up: horizontally on what looks the same in the resting pose (the head and
// the body, which weigh more than the weapon), vertically on the ground of their row. The attack
// is played from a score (poses_score.go) timed on the template's hits. The method is the one of
// the pilots of 2026-12-25, seen in the game: a private study § 20 and 21.

import (
	"bytes"
	"cmp"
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

// The sheets.
const (
	SheetIdle    = "idle"
	SheetAttack  = "attack"
	SheetEffects = "effects"
)

// SheetKinds are the sheets, in the order they are made.
var SheetKinds = []string{SheetIdle, SheetAttack, SheetEffects}

// The layouts of the sheets.
const (
	// minIdle, maxIdle: the figures of an idle sheet (two to four breathing poses, two run
	// poses: models do not always draw the four).
	minIdle = 4
	maxIdle = 6
	// attackPoses is the number of figures of an attack sheet, and of effects of an effects
	// sheet (effectCols by effectRows cells).
	attackPoses = 8
	effectCols  = 4
	effectRows  = 2
	// solidAlpha: under it, a pixel of a sheet does not belong to a figure.
	solidAlpha = 25
	// cutStep is the side of the squares figures are searched on.
	cutStep = 4
	// darkEdge: the mean light of the rim of an effects sheet above which its background is not
	// black.
	darkEdge = 24
	// bodyAlpha: from it, a reduced pixel is kept, solid; the game's sprites have hard edges.
	bodyAlpha = 118
	// paletteSize is the number of colors of all the poses of a unit.
	paletteSize = 120
	// FootTall and LargeTall are the usual heights of the resting body, by build, used when the
	// template's is not one of a unit of that build: above maxFoot, the box of a sprite holds a
	// mount, a companion or scenery (half the units of the game); under minLarge, no mount.
	FootTall  = 65
	LargeTall = 120
	maxFoot   = 75
	minLarge  = 90
	// MinTall, MaxTall: the height of the resting body.
	MinTall = 32
	MaxTall = 256
)

// Builds of a unit: they set its size, the units shown for the style and the text of the idle
// sheet.
const (
	BuildFoot  = "foot"  // a character on foot
	BuildLarge = "large" // mounted, a monster, a giant
)

// PoseParams is the settings of an animation made from pose sheets, those of the page
// ("poses_<key>").
type PoseParams struct {
	// Height: the resting body's height in the sprite sheet, in pixels; 0: Tall's.
	Height int
	// Build is the build of the unit (BuildFoot, BuildLarge).
	Build string
	// Flip: the character of the idle sheet faces right; it is flipped (the attack sheet follows
	// by itself, whichever way it was drawn).
	Flip bool
	// Attack is the kind of attack (AttackStrike, AttackShot, AttackSpell).
	Attack string
	// Advance: how far the unit moves in its attack, in percent of the height.
	Advance int
	// Reach, Lift: the effects farther (or closer) and higher (or lower), in percent of the
	// height.
	Reach, Lift int
	// Effects: the opacity of the effects, in percent (0: none).
	Effects int
	// Light: the light of the character, in percent (100: the rule's).
	Light int
	// Outline: how much the outline is darkened, in percent.
	Outline int
}

// PoseDefaults returns the default settings (those of the pilots).
func PoseDefaults() PoseParams {
	return PoseParams{Build: BuildFoot, Attack: AttackStrike, Advance: 16, Effects: 100, Light: 100, Outline: 25}
}

// PoseKeys are the setting keys, in String's order.
var PoseKeys = []string{"size", "build", "flip", "attack", "advance", "reach", "lift", "effects", "light", "outline"}

// Bounds of the pose settings.
const (
	MaxAdvance = 60
	MaxShift   = 60
	MinLight   = 50
	MaxLight   = 150
	MaxOutline = 80
)

// String returns the settings as ParsePoses reads them.
func (p PoseParams) String() string {
	flip := 0
	if p.Flip {
		flip = 1
	}
	return fmt.Sprintf("size:%d|build:%s|flip:%d|attack:%s|advance:%d|reach:%d|lift:%d|effects:%d|light:%d|outline:%d",
		p.Height, p.Build, flip, p.Attack, p.Advance, p.Reach, p.Lift, p.Effects, p.Light, p.Outline)
}

// Tall returns the height of the resting body: the one set, otherwise the template's (template;
// 0: unknown) if it is one of a unit of this build, otherwise the usual one.
func (p PoseParams) Tall(template int) int {
	switch {
	case p.Height > 0:
		return p.Height
	case p.Build == BuildLarge:
		if template >= minLarge {
			return min(template, MaxTall)
		}
		return LargeTall
	case template >= MinTall && template <= maxFoot:
		return template
	}
	return FootTall
}

// ParsePoses reads settings written by String; a missing key keeps its default value
// (PoseDefaults). The rejections name each setting.
func ParsePoses(s string) (PoseParams, []ParamError) {
	p := PoseDefaults()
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
	ofHeight := tr.N("percent of the height")
	for _, item := range strings.Split(s, "|") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key, v, _ := strings.Cut(item, ":")
		key, v = strings.TrimSpace(key), strings.TrimSpace(v)
		switch key {
		case "size":
			if v == "" || v == "0" {
				p.Height = 0
				continue
			}
			p.Height = num(key, v, tr.N("Size"), tr.N("size"), MinTall, MaxTall, tr.N("pixels high (empty: automatic)"))
		case "build":
			if v != BuildFoot && v != BuildLarge {
				errs = append(errs, ParamError{key, tr.N("Build: \"foot\" or \"large\"."), tr.N("build: \"foot\" or \"large\".")})
				continue
			}
			p.Build = v
		case "flip":
			switch v {
			case "", "0":
				p.Flip = false
			case "1":
				p.Flip = true
			default:
				errs = append(errs, ParamError{key, tr.N("Flip: yes or no."), tr.N("flip: yes or no.")})
			}
		case "attack":
			if _, ok := scores[v]; !ok {
				errs = append(errs, ParamError{key, tr.N("Kind of attack: \"strike\", \"shot\" or \"spell\"."),
					tr.N("kind of attack: \"strike\", \"shot\" or \"spell\".")})
				continue
			}
			p.Attack = v
		case "advance":
			p.Advance = num(key, v, tr.N("Advance"), tr.N("advance"), 0, MaxAdvance, ofHeight)
		case "reach":
			p.Reach = num(key, v, tr.N("Distance of the effects"), tr.N("distance of the effects"), -MaxShift, MaxShift, ofHeight)
		case "lift":
			p.Lift = num(key, v, tr.N("Height of the effects"), tr.N("height of the effects"), -MaxShift, MaxShift, ofHeight)
		case "effects":
			p.Effects = num(key, v, tr.N("Intensity of the effects"), tr.N("intensity of the effects"), 0, 100, tr.N("percent"))
		case "light":
			p.Light = num(key, v, tr.N("Light"), tr.N("light"), MinLight, MaxLight, tr.N("percent"))
		case "outline":
			p.Outline = num(key, v, tr.N("Outline"), tr.N("outline"), 0, MaxOutline, tr.N("percent"))
		default:
			errs = append(errs, ParamError{"", tr.M("Unknown setting: \"%s\".", key), tr.M("unknown setting: \"%s\".", key)})
		}
	}
	return p, errs
}

// ---- the sheets ----

// pose is a figure of a sheet: the figure alone, cropped, and its place in the sheet.
type pose struct {
	img *image.NRGBA
	box image.Rectangle
}

// Sheet is a pose sheet, or an effects sheet, cut.
type Sheet struct {
	Kind string
	// W, H: the size of the image.
	W, H int
	// poses: the figures, row by row, from left to right (idle, attack).
	poses []pose
	// cells: the effects, their light turned into opacity, cropped (nil: an empty cell); cell is
	// the size of a cell.
	cells []*image.NRGBA
	cell  image.Point
}

// Count returns the number of poses, or of effects.
func (s *Sheet) Count() int {
	if s.Kind != SheetEffects {
		return len(s.poses)
	}
	n := 0
	for _, c := range s.cells {
		if c != nil {
			n++
		}
	}
	return n
}

// DecodeSheet reads and cuts a sheet of kind kind (PNG). The rejections are written for the
// administrator.
func DecodeSheet(kind string, data []byte) (*Sheet, error) {
	if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, tr.Errorf("this is not a PNG")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("unreadable PNG (%v)", err)
	}
	if cfg.Width < 64 || cfg.Height < 64 || cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width*cfg.Height > MaxPixels {
		return nil, tr.Errorf("the sheet is %d × %d pixels: from 64 to %d per side", cfg.Width, cfg.Height, MaxSide)
	}
	raw, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("unreadable PNG (%v)", err)
	}
	img := toNRGBA(raw)
	s := &Sheet{Kind: kind, W: cfg.Width, H: cfg.Height}
	switch kind {
	case SheetIdle, SheetAttack:
		if opaqueCorners(img) {
			return nil, tr.Errorf("the sheet has no transparent background: remove its background first")
		}
		s.poses = cutFigures(img)
		n := len(s.poses)
		if kind == SheetIdle && (n < minIdle || n > maxIdle) {
			return nil, tr.Errorf("%d separate poses found, %d expected (four at rest, then two running): choose another image, or generate the sheet again", n, maxIdle)
		}
		if kind == SheetAttack && n != attackPoses {
			return nil, tr.Errorf("%d separate poses found, %d expected: choose another image, or generate the sheet again", n, attackPoses)
		}
	case SheetEffects:
		if light := rimLight(img); light > darkEdge {
			return nil, tr.Errorf("the background of the effects is not black: they are added as light over the battle, and it would show as a rectangle. Generate the sheet again on flat black (#000000)")
		}
		s.cell = image.Pt(s.W/effectCols, s.H/effectRows)
		s.cells = cutEffects(img, s.cell)
		if s.Count() < attackPoses/2 {
			return nil, tr.Errorf("%d effects found, %d expected: choose another image, or generate the sheet again", s.Count(), attackPoses)
		}
	default:
		return nil, tr.Errorf("unknown sheet: \"%s\"", kind)
	}
	return s, nil
}

// opaqueCorners reports whether the four corners of img are opaque.
func opaqueCorners(img *image.NRGBA) bool {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	for _, c := range []image.Point{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
		if img.NRGBAAt(c.X, c.Y).A < 250 {
			return false
		}
	}
	return true
}

// light returns the light a pixel adds: its strongest color, times its opacity.
func light(p []uint8) int { return int(max(p[0], p[1], p[2])) * int(p[3]) / 255 }

// rimLight returns the mean light of the rim of img (its outer 2 %).
func rimLight(img *image.NRGBA) int {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	bx, by := max(1, w/50), max(1, h/50)
	sum, n := 0, 0
	for y := range h {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			if y >= by && y < h-by && x == bx {
				x = w - bx // the inside of the row
			}
			sum += light(row[x*4 : x*4+4])
			n++
		}
	}
	return sum / max(1, n)
}

// cutFigures returns the figures of a sheet as connected shapes, row by row (two rows), from
// left to right. Loose bits (a spark, a lock of hair) go to the nearest figure; specks far from
// any figure are dropped.
func cutFigures(img *image.NRGBA) []pose {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	gw, gh := (w+cutStep-1)/cutStep, (h+cutStep-1)/cutStep
	label := make([]int32, gw*gh) // 0: empty, -1: to label
	for y := range h {
		row := img.Pix[y*img.Stride:]
		cells := label[y/cutStep*gw:]
		for x := range w {
			if row[x*4+3] >= solidAlpha {
				cells[x/cutStep] = -1
			}
		}
	}
	type shape struct {
		n   int
		box image.Rectangle
	}
	shapes := []shape{{}} // from 1
	var stack []int
	for start := range label {
		if label[start] != -1 {
			continue
		}
		id := int32(len(shapes))
		sh := shape{}
		label[start] = id
		stack = append(stack[:0], start)
		for len(stack) > 0 {
			at := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := at%gw, at/gw
			sh.n++
			sh.box = sh.box.Union(image.Rect(x, y, x+1, y+1))
			for yy := max(0, y-1); yy <= min(gh-1, y+1); yy++ {
				for xx := max(0, x-1); xx <= min(gw-1, x+1); xx++ {
					if i := yy*gw + xx; label[i] == -1 {
						label[i] = id
						stack = append(stack, i)
					}
				}
			}
		}
		shapes = append(shapes, sh)
	}
	top := 0
	for _, sh := range shapes {
		top = max(top, sh.n)
	}
	var big []int
	isBig := make([]bool, len(shapes))
	reach := 0 // how far a loose bit may be from its figure: a sixth of a figure's height
	for i, sh := range shapes {
		if i > 0 && sh.n*8 > top {
			big = append(big, i)
			isBig[i] = true
			reach = max(reach, sh.box.Dy()/6)
		}
	}
	if len(big) == 0 {
		return nil
	}
	// owner: the figure each shape belongs to (0: dropped).
	owner := make([]int, len(shapes))
	for i, sh := range shapes {
		if i == 0 {
			continue
		}
		if isBig[i] {
			owner[i] = i
			continue
		}
		best := math.Inf(1)
		near := sh.box.Inset(-reach).Intersect(image.Rect(0, 0, gw, gh))
		for y := near.Min.Y; y < near.Max.Y; y++ {
			for x := near.Min.X; x < near.Max.X; x++ {
				if l := label[y*gw+x]; l > 0 && isBig[l] {
					if d := boxGap(image.Rect(x, y, x+1, y+1), sh.box); d < best {
						best, owner[i] = d, int(l)
					}
				}
			}
		}
	}
	boxes := make([]image.Rectangle, len(shapes))
	for y := range h {
		row := img.Pix[y*img.Stride:]
		cells := label[y/cutStep*gw:]
		for x := range w {
			if row[x*4+3] >= solidAlpha {
				if o := owner[cells[x/cutStep]]; o > 0 {
					boxes[o] = boxes[o].Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
	}
	out := make([]pose, 0, len(big))
	for _, b := range big {
		box := boxes[b]
		fig := crop(img, box)
		for y := range box.Dy() {
			cells := label[(box.Min.Y+y)/cutStep*gw:]
			for x := range box.Dx() {
				if p := fig.Pix[y*fig.Stride+x*4:]; p[3] > 0 && owner[max(0, cells[(box.Min.X+x)/cutStep])] != b {
					p[0], p[1], p[2], p[3] = 0, 0, 0, 0
				}
			}
		}
		out = append(out, pose{fig, box})
	}
	row := func(p pose) int { return min(1, (p.box.Min.Y+p.box.Max.Y)/h) }
	slices.SortStableFunc(out, func(a, b pose) int {
		if c := cmp.Compare(row(a), row(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.box.Min.X+a.box.Max.X, b.box.Min.X+b.box.Max.X)
	})
	return out
}

// boxGap returns the distance between two boxes (0: they touch or overlap).
func boxGap(a, b image.Rectangle) float64 {
	dx := max(0, a.Min.X-b.Max.X, b.Min.X-a.Max.X)
	dy := max(0, a.Min.Y-b.Max.Y, b.Min.Y-a.Max.Y)
	return math.Hypot(float64(dx), float64(dy))
}

// cutEffects returns the effects of a sheet, cell by cell: the black background becomes
// transparent, the light of each pixel its opacity (added over the battle, it gives back the
// pixel). A cell without light is nil.
func cutEffects(img *image.NRGBA, cell image.Point) []*image.NRGBA {
	out := make([]*image.NRGBA, 0, effectCols*effectRows)
	for k := range effectCols * effectRows {
		c := image.NewNRGBA(image.Rect(0, 0, cell.X, cell.Y))
		for y := range cell.Y {
			src := img.Pix[img.PixOffset(k%effectCols*cell.X, k/effectCols*cell.Y+y):]
			for x := range cell.X {
				p := src[x*4 : x*4+4]
				l := light(p)
				a := (l - 10) * 255 / 245
				if a < alphaCut {
					continue
				}
				q := c.Pix[y*c.Stride+x*4:]
				top := int(max(p[0], p[1], p[2]))
				for i := range 3 {
					q[i] = uint8(int(p[i]) * 255 / top)
				}
				q[3] = uint8(a)
			}
		}
		if box := visible(c); box.Dx() > cell.X/20 && box.Dy() > cell.Y/20 {
			out = append(out, crop(c, box))
		} else {
			out = append(out, nil)
		}
	}
	return out
}

// Model returns the reference image of an attack sheet (PNG): the first resting pose and the
// first run pose of an idle sheet, side by side at their size on a plain gray.
func (s *Sheet) Model() []byte {
	if s.Kind != SheetIdle || len(s.poses) < minIdle {
		return nil
	}
	const margin = 40
	list := []pose{s.poses[0], s.poses[len(s.poses)-2]}
	w, h := margin, 0
	for _, p := range list {
		w += p.img.Rect.Dx() + margin
		h = max(h, p.img.Rect.Dy())
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h+2*margin))
	draw.Draw(out, out.Rect, image.NewUniform(plainGray), image.Point{}, draw.Src)
	x := margin
	for _, p := range list {
		at := image.Pt(x, margin+h-p.img.Rect.Dy())
		draw.Draw(out, p.img.Rect.Add(at), p.img, image.Point{}, draw.Over)
		x += p.img.Rect.Dx() + margin
	}
	return encode(out)
}

// plainGray is the background of the reference images.
var plainGray = color.NRGBA{120, 120, 128, 255}

func encode(img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return nil
	}
	return b.Bytes()
}

// SheetThumb returns a sheet reduced to side pixels at most, in PNG (nil: unreadable).
func SheetThumb(data []byte, side int) []byte {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width*cfg.Height > MaxPixels {
		return nil
	}
	raw, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	img := toNRGBA(raw)
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if big := max(w, h); big > side {
		img = resize(img, max(1, w*side/big), max(1, h*side/big))
	}
	return encode(img)
}

// ---- the style sheet ----

// StyleUnit is a game unit shown for its style: its sprite sheet, its frame layout and its
// sequences.
type StyleUnit struct {
	Sheet, CGG, Idle, Move, Atk []byte
}

// solid returns frame layout cgg without its effects (additive or faint pieces, shadows).
func solid(cgg []byte) ([]byte, error) {
	frames, err := unitanim.ParseCGG(cgg)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, f := range frames {
		var keep []unitanim.Part
		for _, p := range f.Parts {
			if p.Blend == unitanim.BlendNormal && p.Opacity >= 90 {
				keep = append(keep, p)
			}
		}
		fmt.Fprintf(&b, "%d,%d,", f.Anchor, len(keep))
		for _, p := range keep {
			fmt.Fprintf(&b, "%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,", p.X, p.Y, p.Flip, p.Blend, p.Opacity, p.Rotate,
				p.Src.Min.X, p.Src.Min.Y, p.Src.Dx(), p.Src.Dy(), p.Page)
		}
		b.WriteString("\r\n")
	}
	return b.Bytes(), nil
}

// Tall returns the height of the body of a unit in its first resting frame, its effects left
// out (0: unknown).
func Tall(sheet, cgg, idle []byte) int {
	body, err := solid(cgg)
	if err != nil {
		return 0
	}
	sp, err := unitanim.New(sheet, body)
	if err != nil {
		return 0
	}
	q, err := sp.Sequence(idle)
	if err != nil {
		return 0
	}
	return visible(q.Frame(0)).Dy()
}

// The cells of the style sheet: around the unit's feet, and their magnification.
const (
	styleW, styleH   = 190, 160
	styleX, styleY   = 95, 145
	styleScale       = 2
	styleCols        = 4
	maxStyleUnits    = 3
	StyleSheetWidth  = styleW * styleCols * styleScale
	StyleSheetHeight = styleH * maxStyleUnits * styleScale
)

// StyleSheet returns the reference image of the game's style (PNG): up to three units, four
// poses each (at rest, running, two moments of the attack), without their effects, magnified
// without blur on a plain gray. An unreadable unit is skipped; nil: none left.
func StyleSheet(units []StyleUnit) []byte {
	out := image.NewNRGBA(image.Rect(0, 0, styleW*styleCols, styleH*maxStyleUnits))
	draw.Draw(out, out.Rect, image.NewUniform(plainGray), image.Point{}, draw.Src)
	rows := 0
	for _, u := range units {
		if rows == maxStyleUnits {
			break
		}
		cgg, err := solid(u.CGG)
		if err != nil {
			continue
		}
		sp, err := unitanim.New(u.Sheet, cgg)
		if err != nil {
			continue
		}
		drawn := false
		put := func(col int, cgs []byte, at float64) {
			q, err := sp.Sequence(cgs)
			if err != nil {
				return
			}
			fr := q.Frame(int(at * float64(q.Len())))
			cell := image.Rect(col*styleW, rows*styleH, (col+1)*styleW, (rows+1)*styleH)
			to := fr.Rect.Add(cell.Min.Add(image.Pt(styleX, styleY)).Sub(q.Layout.Origin))
			clip := to.Intersect(cell)
			draw.Draw(out, clip, fr, clip.Min.Sub(to.Min), draw.Over)
			drawn = drawn || !clip.Empty()
		}
		put(0, u.Idle, 0)
		put(1, u.Move, 0)
		put(2, u.Atk, 0.25)
		put(3, u.Atk, 0.5)
		if drawn {
			rows++
		}
	}
	if rows == 0 {
		return nil
	}
	used := crop(out, image.Rect(0, 0, out.Rect.Dx(), rows*styleH))
	return encode(resize(used, used.Rect.Dx()*styleScale, used.Rect.Dy()*styleScale))
}

// ---- the animation ----

// PoseSet is the cut sheets an animation is made from; Effects may be nil.
type PoseSet struct {
	Idle, Attack, Effects *Sheet
}

// placed is a pose at the game's size and its place in a frame (its top left corner, from the
// feet).
type placed struct {
	img  *image.NRGBA
	x, y int
}

// flipped returns pose p mirrored in a sheet w pixels wide.
func (p pose) flipped(w int) pose {
	img := crop(p.img, p.img.Rect)
	flipH(img)
	return pose{img, image.Rect(w-p.box.Max.X, p.box.Min.Y, w-p.box.Min.X, p.box.Max.Y)}
}

// Flipped returns pose sheet s mirrored, its poses in the same order.
func (s *Sheet) Flipped() *Sheet {
	out := *s
	out.poses = s.facing(true)
	return &out
}

// facing returns the poses of a sheet facing left; a flipped sheet keeps the order of its poses.
func (s *Sheet) facing(flip bool) []pose {
	if !flip {
		return s.poses
	}
	out := make([]pose, len(s.poses))
	for i, p := range s.poses {
		out[i] = p.flipped(s.W)
	}
	return out
}

// feet returns the middle and the width of what touches the ground under pose p, from its left
// edge.
func (p pose) feet() (mid, width float64) {
	w, h := p.img.Rect.Dx(), p.img.Rect.Dy()
	lo, hi := w, -1
	for y := h - max(1, h/25); y < h; y++ {
		row := p.img.Pix[y*p.img.Stride:]
		for x := range w {
			if row[x*4+3] >= 60 {
				lo, hi = min(lo, x), max(hi, x)
			}
		}
	}
	if hi < 0 {
		return float64(w) / 2, float64(w)
	}
	return float64(lo+hi+1) / 2, float64(hi + 1 - lo)
}

// matchTall is the height of the resting body when poses are compared.
const matchTall = 32

// reduced returns pose p divided by f.
func (p pose) reduced(f float64) *image.NRGBA {
	return resize(p.img, max(1, int(math.Round(float64(p.img.Rect.Dx())/f))), max(1, int(math.Round(float64(p.img.Rect.Dy())/f))))
}

// offset returns how far pose p must move right (in pixels of the sheet, from the left edge of
// both) for the character to be where it is in pose ref, a pose of the same sheet.
func offset(ref, p pose) float64 {
	f := float64(ref.img.Rect.Dy()) / matchTall
	x, _ := match(ref.reduced(f), p.reduced(f))
	return float64(x) * f
}

// mirrored reports whether pose p, a resting pose of another sheet, faces the other way than
// resting pose ref: its mirror image looks more like it (by a tenth at least: without a clear
// answer, both face the same way).
func mirrored(ref, p pose) bool {
	a := ref.reduced(float64(ref.img.Rect.Dy()) / matchTall)
	b := p.reduced(float64(p.img.Rect.Dy()) / matchTall)
	_, same := match(a, b)
	flipH(b)
	_, other := match(a, b)
	return other*10 > same*11
}

// match returns how far image b must move right, from the left edge of image a, for most of
// what overlaps to have the same color, and how much does. Bright, colored parts (the head, the
// clothes) count more than the dark ones, found everywhere.
func match(a, b *image.NRGBA) (shift, score int) {
	aw, ah, bw, bh := a.Rect.Dx(), a.Rect.Dy(), b.Rect.Dx(), b.Rect.Dy()
	best, bestX := -1, 0
	for dy := ah - bh - matchTall/2; dy <= ah-bh+matchTall/2; dy++ {
		for dx := -bw * 3 / 4; dx <= aw-bw/4; dx++ {
			sum := 0
			for y := max(0, -dy); y < min(bh, ah-dy); y++ {
				rb, ra := b.Pix[y*b.Stride:], a.Pix[(y+dy)*a.Stride:]
				for x := max(0, -dx); x < min(bw, aw-dx); x++ {
					q, p := rb[x*4:x*4+4], ra[(x+dx)*4:(x+dx)*4+4]
					if q[3] < bodyAlpha || p[3] < bodyAlpha {
						continue
					}
					d := absDiff(q[0], p[0]) + absDiff(q[1], p[1]) + absDiff(q[2], p[2])
					if d < 96 {
						sum += (96 - d) * (64 + int(max(q[0], q[1], q[2])))
					}
				}
			}
			if sum > best {
				best, bestX = sum, dx
			}
		}
	}
	return bestX, best
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// BuildPoses makes the sprite sheet, the frame layout and the sequences seqs from the sheets of
// set, timed on t; tall is the height of the template's resting body (0: unknown;
// PoseParams.Tall). Result.Fig is the size of the resting pose; Result.Params is not set.
func BuildPoses(set PoseSet, p PoseParams, t Timing, tall int, seqs []string) (*Result, error) {
	if set.Idle == nil || set.Attack == nil {
		return nil, tr.Errorf("the idle sheet and the attack sheet are both needed")
	}
	sc, ok := scores[p.Attack]
	if !ok {
		return nil, tr.Errorf("unknown kind of attack: \"%s\"", p.Attack)
	}
	T := p.Tall(tall)
	idle, atk := set.Idle.facing(p.Flip), set.Attack.poses
	if mirrored(idle[0], atk[0]) { // the attack always faces like the idle sheet
		atk = set.Attack.facing(true)
	}
	nIdle := len(idle) - 2
	// The poses at the game's size, on the ground, lined up on the resting pose of their sheet.
	var bodies []placed
	reduceRow := func(list []pose, ground func(k int) int, inAir int) error {
		rest := list[0]
		f := float64(rest.img.Rect.Dy()) / float64(T)
		mid, _ := rest.feet()
		for k, q := range list {
			w, h := max(1, int(math.Round(float64(q.img.Rect.Dx())/f))), max(1, int(math.Round(float64(q.img.Rect.Dy())/f)))
			if w > MaxWidth || h > 4*MaxTall {
				return tr.Errorf("at %d pixels high, a pose would be %d × %d pixels: reduce the size", T, w, h)
			}
			x := -mid
			if k > 0 {
				x += offset(rest, q)
			}
			// A pose near the ground of its row stands on it; higher, it is a jump.
			up := int(math.Round(float64(ground(k)-q.box.Max.Y) / f))
			if up*100 <= 10*T {
				up = 0
			}
			up = min(up, T/3)
			if inAir > 0 && k >= inAir {
				up = max(1, T/32) // running, both feet off the ground
			}
			bodies = append(bodies, placed{resize(q.img, w, h), int(math.Round(x / f)), -h - up})
		}
		return nil
	}
	if err := reduceRow(idle, func(k int) int { return idle[k].box.Max.Y }, nIdle); err != nil {
		return nil, err
	}
	// The ground of the attack's rows: under their resting poses, the first and the last ones.
	if err := reduceRow(atk, func(k int) int { return atk[k/4*7].box.Max.Y }, 0); err != nil {
		return nil, err
	}
	imgs := make([]*image.NRGBA, len(bodies))
	for i := range bodies {
		imgs[i] = bodies[i].img
	}
	tone(imgs, p.Light, p.Outline)

	// The pieces: the poses, the shadow, the effects.
	pieces := imgs
	_, span := idle[0].feet()
	span = span / float64(idle[0].img.Rect.Dy()) * float64(T)
	sw := min(max(24, int(math.Round(span*1.8))), 2*T)
	sh := max(8, sw*22/100)
	shadow := len(pieces)
	pieces = append(pieces, ellipse(sw, sh))
	effects := make([]int, attackPoses)
	for k := range effects {
		effects[k] = -1
		if set.Effects == nil || p.Effects == 0 || set.Effects.cells[k] == nil {
			continue
		}
		c := set.Effects.cells[k]
		r := sc.sizes[k] * float64(T+82) / float64(set.Effects.cell.X)
		effects[k] = len(pieces)
		pieces = append(pieces, resize(c, max(1, int(math.Round(float64(c.Rect.Dx())*r))), max(1, int(math.Round(float64(c.Rect.Dy())*r)))))
	}

	// The frames; the same frame is written once.
	var frames [][]part
	known := map[string]int{}
	frame := func(parts []part) int {
		key := fmt.Sprint(parts)
		if i, ok := known[key]; ok {
			return i
		}
		known[key] = len(frames)
		frames = append(frames, parts)
		return len(frames) - 1
	}
	body := func(i, dx int) []part {
		b := bodies[i]
		return []part{{piece: i, x: b.x + dx, y: b.y, opacity: 100}, {piece: shadow, x: dx - sw/2, y: -sh/2 - 1, opacity: 45}}
	}
	steps := map[string][]step{}
	order, ticks := []int{0, 1, 2, 3}, 13
	switch nIdle {
	case 3:
		order, ticks = []int{0, 1, 2, 1}, 12
	case 2:
		order, ticks = []int{0, 1}, 24
	}
	for _, i := range order {
		steps["idle"] = append(steps["idle"], step{frame(body(i, 0)), ticks})
	}
	for i := nIdle; i < len(idle); i++ {
		steps["move"] = append(steps["move"], step{frame(body(i, 0)), 7})
	}
	beats, impacts := sc.play(t)
	for _, b := range beats {
		if b.cue.pose < 0 { // back at rest
			steps["atk"] = append(steps["atk"], step{frame(body(0, 0)), b.ticks})
			continue
		}
		dx := -int(math.Round(sc.moves[b.cue.pose] * float64(p.Advance*T) / 100))
		i := len(idle) + b.cue.pose
		front := bodies[i].x + dx // its edge on the enemy's side
		var parts []part
		for _, m := range b.cue.marks {
			if piece := effects[m.effect]; piece >= 0 {
				size := pieces[piece].Rect.Size()
				at := m.at.point(front, T, t.Stays, p)
				opacity := m.opacity * p.Effects / 100
				if opacity > 0 {
					parts = append(parts, part{piece: piece, x: at.X - size.X/2, y: at.Y - size.Y/2, flip: m.flip, blend: unitanim.BlendAdd, opacity: opacity})
				}
			}
		}
		steps["atk"] = append(steps["atk"], step{frame(append(parts, body(i, dx)...)), b.ticks})
	}
	res, err := assemble(pieces, frames, steps, seqs)
	if err != nil {
		return nil, err
	}
	res.Fig, res.Impacts = pieces[0].Rect.Size(), impacts
	return res, nil
}
