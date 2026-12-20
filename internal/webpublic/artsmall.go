package webpublic

// Downscaled artwork. A unit's full artwork is about 1,000 px high (up to 1.4 MB), and the
// site draws it much smaller in several places: the versus columns of /, /week and /gates,
// the artwork of a gate page, the Brave Burst cut-in of the home page. The site serves two
// downscaled copies of it, built from the file of the content, never written anywhere:
//
//	/img/unit/<id>-full-480.png    480 px high
//	/img/unit/<id>-full-720.png    720 px high
//
// The pages cite them with the full file in a srcset, with the drawn width in sizes: the
// browser takes the smallest that covers the drawn size at its pixel density, and a dense
// screen that needs the full file still gets it; the cut-in, on screen for a second, stops at
// the 720 copy. A unit page's own stage keeps the full file.
//
// The copy is resampled with a Catmull-Rom (bicubic) filter widened to the reduction, on
// premultiplied alpha, so that the transparent edges of the art keep their colour: no dark or
// light fringe. A plain area average (box filter) was tried first: drawn at its own size, its
// copy is visibly softer than the full file downscaled by the browser; this filter's is not.
// A paletted source (most of the game's art) gives a paletted copy, mapped back to the
// source's own palette; a true-colour source gives a true-colour copy.
//
// Bounded cost (the same store as the battle animations, imgstore.go): one decoding of the
// source gives both heights; the copies are kept in memory, bounded in bytes; two requests for
// the same copy share one build; the builds take the site's few build turns; a new build is
// debited from the address's budget; a source too large, or of 16 bits per channel, is never
// decoded. A request that the bounds refuse (budget used up, no free turn, a source that
// cannot be read) gets the full file at once, with a short cache life: the picture is never
// missing, only heavier. The copies the home page and the week's featured gates cite are built
// at start and kept pinned, out of reach of the requests for other units (Site.Start).

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// smallHeights are the heights of the copies, smallest first, chosen from what the pages
// draw (public-gates.css, public-home.css): at 1x, the versus columns are 352 to 480 px high
// and a gate page's artwork about 478 px (480 covers both); the versus columns at 2x on a
// 1280x720 screen (714 px), the cut-in at 1x (about 700 px at 1280x720) and every placement
// of a phone at 2x (520 to 630 px) fit in 720. Denser or larger screens get the full file.
var smallHeights = [...]int{480, 720}

const (
	// maxSmallPixels: a larger source is never decoded (the largest artwork of the game is
	// 2048 x 2048); maxSmallFile: nor a larger file.
	maxSmallPixels = 2048 * 2048
	maxSmallFile   = 16 << 20
	// maxSmallBytes: bytes of copies kept; maxSmallEntry: a larger copy is served, not kept.
	maxSmallBytes = 24 << 20
	maxSmallEntry = 2 << 20
	// smallWait: a visitor's copy never waits for a build turn: when none is free, the full
	// file at once (the battle animations, which have no such fallback, wait for theirs).
	smallWait = 0
	// warmWait: the warm-up's longest wait for a turn (it builds for no visitor in particular).
	warmWait = 30 * time.Second
	// smallRate, smallBurst: new builds per second and per address, and their burst. A build
	// gives both heights; a page cites at most a dozen artworks.
	smallRate  = 1
	smallBurst = 12
	// smallRetry: the cache life of the full file served in place of a copy.
	smallRetry = "public, max-age=60"
)

// smallArts holds the copies, under the keys {unit, height}.
type smallArts struct {
	*imageStore
	images *images
	log    *slog.Logger
	bad    map[int32]time.Time // sources that could not be read, not retried before imageTTL (guarded by mu)
}

// newSmallArts: sem is the site's build turns.
func newSmallArts(im *images, log *slog.Logger, sem chan struct{}) *smallArts {
	return &smallArts{imageStore: newImageStore(sem, newLimiter(smallRate, smallBurst), maxSmallBytes, maxSmallEntry, smallWait),
		images: im, log: log, bad: map[int32]time.Time{}}
}

