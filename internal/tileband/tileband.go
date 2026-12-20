// Package tileband measures the top band of the summon rail's tiles and pads the first tile
// when it lacks one (intended deviation E60, docs/intended-deviations.md).
//
// The client lays out the summon list so that the top Band rows (in a 600-pixel-wide tile) of
// the FIRST tile sit under the Back bar. The official large banners (top_banner_*.png, 600 ×
// 440) start their frame exactly there: rows 0 to 83 are transparent, apart from the art that
// overflows the frame (hair, weapons). Every other tile starts its frame at row 0: the small
// official banners (small_banner_*.png, 600 × 150), the tiles made by the community and
// those made for this server (forge_banner_*.png, New Heroes, Rare Summon). Shown first, such a
// tile loses its top 84 rows under the bar: half of a small banner (seen in production on
// 2026-12-14 with the Honor Summon tile).
//
// The server sends, for the first tile only, the name of a padded variant (VariantPrefix +
// name): the same image with the missing transparent rows added on top. The content store
// generates it on request from the source image (Padder.Serve). The work is done once per
// image, not per player: an image is decoded once (its frame row is cached) and its padded
// variant encoded once (about 40 ms and 5 MB, freed at once, for a 600 × 440 tile); a GachaList
// then only pays a map lookup.
package tileband

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strings"
	"sync"
)

// Band is the number of rows of a tile Width pixels wide that the client draws under the Back
// bar when the tile is the first of the list (measured on the official large banners, whose
// frame starts at row 84, and on the clipped Honor tile: 84 rows of 150 hidden).
const Band = 84

// Width is the width the official tiles have (600 pixels); Band scales with a tile's width.
const Width = 600

// VariantPrefix starts the name of a padded variant: "bftop84_" + the source image's name.
const VariantPrefix = "bftop84_"

// MaxSource is the largest source image the padder reads (a tile is about 0.5 MB).
const MaxSource = 8 << 20

// opaqueAlpha: a pixel counts as opaque from this alpha (16-bit scale, about 6 %).
const opaqueAlpha = 0x1000

// FrameRow returns the first row of img where at least 80 % of the pixels are opaque: where a
// tile's frame starts. An image without transparency returns 0; a fully transparent one its
// height.
func FrameRow(img image.Image) int {
	b := img.Bounds()
	if b.Dx() <= 0 {
		return 0
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		opaque := 0
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a >= opaqueAlpha {
				opaque++
			}
		}
		if opaque*5 >= b.Dx()*4 {
			return y - b.Min.Y
		}
	}
	return b.Dy()
}

// Needed returns how many transparent rows a tile width pixels wide, whose frame starts at row
// frame, lacks to have its frame start at the band (Band scaled to its width): 0 if none.
func Needed(width, frame int) int {
	if width <= 0 {
		return 0
	}
	band := (Band*width + Width - 1) / Width
	return max(0, band-frame)
}

// Info is what the padder knows of a source image.
type Info struct {
	Width, Height int
	// Frame is the first row of the frame (FrameRow).
	Frame int
	// Missing is the number of transparent rows the padded variant adds on top (Needed).
	Missing int
}

// Analyze decodes a PNG and measures it.
func Analyze(src []byte) (Info, error) {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return Info{}, err
	}
	return info(img), nil
}

func info(img image.Image) Info {
	b := img.Bounds()
	frame := FrameRow(img)
	return Info{Width: b.Dx(), Height: b.Dy(), Frame: frame, Missing: Needed(b.Dx(), frame)}
}

// Pad returns the PNG src with rows transparent rows added on top (src itself if rows <= 0).
func Pad(src []byte, rows int) ([]byte, error) {
	if rows <= 0 {
		return src, nil
	}
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()+rows))
	draw.Draw(out, image.Rect(0, rows, b.Dx(), b.Dy()+rows), img, b.Min, draw.Src)
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// VariantName returns the name of the padded variant of image name.
func VariantName(name string) string { return VariantPrefix + name }

