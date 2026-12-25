package imagegen

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// TestUSD: formatting and reading amounts.
func TestUSD(t *testing.T) {
	for micros, want := range map[int64][2]string{
		150_000:    {"$0.15", "0,15 $"},
		20_000_000: {"$20.00", "20,00 $"},
		9_000:      {"$0.009", "0,009 $"},
		0:          {"$0.00", "0,00 $"},
		1_234_567:  {"$1.234567", "1,234567 $"},
	} {
		if got := FormatUSD(micros, "en"); got != want[0] {
			t.Errorf("%d en: %q", micros, got)
		}
		if got := FormatUSD(micros, "fr"); got != want[1] {
			t.Errorf("%d fr: %q", micros, got)
		}
		if USD(micros).In("fr") != want[1] || USD(micros).String() != want[0] {
			t.Errorf("%d: USD value", micros)
		}
	}
	for in, want := range map[string]int64{"0.15": 150_000, "0,15": 150_000, "$20": 20_000_000, "20 $": 20_000_000,
		" 1.5 ": 1_500_000, ".5": 500_000, "0": 0, "0.000001": 1} {
		if got, ok := ParseUSD(in); !ok || got != want {
			t.Errorf("ParseUSD(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "-1", "1.2.3", "abc", "1e3", "0.0000001", "1234567890", "$"} {
		if _, ok := ParseUSD(in); ok {
			t.Errorf("ParseUSD(%q) accepted", in)
		}
	}
}

// TestPrepareReference: reduced to RefSide, flattened on the dark background, PNG.
func TestPrepareReference(t *testing.T) {
	out, err := PrepareReference(testPNG(t, 2048, 1600, true))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != RefSide || b.Dy() != 800 {
		t.Errorf("size %v", b)
	}
	// The left half was transparent: now the background.
	r, g, b, a := img.At(10, 10).RGBA()
	if a != 0xffff || r>>8 != uint32(refBackground.R) || g>>8 != uint32(refBackground.G) || b>>8 != uint32(refBackground.B) {
		t.Errorf("transparent part: %d %d %d %d", r>>8, g>>8, b>>8, a>>8)
	}
	// A small image keeps its size.
	// A reference the server made (Given.Whole) keeps its pixels, up to WholeSide.
	for _, c := range [][2]int{{1520, 1520}, {4096, WholeSide}} {
		r, err := readRef("sprites:1", testPNG(t, c[0], 960, true), WholeSide)
		if err != nil {
			t.Fatal(err)
		}
		if cfg, err := png.DecodeConfig(bytes.NewReader(r.png)); err != nil || cfg.Width != c[1] {
			t.Errorf("whole reference of %d: %d wide (%v)", c[0], cfg.Width, err)
		}
	}
	small, _ := PrepareReference(testJPEG(t, 100, 60))
	if img, _ := png.Decode(bytes.NewReader(small)); img.Bounds().Dx() != 100 || img.Bounds().Dy() != 60 {
		t.Errorf("small image resized to %v", img.Bounds())
	}
	for _, bad := range [][]byte{nil, []byte("GIF89a......"), testPNG(t, 4, 4, false)[:30]} {
		if _, err := PrepareReference(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// A PNG announcing a huge size is refused before decoding.
	if _, err := PrepareReference(hugeHeader(t)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("huge image: %v", err)
	}
}

// hugeHeader returns a PNG whose header announces 20000 × 20000 pixels.
func hugeHeader(t *testing.T) []byte {
	t.Helper()
	data := testPNG(t, 1, 1, false)
	out := append([]byte(nil), data...)
	// IHDR: 8-byte signature, 4 length, 4 type, then width and height (big endian).
	for i, v := range []byte{0, 0, 0x4e, 0x20, 0, 0, 0x4e, 0x20} {
		out[16+i] = v
	}
	binary.BigEndian.PutUint32(out[29:33], crc32.ChecksumIEEE(out[12:29])) // the chunk's checksum
	return out
}

// TestResize: averaging keeps a uniform colour and the colour of opaque pixels next to
// transparent ones (premultiplied).
func TestResize(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 10, 10))
	for y := range 10 {
		for x := range 10 {
			c := color.NRGBA{200, 100, 50, 255}
			if x%2 == 0 {
				c = color.NRGBA{0, 0, 0, 0}
			}
			src.SetNRGBA(x, y, c)
		}
	}
	dst := resize(src, 5, 5)
	c := dst.NRGBAAt(2, 2)
	if c.A < 120 || c.A > 135 || c.R < 195 || c.G < 95 || c.G > 105 {
		t.Errorf("averaged pixel %v", c)
	}
	if w, h := fit(3000, 1000, 1024); w != 1024 || h != 341 {
		t.Errorf("fit %d×%d", w, h)
	}
	if w, h := fit(10, 4000, 1024); w != 3 || h != 1024 {
		t.Errorf("fit tall %d×%d", w, h)
	}
}

// TestPrepareCandidate: a PNG kept byte for byte, a JPEG converted, a thumbnail of ThumbSide.
func TestPrepareCandidate(t *testing.T) {
	p := testPNG(t, 800, 640, true)
	c, err := prepareCandidate(p)
	if err != nil || !bytes.Equal(c.PNG, p) || c.Width != 800 || c.Height != 640 {
		t.Fatalf("png: %v", err)
	}
	thumb, err := png.Decode(bytes.NewReader(c.Thumb))
	if err != nil || thumb.Bounds().Dx() != ThumbSide || thumb.Bounds().Dy() != 256 {
		t.Errorf("thumbnail: %v %v", err, thumb.Bounds())
	}
	if _, _, _, a := thumb.At(5, 5).RGBA(); a != 0 {
		t.Error("the thumbnail lost the transparency")
	}
	j, err := prepareCandidate(testJPEG(t, 64, 48))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(j.PNG)); err != nil {
		t.Errorf("jpeg not converted: %v", err)
	}
}

// TestParamsAndEstimate: the defaults of each family, the summary, the estimate.
func TestParamsAndEstimate(t *testing.T) {
	nano, gpt := family(t, "nano-banana-pro"), family(t, "gpt-image")
	ve := &ValidationError{}
	p := nano.checkParams(Params{Width: 5, Height: 5}, ve)
	if len(ve.Fields) != 0 || p.Aspect != "5:4" || p.Resolution != "2K" || p.Width != 0 {
		t.Errorf("nano defaults: %+v %v", p, ve)
	}
	p = gpt.checkParams(Params{Aspect: "1:1", Transparent: true}, ve)
	if len(ve.Fields) != 0 || p.Width != 2048 || p.Height != 1664 || p.Aspect != "" || !p.Transparent {
		t.Errorf("gpt defaults: %+v %v", p, ve)
	}
	if s := p.Summary("fr"); s != "2048 × 1664, fond transparent" {
		t.Errorf("summary: %q", s)
	}
	if s := (Params{Aspect: "5:4", Resolution: "4K"}).Summary("en"); s != "5:4, 4K" {
		t.Errorf("summary: %q", s)
	}
	m := Model{PriceMicros: 150_000}
	if e := Estimate(m, nano, 3, Params{Resolution: "4K"}); e != 900_000 {
		t.Errorf("4K estimate: %d", e)
	}
	if e := Estimate(m, nano, 3, Params{Resolution: "2K"}); e != 450_000 {
		t.Errorf("2K estimate: %d", e)
	}
	if s, ok := ParseSize("2048x1664"); !ok || s != (Size{2048, 1664}) || s.Label() != "2048 × 1664" {
		t.Errorf("ParseSize: %v %v", s, ok)
	}
	for _, bad := range []string{"", "x", "2048", "0x10", "10x-1", "a x b", "99999x2"} {
		if _, ok := ParseSize(bad); ok {
			t.Errorf("ParseSize(%q) accepted", bad)
		}
	}
	for _, ep := range []string{"fal-ai/nano-banana-pro/edit", "openai/gpt-image-2.6/flare/edit", "blackforestlabs/flux-3/klein/edit-image"} {
		if !ValidEndpoint(ep) {
			t.Errorf("%s refused", ep)
		}
	}
	for _, ep := range []string{"", "nano", "/fal-ai/x", "fal-ai/x/", "fal-ai/../x", "https://fal.run/x", "fal ai/x", "a/b?c=d"} {
		if ValidEndpoint(ep) {
			t.Errorf("%s accepted", ep)
		}
	}
}