// smallSrc returns the address of the copy of the given height.
func smallSrc(id int32, height int) string {
	return "/img/unit/" + strconv.Itoa(int(id)) + "-full-" + strconv.Itoa(height) + ".png"
}

// smallHeight returns the height named by the end "full-<height>" of an image name.
func smallHeight(variant string) (int, bool) {
	n, ok := strings.CutPrefix(variant, "full-")
	if !ok {
		return 0, false
	}
	for _, h := range smallHeights {
		if n == strconv.Itoa(h) {
			return h, true
		}
	}
	return 0, false
}

// smallWidth returns the width of the copy of a w x h artwork at the given height.
func smallWidth(w, h, height int) int { return max(1, (w*height+h/2)/h) }

// shrinks reports whether an artwork of w x h has a copy of the given height: it is taller,
// and not too large to be decoded.
func shrinks(w, h, height int) bool { return w > 0 && h > height && w*h <= maxSmallPixels }

// ---- The markup ----

// artPlace is where a page draws an artwork, as its drawn height (the stylesheets set the
// height, the width follows): px when the media condition cond matches, otherwise the CSS
// length expr times k. TestArtPlacesFollowCSS checks the stylesheets still say so. capped:
// the full file is no candidate when the largest copy exists.
type artPlace struct {
	cond   string
	px     float64
	expr   string
	k      float64
	capped bool
}

var (
	// .vs-art: 104% of a 250 px band on a phone, 80% of the row (--vs-h) otherwise.
	placeVersus = artPlace{"(max-width: 820px)", 260, "clamp(440px, 62vh, 600px)", 0.8, false}
	// .gh-art: 104% of the stage, 460 px high from 860 px wide, clamp(300px, 70vw, 380px) below.
	placeGate = artPlace{"(min-width: 860px)", 478, "clamp(300px, 70vw, 380px)", 1.04, false}
	// .cutin img: 210% of a 150 px band on a phone, 250% of a band 44% as high as the arena
	// (at least clamp(580px, 88svh, 860px)) otherwise. On screen for a second, moving and
	// clipped: never the full file when there is a 720 copy (capped).
	placeCutIn = artPlace{"(max-width: 820px)", 315, "clamp(580px, 88vh, 860px)", 1.1, true}
)

// sizes returns the sizes attribute of an artwork whose width is r times its height.
func (p artPlace) sizes(r float64) string {
	return p.cond + " " + strconv.Itoa(int(p.px*r+0.999)) + "px, calc(" + p.expr + " * " + strconv.FormatFloat(p.k*r, 'f', 3, 64) + ")"
}

// artPic is an artwork as a page cites it: src (the smallest copy, or the full file), its
// size, and the candidates.
type artPic struct {
	Src    string
	W, H   int
	Srcset string // "": the full file only
	Sizes  string
}

// artPic returns the unit's w x h artwork drawn in place p: the copies smaller than the file
// and the full file as candidates (not the full file in a capped place that has every copy).
func (c *pageCtx) artPic(id int32, w, h int, p artPlace) *artPic {
	pic := &artPic{Src: fullSrc(id), W: w, H: h}
	var set []string
	for _, height := range smallHeights {
		if !shrinks(w, h, height) {
			continue
		}
		sw := smallWidth(w, h, height)
		if len(set) == 0 {
			pic.Src, pic.W, pic.H = smallSrc(id, height), sw, height
		}
		set = append(set, smallSrc(id, height)+" "+strconv.Itoa(sw)+"w")
	}
	if len(set) > 0 {
		if !p.capped || len(set) < len(smallHeights) {
			set = append(set, fullSrc(id)+" "+strconv.Itoa(w)+"w")
		}
		pic.Srcset = strings.Join(set, ", ")
		pic.Sizes = p.sizes(float64(w) / float64(h))
	}
	return pic
}

