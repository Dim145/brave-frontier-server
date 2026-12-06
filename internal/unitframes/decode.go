package unitframes

// Reading the sources: a GIF, an APNG, a series of PNGs, an Aseprite export (sprite sheet and
// JSON). Each frame is composed on the canvas of its animation (GIFs and APNGs only give what
// changes), then trimmed straight away: all the canvases are never kept.

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
)

var (
	pngMagic = []byte("\x89PNG\r\n\x1a\n")
	gifMagic = [][]byte{[]byte("GIF87a"), []byte("GIF89a")}
)

// isGIF, isPNG: the file signature.
func isGIF(b []byte) bool {
	return bytes.HasPrefix(b, gifMagic[0]) || bytes.HasPrefix(b, gifMagic[1])
}

func isPNG(b []byte) bool { return bytes.HasPrefix(b, pngMagic) }

// isJSON: an Aseprite export (its name, or a JSON object).
func isJSON(f File) bool {
	if strings.EqualFold(path.Ext(f.Name), ".json") {
		return true
	}
	t := bytes.TrimLeft(f.Data, " \t\r\n\xef\xbb\xbf")
	return len(t) > 0 && t[0] == '{'
}

// Decode reads the files of an animation: a GIF, an APNG, one still PNG or several (a series,
// in the order of their names), or an Aseprite export (the JSON and its sprite sheet). The
// durations come from the file; those of a series of PNGs are zero (to be given).
func Decode(files []File) (*Source, error) {
	if len(files) == 0 {
		return nil, tr.Errorf("no file")
	}
	var jsons, pngs, other []File
	for _, f := range files {
		switch {
		case len(f.Data) == 0:
			return nil, tr.Errorf("\"%s\" is empty", f.Name)
		case isPNG(f.Data):
			pngs = append(pngs, f)
		case isJSON(f):
			jsons = append(jsons, f)
		default:
			other = append(other, f)
		}
	}
	switch {
	case len(jsons) > 0:
		if len(jsons) > 1 {
			return nil, tr.Errorf("two JSON files: a single Aseprite export per animation")
		}
		if len(other) > 0 {
			return nil, tr.Errorf("\"%s\" does not belong to an Aseprite export (the JSON and its PNG sprite sheet)", other[0].Name)
		}
		ex, err := decodeAseprite(jsons[0], pngs)
		if err != nil {
			return nil, err
		}
		return &Source{Format: FormatAseprite, Export: ex}, nil
	case len(files) == 1 && isGIF(files[0].Data):
		c, err := decodeGIF(files[0].Data)
		if err != nil {
			return nil, err
		}
		return &Source{Format: FormatGIF, Clip: c}, nil
	case len(other) > 0:
		if isGIF(other[0].Data) {
			return nil, tr.Errorf("a single GIF per animation (it already carries its frames)")
		}
		return nil, tr.Errorf("\"%s\": unknown format. Accepted: a GIF, an APNG, PNGs, or an Aseprite export (JSON and PNG sprite sheet)", other[0].Name)
	case len(pngs) == 1:
		c, animated, err := decodeAPNG(pngs[0].Data)
		if err != nil {
			return nil, tr.Errorf("\"%s\": %v", pngs[0].Name, err)
		}
		if animated {
			return &Source{Format: FormatAPNG, Clip: c}, nil
		}
		return &Source{Format: FormatPNG, Clip: c}, nil
	}
	c, err := decodeSuite(pngs)
	if err != nil {
		return nil, err
	}
	return &Source{Format: FormatPNG, Clip: c}, nil
}

// ---- trimming and compositing ----

