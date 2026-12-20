package tileband

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"sync"
	"sync/atomic"
	"testing"
)

// tile returns a w × h PNG whose rows from frame are opaque and the rows above transparent,
// except for a few opaque pixels (hair over the frame: under 80 % of a row).
func tile(t *testing.T, w, h, frame int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if y >= frame || x < w/2 {
				img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFrameRowE60(t *testing.T) {
	for _, c := range []struct{ w, h, frame int }{{600, 440, 84}, {600, 150, 0}, {300, 75, 10}, {600, 150, 150}} {
		info, err := Analyze(tile(t, c.w, c.h, c.frame))
		if err != nil {
			t.Fatal(err)
		}
		want := c.frame
		if c.frame == c.h {
			want = c.h // half-opaque rows only: no frame
		}
		if info.Frame != want || info.Width != c.w || info.Height != c.h {
			t.Errorf("%dx%d frame %d: %v", c.w, c.h, c.frame, info)
		}
	}
	// 80 %: 479 opaque pixels of 600 are not a frame, 480 are.
	for _, n := range []int{479, 480} {
		img := image.NewNRGBA(image.Rect(0, 0, 600, 2))
		for x := 0; x < 600; x++ {
			img.SetNRGBA(x, 1, color.NRGBA{A: 255})
		}
		for x := 0; x < n; x++ {
			img.SetNRGBA(x, 0, color.NRGBA{A: 255})
		}
		if got, want := FrameRow(img), map[int]int{479: 1, 480: 0}[n]; got != want {
			t.Errorf("%d opaque pixels: frame %d, expected %d", n, got, want)
		}
	}
}

func TestNeededE60(t *testing.T) {
	for _, c := range []struct{ w, frame, want int }{
		{600, 0, 84}, {600, 84, 0}, {600, 90, 0}, {600, 20, 64}, {300, 0, 42}, {1200, 0, 168}, {601, 0, 85}, {0, 0, 0},
	} {
		if got := Needed(c.w, c.frame); got != c.want {
			t.Errorf("Needed(%d, %d) = %d, expected %d", c.w, c.frame, got, c.want)
		}
	}
}

func TestPadE60(t *testing.T) {
	src := tile(t, 600, 150, 0)
	out, err := Pad(src, 84)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	orig, _ := png.Decode(bytes.NewReader(src))
	if b := img.Bounds(); b.Dx() != 600 || b.Dy() != 234 {
		t.Fatalf("padded size %v", b)
	}
	if f := FrameRow(img); f != 84 {
		t.Errorf("padded frame row %d", f)
	}
	for y := 0; y < 84; y++ {
		for x := 0; x < 600; x += 37 {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0 {
				t.Fatalf("pixel (%d, %d) of the band is not transparent", x, y)
			}
		}
	}
	for y := 0; y < 150; y += 7 {
		for x := 0; x < 600; x += 13 {
			if a, b := color.NRGBAModel.Convert(img.At(x, y+84)), color.NRGBAModel.Convert(orig.At(x, y)); a != b {
				t.Fatalf("pixel (%d, %d): %v, source %v", x, y, a, b)
			}
		}
	}
	if same, err := Pad(src, 0); err != nil || !bytes.Equal(same, src) {
		t.Errorf("Pad(0) changes the image: %v", err)
	}
	if _, err := Pad([]byte("not a png"), 10); err == nil {
		t.Error("Pad of a non-PNG: no error")
	}
}

func TestVariantNameE60(t *testing.T) {
	if v := VariantName("tile_x_new2.png"); v != "bftop84_tile_x_new2.png" {
		t.Fatalf("VariantName: %s", v)
	}
	for in, want := range map[string]string{"bftop84_a.png": "a.png", "BFTOP84_A.png": "A.png", "a.png": "", "bftop84_": ""} {
		got, ok := SourceName(in)
		if got != want || ok != (want != "") {
			t.Errorf("SourceName(%q) = %q %v", in, got, ok)
		}
	}
}

type files struct {
	mu    sync.Mutex
	data  map[string][]byte
	reads map[string]int
}

func (f *files) read(name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads[name]++
	b, ok := f.data[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return b, nil
}

func TestPadderE60(t *testing.T) {
	small := tile(t, 600, 150, 0)
	large := tile(t, 600, 440, 84)
	f := &files{data: map[string][]byte{"small.png": small, "large.png": large, "bad.png": []byte("x")}, reads: map[string]int{}}
	var gen atomic.Uint64
	p := New(f.read, gen.Load)

	if got := p.FirstTile("small.png"); got != "bftop84_small.png" {
		t.Errorf("small tile: %s", got)
	}
	for _, name := range []string{"large.png", "bad.png", "missing.png", "", "x.jpg", "bftop84_small.png"} {
		if got := p.FirstTile(name); got != name {
			t.Errorf("FirstTile(%q) = %q, expected the name unchanged", name, got)
		}
	}
	// Concurrent requests: the source is read once to measure it, once to pad it.
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := p.Serve("bftop84_small.png"); !ok {
				t.Error("Serve: no variant")
			}
			p.FirstTile("small.png")
		}()
	}
	wg.Wait()
	if n := f.reads["small.png"]; n != 2 {
		t.Errorf("small.png read %d times, expected 2", n)
	}
	body, _ := p.Serve("BFTOP84_small.png")
	if info, err := Analyze(body); err != nil || info.Height != 234 || info.Frame != 84 || info.Missing != 0 {
		t.Errorf("served variant: %v %v", info, err)
	}
	for _, name := range []string{"small.png", "bftop84_missing.png", "bftop84_bad.png"} {
		if _, ok := p.Serve(name); ok {
			t.Errorf("Serve(%q): served", name)
		}
	}
	if info, err := p.Measure("large.png"); err != nil || info.Frame != 84 || info.Missing != 0 {
		t.Errorf("Measure(large): %v %v", info, err)
	}
	if _, err := p.Measure("missing.png"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Measure(missing): %v", err)
	}

	// A new content generation measures again: the image replaced by a large banner.
	f.mu.Lock()
	f.data["small.png"] = large
	f.mu.Unlock()
	if got := p.FirstTile("small.png"); got != "bftop84_small.png" {
		t.Errorf("same generation: %s", got)
	}
	gen.Add(1)
	if got := p.FirstTile("small.png"); got != "small.png" {
		t.Errorf("after a reindex: %s", got)
	}
	if _, ok := p.Serve("bftop84_small.png"); !ok {
		t.Error("variant of a banner that needs nothing: not served")
	} else if body, _ := p.Serve("bftop84_small.png"); !bytes.Equal(body, large) {
		t.Error("variant of a banner that needs nothing: not the image itself")
	}
}

// A source over MaxSource is not decoded.
func TestPadderLimitsE60(t *testing.T) {
	f := &files{data: map[string][]byte{"huge.png": make([]byte, MaxSource+1)}, reads: map[string]int{}}
	p := New(f.read, nil)
	if got := p.FirstTile("huge.png"); got != "huge.png" {
		t.Errorf("huge image: %s", got)
	}
	if _, err := p.Measure("huge.png"); !errors.Is(err, errTooLarge) {
		t.Errorf("huge image: %v", err)
	}
}
