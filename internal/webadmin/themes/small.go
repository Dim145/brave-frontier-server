package themes

// Reduced screens. A page shows up to a dozen screens at a fifth of their size, and a title
// screen of the game weighs up to 1 MB: loaded whole, the frames stay empty for seconds on an
// ordinary line. With ?small=1 the server sends half the width, as a JPEG (about 40 KB), kept in
// memory and rebuilt when the file changes.

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
)

const (
	smallWidth = screenW / 2
	// maxSmall is the number of copies kept (a page has at most a dozen); maxSmallPixels bounds
	// what is decoded.
	maxSmall       = 64
	maxSmallPixels = 4 << 20
)

type smallCopies struct {
	mu   sync.Mutex
	kept map[[sha256.Size]byte][]byte
}

var small = smallCopies{kept: map[[sha256.Size]byte][]byte{}}

// of returns the reduced copy of a picture; nil: it is served as it is (small already, or not
// readable).
func (s *smallCopies) of(data []byte) []byte {
	key := sha256.Sum256(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if out, ok := s.kept[key]; ok {
		return out
	}
	out := reduce(data)
	if len(s.kept) >= maxSmall {
		clear(s.kept)
	}
	s.kept[key] = out
	return out
}

func reduce(data []byte) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= smallWidth || cfg.Width*cfg.Height > maxSmallPixels {
		return nil
	}
	src, ok := decode(data)
	if !ok {
		return nil
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, shrink(src, smallWidth), &jpeg.Options{Quality: 82}); err != nil {
		return nil
	}
	return buf.Bytes()
}

// shrink returns img at the width w (smaller than its own), each pixel the mean of those it
// covers, on black where the picture is transparent.
func shrink(img image.Image, w int) *image.RGBA {
	b := img.Bounds()
	h := max(1, b.Dy()*w/b.Dx())
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := b.Min.Y+y*b.Dy()/h, b.Min.Y+(y+1)*b.Dy()/h
		for x := range w {
			x0, x1 := b.Min.X+x*b.Dx()/w, b.Min.X+(x+1)*b.Dx()/w
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, _ := img.At(sx, sy).RGBA()
					r, g, bl, n = r+cr>>8, g+cg>>8, bl+cb>>8, n+1
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	return out
}