// trimmed returns the visible part of img (non-zero alpha) within the rectangle r, copied, the
// transparent pixels set to zero; nil: nothing visible.
func trimmed(img *image.NRGBA, r image.Rectangle) (*image.NRGBA, image.Point) {
	r = r.Intersect(img.Rect)
	minX, minY, maxX, maxY := r.Max.X, r.Max.Y, r.Min.X-1, r.Min.Y-1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := img.Pix[img.PixOffset(r.Min.X, y):]
		for x := r.Min.X; x < r.Max.X; x++ {
			if row[(x-r.Min.X)*4+3] != 0 {
				minX, maxX = min(minX, x), max(maxX, x)
				minY, maxY = min(minY, y), max(maxY, y)
			}
		}
	}
	if maxX < minX {
		return nil, image.Point{}
	}
	b := image.Rect(minX, minY, maxX+1, maxY+1)
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		src := img.Pix[img.PixOffset(b.Min.X, b.Min.Y+y):][:b.Dx()*4]
		dst := out.Pix[y*out.Stride:][:b.Dx()*4]
		copy(dst, src)
		for i := 0; i < len(dst); i += 4 {
			if dst[i+3] == 0 {
				dst[i], dst[i+1], dst[i+2] = 0, 0, 0
			}
		}
	}
	return out, b.Min.Sub(img.Rect.Min)
}

// toNRGBA returns img in 8-bit straight colours, its corner at (0, 0).
func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	if n, ok := img.(*image.NRGBA); ok && b.Min == (image.Point{}) {
		return n
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Rect, img, b.Min, draw.Src)
	return out
}

// over places src (straight colours) on dst at (at), on top (alpha); source: replaces.
func over(dst, src *image.NRGBA, at image.Point, source bool) {
	r := src.Rect.Add(at).Intersect(dst.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			s := src.Pix[src.PixOffset(x-at.X, y-at.Y):][:4]
			d := dst.Pix[dst.PixOffset(x, y):][:4]
			sa := uint32(s[3])
			switch {
			case source || sa == 255:
				copy(d, s)
			case sa == 0:
			default:
				da := uint32(d[3]) * (255 - sa) / 255
				oa := sa + da
				for c := 0; c < 3; c++ {
					d[c] = uint8((uint32(s[c])*sa + uint32(d[c])*da + oa/2) / oa)
				}
				d[3] = uint8(oa)
			}
		}
	}
}

// clearRect makes r transparent.
func clearRect(img *image.NRGBA, r image.Rectangle) {
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		clear(img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4])
	}
}

// grab returns a copy of the rectangle r of img (to restore it).
func grab(img *image.NRGBA, r image.Rectangle) *image.NRGBA {
	r = r.Intersect(img.Rect)
	out := image.NewNRGBA(r)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		copy(out.Pix[out.PixOffset(r.Min.X, y):][:r.Dx()*4], img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4])
	}
	return out
}

// restore puts the copy saved (grab) back in place.
func restore(img, saved *image.NRGBA) {
	r := saved.Rect
	for y := r.Min.Y; y < r.Max.Y; y++ {
		copy(img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4], saved.Pix[saved.PixOffset(r.Min.X, y):][:r.Dx()*4])
	}
}

// keeper holds the frames of an animation, trimmed as they are read, under the pixel bound.
type keeper struct {
	clip   *Clip
	pixels int
}

func (k *keeper) add(canvas *image.NRGBA, ticks int) error {
	if len(k.clip.Frames) >= MaxImages {
		return tr.Errorf("more than %d frames in an animation", MaxImages)
	}
	img, at := trimmed(canvas, canvas.Rect)
	if img != nil {
		k.pixels += img.Rect.Dx() * img.Rect.Dy()
		if k.pixels > MaxPixels {
			return tr.Errorf("the trimmed frames exceed %d megapixels: reduce them or cut the animation", MaxPixels>>20)
		}
	}
	k.clip.Frames = append(k.clip.Frames, Frame{Img: img, At: at, Ticks: ticks})
	return nil
}

// canvasOK reports whether a w × h canvas is readable.
func canvasOK(w, h int) error {
	if w < 1 || h < 1 {
		return tr.Errorf("frames of %d × %d pixels", w, h)
	}
	if w > MaxCanvas || h > MaxCanvas {
		return tr.Errorf("frames of %d × %d pixels: %d per side at most", w, h, MaxCanvas)
	}
	return nil
}

// ---- GIF ----

// gifTicks converts a GIF delay (hundredths of a second) into sixtieths; 0 or 1: 0.1 s, like
// browsers.
func gifTicks(delay int) int {
	if delay <= 1 {
		return DefaultTicks
	}
	return max(1, int(math.Round(float64(delay)*TicksPerSecond/100)))
}

