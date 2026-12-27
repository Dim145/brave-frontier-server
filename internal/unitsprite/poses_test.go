package unitsprite

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/unitanim"
	"bfserver/internal/unitsprite/spritetest"
)

func sheets(t *testing.T) PoseSet {
	t.Helper()
	read := func(kind string, data []byte) *Sheet {
		s, err := DecodeSheet(kind, data)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return s
	}
	return PoseSet{read(SheetIdle, spritetest.Idle(4)), read(SheetAttack, spritetest.Attack(8)), read(SheetEffects, spritetest.Effects(0))}
}

func TestPoseParams(t *testing.T) {
	d := PoseDefaults()
	if p, errs := ParsePoses(""); len(errs) != 0 || p != d {
		t.Errorf("empty: %+v %v", p, errs)
	}
	want := PoseParams{Height: 80, Build: BuildLarge, Flip: true, Attack: AttackSpell, Advance: 5, Reach: -10, Lift: 20, Effects: 60, Light: 120, Outline: 0}
	if p, errs := ParsePoses(want.String()); len(errs) != 0 || p != want {
		t.Errorf("round trip: %+v %v", p, errs)
	}
	for i, item := range strings.Split(d.String(), "|") {
		if key, _, _ := strings.Cut(item, ":"); key != PoseKeys[i] {
			t.Errorf("key %d: %q, PoseKeys says %q", i, key, PoseKeys[i])
		}
	}
	for _, s := range []string{"size:10", "size:900", "flip:2", "build:tiny", "attack:dance", "advance:-1", "reach:99", "lift:x", "effects:101", "light:20", "outline:95"} {
		key, _, _ := strings.Cut(s, ":")
		if _, errs := ParsePoses(s); len(errs) != 1 || errs[0].Key != key {
			t.Errorf("%s: %v", s, errs)
		}
	}
	if _, errs := ParsePoses("wings:2"); len(errs) != 1 || errs[0].Key != "" {
		t.Errorf("unknown setting: %v", errs)
	}
}

func TestDecodeSheet(t *testing.T) {
	set := sheets(t)
	if set.Idle.Count() != 6 || set.Attack.Count() != 8 || set.Effects.Count() != 8 {
		t.Fatalf("counts: %d %d %d", set.Idle.Count(), set.Attack.Count(), set.Effects.Count())
	}
	for i, p := range set.Attack.poses { // in the order of the cells
		if c := (p.box.Min.X + p.box.Max.X) / 2 / 256; c != i%4 || p.box.Min.Y/256 != i/4 {
			t.Errorf("attack pose %d: %v", i, p.box)
		}
	}
	if s, err := DecodeSheet(SheetIdle, spritetest.Idle(3)); err != nil || s.Count() != 5 {
		t.Errorf("idle sheet of five poses: %v", err)
	}
	opaque := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	for i := range opaque.Pix {
		opaque.Pix[i] = 255
	}
	for name, c := range map[string]struct {
		kind string
		data []byte
		want string
	}{
		"not a PNG":        {SheetIdle, []byte("GIF89a"), "not a PNG"},
		"cut PNG":          {SheetIdle, spritetest.Idle(4)[:200], "unreadable"},
		"too small":        {SheetIdle, pngBytes(t, image.NewNRGBA(image.Rect(0, 0, 32, 32))), "from 64"},
		"no transparency":  {SheetIdle, pngBytes(t, opaque), "transparent"},
		"empty":            {SheetIdle, pngBytes(t, image.NewNRGBA(image.Rect(0, 0, 256, 256))), "0 separate poses"},
		"seven moments":    {SheetAttack, spritetest.Attack(7), "7 separate poses"},
		"gray background":  {SheetEffects, spritetest.Effects(90), "not black"},
		"nothing to show":  {SheetEffects, pngBytes(t, image.NewNRGBA(image.Rect(0, 0, 256, 256))), "0 effects"},
		"another sheet":    {"wings", spritetest.Idle(4), "unknown sheet"},
		"effects as poses": {SheetAttack, spritetest.Effects(0), "transparent"},
	} {
		if _, err := DecodeSheet(c.kind, c.data); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestCutFigures: a weapon reaching over the next column stays with its owner, a loose bit goes
// to the nearest figure, a far speck is dropped.
func TestCutFigures(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 600, 300))
	fill := func(x0, y0, x1, y1 int) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.SetNRGBA(x, y, color.NRGBA{200, 100, 50, 255})
			}
		}
	}
	fill(40, 20, 120, 140) // a figure…
	fill(110, 20, 330, 32) // … and its long weapon, over the second one
	fill(220, 60, 300, 140)
	fill(310, 100, 318, 108) // a loose bit near the second
	fill(580, 280, 588, 288) // a far speck
	got := cutFigures(img)
	if len(got) != 2 || got[0].box != image.Rect(40, 20, 330, 140) || got[1].box != image.Rect(220, 60, 318, 140) {
		t.Fatalf("%d figures: %v", len(got), got)
	}
	if a := got[1].img.NRGBAAt(0, 0).A; a != 255 {
		t.Error("the second figure lost its corner")
	}
	if got[0].img.NRGBAAt(200, 60).A != 0 {
		t.Error("the first figure took the second one's pixels")
	}
}

