package unitanim

// APNG encoder (animated PNG, https://wiki.mozilla.org/APNG_Specification): 8-bit RGBA,
// played in a loop. The standard library only writes still PNGs; the chunks are therefore
// written here, the compression staying that of compress/zlib.
//
//	IHDR, acTL (number of frames, endless loop),
//	fcTL + IDAT            the first frame, over the whole box,
//	(fcTL + fdAT) ...      the following ones: only the rectangle that changes, which replaces
//	                       what it covers (dispose NONE, blend SOURCE),
//	IEND
//
// The fcTL and fdAT chunks carry a shared sequence number, starting at 0. A reader that does
// not know APNG shows the first frame.

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
)

const pngSignature = "\x89PNG\r\n\x1a\n"

// level is the compress/zlib level. Measured on real units: level 9 gains 2 to 7 % for 3 to
// 5 times more time; the default level is kept.
const level = zlib.DefaultCompression

type encoder struct {
	out    []byte
	w, h   int
	frames int    // announced frames
	n      int    // written frames
	seq    uint32 // sequence number of the fcTL and fdAT chunks
	zw     *zlib.Writer
	buf    bytes.Buffer
}

// newEncoder starts a w x h PNG; frames > 1: animated.
func newEncoder(w, h, frames int) *encoder {
	e := &encoder{w: w, h: h, frames: frames}
	e.zw, _ = zlib.NewWriterLevel(&e.buf, level)
	e.out = append(e.out, pngSignature...)
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 8, 6 // 8 bits per channel, colours and alpha
	e.chunk("IHDR", ihdr[:])
	if frames > 1 {
		var actl [8]byte
		binary.BigEndian.PutUint32(actl[0:], uint32(frames))
		// num_plays = 0: looped
		e.chunk("acTL", actl[:])
	}
	return e
}

// chunk writes a chunk: length, type, data, CRC of the type and the data.
func (e *encoder) chunk(typ string, data ...[]byte) {
	n := 0
	for _, d := range data {
		n += len(d)
	}
	e.out = binary.BigEndian.AppendUint32(e.out, uint32(n))
	start := len(e.out)
	e.out = append(e.out, typ...)
	for _, d := range data {
		e.out = append(e.out, d...)
	}
	e.out = binary.BigEndian.AppendUint32(e.out, crc32.ChecksumIEEE(e.out[start:]))
}

// frame adds the frame cur, shown for ticks sixtieths of a second. prev: the previous frame
// (nil for the first one), of which only the difference is written.
func (e *encoder) frame(cur, prev *image.NRGBA, ticks int) {
	r := image.Rect(0, 0, e.w, e.h)
	if e.n > 0 {
		r = changed(cur, prev)
	}
	if e.frames > 1 {
		var fctl [26]byte
		binary.BigEndian.PutUint32(fctl[0:], e.seq)
		binary.BigEndian.PutUint32(fctl[4:], uint32(r.Dx()))
		binary.BigEndian.PutUint32(fctl[8:], uint32(r.Dy()))
		binary.BigEndian.PutUint32(fctl[12:], uint32(r.Min.X))
		binary.BigEndian.PutUint32(fctl[16:], uint32(r.Min.Y))
		binary.BigEndian.PutUint16(fctl[20:], uint16(min(max(ticks, 1), 0xffff)))
		binary.BigEndian.PutUint16(fctl[22:], TicksPerSecond)
		// dispose_op = 0 (NONE), blend_op = 0 (SOURCE)
		e.seq++
		e.chunk("fcTL", fctl[:])
	}
	data := e.deflate(cur, r)
	if e.n == 0 {
		e.chunk("IDAT", data)
	} else {
		var seq [4]byte
		binary.BigEndian.PutUint32(seq[:], e.seq)
		e.seq++
		e.chunk("fdAT", seq[:], data)
	}
	e.n++
}

// finish completes the file.
func (e *encoder) finish() []byte {
	e.chunk("IEND")
	return e.out
}

// changed returns the smallest rectangle outside which cur and prev are identical (one pixel
// if nothing changes: a frame cannot be empty).
func changed(cur, prev *image.NRGBA) image.Rectangle {
	b := cur.Bounds()
	w, h := b.Dx(), b.Dy()
	row := func(y int) (lo, hi int) {
		c, p := cur.Pix[y*cur.Stride:][:w*4], prev.Pix[y*prev.Stride:][:w*4]
		if bytes.Equal(c, p) {
			return -1, -1
		}
		lo, hi = 0, w-1
		for !differs(c, p, lo) {
			lo++
		}
		for !differs(c, p, hi) {
			hi--
		}
		return lo, hi
	}
	r := image.Rectangle{Min: image.Pt(w, h)}
	for y := 0; y < h; y++ {
		lo, hi := row(y)
		if lo < 0 {
			continue
		}
		if r.Min.Y == h {
			r.Min.Y = y
		}
		r.Max.Y = y + 1
		r.Min.X, r.Max.X = min(r.Min.X, lo), max(r.Max.X, hi+1)
	}
	if r.Min.Y == h {
		return image.Rect(0, 0, 1, 1)
	}
	return r
}

func differs(a, b []byte, x int) bool {
	return a[x*4] != b[x*4] || a[x*4+1] != b[x*4+1] || a[x*4+2] != b[x*4+2] || a[x*4+3] != b[x*4+3]
}

// deflate compresses the rectangle r of img into PNG rows: a filter byte (0, none), then the
// pixels. Sprites have few colours and large flat areas: on real units, raw rows compress 25 to
// 50 % better than filtered ones (Sub, Up, Average, Paeth chosen row by row), as for a
// palette PNG.
func (e *encoder) deflate(img *image.NRGBA, r image.Rectangle) []byte {
	e.buf.Reset()
	e.zw.Reset(&e.buf)
	none := []byte{0}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		_, _ = e.zw.Write(none)
		_, _ = e.zw.Write(img.Pix[y*img.Stride+r.Min.X*4:][:r.Dx()*4])
	}
	_ = e.zw.Close()
	return e.buf.Bytes()
}