// gifScan returns the number of frames of a GIF and the sum of their areas, read from the
// blocks without decompressing (the bound before gif.DecodeAll, which keeps all the frames).
func gifScan(b []byte) (frames, area int, err error) {
	bad := tr.Errorf("truncated GIF")
	if len(b) < 13 {
		return 0, 0, bad
	}
	i := 13
	if b[10]&0x80 != 0 {
		i += 3 << (int(b[10]&7) + 1)
	}
	sub := func() error { // a series of sub-blocks
		for {
			if i >= len(b) {
				return bad
			}
			n := int(b[i])
			i += 1 + n
			if n == 0 {
				return nil
			}
		}
	}
	for i < len(b) {
		switch b[i] {
		case 0x3b:
			return frames, area, nil
		case 0x21:
			i += 2
			if err := sub(); err != nil {
				return 0, 0, err
			}
		case 0x2c:
			if i+10 > len(b) {
				return 0, 0, bad
			}
			w, h := int(binary.LittleEndian.Uint16(b[i+5:])), int(binary.LittleEndian.Uint16(b[i+7:]))
			flags := b[i+9]
			i += 10
			if flags&0x80 != 0 {
				i += 3 << (int(flags&7) + 1)
			}
			i++ // LZW code size
			if err := sub(); err != nil {
				return 0, 0, err
			}
			frames++
			area += w * h
		default:
			return 0, 0, tr.Errorf("GIF: unknown block 0x%02x", b[i])
		}
	}
	return frames, area, nil
}

func decodeGIF(data []byte) (*Clip, error) {
	n, area, err := gifScan(data)
	if err != nil {
		return nil, err
	}
	if n > MaxImages {
		return nil, tr.Errorf("the GIF has %d frames; %d at most per animation", n, MaxImages)
	}
	if area > 4*MaxPixels {
		return nil, tr.Errorf("the GIF is too large: %d megapixels in all", area>>20)
	}
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, tr.Errorf("the GIF cannot be read: %v", err)
	}
	w, h := g.Config.Width, g.Config.Height
	if w == 0 || h == 0 {
		for _, pm := range g.Image {
			w, h = max(w, pm.Rect.Max.X), max(h, pm.Rect.Max.Y)
		}
	}
	if err := canvasOK(w, h); err != nil {
		return nil, err
	}
	clip := &Clip{W: w, H: h}
	k := keeper{clip: clip}
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i, pm := range g.Image {
		var disposal byte
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}
		var saved *image.NRGBA
		if disposal == gif.DisposalPrevious {
			saved = grab(canvas, pm.Rect)
		}
		pal := make([]color.NRGBA, len(pm.Palette))
		for j, c := range pm.Palette {
			pal[j] = color.NRGBAModel.Convert(c).(color.NRGBA)
		}
		r := pm.Rect.Intersect(canvas.Rect)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				idx := int(pm.Pix[pm.PixOffset(x, y)])
				if idx >= len(pal) || pal[idx].A == 0 {
					continue // the transparent index shows the previous frame through
				}
				c, d := pal[idx], canvas.Pix[canvas.PixOffset(x, y):][:4]
				d[0], d[1], d[2], d[3] = c.R, c.G, c.B, c.A
			}
		}
		delay := 0
		if i < len(g.Delay) {
			delay = g.Delay[i]
		}
		if err := k.add(canvas, gifTicks(delay)); err != nil {
			return nil, err
		}
		switch disposal {
		case gif.DisposalBackground:
			clearRect(canvas, pm.Rect)
		case gif.DisposalPrevious:
			restore(canvas, saved)
		}
	}
	if len(clip.Frames) == 0 {
		return nil, tr.Errorf("the GIF has no frame")
	}
	return clip, nil
}

// ---- APNG ----

// chunk is a PNG chunk.
type chunk struct {
	typ  string
	data []byte
}

