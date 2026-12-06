package unitanim

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"testing"
)

type pngChunk struct {
	typ  string
	data []byte
}

// readChunks splits a PNG into chunks and checks the signature, the lengths and the CRCs.
func readChunks(t *testing.T, b []byte) []pngChunk {
	t.Helper()
	if !bytes.HasPrefix(b, []byte(pngSignature)) {
		t.Fatal("PNG signature missing")
	}
	var out []pngChunk
	for p := b[8:]; len(p) > 0; {
		if len(p) < 12 {
			t.Fatalf("truncated chunk: %d bytes left", len(p))
		}
		n := int(binary.BigEndian.Uint32(p))
		if len(p) < 12+n {
			t.Fatalf("chunk %q: length %d beyond the file", p[4:8], n)
		}
		if got, want := binary.BigEndian.Uint32(p[8+n:]), crc32.ChecksumIEEE(p[4:8+n]); got != want {
			t.Errorf("chunk %q: CRC %08x, want %08x", p[4:8], got, want)
		}
		out = append(out, pngChunk{string(p[4:8]), p[8 : 8+n]})
		p = p[12+n:]
	}
	return out
}

// fctl is an fcTL chunk that was read.
type fctl struct {
	seq        uint32
	rect       image.Rectangle
	num, den   uint16
	dispose    byte
	blend      byte
	dataChunks int
}

// decodeAPNG replays an APNG: the complete frames, in order, and their fcTL chunks. It checks
// the order of the chunks and the sequence numbers.
func decodeAPNG(t *testing.T, b []byte) (frames []*image.NRGBA, ctl []fctl, plays uint32) {
	t.Helper()
	chunks := readChunks(t, b)
	if len(chunks) < 4 || chunks[0].typ != "IHDR" || chunks[1].typ != "acTL" || chunks[len(chunks)-1].typ != "IEND" {
		t.Fatalf("chunk order: %v", chunkTypes(chunks))
	}
	ihdr := chunks[0].data
	if len(ihdr) != 13 || ihdr[8] != 8 || ihdr[9] != 6 || ihdr[10] != 0 || ihdr[11] != 0 || ihdr[12] != 0 {
		t.Fatalf("IHDR: % x (want: 8 bits, RGBA, no interlacing)", ihdr)
	}
	w, h := int(binary.BigEndian.Uint32(ihdr[0:])), int(binary.BigEndian.Uint32(ihdr[4:]))
	if len(chunks[1].data) != 8 {
		t.Fatalf("acTL: %d bytes", len(chunks[1].data))
	}
	count := binary.BigEndian.Uint32(chunks[1].data[0:])
	plays = binary.BigEndian.Uint32(chunks[1].data[4:])
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	var seq uint32
	var cur *fctl
	apply := func(data []byte) {
		t.Helper()
		// the partial frame, read back as an ordinary PNG of its size
		var hdr [13]byte
		copy(hdr[:], ihdr)
		binary.BigEndian.PutUint32(hdr[0:], uint32(cur.rect.Dx()))
		binary.BigEndian.PutUint32(hdr[4:], uint32(cur.rect.Dy()))
		e := &encoder{out: []byte(pngSignature)}
		e.chunk("IHDR", hdr[:])
		e.chunk("IDAT", data)
		e.chunk("IEND")
		img, err := png.Decode(bytes.NewReader(e.out))
		if err != nil {
			t.Fatalf("frame %d: %v", len(frames), err)
		}
		if img.Bounds().Size() != cur.rect.Size() {
			t.Fatalf("frame %d: %v, want %v", len(frames), img.Bounds().Size(), cur.rect.Size())
		}
		for y := 0; y < cur.rect.Dy(); y++ {
			for x := 0; x < cur.rect.Dx(); x++ {
				canvas.Set(cur.rect.Min.X+x, cur.rect.Min.Y+y, img.At(x, y)) // blend SOURCE
			}
		}
		out := image.NewNRGBA(canvas.Rect)
		copy(out.Pix, canvas.Pix)
		frames = append(frames, out)
	}
	for i, c := range chunks[2 : len(chunks)-1] {
		switch c.typ {
		case "fcTL":
			if len(c.data) != 26 {
				t.Fatalf("fcTL: %d bytes", len(c.data))
			}
			if cur != nil && cur.dataChunks != 1 {
				t.Errorf("frame %d: %d data chunks", len(ctl)-1, cur.dataChunks)
			}
			f := fctl{seq: binary.BigEndian.Uint32(c.data[0:]), num: binary.BigEndian.Uint16(c.data[20:]), den: binary.BigEndian.Uint16(c.data[22:]),
				dispose: c.data[24], blend: c.data[25]}
			rw, rh := int(binary.BigEndian.Uint32(c.data[4:])), int(binary.BigEndian.Uint32(c.data[8:]))
			rx, ry := int(binary.BigEndian.Uint32(c.data[12:])), int(binary.BigEndian.Uint32(c.data[16:]))
			f.rect = image.Rect(rx, ry, rx+rw, ry+rh)
			if f.seq != seq {
				t.Errorf("fcTL %d: sequence number %d, want %d", len(ctl), f.seq, seq)
			}
			seq++
			if rw <= 0 || rh <= 0 || !f.rect.In(canvas.Rect) {
				t.Errorf("fcTL %d: rectangle %v outside the canvas %v", len(ctl), f.rect, canvas.Rect)
			}
			if len(ctl) == 0 && f.rect != canvas.Rect {
				t.Errorf("the first frame does not cover the canvas: %v", f.rect)
			}
			if f.dispose != 0 || f.blend != 0 {
				t.Errorf("fcTL %d: dispose %d, blend %d (want 0, 0)", len(ctl), f.dispose, f.blend)
			}
			ctl = append(ctl, f)
			cur = &ctl[len(ctl)-1]
		case "IDAT":
			if len(ctl) != 1 || i != 1 {
				t.Fatalf("IDAT outside the first frame")
			}
			cur.dataChunks++
			apply(c.data)
		case "fdAT":
			if len(ctl) < 2 {
				t.Fatalf("fdAT before the second frame")
			}
			if got := binary.BigEndian.Uint32(c.data); got != seq {
				t.Errorf("fdAT: sequence number %d, want %d", got, seq)
			}
			seq++
			cur.dataChunks++
			apply(c.data[4:])
		default:
			t.Errorf("unexpected chunk %q", c.typ)
		}
	}
	if int(count) != len(ctl) || len(frames) != len(ctl) {
		t.Errorf("acTL announces %d frames: %d fcTL, %d frames", count, len(ctl), len(frames))
	}
	return frames, ctl, plays
}