func TestBuildPoses(t *testing.T) {
	set := sheets(t)
	seqs := []string{"idle", "move", "atk"}
	timing := Timing{Hits: []int{36, 24, 30, 82, 94, 88}, End: 140}
	for _, kind := range AttackKinds {
		p := PoseDefaults()
		p.Attack = kind
		res, err := BuildPoses(set, p, timing, 64, seqs)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if res.Fig.Y != 64 {
			t.Errorf("%s: resting body of %v", kind, res.Fig)
		}
		frames, steps := parsed(t, res)
		if n := total(steps["atk"]); n != 140 {
			t.Errorf("%s: attack of %d sixtieths, want 140", kind, n)
		}
		if !slices.Equal(res.Impacts, []int{24, 82}) {
			t.Errorf("%s: impacts %v", kind, res.Impacts)
		}
		at := starts(steps["atk"])
		for _, h := range res.Impacts { // something lights up on each impact, in additive blending
			i := slices.Index(at, h)
			if i < 0 {
				t.Errorf("%s: no step starts on the hit at %d: %v", kind, h, at)
				continue
			}
			if !slices.ContainsFunc(frames[steps["atk"][i].Frame].Parts, func(p unitanim.Part) bool { return p.Blend == unitanim.BlendAdd }) {
				t.Errorf("%s: no effect on the hit at %d", kind, h)
			}
		}
		if len(steps["idle"]) != 4 || len(steps["move"]) != 2 {
			t.Errorf("%s: %d idle steps, %d move steps", kind, len(steps["idle"]), len(steps["move"]))
		}
		// The character stays in place at rest: the same feet in every frame.
		for _, s := range steps["idle"] {
			b := frames[s.Frame].Parts[0]
			if bottom := b.Y + b.Src.Dy(); bottom != 0 {
				t.Errorf("%s: idle frame %d, feet at %d", kind, s.Frame, bottom)
			}
			if first := frames[steps["idle"][0].Frame].Parts[0]; b.X < first.X-1 || b.X > first.X+1 {
				t.Errorf("%s: idle frame %d at x %d, the first at %d", kind, s.Frame, b.X, first.X)
			}
		}
	}

	// The same sheets give the same files.
	a, _ := BuildPoses(set, PoseDefaults(), timing, 64, seqs)
	b, _ := BuildPoses(set, PoseDefaults(), timing, 64, seqs)
	if !bytes.Equal(a.Sheet, b.Sheet) || !bytes.Equal(a.CGG, b.CGG) || !bytes.Equal(a.CGS["atk"], b.CGS["atk"]) {
		t.Error("two runs differ")
	}

	// Without effects: no additive part. A missing sheet: a refusal.
	res, err := BuildPoses(PoseSet{Idle: set.Idle, Attack: set.Attack}, PoseDefaults(), timing, 0, seqs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fig.Y != FootTall {
		t.Errorf("height without a template: %v", res.Fig)
	}
	frames, _ := parsed(t, res)
	for i, f := range frames {
		for _, p := range f.Parts {
			if p.Blend == unitanim.BlendAdd {
				t.Errorf("frame %d has an effect", i)
			}
		}
	}
	if _, err := BuildPoses(PoseSet{Idle: set.Idle}, PoseDefaults(), timing, 0, seqs); err == nil {
		t.Error("made without an attack sheet")
	}
}

// TestPosesStays: the hits of a unit that attacks from its place land where the enemy stands, not
// next to the unit as for one that goes to the enemy; "Distance of the effects" still moves them.
func TestPosesStays(t *testing.T) {
	set := sheets(t)
	// center returns the x of the center of the effect on top, on the first impact.
	center := func(kind string, stays bool, reach int) int {
		p := PoseDefaults()
		p.Attack, p.Reach = kind, reach
		res, err := BuildPoses(set, p, Timing{Hits: []int{36, 90}, End: 140, Stays: stays}, 64, []string{"idle", "move", "atk"})
		if err != nil {
			t.Fatal(err)
		}
		frames, steps := parsed(t, res)
		i := slices.Index(starts(steps["atk"]), res.Impacts[0])
		if i < 0 {
			t.Fatalf("%s: no step on the first impact", kind)
		}
		b := frames[steps["atk"][i].Frame].Parts[0]
		if b.Blend != unitanim.BlendAdd {
			t.Fatalf("%s: no effect on the first impact", kind)
		}
		return b.X + b.Src.Dx()/2
	}
	for _, kind := range []string{AttackShot, AttackSpell} {
		near, far, farther := center(kind, false, 0), center(kind, true, 0), center(kind, true, 50)
		if near < -stayDistance+30 {
			t.Errorf("%s, next to the enemy: effect at %d", kind, near)
		}
		if far < -stayDistance-1 || far > -stayDistance+1 {
			t.Errorf("%s, from its place: effect at %d, want %d", kind, far, -stayDistance)
		}
		if d := far - farther; d < 31 || d > 33 {
			t.Errorf("%s: a reach of 50 %% of 64 moves the effect by %d", kind, d)
		}
	}
}

// TestPoseTall: the size of a unit without one: the template's when it is one of a unit of its
// build, the usual one otherwise (a mount or scenery in the template's sprite).
func TestPoseTall(t *testing.T) {
	for _, c := range []struct {
		p              PoseParams
		template, want int
	}{
		{PoseParams{Build: BuildFoot}, 0, FootTall}, {PoseParams{Build: BuildFoot}, 58, 58}, {PoseParams{Build: BuildFoot}, 116, FootTall},
		{PoseParams{Build: BuildLarge}, 0, LargeTall}, {PoseParams{Build: BuildLarge}, 58, LargeTall}, {PoseParams{Build: BuildLarge}, 142, 142},
		{PoseParams{Build: BuildLarge}, 900, MaxTall}, {PoseParams{Build: BuildLarge, Height: 80}, 142, 80},
	} {
		if got := c.p.Tall(c.template); got != c.want {
			t.Errorf("%+v, template %d: %d, expected %d", c.p, c.template, got, c.want)
		}
	}
}

// TestPoseFlip: sheets facing right, flipped, give the figure of the sheets facing left; the
// attack sheet faces like the idle one, whichever way it was drawn.
func TestPoseFlip(t *testing.T) {
	set := sheets(t)
	mirror := func(data []byte) []byte {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		n := toNRGBA(img)
		w := n.Rect.Dx() / 256 * 256
		out := image.NewNRGBA(n.Rect)
		for y := range n.Rect.Dy() { // each cell in its place, its figure mirrored
			for x := range w {
				out.SetNRGBA(x/256*256+255-x%256, y, n.NRGBAAt(x, y))
			}
		}
		return pngBytes(t, out)
	}
	right, err := DecodeSheet(SheetAttack, mirror(spritetest.Attack(8)))
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range right.facing(true) {
		want := set.Attack.poses[i]
		if p.img.Rect != want.img.Rect || !bytes.Equal(p.img.Pix, want.img.Pix) {
			t.Errorf("pose %d: not the same figure once flipped", i)
		}
	}
	idle, err := DecodeSheet(SheetIdle, mirror(spritetest.Idle(4)))
	if err != nil {
		t.Fatal(err)
	}
	seqs := []string{"idle", "move", "atk"}
	want, err := BuildPoses(set, PoseDefaults(), Timing{}, 80, seqs)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		set  PoseSet
		flip bool
	}{
		"idle to the right":   {PoseSet{idle, set.Attack, set.Effects}, true}, // the attack drawn from the flipped model
		"both to the right":   {PoseSet{idle, right, set.Effects}, true},
		"attack to the right": {PoseSet{set.Idle, right, set.Effects}, false},
	} {
		p := PoseDefaults()
		p.Flip = c.flip
		got, err := BuildPoses(c.set, p, Timing{}, 80, seqs)
		if err != nil || !bytes.Equal(got.Sheet, want.Sheet) || !bytes.Equal(got.CGG, want.CGG) {
			t.Errorf("%s: not the animation of the sheets facing left (%v)", name, err)
		}
	}
}

