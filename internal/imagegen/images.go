package imagegen

// Image work, in pure Go (no image library outside the standard one): the references sent to
// the provider (reduced, flattened), the candidates kept (PNG) and their thumbnails.

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // references and answers in JPEG
	"image/png"
)

// Limits of the images.
const (
	// RefSide is the longest side of a reference sent to the provider (the pilot's 1,024).
	RefSide = 1024
	// WholeSide is the longest side of a reference the server made for the generation (Given.Whole:
	// a style sheet of game sprites, whose pixels must stay sharp).
	WholeSide = 2048
	// ThumbSide is the longest side of a candidate's thumbnail.
	ThumbSide = 320
	// CutoutSide is the longest side of an image sent to a background removal: a candidate is
	// sent at full size up to it (a 4K answer is reduced; the game's artworks are about 1,300
	// pixels wide).
	CutoutSide = 4096
	// maxPixels bounds an image decoded (a reference, an answer): 64 megapixels.
	maxPixels = 64 << 20
)

// refBackground is the color the transparent parts of a reference are flattened on: the dark
// blue of the pilot (38, 40, 52), which no model mistook for part of the character.
var refBackground = color.NRGBA{38, 40, 52, 255}

// decode reads a PNG or a JPEG, after checking its size from its header (no decompression
// bomb).
func decode(data []byte) (image.Image, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", tr.Errorf("Not a PNG or JPEG image.")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, "", tr.Errorf("The image is too large (%d × %d pixels).", cfg.Width, cfg.Height)
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", tr.Errorf("The image is damaged: %v", err)
	}
	return img, format, nil
}

// toNRGBA returns img as an *image.NRGBA whose bounds start at 0, 0.
func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	if n, ok := img.(*image.NRGBA); ok && b.Min == (image.Point{}) {
		return n
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out
}

// fit returns the size of w × h reduced so that its longest side is at most side (never
// enlarged).
func fit(w, h, side int) (int, int) {
	if w <= side && h <= side {
		return w, h
	}
	if w >= h {
		nh := (h*side + w/2) / w
		return side, max(nh, 1)
	}
	nw := (w*side + h/2) / h
	return max(nw, 1), side
}

// span is the share of a source pixel in a destination pixel.
type span struct {
	i int
	w float32
}

// weights returns, for each of the dst pixels of a line, the source pixels it covers and their
// share (area averaging: each destination pixel is the mean of the source area it covers).
func weights(src, dst int) [][]span {
	out := make([][]span, dst)
	scale := float64(src) / float64(dst)
	for x := range dst {
		x0, x1 := float64(x)*scale, float64(x+1)*scale
		for i := int(x0); i < src && float64(i) < x1; i++ {
			lo, hi := max(x0, float64(i)), min(x1, float64(i+1))
			if hi > lo {
				out[x] = append(out[x], span{i, float32((hi - lo) / scale)})
			}
		}
	}
	return out
}

// resize returns src reduced to w × h by area averaging, in premultiplied alpha (the colors
// of transparent pixels do not bleed into the edges).
func resize(src *image.NRGBA, w, h int) *image.NRGBA {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	if sw == w && sh == h {
		return src
	}
	// Horizontal pass: sw × sh -> w × sh, premultiplied, in floats.
	hx := weights(sw, w)
	tmp := make([]float32, w*sh*4)
	for y := range sh {
		row := src.Pix[y*src.Stride:]
		for x, spans := range hx {
			var r, g, b, a float32
			for _, s := range spans {
				p := row[s.i*4 : s.i*4+4]
				pa := float32(p[3]) * s.w
				r += float32(p[0]) * pa
				g += float32(p[1]) * pa
				b += float32(p[2]) * pa
				a += pa
			}
			o := (y*w + x) * 4
			tmp[o], tmp[o+1], tmp[o+2], tmp[o+3] = r, g, b, a
		}
	}
	// Vertical pass: w × sh -> w × h, then back to straight alpha.
	vy := weights(sh, h)
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y, spans := range vy {
		for x := range w {
			var r, g, b, a float32
			for _, s := range spans {
				o := (s.i*w + x) * 4
				r += tmp[o] * s.w
				g += tmp[o+1] * s.w
				b += tmp[o+2] * s.w
				a += tmp[o+3] * s.w
			}
			p := out.Pix[y*out.Stride+x*4:]
			if a > 0 {
				p[0], p[1], p[2] = clamp8(r/a), clamp8(g/a), clamp8(b/a)
			}
			p[3] = clamp8(a)
		}
	}
	return out
}