func chunkTypes(chunks []pngChunk) []string {
	out := make([]string, len(chunks))
	for i, c := range chunks {
		out[i] = c.typ
	}
	return out
}

func TestAPNG(t *testing.T) {
	q := sequence(t, [][]Part{
		{part(0, 0, srcRGB), part(4, 3, srcWhite)},
		{part(0, 0, srcRGB), part(5, 3, srcGreen)},
		{part(1, 1, srcRed)},
	},
		Step{Frame: 0, Ticks: 12},
		Step{Frame: 1, Ticks: 3},
		Step{Frame: 1, Ticks: 4},               // merged into the previous one: 7
		Step{Frame: 2, Ticks: 90000},           // capped at 65535
		Step{Frame: 2, DX: 0, DY: 0, Ticks: 0}, // ignored
		Step{Frame: 0, Ticks: 1},
	)
	b := q.APNG()
	frames, ctl, plays := decodeAPNG(t, b)
	if plays != 0 {
		t.Errorf("num_plays = %d, want 0 (loop)", plays)
	}
	if len(frames) != 4 || q.Len() != 4 {
		t.Fatalf("%d frames, %d steps, want 4", len(frames), q.Len())
	}
	for i, img := range frames {
		if want := q.Frame(i); !bytes.Equal(img.Pix, want.Pix) {
			t.Errorf("frame %d: the APNG replay differs from the composed step", i)
		}
	}
	for i, want := range []uint16{12, 7, 65535, 1} {
		if ctl[i].num != want || ctl[i].den != TicksPerSecond {
			t.Errorf("frame %d: duration %d/%d, want %d/%d", i, ctl[i].num, ctl[i].den, want, TicksPerSecond)
		}
	}
	// Only what changes is rewritten: from frame 0 to frame 1, the bottom-right square.
	if want := image.Rect(4, 3, 7, 5); ctl[1].rect != want {
		t.Errorf("frame 1: rectangle %v, want %v", ctl[1].rect, want)
	}
	// Sequence numbers: fcTL 0, fcTL 1, fdAT 2, fcTL 3, fdAT 4, fcTL 5, fdAT 6.
	for i, want := range []uint32{0, 1, 3, 5} {
		if ctl[i].seq != want {
			t.Errorf("fcTL %d: sequence number %d, want %d", i, ctl[i].seq, want)
		}
	}
	// A reader that ignores APNG sees the first frame.
	first, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := first.(*image.NRGBA); !ok || !bytes.Equal(n.Pix, q.Frame(0).Pix) {
		t.Errorf("the PNG read without the animation is not the first frame (%T)", first)
	}
	// The rendering is stable: two compositions give the same bytes.
	if !bytes.Equal(b, q.APNG()) {
		t.Error("two renderings of the same sequence differ")
	}
}