// TestScores: whatever the template's hits, the attack lasts to its end and each group of hits
// starts on a step.
func TestScores(t *testing.T) {
	for kind, sc := range scores {
		for _, c := range []struct {
			hits   []int
			end    int
			groups []int
		}{
			{nil, 0, []int{DefaultHit}},
			{[]int{1}, 30, []int{1}},
			{[]int{0}, 10, []int{0}},
			{[]int{40}, 90, []int{40}},
			{[]int{40, 44, 48}, 100, []int{40}},
			{[]int{10, 24}, 60, []int{10, 24}},
			{[]int{39, 46, 53, 60, 84, 98, 112, 138}, 164, []int{39, 84}},
			{[]int{20, 26, 32, 38, 44, 50}, 90, nil},
			{[]int{300}, 360, []int{300}},
			{[]int{30, 400}, 420, []int{30, 400}},
		} {
			beats, impacts := sc.play(Timing{Hits: c.hits, End: c.end})
			now := 0
			at := map[int]bool{}
			for _, b := range beats {
				if b.ticks <= 0 {
					t.Errorf("%s %v: a step of %d", kind, c.hits, b.ticks)
				}
				at[now] = true
				now += b.ticks
			}
			if now < c.end {
				t.Errorf("%s %v: %d sixtieths, the template lasts %d", kind, c.hits, now, c.end)
			}
			if c.groups != nil && !slices.Equal(impacts, c.groups) {
				t.Errorf("%s %v: groups %v, want %v", kind, c.hits, impacts, c.groups)
			}
			for _, h := range impacts {
				if !at[h] {
					t.Errorf("%s %v: no step starts at %d", kind, c.hits, h)
				}
			}
		}
	}
}

