package unitframes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	"bfserver/internal/i18n"
	"bfserver/internal/unitanim"
)

// box returns a transparent w × h image with a rectangle r of colour c.
func box(w, h int, r image.Rectangle, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func pngBytes(t testing.TB, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	red   = color.NRGBA{220, 40, 40, 255}
	blue  = color.NRGBA{40, 40, 220, 255}
	green = color.NRGBA{40, 200, 40, 255}
)

// apngOf builds an animated PNG of a few whole frames (fcTL before IDAT: the default image opens
// the animation), delays in hundredths; hidden: a default image outside the animation.
func apngOf(t testing.TB, frames []*image.NRGBA, delays []int, hidden *image.NRGBA) []byte {
	t.Helper()
	w, h := frames[0].Rect.Dx(), frames[0].Rect.Dy()
	var out bytes.Buffer
	out.Write(pngMagic)
	idat := func(img *image.NRGBA) []byte { // the IDATs of an ordinary PNG of the image
		chunks, err := pngChunks(pngBytes(t, img))
		if err != nil {
			t.Fatal(err)
		}
		var d []byte
		for _, c := range chunks {
			if c.typ == "IDAT" {
				d = append(d, c.data...)
			}
		}
		return d
	}
	head, _ := pngChunks(pngBytes(t, frames[0]))
	writeChunk(&out, "IHDR", head[0].data)
	var actl [8]byte
	binary.BigEndian.PutUint32(actl[:], uint32(len(frames)))
	writeChunk(&out, "acTL", actl[:])
	seq := uint32(0)
	fctl := func(i int) {
		var d [26]byte
		binary.BigEndian.PutUint32(d[0:], seq)
		binary.BigEndian.PutUint32(d[4:], uint32(w))
		binary.BigEndian.PutUint32(d[8:], uint32(h))
		binary.BigEndian.PutUint16(d[20:], uint16(delays[i]))
		binary.BigEndian.PutUint16(d[22:], 100)
		seq++
		writeChunk(&out, "fcTL", d[:])
	}
	if hidden != nil {
		writeChunk(&out, "IDAT", idat(hidden))
	}
	for i, f := range frames {
		if i == 0 && hidden == nil {
			fctl(0)
			writeChunk(&out, "IDAT", idat(f))
			continue
		}
		fctl(i)
		var s [4]byte
		binary.BigEndian.PutUint32(s[:], seq)
		seq++
		writeChunk(&out, "fdAT", append(s[:], idat(f)...))
	}
	writeChunk(&out, "IEND", nil)
	return out.Bytes()
}

// gifOf builds a GIF of the frames (palette: transparent, red, blue, green), delays in
// hundredths, each frame whole except sub (rectangle of the second frame only, disposal NONE).
func gifOf(t testing.TB, frames []*image.NRGBA, delays []int, disposal byte) []byte {
	t.Helper()
	pal := color.Palette{color.NRGBA{}, red, blue, green}
	g := &gif.GIF{}
	for i, f := range frames {
		pm := image.NewPaletted(f.Rect, pal)
		for y := 0; y < f.Rect.Dy(); y++ {
			for x := 0; x < f.Rect.Dx(); x++ {
				c := f.NRGBAAt(x, y)
				if c.A == 0 {
					pm.SetColorIndex(x, y, 0)
					continue
				}
				pm.SetColorIndex(x, y, uint8(pal.Index(c)))
			}
		}
		g.Image = append(g.Image, pm)
		g.Delay = append(g.Delay, delays[i])
		g.Disposal = append(g.Disposal, disposal)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestDecodeGIF checks the frames of a GIF on their canvas, trimmed, the delays in sixtieths;
// a frame that only replaces what it covers (disposal NONE) shows the previous one through;
// BACKGROUND removes it.
func TestDecodeGIF(t *testing.T) {
	a := box(40, 30, image.Rect(10, 5, 20, 30), red)
	b := box(40, 30, image.Rect(12, 5, 22, 30), blue)
	src, err := Decode([]File{{"anim.gif", gifOf(t, []*image.NRGBA{a, b}, []int{10, 0}, gif.DisposalBackground)}})
	if err != nil {
		t.Fatal(err)
	}
	if src.Format != FormatGIF || src.Clip.W != 40 || src.Clip.H != 30 || len(src.Clip.Frames) != 2 {
		t.Fatalf("read: %s %dx%d, %d frames", src.Format, src.Clip.W, src.Clip.H, len(src.Clip.Frames))
	}
	f0, f1 := src.Clip.Frames[0], src.Clip.Frames[1]
	if f0.At != image.Pt(10, 5) || f0.Img.Rect.Size() != image.Pt(10, 25) || f0.Ticks != 6 {
		t.Fatalf("image 1 : %v %v %d", f0.At, f0.Img.Rect.Size(), f0.Ticks)
	}
	if f1.At != image.Pt(12, 5) || f1.Img.Rect.Size() != image.Pt(10, 25) || f1.Ticks != DefaultTicks {
		t.Fatalf("frame 2 (disposal BACKGROUND): %v %v %d", f1.At, f1.Img.Rect.Size(), f1.Ticks)
	}
	// Disposal NONE: the second frame only covers its rectangle, the first stays underneath.
	g := gifOf(t, []*image.NRGBA{a, b}, []int{5, 5}, gif.DisposalNone)
	src, err = Decode([]File{{"x.gif", g}})
	if err != nil {
		t.Fatal(err)
	}
	if f := src.Clip.Frames[1]; f.At != image.Pt(10, 5) || f.Img.Rect.Dx() != 12 {
		t.Fatalf("disposal NONE: %v %v", f.At, f.Img.Rect)
	}
	if n, _, err := gifScan(g); err != nil || n != 2 {
		t.Fatalf("gifScan: %d, %v", n, err)
	}
	if _, err := Decode([]File{{"x.gif", g[:len(g)/2]}}); err == nil {
		t.Fatal("truncated GIF accepted")
	}
}

// TestDecodeAPNG checks an APNG read frame by frame (num/den delays), the default image outside
// the animation discarded; a still PNG gives one frame without duration.
func TestDecodeAPNG(t *testing.T) {
	a := box(32, 32, image.Rect(4, 4, 12, 30), red)
	b := box(32, 32, image.Rect(6, 2, 14, 30), blue)
	for _, hidden := range []*image.NRGBA{nil, box(32, 32, image.Rect(0, 0, 32, 32), green)} {
		src, err := Decode([]File{{"a.png", apngOf(t, []*image.NRGBA{a, b}, []int{10, 25}, hidden)}})
		if err != nil {
			t.Fatal(err)
		}
		if src.Format != FormatAPNG || len(src.Clip.Frames) != 2 {
			t.Fatalf("read: %s, %d frames", src.Format, len(src.Clip.Frames))
		}
		f0, f1 := src.Clip.Frames[0], src.Clip.Frames[1]
		if f0.At != image.Pt(4, 4) || f0.Ticks != 6 || f1.At != image.Pt(6, 2) || f1.Ticks != 15 {
			t.Fatalf("frames: %v %d, %v %d", f0.At, f0.Ticks, f1.At, f1.Ticks)
		}
		if c := f1.Img.NRGBAAt(0, 0); c != blue {
			t.Fatalf("color %v", c)
		}
	}
	// An APNG composed by unitanim (partial frames, dispose NONE, blend SOURCE).
	cgg := "0,1,-8,-16,0,0,100,0,0,0,16,16,0,\r\n0,1,-4,-16,0,0,100,0,16,0,8,16,0,\r\n"
	sheet := box(24, 16, image.Rect(0, 0, 24, 16), red)
	sp, err := unitanim.New(pngBytes(t, sheet), []byte(cgg))
	if err != nil {
		t.Fatal(err)
	}
	seq, err := sp.Sequence([]byte("0,0,0,4,\r\n1,0,0,8,\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := Decode([]File{{"site.png", seq.APNG()}})
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Clip.Frames) != 2 || src.Clip.Frames[1].Img.Rect.Dx() != 8 || src.Clip.Frames[1].At.X != 4 || src.Clip.Frames[1].Ticks != 8 {
		t.Fatalf("APNG from unitanim: %+v", src.Clip.Frames[1])
	}
	// Still PNG.
	src, err = Decode([]File{{"still.png", pngBytes(t, a)}})
	if err != nil || src.Format != FormatPNG || len(src.Clip.Frames) != 1 || src.Clip.Frames[0].Ticks != 0 {
		t.Fatalf("still PNG: %+v %v", src, err)
	}
}

// TestDecodeSuite checks PNGs in the natural order of their names; different sizes, an APNG
// among them: rejected.
func TestDecodeSuite(t *testing.T) {
	var files []File
	for i := 10; i >= 1; i-- {
		files = append(files, File{fmt.Sprintf("walk_%d.png", i), pngBytes(t, box(20, 20, image.Rect(i, 0, i+5, 20), red))})
	}
	src, err := Decode(files)
	if err != nil {
		t.Fatal(err)
	}
	if src.Format != FormatPNG || len(src.Clip.Frames) != 10 {
		t.Fatalf("series: %s %d", src.Format, len(src.Clip.Frames))
	}
	for i, f := range src.Clip.Frames {
		if f.At.X != i+1 {
			t.Fatalf("order: frame %d at x %d", i, f.At.X)
		}
	}
	bad := append(files[:2:2], File{"z.png", pngBytes(t, box(21, 20, image.Rect(0, 0, 3, 3), red))})
	if _, err := Decode(bad); err == nil || !strings.Contains(i18n.Localize("en", err), "same size") {
		t.Fatalf("different sizes: %v", err)
	}
	anim := apngOf(t, []*image.NRGBA{box(20, 20, image.Rect(0, 0, 2, 2), red), box(20, 20, image.Rect(0, 0, 3, 3), red)}, []int{5, 5}, nil)
	if _, err := Decode([]File{files[0], {"anim.png", anim}}); err == nil || !strings.Contains(i18n.Localize("en", err), "animated PNG") {
		t.Fatalf("APNG in a series: %v", err)
	}
	if naturalLess("img2.png", "img10.png") >= 0 || naturalLess("b", "a") <= 0 || naturalLess("a01", "a1") != 0 {
		t.Fatal("natural order")
	}
}

// aseExport builds an Aseprite export of n frames (a sprite sheet in a row, each frame trimmed
// by 2 pixels), in array or object format, with its tags.
func aseExport(t testing.TB, n int, hash bool, tags string) (File, File) {
	t.Helper()
	const w, h = 24, 32
	sheet := image.NewNRGBA(image.Rect(0, 0, n*w, h))
	var frames []string
	for i := range n {
		for y := 2; y < h; y++ {
			for x := 2; x < w-2; x++ {
				sheet.SetNRGBA(i*w+x, y, color.NRGBA{uint8(20 * i), 100, 200, 255})
			}
		}
		fr := fmt.Sprintf(`{"frame":{"x":%d,"y":2,"w":20,"h":30},"rotated":false,"trimmed":true,"spriteSourceSize":{"x":2,"y":2,"w":20,"h":30},"sourceSize":{"w":%d,"h":%d},"duration":%d}`,
			i*w+2, w, h, 100+50*(i%2))
		if hash {
			fr = fmt.Sprintf(`"hero %d.aseprite":%s`, i, fr)
		}
		frames = append(frames, fr)
	}
	open, close := "[", "]"
	if hash {
		open, close = "{", "}"
	}
	js := fmt.Sprintf(`{"frames":%s%s%s,"meta":{"app":"https://www.aseprite.org/","image":"hero.png","size":{"w":%d,"h":%d},"frameTags":[%s]}}`,
		open, strings.Join(frames, ","), close, n*w, h, tags)
	return File{"hero.json", []byte(js)}, File{"hero.png", pngBytes(t, sheet)}
}

// TestDecodeAseprite checks array or object (file order), durations in milliseconds, tags
// recognised by the sequence names, direction; the missing sprite sheet, a frame outside the
// sheet.
func TestDecodeAseprite(t *testing.T) {
	tags := `{"name":"Attente","from":0,"to":1,"direction":"forward"},{"name":"walk","from":2,"to":3,"direction":"pingpong"},{"name":"Attack","from":4,"to":7,"direction":"reverse"}`
	for _, hash := range []bool{false, true} {
		js, sheet := aseExport(t, 8, hash, tags)
		src, err := Decode([]File{sheet, js})
		if err != nil {
			t.Fatal(err)
		}
		ex := src.Export
		if src.Format != FormatAseprite || len(ex.Frames) != 8 || ex.W != 24 || ex.H != 32 || len(ex.Tags) != 3 {
			t.Fatalf("export: %s %d frames %dx%d %d tags", src.Format, len(ex.Frames), ex.W, ex.H, len(ex.Tags))
		}
		if f := ex.Frames[3]; f.At != image.Pt(2, 2) || f.Ticks != 9 || f.Img.Rect.Size() != image.Pt(20, 30) {
			t.Fatalf("image 4 : %v %d %v", f.At, f.Ticks, f.Img.Rect.Size())
		}
		for seq, want := range map[string][]int{"idle": {0, 20}, "move": {40, 60}, "atk": {140, 120, 100, 80}} {
			tag, ok := ex.TagFor(seq)
			if !ok {
				t.Fatalf("%s: no tag", seq)
			}
			c := ex.Clip(tag)
			var got []int
			for _, f := range c.Frames {
				got = append(got, int(f.Img.Pix[0]))
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("%s: %v, want %v", seq, got, want)
			}
		}
		if c := ex.Clip(Tag{}); len(c.Frames) != 8 {
			t.Fatal("all the frames")
		}
	}
	js, _ := aseExport(t, 4, false, `{"name":"a","from":0,"to":3,"direction":"pingpong"}`)
	if _, err := Decode([]File{js}); err == nil || !strings.Contains(i18n.Localize("en", err), "sprite sheet") {
		t.Fatalf("missing sprite sheet: %v", err)
	}
	js, sheet := aseExport(t, 4, false, `{"name":"a","from":0,"to":3,"direction":"pingpong"}`)
	src, _ := Decode([]File{js, sheet})
	if c := src.Export.Clip(src.Export.Tags[0]); len(c.Frames) != 6 {
		t.Fatalf("round trip: %d frames", len(c.Frames))
	}
	bad := File{"hero.json", bytes.Replace(js.Data, []byte(`"x":2,`), []byte(`"x":2000,`), 1)}
	if _, err := Decode([]File{bad, sheet}); err == nil || !strings.Contains(i18n.Localize("en", err), "goes outside the sprite sheet") {
		t.Fatalf("outside the sprite sheet: %v", err)
	}
	// UPL-4: a rectangle larger than its frame, and transparent rectangles that add up
	// beyond the sprite sheet's bound, are refused.
	wide := File{"hero.json", bytes.Replace(js.Data, []byte(`"w":20,"h":30},"rotated"`), []byte(`"w":90,"h":30},"rotated"`), 1)}
	if _, err := Decode([]File{wide, sheet}); err == nil || !strings.Contains(err.Error(), "larger than the frame") {
		t.Fatalf("rectangle larger than the frame: %v", err)
	}
	var many []string
	for range 20 {
		many = append(many, `{"frame":{"x":0,"y":0,"w":2048,"h":2048},"sourceSize":{"w":2048,"h":2048}}`)
	}
	blank := File{"empty.json", []byte(`{"frames":[` + strings.Join(many, ",") + `],"meta":{"image":"empty.png"}}`)}
	if _, err := Decode([]File{blank, {"empty.png", pngBytes(t, image.NewNRGBA(image.Rect(0, 0, 2048, 2048)))}}); err == nil {
		t.Fatal("20 transparent 2048 × 2048 rectangles accepted")
	}
	if _, err := Decode([]File{js, sheet, {"autre.gif", gifOf(t, []*image.NRGBA{box(4, 4, image.Rect(0, 0, 1, 1), red)}, []int{1}, 0)}}); err == nil {
		t.Fatal("a GIF with the export accepted")
	}
}

// TestRotatedFrame checks that a frame laid down in the sprite sheet (TexturePacker convention)
// is turned back upright.
func TestRotatedFrame(t *testing.T) {
	up := image.NewNRGBA(image.Rect(0, 0, 3, 2)) // 3 wide, 2 high; (0,0) red
	up.SetNRGBA(0, 0, red)
	up.SetNRGBA(2, 1, blue)
	// Laid down clockwise: 2 wide, 3 high; (0,0) of the upright image goes to (1,0).
	lying := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	lying.SetNRGBA(1, 0, red)
	lying.SetNRGBA(0, 2, blue)
	got := turnBack(lying)
	if got.Rect.Size() != image.Pt(3, 2) || got.NRGBAAt(0, 0) != red || got.NRGBAAt(2, 1) != blue {
		t.Fatalf("set upright: %v %v %v", got.Rect, got.NRGBAAt(0, 0), got.NRGBAAt(2, 1))
	}
}

// TestDecodeRefusals checks unknown format, two JSONs, a GIF among PNGs, empty files.
func TestDecodeRefusals(t *testing.T) {
	p := pngBytes(t, box(4, 4, image.Rect(0, 0, 2, 2), red))
	g := gifOf(t, []*image.NRGBA{box(4, 4, image.Rect(0, 0, 1, 1), red)}, []int{1}, 0)
	for name, files := range map[string][]File{
		"unknown format":      {{"x.bmp", []byte("BM......")}},
		"two JSON files":      {{"a.json", []byte("{}")}, {"b.json", []byte("{}")}, {"a.png", p}},
		"GIF and PNG":         {{"a.gif", g}, {"b.png", p}},
		"empty":               {{"a.png", nil}},
		"none":                nil,
		"JSON without frames": {{"a.json", []byte(`{"meta":{}}`)}, {"a.png", p}},
	} {
		if _, err := Decode(files); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestTooMany checks more than MaxImages frames in an animation: rejected on reading.
func TestTooMany(t *testing.T) {
	var files []File
	one := pngBytes(t, box(4, 4, image.Rect(0, 0, 2, 2), red))
	for i := 0; i <= MaxImages; i++ {
		files = append(files, File{fmt.Sprintf("%03d.png", i), one})
	}
	if _, err := Decode(files); err == nil || !strings.Contains(i18n.Localize("en", err), "at most") {
		t.Fatalf("too many frames: %v", err)
	}
	frames := make([]*image.NRGBA, MaxImages+1)
	delays := make([]int, MaxImages+1)
	for i := range frames {
		frames[i] = box(4, 4, image.Rect(0, 0, 1+i%3, 1), red)
		delays[i] = 2
	}
	if _, err := Decode([]File{{"long.gif", gifOf(t, frames, delays, 0)}}); err == nil || !strings.Contains(i18n.Localize("en", err), "at most") {
		t.Fatalf("GIF too long: %v", err)
	}
	if _, err := Decode([]File{{"grand.png", pngBytes(t, image.NewNRGBA(image.Rect(0, 0, MaxCanvas+1, 2)))}}); err == nil {
		t.Fatal("canvas too large accepted")
	}
}

// clipOf builds an animation of n w × h frames (a rectangle that moves by one pixel), ticks each.
func clipOf(n, w, h, ticks int, c color.NRGBA) *Clip {
	cl := &Clip{W: w * 2, H: h + 10}
	for i := range n {
		img, at := trimmed(box(w*2, h+10, image.Rect(i, 10, i+w, h+10), c), image.Rect(0, 0, w*2, h+10))
		cl.Frames = append(cl.Frames, Frame{Img: img, At: at, Ticks: ticks})
	}
	return cl
}

// TestBuild checks the sprite sheet, one part per frame, identical frames kept once (including
// from one animation to another), the anchor on the ground (the bottom of the character), the
// durations; the whole composes and the anchor is found again in the composed box.
func TestBuild(t *testing.T) {
	idle := clipOf(4, 30, 50, 10, red)
	idle.Frames = append(idle.Frames, idle.Frames[0]) // a repeated frame
	move := clipOf(2, 30, 50, 5, red)                 // the first two frames of the idle
	atk := clipOf(3, 40, 50, 7, blue)
	atk.Frames = append(atk.Frames, Frame{Ticks: 4}) // an empty frame
	anchor, ok := idle.Anchor()
	if !ok || anchor != image.Pt(15, 60) {
		t.Fatalf("anchor: %v", anchor)
	}
	res, err := Build([]Seq{{"idle", idle, anchor}, {"move", move, anchor}, {"atk", atk, image.Pt(20, 60)}})
	if err != nil {
		t.Fatal(err)
	}
	// The idle frames are the same red rectangle at different places: one part; those of
	// the attack, another.
	if res.Pieces != 2 || res.Images != 8 {
		t.Fatalf("%d parts, %d frames (want 2 and 8)", res.Pieces, res.Images)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(res.Sheet))
	if err != nil || cfg.Width != res.W || cfg.Height != res.H || res.W > SafeSheet {
		t.Fatalf("sprite sheet %dx%d (%v)", res.W, res.H, err)
	}
	frames, err := unitanim.ParseCGG(res.CGG)
	if err != nil {
		t.Fatal(err)
	}
	if p := frames[0].Parts[0]; p.X != -15 || p.Y != -50 || p.Opacity != 100 || p.Src.Dx() != 30 || p.Src.Dy() != 50 {
		t.Fatalf("first part: %+v", p)
	}
	if !strings.HasSuffix(string(res.CGG), ",\r\n") {
		t.Fatal("end of line of the CGG")
	}
	steps, _ := unitanim.ParseCGS(res.CGS["idle"])
	if len(steps) != 5 || steps[4].Frame != steps[0].Frame || steps[0].Ticks != 10 {
		t.Fatalf("idle: %+v", steps)
	}
	if ms, _ := unitanim.ParseCGS(res.CGS["move"]); ms[0].Frame != steps[0].Frame || ms[1].Frame != steps[1].Frame {
		t.Fatal("the walk does not reuse the frames of the idle")
	}
	sp, err := unitanim.New(res.Sheet, res.CGG)
	if err != nil {
		t.Fatal(err)
	}
	seq, err := sp.Sequence(res.CGS["idle"])
	if err != nil {
		t.Fatal(err)
	}
	if seq.Layout.Origin != image.Pt(15, 50) || seq.Layout.Ticks != 50 {
		t.Fatalf("frame of the idle: %+v", seq.Layout)
	}
	// The top-left corner pixel of the first step is the red of the frame.
	if c := seq.Frame(0).NRGBAAt(0, 0); c != red {
		t.Fatalf("composed: %v", c)
	}
	as, _ := unitanim.ParseCGS(res.CGS["atk"])
	if len(as) != 4 || as[3].Ticks != 4 || len(frames[as[3].Frame].Parts) != 0 {
		t.Fatalf("empty frame of the attack: %+v", as)
	}
}

// TestBuildRefusals checks an animation with nothing visible; a sprite sheet beyond 4,096;
// beyond 2,048, arranged under 4,096.
func TestBuildRefusals(t *testing.T) {
	_, err := Build([]Seq{{"idle", &Clip{W: 4, H: 4, Frames: []Frame{{Ticks: 1}}}, image.Point{}}})
	var se *SeqError
	if !errors.As(err, &se) || se.Seq != "idle" {
		t.Fatalf("transparent animation: %v", err)
	}
	// All-different frames of 1,000 × 1,000: 5 fit under 4,096, not 20.
	big := func(n int) *Clip {
		c := &Clip{W: 1000, H: 1000}
		for i := range n {
			img := box(1000, 1000, image.Rect(0, 0, 1000, 1000), color.NRGBA{uint8(i), uint8(i * 7), 9, 255})
			c.Frames = append(c.Frames, Frame{Img: img, Ticks: 2})
		}
		return c
	}
	res, err := Build([]Seq{{"idle", big(5), image.Pt(500, 1000)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.W <= SafeSheet && res.H <= SafeSheet || res.W > MaxSheet || res.H > MaxSheet {
		t.Fatalf("sprite sheet of five frames of 1,000: %dx%d", res.W, res.H)
	}
	// Six strips of 2,100 × 700: one per shelf, 4,214 high.
	wide := &Clip{W: 2100, H: 700}
	for i := range 6 {
		wide.Frames = append(wide.Frames, Frame{Img: box(2100, 700, image.Rect(0, 0, 2100, 700), color.NRGBA{uint8(i), 1, 2, 255}), Ticks: 2})
	}
	if _, err := Build([]Seq{{"idle", wide, image.Pt(1050, 700)}}); err == nil || !strings.Contains(i18n.Localize("en", err), "4096") {
		t.Fatalf("sprite sheet too large: %v", err)
	}
}

// TestScaledAndTicks checks nearest-neighbour magnification; the given durations (one for
// all, one per frame, a wrong count); ParseTicks.
func TestScaledAndTicks(t *testing.T) {
	c := clipOf(2, 3, 4, 0, green)
	s, err := c.Scaled(3)
	if err != nil {
		t.Fatal(err)
	}
	if s.W != c.W*3 || s.Frames[1].At != c.Frames[1].At.Mul(3) || s.Frames[1].Img.Rect.Size() != image.Pt(9, 12) || s.Frames[1].Img.NRGBAAt(8, 11) != green {
		t.Fatalf("magnified: %+v", s.Frames[1])
	}
	if _, err := (&Clip{W: 1000, H: 10}).Scaled(3); err == nil {
		t.Fatal("magnification beyond the canvas accepted")
	}
	// UPL-2: 64 opaque 512 × 512 frames fit MaxPixels, but not magnified 4 times.
	big := &Clip{W: 512, H: 512, Frames: make([]Frame, 64)}
	for i := range big.Frames {
		big.Frames[i].Img = image.NewNRGBA(image.Rect(0, 0, 512, 512))
	}
	if _, err := big.Scaled(4); err == nil {
		t.Fatal("magnified frames beyond MaxPixels accepted")
	}
	if err := c.Retime(nil); err != nil || c.Frames[0].Ticks != DefaultTicks {
		t.Fatalf("default duration: %d", c.Frames[0].Ticks)
	}
	if err := c.Retime([]int{4, 9}); err != nil || c.Frames[1].Ticks != 9 {
		t.Fatal("one duration per frame")
	}
	if err := c.Retime([]int{4, 9, 1}); err == nil {
		t.Fatal("three durations for two frames accepted")
	}
	for s, want := range map[string]string{"6": "[6]", " 6, 6 ;10 ": "[6 6 10]", "": "[]"} {
		got, err := ParseTicks(s)
		if err != nil || fmt.Sprint(got) != want {
			t.Errorf("ParseTicks(%q): %v %v", s, got, err)
		}
	}
	for _, s := range []string{"0", "a", "601", "6,-1"} {
		if _, err := ParseTicks(s); err == nil {
			t.Errorf("ParseTicks(%q) accepted", s)
		}
	}
}

// TestShiftRetime checks the settings of a made sequence: the anchor (step offset), the
// durations.
func TestShiftRetime(t *testing.T) {
	cgs := []byte("0,0,0,5,\r\n1,-3,0,6,\r\n")
	b, err := Shift(cgs, 2, -4)
	if err != nil || string(b) != "0,2,-4,5,\r\n1,-1,-4,6,\r\n" {
		t.Fatalf("Shift: %q %v", b, err)
	}
	b, err = Retime(cgs, []int{7})
	if err != nil || string(b) != "0,0,0,7,\r\n1,-3,0,7,\r\n" {
		t.Fatalf("Retime: %q %v", b, err)
	}
	if _, err := Retime(cgs, []int{1, 2, 3}); err == nil {
		t.Fatal("three durations for two steps")
	}
	if ticks, _ := Ticks(cgs); fmt.Sprint(ticks) != "[5 6]" {
		t.Fatal("Ticks")
	}
}

// TestChunkCRC checks that a damaged PNG is rejected.
func TestChunkCRC(t *testing.T) {
	b := pngBytes(t, box(4, 4, image.Rect(0, 0, 2, 2), red))
	b[len(pngMagic)+8] ^= 1 // the IHDR
	if _, err := pngChunks(b); err == nil {
		t.Fatal("wrong CRC accepted")
	}
}