// Pause: the last step lasts longer, the others do not change.
func TestPause(t *testing.T) {
	q := sequence(t, [][]Part{{part(0, 0, srcRed)}, {part(1, 0, srcGreen)}}, Step{Frame: 0, Ticks: 5}, Step{Frame: 1, Ticks: 6})
	q.Pause(0)
	q.Pause(-3)
	q.Pause(42)
	if q.Ticks(0) != 5 || q.Ticks(1) != 48 || q.Layout.Ticks != 53 {
		t.Fatalf("durations %d, %d; loop of %d", q.Ticks(0), q.Ticks(1), q.Layout.Ticks)
	}
	_, ctl, _ := decodeAPNG(t, q.APNG())
	if ctl[0].num != 5 || ctl[1].num != 48 {
		t.Errorf("written durations: %d, %d", ctl[0].num, ctl[1].num)
	}
}

// Two neighbouring frames identical down to the pixel but coming from different steps: a
// one-pixel rectangle, never empty.
func TestAPNGUnchangedFrame(t *testing.T) {
	q := sequence(t, [][]Part{{part(0, 0, srcWhite)}, {part(0, 0, srcWhite)}}, Step{Frame: 0, Ticks: 5}, Step{Frame: 1, Ticks: 6})
	frames, ctl, _ := decodeAPNG(t, q.APNG())
	if len(frames) != 2 || ctl[1].rect != image.Rect(0, 0, 1, 1) {
		t.Fatalf("%d frames, rectangle %v", len(frames), ctl[1].rect)
	}
	if !bytes.Equal(frames[1].Pix, q.Frame(1).Pix) {
		t.Error("frame 1 altered")
	}
}

// A sequence of a single step, and the still frame: an ordinary PNG, without an animation chunk.
func TestStill(t *testing.T) {
	one := sequence(t, [][]Part{{part(0, 0, srcRGB)}}, Step{Frame: 0, Ticks: 9})
	many := sequence(t, [][]Part{{part(0, 0, srcRGB)}, {part(1, 0, srcRed)}}, Step{Frame: 0, Ticks: 9}, Step{Frame: 1, Ticks: 9})
	for name, tc := range map[string]struct {
		b    []byte
		want *image.NRGBA
	}{
		"single step": {one.APNG(), one.Frame(0)},
		"still image": {many.Still(), many.Frame(0)},
	} {
		types := chunkTypes(readChunks(t, tc.b))
		if len(types) != 3 || types[0] != "IHDR" || types[1] != "IDAT" || types[2] != "IEND" {
			t.Errorf("%s: chunks %v, want IHDR IDAT IEND", name, types)
		}
		img, err := png.Decode(bytes.NewReader(tc.b))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n, ok := img.(*image.NRGBA); !ok || n.Rect != tc.want.Rect || !bytes.Equal(n.Pix, tc.want.Pix) {
			t.Errorf("%s: image differs from the first step", name)
		}
	}
	// the still frame keeps the common box of the sequence
	if cfg, err := png.DecodeConfig(bytes.NewReader(many.Still())); err != nil || cfg.Width != many.Layout.W || cfg.Height != many.Layout.H {
		t.Errorf("still image: %d x %d, want %d x %d (%v)", cfg.Width, cfg.Height, many.Layout.W, many.Layout.H, err)
	}
}

func TestChanged(t *testing.T) {
	a, b := image.NewNRGBA(image.Rect(0, 0, 6, 5)), image.NewNRGBA(image.Rect(0, 0, 6, 5))
	if got := changed(a, b); got != image.Rect(0, 0, 1, 1) {
		t.Errorf("identical images: %v", got)
	}
	b.Pix[(1*6+2)*4+3] = 9 // (2, 1), alpha only
	b.Pix[(3*6+4)*4+0] = 9 // (4, 3)
	if got := changed(a, b); got != image.Rect(2, 1, 5, 4) {
		t.Errorf("two pixels changed: %v, want (2,1)-(5,4)", got)
	}
}