func TestStyleSheet(t *testing.T) {
	res, err := Build(figure(40, 60, 4), Defaults(), Timing{Hits: []int{30}, End: 80}, []string{"idle", "move", "atk"})
	if err != nil {
		t.Fatal(err)
	}
	u := StyleUnit{res.Sheet, res.CGG, res.CGS["idle"], res.CGS["move"], res.CGS["atk"]}
	if h := Tall(u.Sheet, u.CGG, u.Idle); h < 50 || h > 70 {
		t.Errorf("height of the body: %d (figure of %v)", h, res.Fig)
	}
	if h := Tall(nil, nil, nil); h != 0 {
		t.Errorf("height without a sprite: %d", h)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(StyleSheet([]StyleUnit{u, {}, u, u, u})))
	if err != nil || cfg.Width != StyleSheetWidth || cfg.Height != StyleSheetHeight {
		t.Errorf("style sheet: %+v %v", cfg, err)
	}
	if StyleSheet([]StyleUnit{{}}) != nil {
		t.Error("a style sheet without a unit")
	}
	model := sheets(t).Idle.Model()
	if _, err := png.DecodeConfig(bytes.NewReader(model)); err != nil {
		t.Errorf("model of the attack: %v", err)
	}
	thumb, err := png.DecodeConfig(bytes.NewReader(SheetThumb(spritetest.Idle(4), 320)))
	if err != nil || thumb.Width != 320 {
		t.Errorf("thumbnail: %+v %v", thumb, err)
	}
	if SheetThumb([]byte("no"), 320) != nil {
		t.Error("a thumbnail of nothing")
	}
}

func TestQuantize(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(4 * x), uint8(4 * y), uint8(x * y / 16), 255})
		}
	}
	quantize([]*image.NRGBA{img}, 50)
	seen := map[string]bool{}
	eachSolid(img, func(p []uint8) { seen[fmt.Sprint(p[:3])] = true })
	if len(seen) > 50 || len(seen) < 40 {
		t.Errorf("%d colors", len(seen))
	}
}