// pngChunks returns the chunks of a PNG (signature and CRC checked).
func pngChunks(b []byte) ([]chunk, error) {
	if !isPNG(b) {
		return nil, tr.Errorf("this is not a PNG")
	}
	var out []chunk
	i := len(pngMagic)
	for i+8 <= len(b) {
		n := int(binary.BigEndian.Uint32(b[i:]))
		if n < 0 || i+12+n > len(b) {
			return nil, tr.Errorf("truncated PNG")
		}
		typ := string(b[i+4 : i+8])
		data := b[i+8 : i+8+n]
		if crc32.ChecksumIEEE(b[i+4:i+8+n]) != binary.BigEndian.Uint32(b[i+8+n:]) {
			return nil, tr.Errorf("damaged PNG (%s chunk)", typ)
		}
		out = append(out, chunk{typ, data})
		i += 12 + n
		if typ == "IEND" {
			return out, nil
		}
	}
	return nil, tr.Errorf("truncated PNG (no IEND)")
}

// apngFrame is a frame of an APNG (fcTL) and its compressed data.
type apngFrame struct {
	w, h, x, y     int
	num, den       int
	dispose, blend byte
	data           [][]byte
}

// apngTicks converts the duration num/den seconds into sixtieths (den 0: hundredths).
func apngTicks(num, den int) int {
	if den == 0 {
		den = 100
	}
	return max(1, int(math.Round(float64(num)*TicksPerSecond/float64(den))))
}

// writeChunk writes a PNG chunk (length, type, data, CRC).
func writeChunk(buf *bytes.Buffer, typ string, data []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(data)))
	buf.Write(n[:])
	start := buf.Len()
	buf.WriteString(typ)
	buf.Write(data)
	binary.BigEndian.PutUint32(n[:], crc32.ChecksumIEEE(buf.Bytes()[start:]))
	buf.Write(n[:])
}

