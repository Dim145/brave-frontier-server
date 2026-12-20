package webpublic

// The downscaled artwork (artsmall.go): the resampler, the route, the bounds of the builds and
// the markup of the pages that draw the artwork smaller than its file.

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// paletted returns a w x h paletted picture: a red disc (opaque, its edge half transparent) on
// a transparent background whose colour is white, as the game's art often has.
func paletted(w, h int) *image.Paletted {
	pal := color.Palette{color.NRGBA{255, 255, 255, 0}, color.NRGBA{200, 20, 20, 255}, color.NRGBA{200, 20, 20, 128}, color.NRGBA{20, 20, 200, 255}}
	m := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	cx, cy, r := float64(w)/2, float64(h)/2, float64(min(w, h))/3
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			switch {
			case d < r-2:
				m.SetColorIndex(x, y, 1)
				if x%7 == 0 {
					m.SetColorIndex(x, y, 3)
				}
			case d < r:
				m.SetColorIndex(x, y, 2)
			}
		}
	}
	return m
}

func pngWidth(b []byte) int  { w, _ := pngDims(b); return w }
func pngHeight(b []byte) int { _, h := pngDims(b); return h }

func encodePNG(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decodePNG(t *testing.T, b []byte) image.Image {
	t.Helper()
	m, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not a PNG: %v", err)
	}
	return m
}

// The weights of each output pixel add up to 1, inside the source.
func TestSpans(t *testing.T) {
	for _, c := range [][2]int{{10, 5}, {7, 3}, {953, 480}, {989, 498}, {5, 5}, {3, 1}} {
		sp := spans(c[0], c[1])
		if len(sp) != c[1] {
			t.Fatalf("%v: %d spans", c, len(sp))
		}
		total := 0.0
		for i, s := range sp {
			sum := 0.0
			for _, w := range s.w {
				sum += float64(w)
			}
			if math.Abs(sum-1) > 1e-4 || s.first < 0 || s.first+len(s.w) > c[0] {
				t.Errorf("%v: span %d = %+v (sum %v)", c, i, s, sum)
			}
			total += sum
		}
		if math.Abs(total-float64(c[1])) > 1e-3 {
			t.Errorf("%v: total weight %v", c, total)
		}
	}
}

func TestDownscaleSizes(t *testing.T) {
	for _, c := range [][4]int{{989, 953, 498, 480}, {781, 656, 571, 480}, {1066, 1016, 755, 720}, {10, 10, 5, 5}, {7, 3, 2, 1}} {
		src := image.NewNRGBA(image.Rect(0, 0, c[0], c[1]))
		if w := smallWidth(c[0], c[1], c[3]); w != c[2] {
			t.Errorf("smallWidth(%d, %d, %d) = %d, want %d", c[0], c[1], c[3], w, c[2])
		}
		if b := downscale(src, c[2], c[3]).Bounds(); b.Dx() != c[2] || b.Dy() != c[3] {
			t.Errorf("%v: %v", c, b)
		}
	}
}

// An opaque picture: a 2x2 checkerboard gives its mean grey, a flat colour is kept exactly,
// and the copy is a true-colour PNG without an alpha channel.
func TestDownscaleOpaque(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := color.NRGBA{0, 0, 0, 255}
			if (x+y)%2 == 0 {
				c = color.NRGBA{254, 254, 254, 255}
			}
			if x >= 32 { // the right half: flat
				c = color.NRGBA{12, 200, 99, 255}
			}
			src.SetNRGBA(x, y, c)
		}
	}
	d := downscale(src, 32, 32)
	if got := d.RGBAAt(3, 3); got.A != 255 || got.R < 125 || got.R > 129 || got.R != got.G || got.G != got.B {
		t.Errorf("checkerboard averaged to %v", got)
	}
	if got := d.RGBAAt(20, 9); got != (color.RGBA{12, 200, 99, 255}) {
		t.Errorf("flat colour became %v", got)
	}
	body, err := encodeSmall(d, src)
	if err != nil {
		t.Fatal(err)
	}
	if body[25] != 2 { // IHDR colour type: 2 = RGB, no alpha
		t.Errorf("colour type %d, want 2 (opaque true colour)", body[25])
	}
}