// ---- Serving ----

// serve handles /img/unit/<id>-full-<height>.png: the copy, or the full file when there is no
// copy of this height (a source not taller, or too large) or when the bounds refuse one; 404
// without a body if the unit has no artwork.
func (a *smallArts) serve(w http.ResponseWriter, r *http.Request, ip string, id int32, height int, now time.Time) {
	info := a.images.info(fullRel(id), true, now)
	if !info.ok || !shrinks(info.w, info.h, height) {
		a.images.serve(w, r, fullRel(id))
		return
	}
	img, err := a.get(r.Context(), ip, id, height, info, now, true)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return // the client has gone
		}
		a.images.serveFile(w, r, fullRel(id), smallRetry)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", imageCache)
	h.Set("ETag", img.etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(img.body))
}

// errBadSource: the source could not be read recently.
var errBadSource = errors.New("artwork unreadable")

// get returns the copy of the given height of the unit's artwork (info), built if needed;
// charge: debit the address ip's budget for a new build.
func (a *smallArts) get(ctx context.Context, ip string, id int32, height int, info imageInfo, now time.Time, charge bool) (*builtImage, error) {
	a.mu.Lock()
	t, bad := a.bad[id]
	a.mu.Unlock()
	if bad && !now.Before(t) && now.Sub(t) < imageTTL {
		return nil, errBadSource
	}
	wait := a.wait
	if !charge {
		wait = warmWait // the warm-up
	}
	return a.imageStore.get(ctx, ip, imageKey{id, height}, imageKey{id, 0}, info.sig, charge, wait, now,
		func() ([]*builtImage, error) { return a.build(id, info) },
		func(err error) {
			a.mu.Lock()
			if len(a.bad) >= maxBattleMemo {
				a.bad = map[int32]time.Time{}
			}
			a.bad[id] = now
			a.mu.Unlock()
			if a.log != nil {
				a.log.Warn("public site: artwork not downscaled, the full file is served", "unit", id, "error", err)
			}
		})
}

// build decodes the unit's artwork once and returns its copies; run in a build turn.
func (a *smallArts) build(id int32, info imageInfo) ([]*builtImage, error) {
	start := time.Now()
	p, ok := a.images.finder.Find(fullRel(id))
	if !ok {
		return nil, errNoImage
	}
	raw, _, err := readSmall(p, maxSmallFile)
	if err != nil {
		return nil, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width*cfg.Height > maxSmallPixels {
		return nil, errors.New("artwork too large to downscale")
	}
	switch cfg.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
		// Decoded at 8 bytes a pixel (33.5 MB for 2048 x 2048), then copied: the pixel bound
		// would no longer bound the memory. None in the game's content.
		return nil, errors.New("artwork of 16 bits per channel, not downscaled")
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	var out []*builtImage
	for _, height := range smallHeights {
		if !shrinks(sw, sh, height) {
			continue
		}
		body, err := encodeSmall(downscale(src, smallWidth(sw, sh, height), height), src)
		if err != nil {
			return nil, err
		}
		out = append(out, newBuiltImage(imageKey{id, height}, info.sig, body))
	}
	if a.log != nil {
		a.log.Debug("public site: artwork downscaled", "unit", id, "width", sw, "height", sh, "copies", len(out), "ms", time.Since(start).Milliseconds())
	}
	return out, nil
}

// warm pins the copies of the units' artwork (only those stay pinned) and builds those not
// kept yet, outside any address budget; returns how many builds it made.
func (a *smallArts) warm(ctx context.Context, ids []int32, now func() time.Time) int {
	if a == nil || a.images == nil {
		return 0
	}
	keys := make([]imageKey, 0, len(ids)*len(smallHeights))
	for _, id := range ids {
		for _, height := range smallHeights {
			keys = append(keys, imageKey{id, height})
		}
	}
	a.pin(keys)
	n := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return n
		}
		at := now()
		info := a.images.info(fullRel(id), true, at)
		if !info.ok || !shrinks(info.w, info.h, smallHeights[0]) {
			continue
		}
		missing := 0 // a height to ask for: one build gives every height
		for _, height := range smallHeights {
			if shrinks(info.w, info.h, height) && !a.kept(imageKey{id, height}, info.sig) {
				missing = height
				break
			}
		}
		if missing > 0 {
			if _, err := a.get(ctx, "", id, missing, info, at, false); err == nil {
				n++
			}
		}
	}
	return n
}

