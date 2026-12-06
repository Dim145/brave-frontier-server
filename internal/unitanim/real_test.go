package unitanim

// Tests on the real game files, outside the ordinary suite: they only run if
// BF_UNITANIM_DATA points to the game's content/ directory (data/game/assets/content).
//
//	BF_UNITANIM_DATA=…/content BF_UNITANIM_OUT=/out BF_UNITANIM_IDS=10017,860978 \
//	  go test ./internal/unitanim/ -run TestRealSheets -v
//	    one PNG contact sheet per unit and per sequence in BF_UNITANIM_OUT, the game's
//	    thumbnail in the first cell to compare the pose, the anchor marked by a cross;
//	    composition time and APNG size. Settings: BF_UNITANIM_SEQS (idle,atk,move),
//	    BF_UNITANIM_SCALE (magnification), BF_UNITANIM_FRAMES (frames of the CGG instead
//	    of a sequence: "16,32"), BF_UNITANIM_CROP (x0,y0,x1,y1 around the anchor),
//	    BF_UNITANIM_PREFIX, BF_UNITANIM_APNG (also writes the APNG).
//	BF_UNITANIM_DATA=…/content go test ./internal/unitanim/ -run TestRealAll -v
//	    all units: boxes, rejections; with BF_UNITANIM_ENCODE=1, each sequence is
//	    composed and encoded: size and time.
//	BF_UNITANIM_DATA=…/content go test ./internal/unitanim/ -run TestReal10011Walk -v
//	    the walk of 10011, of zero duration, rendered as a still frame (batch UN3).
//
// The images produced are game data: never in the repository (data/ is ignored).

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/storage"
)

var sequences = []string{"idle", "atk", "move"}

func realRoot(t *testing.T) string {
	root := os.Getenv("BF_UNITANIM_DATA")
	if root == "" {
		t.Skip("BF_UNITANIM_DATA is not set")
	}
	return root
}

type realFiles struct{ sheet, cgg []byte }

func readUnit(root string, id int) (realFiles, error) {
	var f realFiles
	var err error
	if f.sheet, err = storage.ReadFile(filepath.Join(root, "unit/img", "unit_anime_"+strconv.Itoa(id)+".png")); err != nil {
		return f, err
	}
	f.cgg, err = storage.ReadFile(filepath.Join(root, "unit/cgg", "unit_cgg_"+strconv.Itoa(id)+".csv"))
	return f, err
}

func readSeq(root, seq string, id int) ([]byte, error) {
	return storage.ReadFile(filepath.Join(root, "unit/cgs", "unit_"+seq+"_cgs_"+strconv.Itoa(id)+".csv"))
}

// contact lays the frames of a sequence side by side, on a dark background, magnified scale
// times; thumb (the game's thumbnail) takes the first cell.
func contact(q *Sequence, thumb image.Image, scale, maxFrames int) *image.NRGBA {
	n := min(q.Len(), maxFrames)
	crop := image.Rect(0, 0, q.Layout.W, q.Layout.H)
	if v := strings.Split(os.Getenv("BF_UNITANIM_CROP"), ","); len(v) == 4 { // x0,y0,x1,y1 relative to the anchor
		var c [4]int
		for i := range c {
			c[i], _ = strconv.Atoi(v[i])
		}
		crop = image.Rect(c[0], c[1], c[2], c[3]).Add(q.Layout.Origin).Intersect(crop)
	}
	cw, ch := crop.Dx()*scale+2, crop.Dy()*scale+2
	cells := n
	if thumb != nil {
		cells++
		cw, ch = max(cw, thumb.Bounds().Dx()+2), max(ch, thumb.Bounds().Dy()+2)
	}
	cols := max(1, min(cells, 1800/cw))
	rows := (cells + cols - 1) / cols
	out := image.NewNRGBA(image.Rect(0, 0, cols*cw, rows*ch))
	for y := 0; y < out.Rect.Dy(); y++ {
		for x := 0; x < out.Rect.Dx(); x++ {
			c := color.NRGBA{24, 22, 44, 255}
			if (x/8+y/8)%2 == 0 {
				c = color.NRGBA{30, 28, 54, 255}
			}
			if x%cw == 0 || y%ch == 0 {
				c = color.NRGBA{70, 66, 110, 255}
			}
			out.SetNRGBA(x, y, c)
		}
	}
	cell := 0
	if thumb != nil {
		draw.Draw(out, thumb.Bounds().Sub(thumb.Bounds().Min).Add(image.Pt(1, 1)), thumb, thumb.Bounds().Min, draw.Over)
		cell++
	}
	for i := 0; i < n; i++ {
		f := q.Frame(i).SubImage(crop).(*image.NRGBA)
		ox, oy := (cell%cols)*cw+1, (cell/cols)*ch+1
		for y := 0; y < f.Rect.Dy()*scale; y++ {
			for x := 0; x < f.Rect.Dx()*scale; x++ {
				c := f.NRGBAAt(f.Rect.Min.X+x/scale, f.Rect.Min.Y+y/scale)
				if c.A == 0 {
					continue
				}
				bg := out.NRGBAAt(ox+x, oy+y)
				a := uint32(c.A)
				mix := func(s, d uint8) uint8 { return uint8((uint32(s)*a + uint32(d)*(255-a) + 127) / 255) }
				out.SetNRGBA(ox+x, oy+y, color.NRGBA{mix(c.R, bg.R), mix(c.G, bg.G), mix(c.B, bg.B), 255})
			}
		}
		// the anchor (the feet): a marker
		ax, ay := ox+(q.Layout.Origin.X-crop.Min.X)*scale, oy+(q.Layout.Origin.Y-crop.Min.Y)*scale
		for d := -3; d <= 3; d++ {
			for _, p := range []image.Point{{ax + d, ay}, {ax, ay + d}} {
				if p.In(out.Rect) {
					out.SetNRGBA(p.X, p.Y, color.NRGBA{255, 60, 60, 255})
				}
			}
		}
		cell++
	}
	return out
}