// The transparent edge of the art: resampled on premultiplied alpha, a red pixel next to a
// transparent white one gives a partly transparent red, never a pinkish (light) or dark fringe;
// in true colour and with the source's palette.
func TestDownscaleTransparentEdge(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		src.SetNRGBA(0, y, color.NRGBA{255, 255, 255, 0}) // transparent white
		src.SetNRGBA(1, y, color.NRGBA{200, 20, 20, 255})
		src.SetNRGBA(2, y, color.NRGBA{200, 20, 20, 255})
		src.SetNRGBA(3, y, color.NRGBA{0, 0, 0, 0}) // transparent black
	}
	d := downscale(src, 2, 1)
	for x := 0; x < 2; x++ {
		c := color.NRGBAModel.Convert(d.At(x, 0)).(color.NRGBA)
		if c.A < 64 || c.A > 192 || c.R < 195 || c.R > 205 || c.G < 15 || c.G > 25 || c.B < 15 || c.B > 25 {
			t.Errorf("edge pixel %d: %v, want {200 20 20} partly transparent", x, c)
		}
	}

	// Paletted: the copy is paletted on the source's palette, its edge on the palette's
	// half-transparent red, never on the half-transparent pink that mixing the colours without
	// their alpha would give (red and transparent white averaged: {227 137 137 128}).
	pm := image.NewPaletted(image.Rect(0, 0, 300, 300), color.Palette{color.NRGBA{255, 255, 255, 0},
		color.NRGBA{200, 20, 20, 255}, color.NRGBA{200, 20, 20, 128}, color.NRGBA{228, 138, 138, 128}})
	for y := 0; y < 300; y++ {
		for x := 0; x < 151; x++ {
			pm.SetColorIndex(x, y, 1) // red on the left, transparent white on the right
		}
	}
	body, err := encodeSmall(downscale(pm, 150, 100), pm)
	if err != nil {
		t.Fatal(err)
	}
	out, ok := decodePNG(t, body).(*image.Paletted)
	if !ok {
		t.Fatal("copy of a paletted picture is not paletted")
	}
	if out.Bounds().Dx() != 150 {
		t.Fatalf("paletted copy %v", out.Bounds())
	}
	if len(out.Palette) != len(pm.Palette) {
		t.Errorf("palette of %d colours, want the source's %d", len(out.Palette), len(pm.Palette))
	}
	edge := 0
	for y := 0; y < 100; y++ {
		for x := 0; x < 150; x++ {
			c := color.NRGBAModel.Convert(out.At(x, y)).(color.NRGBA)
			if c.A > 0 && c.A < 255 && (c.R != 200 || c.G != 20 || c.B != 20) {
				t.Fatalf("fringe at %d,%d: %v", x, y, c)
			}
			if c.A > 0 && c.A < 255 {
				edge++
			}
		}
	}
	if edge == 0 {
		t.Error("no partly transparent edge in the paletted copy")
	}
}

// artFixture: the featured unit 860217 has a paletted artwork of 400 x 1000.
func artFixture(t *testing.T) *fixture {
	f := newFixture(t, "en", nil)
	f.image(fullRel(860217), encodePNG(t, paletted(400, 1000)))
	return f
}