// artIDs returns the units whose copies the warm-up builds: the party's (the cut-in), the
// home page's versus columns' and every featured gate's (/week, /gates and the gate pages).
func (s *Site) artIDs(w *world, party []int32) []int32 {
	c := &pageCtx{s: s, w: w, lang: s.cfg.Lang, now: s.cfg.Now()}
	ids := append([]int32(nil), party...)
	row, _ := c.homeVersus()
	for _, col := range row.Cols {
		ids = append(ids, col.unit)
	}
	for _, g := range c.featuredGates() {
		ids = append(ids, c.featured(g, &placeVersus).ID)
	}
	seen := map[int32]bool{0: true}
	out := ids[:0]
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// reset forgets the copies and the unreadable sources.
func (a *smallArts) reset() {
	if a == nil {
		return
	}
	a.clear()
	a.mu.Lock()
	a.bad = map[int32]time.Time{}
	a.mu.Unlock()
}

// ---- Downscaling ----

// span is the share of each source pixel in an output pixel, along one axis: the pixels
// first, first+1, ... weigh w[0], w[1], ... (their sum is 1; the outer ones may be negative).
type span struct {
	first int
	w     []float32
}

// catmullRom is the Catmull-Rom cubic (B = 0, C = 0.5), zero beyond 2.
func catmullRom(x float64) float64 {
	x = math.Abs(x)
	switch {
	case x < 1:
		return (1.5*x-2.5)*x*x + 1
	case x < 2:
		return ((-0.5*x+2.5)*x-4)*x + 2
	}
	return 0
}

// spans returns, for each of the dst pixels of an axis, the source pixels under the filter
// and their weights (src >= dst): the filter is widened by the reduction, so that every source
// pixel counts; at the borders, the weights of the pixels inside are scaled back to 1.
func spans(src, dst int) []span {
	out := make([]span, dst)
	scale := float64(src) / float64(dst)
	for i := range out {
		c := (float64(i)+0.5)*scale - 0.5 // the centre of the output pixel, in source pixels
		lo, hi := max(int(math.Ceil(c-2*scale)), 0), min(int(math.Floor(c+2*scale)), src-1)
		w, sum := make([]float64, 0, hi-lo+1), 0.0
		for j := lo; j <= hi; j++ {
			k := catmullRom((float64(j) - c) / scale)
			w, sum = append(w, k), sum+k
		}
		s := span{first: lo, w: make([]float32, len(w))}
		for j, k := range w {
			s.w[j] = float32(k / sum)
		}
		out[i] = s
	}
	return out
}

// downscale returns src reduced to dw x dh (no larger than src), resampled on premultiplied
// alpha (spans).
func downscale(src image.Image, dw, dh int) *image.RGBA {
	b := src.Bounds()
	sw := b.Dx()
	row := make([]float32, sw*4) // the source row, premultiplied
	var read func(y int)
	switch m := src.(type) {
	case *image.Paletted:
		var pal [256][4]float32
		for i, c := range m.Palette {
			r, g, bl, a := c.RGBA()
			pal[i] = [4]float32{float32(r >> 8), float32(g >> 8), float32(bl >> 8), float32(a >> 8)}
		}
		read = func(y int) {
			p := m.Pix[m.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := 0; x < sw; x++ {
				copy(row[x*4:x*4+4], pal[p[x]][:])
			}
		}
	case *image.NRGBA:
		read = func(y int) {
			p := m.Pix[m.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := 0; x < sw; x++ {
				a := float32(p[x*4+3])
				f := a / 255
				row[x*4], row[x*4+1], row[x*4+2], row[x*4+3] = float32(p[x*4])*f, float32(p[x*4+1])*f, float32(p[x*4+2])*f, a
			}
		}
	default:
		rgba, ok := src.(*image.RGBA)
		if !ok {
			rgba = image.NewRGBA(image.Rect(0, 0, sw, b.Dy()))
			draw.Draw(rgba, rgba.Rect, src, b.Min, draw.Src)
			b = rgba.Rect
		}
		read = func(y int) {
			p := rgba.Pix[rgba.PixOffset(b.Min.X, b.Min.Y+y):]
			for i := range row {
				row[i] = float32(p[i])
			}
		}
	}
	xs, ys := spans(sw, dw), spans(b.Dy(), dh)
	// The source rows reduced across, each once: a ring as deep as the widest vertical span
	// (the spans of successive output rows only move down, so a row leaves once unused).
	depth := 0
	for _, sy := range ys {
		depth = max(depth, len(sy.w))
	}
	ring, held := make([][]float32, depth), make([]int, depth)
	for i := range ring {
		ring[i], held[i] = make([]float32, dw*4), -1
	}
	across := func(sy int) []float32 {
		line := ring[sy%depth]
		if held[sy%depth] == sy {
			return line
		}
		read(sy)
		for x, sx := range xs {
			var r, g, bl, a float32
			for j, wx := range sx.w {
				o := (sx.first + j) * 4
				r += row[o] * wx
				g += row[o+1] * wx
				bl += row[o+2] * wx
				a += row[o+3] * wx
			}
			line[x*4], line[x*4+1], line[x*4+2], line[x*4+3] = r, g, bl, a
		}
		held[sy%depth] = sy
		return line
	}
	acc := make([]float32, dw*4) // an output row
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y, sy := range ys {
		clear(acc)
		for k, wy := range sy.w {
			for i, v := range across(sy.first + k) {
				acc[i] += v * wy
			}
		}
		p := dst.Pix[y*dst.Stride : y*dst.Stride+dw*4]
		for x := 0; x < dw; x++ {
			// The filter's negative lobes can go past 0 or 255; premultiplied, a colour never
			// exceeds its alpha.
			a := min(max(acc[x*4+3]+0.5, 0), 255)
			p[x*4+3] = uint8(a)
			for c := 0; c < 3; c++ {
				p[x*4+c] = uint8(min(max(acc[x*4+c]+0.5, 0), float32(p[x*4+3])))
			}
		}
	}
	return dst
}

// encodeSmall encodes the copy m of src as a PNG: paletted on src's palette when src is
// paletted, true colour otherwise (without alpha when it is opaque).
func encodeSmall(m *image.RGBA, src image.Image) ([]byte, error) {
	var out image.Image = m
	if p, ok := src.(*image.Paletted); ok && len(p.Palette) > 0 {
		out = toPalette(m, p.Palette)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// toPalette maps each pixel of m to the nearest colour of pal (premultiplied RGBA distance).
func toPalette(m *image.RGBA, pal color.Palette) *image.Paletted {
	out := image.NewPaletted(m.Rect, pal)
	memo := map[uint32]uint8{}
	for i := 0; i+3 < len(m.Pix); i += 4 {
		px := m.Pix[i : i+4 : i+4]
		k := uint32(px[0])<<24 | uint32(px[1])<<16 | uint32(px[2])<<8 | uint32(px[3])
		idx, ok := memo[k]
		if !ok {
			idx = uint8(pal.Index(color.RGBA{px[0], px[1], px[2], px[3]}))
			memo[k] = idx
		}
		out.Pix[i/4] = idx
	}
	return out
}