func realIDs(t *testing.T) []int {
	list := os.Getenv("BF_UNITANIM_IDS")
	if list == "" {
		list = "10017,860978"
	}
	var ids []int
	for _, s := range strings.Split(list, ",") {
		id, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			t.Fatalf("BF_UNITANIM_IDS: %v", err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestRealSheets(t *testing.T) {
	root := realRoot(t)
	out := os.Getenv("BF_UNITANIM_OUT")
	prefix := os.Getenv("BF_UNITANIM_PREFIX")
	if prefix == "" {
		prefix = "w12-battle-contact-"
	}
	seqs := sequences
	if s := os.Getenv("BF_UNITANIM_SEQS"); s != "" {
		seqs = strings.Split(s, ",")
	}
	scale0, _ := strconv.Atoi(os.Getenv("BF_UNITANIM_SCALE"))
	for _, id := range realIDs(t) {
		f, err := readUnit(root, id)
		if err != nil {
			t.Errorf("%d: %v", id, err)
			continue
		}
		start := time.Now()
		sp, err := New(f.sheet, f.cgg)
		if err != nil {
			t.Errorf("%d: %v", id, err)
			continue
		}
		decode := time.Since(start)
		var thumb image.Image
		if b, err := storage.ReadFile(filepath.Join(root, "unit/img", "unit_ills_thum_"+strconv.Itoa(id)+".png")); err == nil {
			thumb, _ = png.Decode(bytes.NewReader(b))
		}
		for _, seq := range seqs {
			cgs, err := readSeq(root, seq, id)
			if list := os.Getenv("BF_UNITANIM_FRAMES"); list != "" { // chosen frames of the CGG
				cgs, err = nil, nil
				for _, n := range strings.Split(list, ",") {
					cgs = append(cgs, n+",0,0,10,\r\n"...)
				}
			}
			if err != nil {
				t.Logf("%d %s: missing", id, seq)
				continue
			}
			q, err := sp.Sequence(cgs)
			if err != nil {
				t.Errorf("%d %s: %v", id, seq, err)
				continue
			}
			start = time.Now()
			anim := q.APNG()
			compose := time.Since(start)
			start = time.Now()
			still := q.Still()
			t.Logf("%d %-4s: %3d x %3d, %2d steps, %4d ticks; sprite sheet %s (decoding %v); APNG %7d bytes in %v; still %6d bytes in %v",
				id, seq, q.Layout.W, q.Layout.H, q.Len(), q.Layout.Ticks, strconv.Itoa(len(f.sheet)), decode.Round(time.Millisecond),
				len(anim), compose.Round(time.Millisecond), len(still), time.Since(start).Round(time.Millisecond))
			if out == "" {
				continue
			}
			scale := scale0
			if scale == 0 {
				scale = 1
				if q.Layout.W <= 220 && q.Layout.H <= 220 {
					scale = 2
				}
			}
			var b bytes.Buffer
			if err := png.Encode(&b, contact(q, thumb, scale, 48)); err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(out, fmt.Sprintf("%s%d-%s.png", prefix, id, seq))
			if err := os.WriteFile(name, b.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			if os.Getenv("BF_UNITANIM_APNG") != "" {
				_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("%s%d-%s.apng.png", prefix, id, seq)), anim, 0o644)
			}
		}
	}
}

// TestRealAll covers all the units of the content. With BF_UNITANIM_ENCODE=1, each sequence
// is also composed and encoded (slow).
func TestRealAll(t *testing.T) {
	root := realRoot(t)
	entries, err := storage.ReadDir(filepath.Join(root, "unit/cgg"))
	if err != nil {
		t.Fatal(err)
	}
	encode := os.Getenv("BF_UNITANIM_ENCODE") != ""
	type stat struct {
		n, failed, missing int
		w, h, steps, size  []int
		spent              time.Duration
		slowest            time.Duration
		slowID, bigID      int
		invalidSteps       int
		wide, wideID       int
	}
	stats := map[string]*stat{}
	for _, s := range sequences {
		stats[s] = &stat{}
	}
	units := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "unit_cgg_") || !strings.HasSuffix(name, ".csv") {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "unit_cgg_"), ".csv"))
		if err != nil {
			continue
		}
		cgg, err := storage.ReadFile(filepath.Join(root, "unit/cgg", name))
		if err != nil {
			t.Fatal(err)
		}
		frames, err := ParseCGG(cgg)
		if err != nil {
			t.Errorf("%d: %v", id, err)
			continue
		}
		units++
		var sp *Sprite
		if encode {
			f, err := readUnit(root, id)
			if err != nil {
				continue // no sprite sheet (avatars on two pages)
			}
			if sp, err = New(f.sheet, f.cgg); err != nil {
				t.Errorf("%d: %v", id, err)
				continue
			}
		}
		for _, seq := range sequences {
			st := stats[seq]
			cgs, err := readSeq(root, seq, id)
			if err != nil {
				st.missing++
				continue
			}
			steps, err := ParseCGS(cgs)
			if err != nil {
				t.Errorf("%d %s: %v", id, seq, err)
				st.failed++
				continue
			}
			for _, s := range steps {
				if s.Frame < 0 || s.Frame >= len(frames) {
					st.invalidSteps++
				}
			}
			l, err := Measure(frames, cgs)
			if err != nil {
				t.Logf("%d %s: %v", id, seq, err)
				st.failed++
				continue
			}
			st.n++
			if l.W > st.wide {
				st.wide, st.wideID = l.W, id
			}
			st.w, st.h, st.steps = append(st.w, l.W), append(st.h, l.H), append(st.steps, l.Steps)
			if sp == nil {
				continue
			}
			q, err := sp.Sequence(cgs)
			if err != nil {
				t.Errorf("%d %s: %v", id, seq, err)
				continue
			}
			start := time.Now()
			anim := q.APNG()
			d := time.Since(start)
			st.spent += d
			if d > st.slowest {
				st.slowest, st.slowID = d, id
			}
			if len(st.size) == 0 || len(anim) > st.size[len(st.size)-1] {
				st.bigID = id
			}
			st.size = append(st.size, len(anim))
			sort.Ints(st.size)
		}
	}
	pct := func(v []int) string {
		if len(v) == 0 {
			return "-"
		}
		s := append([]int(nil), v...)
		sort.Ints(s)
		at := func(p float64) int { return s[min(len(s)-1, int(p*float64(len(s))))] }
		return fmt.Sprintf("min %d, p50 %d, p90 %d, p99 %d, max %d", s[0], at(0.5), at(0.9), at(0.99), s[len(s)-1])
	}
	t.Logf("%d units", units)
	for _, seq := range sequences {
		st := stats[seq]
		t.Logf("%-4s: %d sequences, %d missing, %d rejected, %d steps outside the CGG", seq, st.n, st.missing, st.failed, st.invalidSteps)
		t.Logf("       width: %s; widest: %d", pct(st.w), st.wideID)
		t.Logf("       height: %s", pct(st.h))
		t.Logf("       steps: %s", pct(st.steps))
		if encode && len(st.size) > 0 {
			total := 0
			for _, v := range st.size {
				total += v
			}
			t.Logf("       APNG: %s bytes; total %d MB; heaviest: %d", pct(st.size), total>>20, st.bigID)
			t.Logf("       time: mean %v, longest %v (%d)", (st.spent / time.Duration(len(st.size))).Round(time.Millisecond), st.slowest.Round(time.Millisecond), st.slowID)
		}
	}
}