// The route: both heights, with the headers and validators of the other unit images; the
// full file for a height the source does not exceed; 404 without an artwork; nothing else
// matches.
func TestSmallArtRoute(t *testing.T) {
	f := artFixture(t)
	for _, c := range []struct {
		path string
		w, h int
	}{{"/img/unit/860217-full-480.png", 192, 480}, {"/img/unit/860217-full-720.png", 288, 720}} {
		w := f.get(c.path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", c.path, w.Code)
		}
		h := w.Header()
		if h.Get("Content-Type") != "image/png" || h.Get("Cache-Control") != imageCache || h.Get("ETag") == "" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Set-Cookie") != "" {
			t.Errorf("%s: headers %v", c.path, h)
		}
		if gw, gh := pngDims(w.Body.Bytes()); gw != c.w || gh != c.h {
			t.Errorf("%s: %dx%d, want %dx%d", c.path, gw, gh, c.w, c.h)
		}
		if again := f.do(http.MethodGet, c.path, map[string]string{"If-None-Match": h.Get("ETag")}); again.Code != http.StatusNotModified {
			t.Errorf("%s with its ETag: %d", c.path, again.Code)
		}
	}
	if _, _, n := f.site.small.stats(); n != 1 {
		t.Errorf("%d builds for both heights of one artwork, want 1", n)
	}
	// A source no taller than the height: the full file under the address.
	f.image(fullRel(10017), encodePNG(t, paletted(300, 600)))
	if w := f.get("/img/unit/10017-full-720.png"); w.Code != 200 || pngHeight(w.Body.Bytes()) != 600 {
		t.Errorf("source shorter than 720: %d", w.Code)
	}
	if w := f.get("/img/unit/424242-full-480.png"); w.Code != http.StatusNotFound || w.Body.Len() != 0 {
		t.Errorf("unit without artwork: %d %q", w.Code, w.Body.String())
	}
	for _, p := range []string{"/img/unit/860217-full-500.png", "/img/unit/860217-full-.png", "/img/unit/860217-full-480.jpg", "/img/unit/860217-full-0480.png"} {
		if f.site.Match(p) {
			t.Errorf("%s matched", p)
		}
	}
	if w := f.do(http.MethodPost, "/img/unit/860217-full-480.png", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
}