// decodeAPNG reads an animated PNG (true) or a still one (false: one frame, without duration).
func decodeAPNG(data []byte) (*Clip, bool, error) {
	chunks, err := pngChunks(data)
	if err != nil {
		return nil, false, err
	}
	if len(chunks) == 0 || chunks[0].typ != "IHDR" || len(chunks[0].data) != 13 {
		return nil, false, tr.Errorf("PNG without a header")
	}
	ihdr := chunks[0].data
	w, h := int(binary.BigEndian.Uint32(ihdr[0:])), int(binary.BigEndian.Uint32(ihdr[4:]))
	if err := canvasOK(w, h); err != nil {
		return nil, false, err
	}
	var shared []chunk // PLTE, tRNS: what is needed to decode each frame
	var frames []*apngFrame
	var cur *apngFrame
	animated, seenIDAT := false, false
	declared := 0
	for _, c := range chunks[1:] {
		switch c.typ {
		case "acTL":
			if len(c.data) != 8 {
				return nil, false, tr.Errorf("APNG: damaged acTL chunk")
			}
			animated = true
			declared = int(binary.BigEndian.Uint32(c.data))
			if declared > MaxImages {
				return nil, false, tr.Errorf("the APNG has %d frames; %d at most per animation", declared, MaxImages)
			}
		case "PLTE", "tRNS":
			if !seenIDAT {
				shared = append(shared, c)
			}
		case "fcTL":
			if len(c.data) != 26 {
				return nil, false, tr.Errorf("APNG: damaged fcTL chunk")
			}
			d := c.data
			cur = &apngFrame{w: int(binary.BigEndian.Uint32(d[4:])), h: int(binary.BigEndian.Uint32(d[8:])),
				x: int(binary.BigEndian.Uint32(d[12:])), y: int(binary.BigEndian.Uint32(d[16:])),
				num: int(binary.BigEndian.Uint16(d[20:])), den: int(binary.BigEndian.Uint16(d[22:])), dispose: d[24], blend: d[25]}
			if cur.w < 1 || cur.h < 1 || cur.x+cur.w > w || cur.y+cur.h > h || cur.x < 0 || cur.y < 0 {
				return nil, false, tr.Errorf("APNG: a frame overflows the canvas")
			}
			if len(frames) >= MaxImages {
				return nil, false, tr.Errorf("the APNG has more than %d frames; %d at most per animation", MaxImages, MaxImages)
			}
			frames = append(frames, cur)
		case "IDAT":
			seenIDAT = true
			if cur != nil && len(frames) == 1 {
				cur.data = append(cur.data, c.data) // fcTL before IDAT: the default image opens the animation
			}
		case "fdAT":
			if cur == nil || len(c.data) < 4 {
				return nil, false, tr.Errorf("APNG: fdAT chunk without fcTL")
			}
			cur.data = append(cur.data, c.data[4:])
		}
	}
	if !animated || declared <= 1 && len(frames) <= 1 {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, false, tr.Errorf("the PNG cannot be decoded: %v", err)
		}
		clip := &Clip{W: w, H: h}
		k := keeper{clip: clip}
		if err := k.add(toNRGBA(img), 0); err != nil {
			return nil, false, err
		}
		return clip, false, nil
	}
	clip := &Clip{W: w, H: h}
	k := keeper{clip: clip}
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	for i, fr := range frames {
		if len(fr.data) == 0 {
			continue // a frame without data (the default image outside the animation, read separately)
		}
		buf.Reset()
		buf.Write(pngMagic)
		hd := slices.Clone(ihdr)
		binary.BigEndian.PutUint32(hd[0:], uint32(fr.w))
		binary.BigEndian.PutUint32(hd[4:], uint32(fr.h))
		writeChunk(&buf, "IHDR", hd)
		for _, c := range shared {
			writeChunk(&buf, c.typ, c.data)
		}
		writeChunk(&buf, "IDAT", bytes.Join(fr.data, nil))
		writeChunk(&buf, "IEND", nil)
		img, err := png.Decode(&buf)
		if err != nil {
			return nil, false, tr.Errorf("frame %d of the APNG cannot be decoded: %v", i+1, err)
		}
		r := image.Rect(fr.x, fr.y, fr.x+fr.w, fr.y+fr.h)
		dispose := fr.dispose
		if i == 0 && dispose == 2 {
			dispose = 1 // "previous" for the first frame: the background
		}
		var saved *image.NRGBA
		if dispose == 2 {
			saved = grab(canvas, r)
		}
		over(canvas, toNRGBA(img), r.Min, fr.blend == 0)
		if err := k.add(canvas, apngTicks(fr.num, fr.den)); err != nil {
			return nil, false, err
		}
		switch dispose {
		case 1:
			clearRect(canvas, r)
		case 2:
			restore(canvas, saved)
		}
	}
	if len(clip.Frames) == 0 {
		return nil, false, tr.Errorf("the APNG has no frame")
	}
	return clip, true, nil
}

// ---- series of PNGs ----