func clamp8(v float32) uint8 {
	switch {
	case v <= 0:
		return 0
	case v >= 255:
		return 255
	}
	return uint8(v + 0.5)
}

// encodePNG writes img in PNG (the encoder drops the alpha channel of an opaque image).
func encodePNG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := enc.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// PrepareReference returns a reference ready to send: reduced to RefSide pixels at most,
// flattened on the dark background, in PNG.
func PrepareReference(data []byte) ([]byte, error) { return prepare(data, RefSide) }

// prepare is PrepareReference for a longest side of side pixels.
func prepare(data []byte, side int) ([]byte, error) {
	img, _, err := decode(data)
	if err != nil {
		return nil, err
	}
	src := toNRGBA(img)
	w, h := fit(src.Rect.Dx(), src.Rect.Dy(), side)
	small := resize(src, w, h)
	flat := image.NewRGBA(small.Rect)
	draw.Draw(flat, flat.Rect, image.NewUniform(refBackground), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Rect, small, image.Point{}, draw.Over)
	return encodePNG(flat)
}

// Candidate is an image of an answer, ready to keep: the PNG, its thumbnail, its size, and
// whether it has a transparent background (Transparent).
type Candidate struct {
	PNG, Thumb    []byte
	Width, Height int
	Transparent   bool
}

// Transparency thresholds: a pixel is transparent under alphaClear; an image "has a transparent
// background" when at least transparentShare of its pixels are (an opaque answer has none; a
// cut-out character on its canvas, a third to a half).
const (
	alphaClear       = 16
	transparentShare = 0.01
)

// hasTransparency reports whether img has a meaningful transparent part.
func hasTransparency(img *image.NRGBA) bool {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w == 0 || h == 0 {
		return false
	}
	clear := 0
	for y := range h {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for i := 3; i < len(row); i += 4 {
			if row[i] < alphaClear {
				clear++
			}
		}
	}
	return float64(clear) >= transparentShare*float64(w*h)
}

// HasTransparency reports whether an image (PNG or JPEG) has a transparent background (at least
// 1 % of its pixels transparent).
func HasTransparency(data []byte) (bool, error) {
	img, _, err := decode(data)
	if err != nil {
		return false, err
	}
	return hasTransparency(toNRGBA(img)), nil
}

// prepareCutoutInput returns the image a background removal is sent: the candidate as is (PNG,
// full size) up to CutoutSide pixels, otherwise reduced to it.
func prepareCutoutInput(data []byte) ([]byte, error) {
	img, format, err := decode(data)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := fit(b.Dx(), b.Dy(), CutoutSide)
	if format == "png" && w == b.Dx() && h == b.Dy() {
		return data, nil
	}
	return encodePNG(resize(toNRGBA(img), w, h))
}

// prepareCandidate checks an image returned by a provider and returns it in PNG (a PNG is
// kept byte for byte; a JPEG is converted), with its thumbnail.
func prepareCandidate(data []byte) (Candidate, error) {
	img, format, err := decode(data)
	if err != nil {
		return Candidate{}, err
	}
	out := Candidate{PNG: data, Width: img.Bounds().Dx(), Height: img.Bounds().Dy()}
	if format != "png" {
		if out.PNG, err = encodePNG(img); err != nil {
			return Candidate{}, err
		}
	}
	src := toNRGBA(img)
	out.Transparent = hasTransparency(src)
	w, h := fit(out.Width, out.Height, ThumbSide)
	if out.Thumb, err = encodePNG(resize(src, w, h)); err != nil {
		return Candidate{}, err
	}
	return out, nil
}