// A source that cannot be decoded (or is too large) gets the full file, with a short cache
// life, and is not tried again before imageTTL.
func TestSmallArtUnreadable(t *testing.T) {
	f := newFixture(t, "en", nil)
	f.image(fullRel(860217), pngHeader(400, 1000)) // a header, no picture
	for i := 0; i < 3; i++ {
		w := f.get("/img/unit/860217-full-480.png")
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != smallRetry || w.Body.Len() != len(pngHeader(400, 1000)) {
			t.Fatalf("unreadable source: %d %q, %d bytes", w.Code, w.Header().Get("Cache-Control"), w.Body.Len())
		}
	}
	if images, _, n := f.site.small.stats(); images != 0 || n != 0 || f.site.small.tries != 1 {
		t.Errorf("%d images, %d builds, %d tried, want one try for three requests", images, n, f.site.small.tries)
	}
	// Tried again once imageTTL has passed.
	f.now = f.now.Add(imageTTL)
	f.get("/img/unit/860217-full-480.png")
	if f.site.small.tries != 2 {
		t.Errorf("%d tries after imageTTL, want 2", f.site.small.tries)
	}

	// A source of 16 bits per channel is not decoded: the full file.
	f.image(fullRel(10017), encodePNG(t, image.NewNRGBA64(image.Rect(0, 0, 400, 1000))))
	if w := f.get("/img/unit/10017-full-480.png"); w.Code != 200 || w.Header().Get("Cache-Control") != smallRetry || pngHeight(w.Body.Bytes()) != 1000 {
		t.Errorf("16-bit source: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if _, _, n := f.site.small.stats(); n != 0 {
		t.Errorf("16-bit source built (%d)", n)
	}
	if !shrinks(2048, 2048, 720) || shrinks(2049, 2048, 720) || shrinks(400, 480, 480) {
		t.Error("shrinks: wrong bounds")
	}
}

// Bounds: the copies stay under their bytes; two requests share one build; a client asking for
// more copies than its budget gets the full files beyond it (never an error), and another
// address keeps its budget; no turn in time: the full file.
func TestSmallArtBounds(t *testing.T) {
	f := newFixture(t, "en", nil)
	const units = 30
	for i := 0; i < units; i++ {
		f.image(fullRel(int32(1001+i)), encodePNG(t, paletted(200, 600)))
	}
	a := f.site.small
	first := f.get("/img/unit/1001-full-480.png")
	if first.Code != 200 {
		t.Fatalf("first copy: %d", first.Code)
	}
	a.mu.Lock()
	a.maxBytes = 3 * first.Body.Len()
	a.mu.Unlock()
	codes, full := map[int]int{}, 0
	for i := 1; i < units; i++ {
		w := f.get("/img/unit/" + strconv.Itoa(1001+i) + "-full-480.png")
		codes[w.Code]++
		if w.Header().Get("Cache-Control") == smallRetry {
			full++
		}
	}
	images, size, built := a.stats()
	t.Logf("%d requests: codes %v, %d full files, %d builds, %d kept (%d bytes)", units, codes, full, built, images, size)
	if codes[200] != units-1 {
		t.Errorf("codes %v: every request gets a picture", codes)
	}
	if built > smallBurst+1 || full == 0 {
		t.Errorf("%d builds for one address (bound %d), %d full files", built, smallBurst+1, full)
	}
	if size > a.maxBytes {
		t.Errorf("%d bytes kept over the bound %d", size, a.maxBytes)
	}
	// Another address keeps its budget.
	r := httptest.NewRequest(http.MethodGet, "/img/unit/1030-full-480.png", nil)
	r.RemoteAddr = "203.0.113.9:4444"
	w := httptest.NewRecorder()
	f.site.ServeWeb(w, r, r.URL.Path)
	if w.Code != 200 || w.Header().Get("Cache-Control") != imageCache {
		t.Errorf("other address: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}

	// Simultaneous requests for one copy: one build.
	g := artFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			info := g.site.images.info(fullRel(860217), true, g.now)
			if img, err := g.site.small.get(context.Background(), "test", 860217, smallHeights[i%2], info, g.now, true); err != nil || len(img.body) == 0 {
				t.Errorf("request %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if _, _, n := g.site.small.stats(); n != 1 {
		t.Errorf("%d builds for 16 simultaneous requests", n)
	}

	// Every build turn taken (the battle animations share them): the full file.
	h := artFixture(t)
	s := h.site.small
	for i := 0; i < cap(s.sem); i++ {
		s.sem <- struct{}{}
	}
	start := time.Now()
	busy := h.get("/img/unit/860217-full-480.png")
	if d := time.Since(start); d > time.Second {
		t.Errorf("no turn: the full file after %v, want at once", d)
	}
	for i := 0; i < cap(s.sem); i++ {
		<-s.sem
	}
	if busy.Code != 200 || busy.Header().Get("Cache-Control") != smallRetry || pngHeight(busy.Body.Bytes()) != 1000 {
		t.Errorf("no turn: %d %q", busy.Code, busy.Header().Get("Cache-Control"))
	}
	if h.site.small.sem != h.site.battles.sem {
		t.Error("the copies and the battle animations do not share the build turns")
	}
	if w := h.get("/img/unit/860217-full-480.png"); w.Header().Get("Cache-Control") != imageCache {
		t.Error("copy not built once a turn is free")
	}
}

// The warm-up builds the copies of the units the home page and the featured gates draw, once,
// outside any address budget.
func TestSmallArtWarm(t *testing.T) {
	f := artFixture(t)
	w := f.site.world(context.Background(), f.now)
	ids := f.site.artIDs(w, nil)
	if len(ids) == 0 || ids[0] != 860217 {
		t.Fatalf("units to warm: %v, want the featured gate's 860217", ids)
	}
	now := func() time.Time { return f.now }
	if n := f.site.small.warm(context.Background(), ids, now); n != 1 {
		t.Fatalf("warm built %d, want 1", n)
	}
	if n := f.site.small.warm(context.Background(), ids, now); n != 0 {
		t.Errorf("second warm built %d, want 0", n)
	}
	f.site.small.budget.mu.Lock()
	buckets := len(f.site.small.budget.buckets)
	f.site.small.budget.mu.Unlock()
	if buckets != 0 {
		t.Errorf("warm used the per-address budget (%d buckets)", buckets)
	}
	if images, _, _ := f.site.small.stats(); images != 2 {
		t.Errorf("%d copies kept, want both heights", images)
	}
	if pinned, _ := f.site.small.pinStats(); pinned != 2 {
		t.Errorf("%d copies pinned, want both heights", pinned)
	}

	// Requests for other units, more than the bound keeps, do not push the pinned ones out.
	a := f.site.small
	_, pinBytes := a.pinStats()
	a.maxBytes = 2 * pinBytes // room for the pinned copies, and for two or three others
	for i := 0; i < 12; i++ {
		f.image(fullRel(int32(2001+i)), encodePNG(t, paletted(400, 1000)))
	}
	for i := 0; i < 12; i++ {
		f.get("/img/unit/" + strconv.Itoa(2001+i) + "-full-720.png")
	}
	info := f.site.images.info(fullRel(860217), true, f.now)
	if !a.kept(imageKey{860217, 480}, info.sig) || !a.kept(imageKey{860217, 720}, info.sig) {
		t.Error("the pinned copies were pushed out")
	}
	if images, size, _ := a.stats(); images <= 2 || images >= 2+24 {
		t.Errorf("%d copies kept (%d bytes), want the 2 pinned and a few of the 24 others", images, size)
	}

	// A replaced source: the pinned copy is no longer served, and is built again.
	f.image(fullRel(860217), encodePNG(t, paletted(500, 1000)))
	f.site.images.reset()
	f.now = f.now.Add(time.Minute) // the address's budget, used by the requests above, refills
	if w := f.get("/img/unit/860217-full-480.png"); w.Body.Len() == 0 || pngWidth(w.Body.Bytes()) != 240 {
		t.Errorf("copy of the replaced source: %d px wide, want 240", pngWidth(w.Body.Bytes()))
	}

	f.site.Flush()
	if images, _, _ := f.site.small.stats(); images != 0 {
		t.Errorf("Flush kept %d copies", images)
	}
	if n := f.site.small.warm(context.Background(), ids, now); n != 1 {
		t.Errorf("warm after Flush built %d, want 1", n)
	}
	if pinned, _ := f.site.small.pinStats(); pinned != 2 {
		t.Errorf("%d copies pinned after Flush and warm-up, want 2", pinned)
	}
}

// The markup: the versus column, the gate page and the cut-in cite the copies and the full
// file with the drawn width; the unit page keeps the full file; a short source, the full file
// alone.
func TestSmallArtMarkup(t *testing.T) {
	useCppZone(t)
	f := artFixture(t)
	set := `srcset="/img/unit/860217-full-480.png 192w, /img/unit/860217-full-720.png 288w, /img/unit/860217-full.png 400w"`
	wants(t, "/gates", f.body("/gates", 200), `<img class="vs-art" src="/img/unit/860217-full-480.png" `+set+
		` sizes="(max-width: 820px) 104px, calc(clamp(440px, 62vh, 600px) * 0.320)" alt="" width="192" height="480" fetchpriority="high" decoding="async">`)
	wants(t, "/", f.body("/", 200), `<img class="vs-art" src="/img/unit/860217-full-480.png" `+set+
		` sizes="(max-width: 820px) 104px, calc(clamp(440px, 62vh, 600px) * 0.320)" alt="" width="192" height="480" loading="lazy" decoding="async">`)
	wants(t, "gate page", f.body("/gates/16920", 200), `<img class="gh-art" src="/img/unit/860217-full-480.png" `+set+
		` sizes="(min-width: 860px) 192px, calc(clamp(300px, 70vw, 380px) * 0.416)" alt="" width="192" height="480" decoding="async" fetchpriority="high">`)
	unit := f.body("/units/860217", 200)
	wants(t, "unit page", unit, `<img class="unit-art" src="/img/unit/860217-full.png" alt="Vargas, Fire God, full illustration" width="400" height="1000"`)
	refuses(t, "unit page", unit, "-full-480", "-full-720")

	pf := partyFixture(t, "860217 10017 20017")
	pf.image(fullRel(860217), encodePNG(t, paletted(400, 1000)))
	pf.site.Invalidate()
	// The cut-in, on screen for a second, stops at the 720 copy.
	wants(t, "cut-in", pf.body("/", 200), `<div class="cutin c-1 tint-fire"><img src="/img/unit/860217-full-480.png" `+
		`srcset="/img/unit/860217-full-480.png 192w, /img/unit/860217-full-720.png 288w" `+
		`sizes="(max-width: 820px) 126px, calc(clamp(580px, 88vh, 860px) * 0.440)" alt="" width="192" height="480" loading="lazy" decoding="async">`)

	// A source no taller than the smallest copy: the full file alone.
	f.image(fullRel(860217), pngHeader(640, 480))
	f.site.Flush()
	body := f.body("/gates", 200)
	wants(t, "short source", body, `<img class="vs-art" src="/img/unit/860217-full.png" alt="" width="640" height="480"`)
	refuses(t, "short source", body, "srcset", "-full-480")
}

// The drawn heights of artPlace are those of the stylesheets.
func TestArtPlacesFollowCSS(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("../web/static/css/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), "")
	}
	gates, home := read("public-gates.css"), read("public-home.css")
	for _, s := range []string{
		// versus: 80% of --vs-h, 104% of a 250 px band below 820 px
		"--vs-h:clamp(440px,62svh,600px)", ".vs-art{position:absolute;left:50%;top:0;z-index:-2;width:auto;max-width:none;height:80%",
		"@media(max-width:820px)", ".vs,.n-1.vs{flex:none;height:250px", ".vs-art{left:auto;right:-6%;height:104%",
		// gate page: 104% of a 460 px stage from 860 px, of clamp(300px, 70vw, 380px) below
		".gh-art{position:absolute;left:50%;bottom:0;width:auto;max-width:none;height:104%",
		"min-height:clamp(300px,70vw,380px)", "@media(min-width:860px){.gate-hero{grid-template-columns:minmax(0,5fr)minmax(0,6fr);}.gh-stage{min-height:460px;}",
	} {
		if !strings.Contains(gates, s) {
			t.Errorf("public-gates.css no longer says %q: update placeVersus / placeGate (artsmall.go)", s)
		}
	}
	for _, s := range []string{
		// cut-in: 250% of 44% of the arena, 210% of a 150 px band below 820 px
		".battle.has-party.arena{min-height:clamp(580px,88svh,860px);}", "height:44%;", ".cutin img{position:absolute;right:5%;top:50%;width:auto;max-width:none;height:250%",
		".cutin{top:auto;bottom:150px;height:150px;}", ".cutin img{right:-20%;height:210%;}",
	} {
		if !strings.Contains(home, strings.ReplaceAll(s, " ", "")) {
			t.Errorf("public-home.css no longer says %q: update placeCutIn (artsmall.go)", s)
		}
	}
}

// Worst case of one build, on the largest artwork of the content when it is there (the tests
// run with data/ mounted read-only): time and allocations.
func TestSmallArtWorstCase(t *testing.T) {
	const big = "../../data/game/assets/content/unit/img/unit_ills_full_"
	var raw []byte
	var name string
	for _, id := range []string{"760006", "820867", "10017"} { // 760006: 2048 x 2048, true colour, 3.3 MB
		if b, err := os.ReadFile(big + id + ".png"); err == nil {
			raw, name = b, id
			break
		}
	}
	if raw == nil {
		t.Skip("no game artwork here")
	}
	f := newFixture(t, "en", nil)
	f.image(fullRel(860217), raw)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	info := f.site.images.info(fullRel(860217), true, f.now)
	if _, err := f.site.small.get(context.Background(), "test", 860217, 480, info, f.now, false); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	_, size, _ := f.site.small.stats()
	t.Logf("unit %s, %dx%d, %d bytes: both copies (%d bytes) in %v, %.1f MB allocated", name, info.w, info.h, len(raw), size, took, float64(after.TotalAlloc-before.TotalAlloc)/1e6)
}