// naturalLess is the order of names, numbers counted as numbers (image2 before image10).
func naturalLess(a, b string) int {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		da, db := digits(a), digits(b)
		if da > 0 && db > 0 {
			na, _ := strconv.ParseUint(strings.TrimLeft(a[:da], "0")+"0", 10, 64)
			nb, _ := strconv.ParseUint(strings.TrimLeft(b[:db], "0")+"0", 10, 64)
			if na != nb {
				return cmp.Compare(na, nb)
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

func digits(s string) int {
	n := 0
	for n < len(s) && n < 18 && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

func decodeSuite(files []File) (*Clip, error) {
	if len(files) > MaxImages {
		return nil, tr.Errorf("%d PNGs; %d at most per animation", len(files), MaxImages)
	}
	files = slices.Clone(files)
	slices.SortStableFunc(files, func(a, b File) int { return naturalLess(a.Name, b.Name) })
	var clip *Clip
	var k keeper
	for _, f := range files {
		c, animated, err := decodeAPNG(f.Data)
		if err != nil {
			return nil, tr.Errorf("\"%s\": %v", f.Name, err)
		}
		if animated {
			return nil, tr.Errorf("\"%s\" is an animated PNG: send it alone, or still PNGs", f.Name)
		}
		if clip == nil {
			clip = &Clip{W: c.W, H: c.H}
			k = keeper{clip: clip}
		} else if c.W != clip.W || c.H != clip.H {
			return nil, tr.Errorf("\"%s\" is %d × %d pixels, the frames before it %d × %d: all the frames of a series have the same size",
				f.Name, c.W, c.H, clip.W, clip.H)
		}
		fr := c.Frames[0]
		if len(clip.Frames) >= MaxImages {
			return nil, tr.Errorf("more than %d frames in an animation", MaxImages)
		}
		if fr.Img != nil {
			k.pixels += fr.Img.Rect.Dx() * fr.Img.Rect.Dy()
			if k.pixels > MaxPixels {
				return nil, tr.Errorf("the trimmed frames exceed %d megapixels: reduce them or cut the animation", MaxPixels>>20)
			}
		}
		clip.Frames = append(clip.Frames, fr)
	}
	return clip, nil
}

// ---- Aseprite export ----

// aseRect is a rectangle of the Aseprite JSON.
type aseRect struct{ X, Y, W, H int }

type aseFrame struct {
	Filename         string  `json:"filename"`
	Frame            aseRect `json:"frame"`
	Rotated          bool    `json:"rotated"`
	SpriteSourceSize aseRect `json:"spriteSourceSize"`
	SourceSize       struct {
		W, H int
	} `json:"sourceSize"`
	Duration *int `json:"duration"`
}

type aseMeta struct {
	Image     string `json:"image"`
	FrameTags []struct {
		Name      string `json:"name"`
		From      int    `json:"from"`
		To        int    `json:"to"`
		Direction string `json:"direction"`
	} `json:"frameTags"`
}

// aseFrames returns the frames of the JSON, in their order: an array, or an object (one key per
// frame, in file order).
func aseFrames(raw json.RawMessage) ([]aseFrame, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		var out []aseFrame
		err := json.Unmarshal(raw, &out)
		return out, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, tr.Errorf("\"frames\" is neither an array nor an object")
	}
	var out []aseFrame
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var f aseFrame
		if err := dec.Decode(&f); err != nil {
			return nil, err
		}
		if f.Filename == "" {
			f.Filename, _ = key.(string)
		}
		out = append(out, f)
	}
	return out, nil
}

func decodeAseprite(js File, pngs []File) (*Export, error) {
	var doc struct {
		Frames json.RawMessage `json:"frames"`
		Meta   aseMeta         `json:"meta"`
	}
	if err := json.Unmarshal(js.Data, &doc); err != nil {
		return nil, tr.Errorf("\"%s\" cannot be read: %v", js.Name, err)
	}
	if len(doc.Frames) == 0 {
		return nil, tr.Errorf("\"%s\" is not an Aseprite export (no \"frames\")", js.Name)
	}
	frames, err := aseFrames(doc.Frames)
	if err != nil {
		return nil, tr.Errorf("\"%s\": %v", js.Name, err)
	}
	if len(frames) == 0 {
		return nil, tr.Errorf("\"%s\" has no frame", js.Name)
	}
	if len(frames) > MaxExportImages {
		return nil, tr.Errorf("\"%s\" has %d frames; %d at most", js.Name, len(frames), MaxExportImages)
	}
	// The sprite sheet: the one meta.image names, otherwise the only PNG sent.
	var sheetFile *File
	want := path.Base(strings.ReplaceAll(doc.Meta.Image, `\`, "/"))
	for i := range pngs {
		if want != "" && strings.EqualFold(path.Base(pngs[i].Name), want) {
			sheetFile = &pngs[i]
		}
	}
	if sheetFile == nil && len(pngs) == 1 {
		sheetFile = &pngs[0]
	}
	if sheetFile == nil {
		if len(pngs) == 0 {
			return nil, tr.Errorf("the sprite sheet of the Aseprite export is missing (%s): send it with the JSON", orMsg(want, tr.N("a PNG")))
		}
		return nil, tr.Errorf("several PNGs with the JSON, none named %s (meta.image)", orMsg(want, tr.N("like the sprite sheet")))
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(sheetFile.Data))
	if err != nil {
		return nil, tr.Errorf("the sprite sheet \"%s\" cannot be read: %v", sheetFile.Name, err)
	}
	if cfg.Width > MaxExportSheet || cfg.Height > MaxExportSheet || cfg.Width*cfg.Height > 4*MaxPixels {
		return nil, tr.Errorf("the sprite sheet \"%s\" is %d × %d pixels; %d per side at most", sheetFile.Name, cfg.Width, cfg.Height, MaxExportSheet)
	}
	simg, err := png.Decode(bytes.NewReader(sheetFile.Data))
	if err != nil {
		return nil, tr.Errorf("the sprite sheet \"%s\" cannot be decoded: %v", sheetFile.Name, err)
	}
	sheet := toNRGBA(simg)
	ex := &Export{}
	pixels, cut := 0, 0
	for i, f := range frames {
		w, h := f.SourceSize.W, f.SourceSize.H
		if w == 0 || h == 0 {
			w, h = f.Frame.W, f.Frame.H
		}
		if err := canvasOK(w, h); err != nil {
			return nil, tr.Errorf("frame %d of the export: %v", i+1, err)
		}
		if i == 0 {
			ex.W, ex.H = w, h
		} else if w != ex.W || h != ex.H {
			return nil, tr.Errorf("the frames of the export do not all have the same size (%d × %d, then %d × %d)", ex.W, ex.H, w, h)
		}
		// In the sprite sheet: the rectangle of the frame, laid down by a quarter turn
		// (clockwise) if "rotated" (the TexturePacker convention; Aseprite never lays down).
		sw, sh := f.Frame.W, f.Frame.H
		if f.Rotated {
			sw, sh = sh, sw
		}
		r := image.Rect(f.Frame.X, f.Frame.Y, f.Frame.X+sw, f.Frame.Y+sh)
		if sw < 0 || sh < 0 || !r.In(sheet.Rect) {
			return nil, tr.Errorf("frame %d of the export: its rectangle goes outside the sprite sheet", i+1)
		}
		// Each rectangle is copied and scanned: it is bounded by its frame's size, and all of
		// them by the sprite sheet's bound (the trimmed bound above misses transparent frames).
		if f.Frame.W > w || f.Frame.H > h {
			return nil, tr.Errorf("frame %d of the export: its rectangle (%d × %d) is larger than the frame (%d × %d)", i+1, f.Frame.W, f.Frame.H, w, h)
		}
		if cut += sw * sh; cut > 4*MaxPixels {
			return nil, tr.Errorf("the frames of the export cut more than %d megapixels out of the sprite sheet", 4*MaxPixels>>20)
		}
		piece := grab(sheet, r)
		piece.Rect = piece.Rect.Sub(r.Min)
		if f.Rotated {
			piece = turnBack(piece)
		}
		at := image.Pt(f.SpriteSourceSize.X, f.SpriteSourceSize.Y)
		img, off := trimmed(piece, piece.Rect)
		ticks := DefaultTicks
		if f.Duration != nil {
			ticks = max(1, int(math.Round(float64(*f.Duration)*TicksPerSecond/1000)))
		}
		fr := Frame{Ticks: ticks}
		if img != nil {
			fr.Img, fr.At = img, at.Add(off)
			pixels += img.Rect.Dx() * img.Rect.Dy()
			if pixels > MaxPixels {
				return nil, tr.Errorf("the trimmed frames of the export exceed %d megapixels", MaxPixels>>20)
			}
		}
		ex.Frames = append(ex.Frames, fr)
	}
	for _, t := range doc.Meta.FrameTags {
		if t.From < 0 || t.To < t.From || t.To >= len(frames) {
			return nil, tr.Errorf("the tag \"%s\" names missing frames (%d to %d)", t.Name, t.From, t.To)
		}
		ex.Tags = append(ex.Tags, Tag{Name: t.Name, From: t.From, To: t.To, Direction: t.Direction})
	}
	return ex, nil
}

// turnBack turns an image laid down by a quarter turn (clockwise) back upright.
func turnBack(img *image.NRGBA) *image.NRGBA {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// The pixel (x, y) of the laid-down image is the pixel (y, w-1-x) of the upright
			// image.
			copy(out.Pix[out.PixOffset(y, w-1-x):][:4], img.Pix[img.PixOffset(x, y):][:4])
		}
	}
	return out
}