// SourceName returns the source image of a variant name, false for another name.
func SourceName(variant string) (string, bool) {
	if len(variant) <= len(VariantPrefix) || !strings.EqualFold(variant[:len(VariantPrefix)], VariantPrefix) {
		return "", false
	}
	return variant[len(VariantPrefix):], true
}

// Source reads a game file by its name (content.Store.ReadName).
type Source func(name string) ([]byte, error)

// Padder caches, per source image, its measure and its padded variant. Each image is decoded
// and encoded at most once per content generation, whatever the number of concurrent requests.
type Padder struct {
	read Source
	// generation: the content index generation (content.Store.Generation); a cached entry of
	// another generation is measured again (files changed by a reindex, Go extension X23).
	generation func() uint64

	mu      sync.Mutex
	entries map[string]*entry // by lowercase source name
}

type entry struct {
	gen uint64
	// measured: closed once info and err are set.
	measured chan struct{}
	info     Info
	err      error
	// padOnce builds padded (the variant), only when served.
	padOnce sync.Once
	padded  []byte
	padErr  error
}

// maxEntries bounds the cache: only rail tiles go through it (about 40 names).
const maxEntries = 512

// New returns a padder reading the images with read; generation may be nil (one generation).
func New(read Source, generation func() uint64) *Padder {
	if generation == nil {
		generation = func() uint64 { return 0 }
	}
	return &Padder{read: read, generation: generation, entries: map[string]*entry{}}
}

// errTooLarge: a source image over MaxSource is not decoded.
var errTooLarge = errors.New("tileband: image too large")

// get returns the measured entry of a source image, measuring it once.
func (p *Padder) get(name string) *entry {
	key := strings.ToLower(name)
	gen := p.generation()
	p.mu.Lock()
	e, ok := p.entries[key]
	if !ok || e.gen != gen {
		if len(p.entries) >= maxEntries {
			clear(p.entries)
		}
		e = &entry{gen: gen, measured: make(chan struct{})}
		p.entries[key] = e
		p.mu.Unlock()
		e.info, e.err = p.measure(name)
		close(e.measured)
		return e
	}
	p.mu.Unlock()
	<-e.measured
	return e
}

func (p *Padder) measure(name string) (Info, error) {
	src, err := p.read(name)
	if err != nil {
		return Info{}, err
	}
	if len(src) > MaxSource {
		return Info{}, errTooLarge
	}
	return Analyze(src)
}

// Measure returns what the padder knows of an image (admin, tiles page).
func (p *Padder) Measure(name string) (Info, error) {
	e := p.get(name)
	return e.info, e.err
}

// FirstTile returns the image name to send for the first tile of the rail: the padded variant
// if the image lacks the band, the name itself otherwise (and for an image the server cannot
// read or decode: the client gets what it got before).
func (p *Padder) FirstTile(name string) string {
	if name == "" || !strings.EqualFold(pathExt(name), ".png") {
		return name
	}
	if _, isVariant := SourceName(name); isVariant {
		return name
	}
	e := p.get(name)
	if e.err != nil || e.info.Missing <= 0 {
		return name
	}
	return VariantName(name)
}

// Serve returns the bytes of a padded variant, false for another name or a source the padder
// cannot read (the content store then goes on as for a missing file).
func (p *Padder) Serve(variant string) ([]byte, bool) {
	name, ok := SourceName(variant)
	if !ok {
		return nil, false
	}
	e := p.get(name)
	if e.err != nil {
		return nil, false
	}
	e.padOnce.Do(func() {
		src, err := p.read(name)
		if err != nil {
			e.padErr = err
			return
		}
		e.padded, e.padErr = Pad(src, e.info.Missing)
	})
	if e.padErr != nil {
		return nil, false
	}
	return e.padded, true
}

// pathExt is path.Ext without importing path for one call.
func pathExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

// String describes an Info for the logs.
func (i Info) String() string {
	return fmt.Sprintf("%d×%d, frame from row %d, %d row(s) missing", i.Width, i.Height, i.Frame, i.Missing)
}