// TestReal10011Walk (batch UN3): the walk of Fencer Vargas (10011) fits in one step of zero
// duration, "12,0,0,0", which the game shows. It is composed as a still frame: frame 12 of the
// frame layout, like a step that would last.
func TestReal10011Walk(t *testing.T) {
	root := realRoot(t)
	f, err := readUnit(root, 10011)
	if err != nil {
		t.Fatal(err)
	}
	walk, err := readSeq(root, "move", 10011)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(walk)) != "12,0,0,0," {
		t.Fatalf("the walk of 10011 has changed: %q", walk)
	}
	sp, err := New(f.sheet, f.cgg)
	if err != nil {
		t.Fatal(err)
	}
	q, err := sp.Sequence(walk)
	if err != nil {
		t.Fatalf("walk of 10011: %v", err)
	}
	if q.Len() != 1 || q.Layout.Ticks != 0 {
		t.Fatalf("walk of 10011: %d steps, %+v", q.Len(), q.Layout)
	}
	ref, err := sp.Sequence([]byte("12,0,0,1,\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(q.APNG(), ref.APNG()) {
		t.Error("walk of 10011: the still image is not frame 12 of the frame layout")
	}
	t.Logf("walk of 10011: still image of %d x %d, anchor %v", q.Layout.W, q.Layout.H, q.Layout.Origin)
}
