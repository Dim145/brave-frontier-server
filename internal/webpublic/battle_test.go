package webpublic

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Test files of a unit: an 8 x 8 sheet (a red square, a green square), two frames, three
// sequences.
//
//	idle         8 x 5, two steps
//	attack      16 x 5, three steps (the unit moves forward 6 then 12 pixels)
//	movement     8 x 5, a single step: an ordinary PNG
const (
	testCGG  = "0,1,-2,-4,0,0,100,0,0,0,4,4,0,\r\n0,2,-2,-5,0,0,100,0,0,0,4,4,0,2,-4,0,0,100,0,4,0,4,4,0,\r\n"
	testIdle = "0,0,0,10,\r\n1,0,0,10,\r\n"
	testAtk  = "0,0,0,5,\r\n1,-6,0,5,\r\n0,-12,0,5,\r\n"
	testMove = "1,0,0,8,\r\n"
)

func testSheet(t *testing.T, tint color.NRGBA) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			m.SetNRGBA(x, y, tint)
			m.SetNRGBA(x+4, y, color.NRGBA{0, 255, 0, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// sprite puts in the content the sheet, the composition and the sequences seqs of the unit.
func (f *fixture) sprite(id string, seqs map[string]string) {
	f.t.Helper()
	f.image("unit/img/unit_anime_"+id+".png", testSheet(f.t, color.NRGBA{255, 0, 0, 255}))
	f.image("unit/cgg/unit_cgg_"+id+".csv", []byte(testCGG))
	for seq, cgs := range seqs {
		f.image("unit/cgs/unit_"+seq+"_cgs_"+id+".csv", []byte(cgs))
	}
}

// battleFixture: 860217 has the artwork and the three sequences; 10017 has neither artwork
// nor any sequence other than the idle; 30017 has no animation file.
func battleFixture(t *testing.T, lang string) *fixture {
	f := newFixture(t, lang, nil)
	f.sprite("860217", map[string]string{"idle": testIdle, "atk": testAtk, "move": testMove})
	f.sprite("10017", map[string]string{"idle": testIdle})
	return f
}

func pngDims(b []byte) (w, h int) {
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func TestBattleMatch(t *testing.T) {
	f := newFixture(t, "en", nil)
	for path, want := range map[string]bool{
		"/img/unit/10017-battle.png": true, "/img/unit/10017-battle-atk.png": true, "/img/unit/10017-battle-move.png": true,
		"/img/unit/10017-battle-still.png": true, "/img/unit/10017.png": true, "/img/unit/10017-full.png": true,
		"/img/unit/10017-battle-idle.png": false, "/img/unit/10017-battle-x.png": false, "/img/unit/10017-battleatk.png": false,
		"/img/unit/10017-battle-.png": false, "/img/unit/10017-.png": false, "/img/unit/-battle.png": false,
		"/img/unit/10017-full-battle.png": false, "/img/unit/10017-battle.gif": false, "/img/unit/010017-battle.png": false,
		"/img/unit/10017-battle-atk-still.png": false, "/img/unit/10017-battle.png/": false,
	} {
		if got := f.site.Match(path); got != want {
			t.Errorf("Match(%q) = %v", path, got)
		}
	}
}

// The animation is composed on demand, served like the other images (without a cookie, one
// day of cache, ETag), and kept: the second request recomposes nothing.
func TestBattleImages(t *testing.T) {
	f := battleFixture(t, "en")
	w := f.get("/img/unit/860217-battle.png")
	h := w.Header()
	if w.Code != 200 || h.Get("Content-Type") != "image/png" || h.Get("Cache-Control") != "public, max-age=86400" || h.Get("Set-Cookie") != "" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		t.Fatalf("idle: %d %v", w.Code, h)
	}
	etag := h.Get("ETag")
	if !regexp.MustCompile(`^"[0-9a-f]{16}"$`).MatchString(etag) {
		t.Errorf("ETag %q", etag)
	}
	idle := w.Body.Bytes()
	if pw, ph := pngDims(idle); pw != 8 || ph != 5 || !bytes.Contains(idle, []byte("acTL")) || bytes.Count(idle, []byte("fcTL")) != 2 {
		t.Errorf("idle: %d x %d, animated %v", pw, ph, bytes.Contains(idle, []byte("acTL")))
	}
	if _, _, n := f.site.battles.stats(); n != 1 {
		t.Fatalf("%d compositions after the first request", n)
	}

	// The still image comes from the same composition; nothing is recomposed afterwards.
	still := f.get("/img/unit/860217-battle-still.png")
	if pw, ph := pngDims(still.Body.Bytes()); still.Code != 200 || pw != 8 || ph != 5 || bytes.Contains(still.Body.Bytes(), []byte("acTL")) {
		t.Errorf("still image: %d, %d x %d", still.Code, pw, ph)
	}
	if again := f.get("/img/unit/860217-battle.png"); !bytes.Equal(again.Body.Bytes(), idle) || again.Header().Get("ETag") != etag {
		t.Error("the second response differs from the first")
	}
	if images, size, n := f.site.battles.stats(); n != 1 || images != 2 || size != len(idle)+still.Body.Len() {
		t.Errorf("cache: %d images, %d bytes, %d compositions", images, size, n)
	}

	// Conditional requests and HEAD.
	if w := f.do(http.MethodGet, "/img/unit/860217-battle.png", map[string]string{"If-None-Match": etag}); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Errorf("If-None-Match: %d, %d bytes", w.Code, w.Body.Len())
	}
	if w := f.do(http.MethodHead, "/img/unit/860217-battle.png", nil); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(idle)) {
		t.Errorf("HEAD: %d, %d bytes, Content-Length %q", w.Code, w.Body.Len(), w.Header().Get("Content-Length"))
	}
	if w := f.do(http.MethodPost, "/img/unit/860217-battle.png", nil); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST: %d", w.Code)
	}

	// The other sequences: the attack on its own frame, the single-step movement as a still PNG.
	atk := f.get("/img/unit/860217-battle-atk.png")
	if pw, ph := pngDims(atk.Body.Bytes()); atk.Code != 200 || pw != 16 || ph != 5 || bytes.Count(atk.Body.Bytes(), []byte("fcTL")) != 3 {
		t.Errorf("attack: %d, %d x %d", atk.Code, pw, ph)
	}
	// The attack pauses before starting again: its last step lasts 5 + attackPause.
	last := atk.Body.Bytes()[bytes.LastIndex(atk.Body.Bytes(), []byte("fcTL")):]
	if delay := int(last[24])<<8 | int(last[25]); delay != 5+attackPause {
		t.Errorf("last step of the attack: %d sixtieths of a second", delay)
	}
	move := f.get("/img/unit/860217-battle-move.png")
	if pw, ph := pngDims(move.Body.Bytes()); move.Code != 200 || pw != 8 || ph != 5 || bytes.Contains(move.Body.Bytes(), []byte("acTL")) {
		t.Errorf("move: %d, %d x %d", move.Code, pw, ph)
	}
	if _, _, n := f.site.battles.stats(); n != 3 {
		t.Errorf("%d compositions for three sequences", n)
	}

	// 404 without a body: sequence missing, unit without an animation, unknown unit.
	for _, p := range []string{"/img/unit/10017-battle-atk.png", "/img/unit/10017-battle-move.png", "/img/unit/30017-battle.png",
		"/img/unit/30017-battle-still.png", "/img/unit/424242-battle.png"} {
		if w := f.get(p); w.Code != http.StatusNotFound || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "public, max-age=60" || w.Header().Get("ETag") != "" {
			t.Errorf("%s: %d %v", p, w.Code, w.Header())
		}
	}
	// Without content: nothing.
	g := newFixture(t, "en", func(c *Config) { c.Images = nil })
	if w := g.get("/img/unit/860217-battle.png"); w.Code != http.StatusNotFound {
		t.Errorf("without content: %d", w.Code)
	}
}

// A sequence none of whose steps lasts (the walk of 10011, "12,0,0,0"): unitanim renders it as
// a still image since batch UN3, for the workshop preview; the site does not change: no
// movement for this unit, neither on the unit page nor at its address.
func TestBattleZeroDuration(t *testing.T) {
	f := newFixture(t, "en", nil)
	f.sprite("10011", map[string]string{"idle": testIdle, "move": "1,0,0,0,\r\n"})
	if w := f.get("/img/unit/10011-battle.png"); w.Code != 200 {
		t.Fatalf("idle: %d", w.Code)
	}
	if w := f.get("/img/unit/10011-battle-move.png"); w.Code != http.StatusNotFound {
		t.Errorf("zero-duration move: %d, want 404", w.Code)
	}
	if v := f.site.battles.info(10011, time.Now()); !v.ok || v.cgs[seqMove] != "" {
		t.Errorf("zero-duration move listed: %+v", v)
	}
}

// The image bucket also applies to animations.
func TestBattleRateLimit(t *testing.T) {
	f := battleFixture(t, "en")
	f.site.media = newLimiter(1, 2)
	codes := []int{}
	for i := 0; i < 3; i++ {
		codes = append(codes, f.do(http.MethodGet, "/img/unit/860217-battle.png", nil).Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("codes: %v", codes)
	}
	if w := f.do(http.MethodGet, "/img/unit/860217.png", nil); w.Code != http.StatusTooManyRequests {
		t.Errorf("the thumbnail does not share the bucket: %d", w.Code)
	}
}

// Replaced files give another image, at the latest after imageTTL; an unreadable sheet
// removes the animation without breaking the unit page.
func TestBattleFilesChange(t *testing.T) {
	f := battleFixture(t, "en")
	first := f.get("/img/unit/860217-battle.png")
	f.image("unit/img/unit_anime_860217.png", testSheet(t, color.NRGBA{0, 0, 255, 255}))
	// The geometry is held in memory: during imageTTL, the old image is served.
	if w := f.get("/img/unit/860217-battle.png"); w.Header().Get("ETag") != first.Header().Get("ETag") {
		t.Error("image recomposed before imageTTL")
	}
	f.now = f.now.Add(imageTTL + time.Second)
	second := f.get("/img/unit/860217-battle.png")
	if second.Code != 200 || second.Header().Get("ETag") == first.Header().Get("ETag") || bytes.Equal(second.Body.Bytes(), first.Body.Bytes()) {
		t.Errorf("sheet replaced: %d, ETag %q", second.Code, second.Header().Get("ETag"))
	}
	if images, _, n := f.site.battles.stats(); n != 2 || images != 2 {
		t.Errorf("after the replacement: %d images, %d compositions", images, n)
	}

	// Unreadable sheet: 404, and the next unit page no longer cites the sprite.
	f.image("unit/img/unit_anime_860217.png", []byte("not a PNG"))
	f.now = f.now.Add(imageTTL + time.Second)
	wants(t, "unit page before the request", f.body("/units/860217", 200), "/img/unit/860217-battle.png")
	if w := f.get("/img/unit/860217-battle.png"); w.Code != http.StatusNotFound {
		t.Errorf("unreadable sheet: %d", w.Code)
	}
	if w := f.get("/img/unit/860217-battle-atk.png"); w.Code != http.StatusNotFound {
		t.Errorf("unreadable sheet, attack: %d", w.Code)
	}
	f.site.Invalidate()
	body := f.body("/units/860217", 200)
	refuses(t, "page of a unit with an unreadable sheet", body, "unit-sprite", "view-switch", "-battle")
	wants(t, "page of a unit with an unreadable sheet", body, `<img class="unit-art" src="/img/unit/860217-full.png"`)

	// Unreadable composition or sequence: the animation does not exist.
	g := battleFixture(t, "en")
	g.image("unit/cgs/unit_idle_cgs_860217.csv", []byte("0,0,0,\r\n"))
	g.image("unit/cgg/unit_cgg_10017.csv", []byte("0,3,1,2,\r\n"))
	for _, p := range []string{"/img/unit/860217-battle.png", "/img/unit/860217-battle-atk.png", "/img/unit/10017-battle.png"} {
		if w := g.get(p); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if _, _, n := g.site.battles.stats(); n != 0 {
		t.Errorf("%d compositions tried on unreadable files", n)
	}
}

// The cache is bounded in bytes: the least recently served images go.
func TestBattleCacheBound(t *testing.T) {
	f := battleFixture(t, "en")
	b := f.site.battles
	idle := f.get("/img/unit/860217-battle.png").Body.Len()
	still := f.get("/img/unit/860217-battle-still.png").Body.Len()
	atk := f.get("/img/unit/860217-battle-atk.png").Body.Len()
	// Room for two images out of three: the still image, the least recently served, is gone.
	b.mu.Lock()
	b.maxBytes = idle + atk
	b.mu.Unlock()
	f.get("/img/unit/860217-battle.png") // the idle becomes the most recent again
	move := f.get("/img/unit/860217-battle-move.png").Body.Len()
	images, size, n := b.stats()
	if size > idle+atk || images < 1 || n != 3 {
		t.Fatalf("cache: %d images, %d bytes (bound %d), %d compositions", images, size, idle+atk, n)
	}
	b.mu.Lock()
	_, hasStill := b.cache[imageKey{860217, kindStill}]
	_, hasIdle := b.cache[imageKey{860217, seqIdle}]
	_, hasMove := b.cache[imageKey{860217, seqMove}]
	b.mu.Unlock()
	if hasStill || !hasIdle || !hasMove {
		t.Errorf("still image kept %v, idle kept %v, move kept %v (bytes: %d, %d, %d, %d)", hasStill, hasIdle, hasMove, idle, still, atk, move)
	}
	// An evicted image is composed again.
	if w := f.get("/img/unit/860217-battle-still.png"); w.Code != 200 {
		t.Fatalf("still image evicted: %d", w.Code)
	}
	if _, _, n := b.stats(); n != 4 {
		t.Errorf("%d compositions after the eviction", n)
	}
	// An image heavier than maxEntry is served without being kept.
	b.mu.Lock()
	b.maxEntry = 10
	b.mu.Unlock()
	if w := f.get("/img/unit/10017-battle.png"); w.Code != 200 {
		t.Fatalf("image not kept: %d", w.Code)
	}
	b.mu.Lock()
	_, kept := b.cache[imageKey{10017, seqIdle}]
	b.mu.Unlock()
	if kept {
		t.Error("too heavy image kept")
	}
}

// Several requests for the same image make only one composition.
func TestBattleSingleFlight(t *testing.T) {
	f := battleFixture(t, "en")
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(still bool) {
			defer wg.Done()
			kind := seqIdle
			if still {
				kind = kindStill
			}
			img, err := f.site.battles.get(context.Background(), "test", 860217, kind, f.now)
			if err == nil && len(img.body) == 0 {
				err = fmt.Errorf("empty image")
			}
			errs <- err
		}(i%2 == 1)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if _, _, n := f.site.battles.stats(); n != 1 {
		t.Errorf("%d compositions for 16 simultaneous requests", n)
	}
}

// Capped compositions: when all the slots are taken for too long, 503 and the invitation
// to come back; the animation stays available afterwards.
func TestBattleBusy(t *testing.T) {
	f := battleFixture(t, "en")
	b := f.site.battles
	b.wait = 20 * time.Millisecond
	for i := 0; i < cap(b.sem); i++ {
		b.sem <- struct{}{}
	}
	w := f.get("/img/unit/860217-battle.png")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("slots taken: %d %v", w.Code, w.Header())
	}
	for i := 0; i < cap(b.sem); i++ {
		<-b.sem
	}
	if w := f.get("/img/unit/860217-battle.png"); w.Code != 200 {
		t.Errorf("slots released: %d", w.Code)
	}
	// A caller waiting for a composition in progress gives up when its request stops.
	b.sem <- struct{}{}
	if cap(b.sem) > 1 {
		b.sem <- struct{}{}
	}
	b.wait = time.Second
	done := make(chan error, 1)
	go func() {
		_, err := b.get(context.Background(), "test", 10017, seqIdle, f.now)
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		b.mu.Lock()
		n := len(b.jobs)
		b.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.get(ctx, "test", 10017, seqIdle, f.now); err != context.Canceled {
		t.Errorf("wait cancelled: %v", err)
	}
	for i := 0; i < cap(b.sem); i++ {
		<-b.sem
	}
	if err := <-done; err != nil {
		t.Errorf("composition after the wait: %v", err)
	}
}

// The unit page: the sprite placed on the artwork, the choice of the view and that of the
// sequence as native radio buttons; none of this without animation files.
func TestUnitBattle(t *testing.T) {
	f := battleFixture(t, "en")
	body := f.body("/units/860217", 200)
	wants(t, "unit page with sprite", body,
		`<section class="unit-hero under-header tint-fire" aria-labelledby="unit-title">`, `<div class="unit-visual">
    <div class="unit-stage light-el-fire">
      <span class="unit-ring" aria-hidden="true"><span class="unit-ring-disc"></span></span><img class="unit-art" src="/img/unit/860217-full.png" alt="Vargas, Fire God, full illustration" width="640" height="480" decoding="async" fetchpriority="high">`,
		`<div class="unit-sprite unit-sprite-idle fit-a5"><picture class="px-anim"><source media="(prefers-reduced-motion: reduce)" srcset="/img/unit/860217-battle-still.png">`+
			`<img src="/img/unit/860217-battle.png" alt="Vargas, Fire God, battle sprite" width="8" height="5" decoding="async" fetchpriority="low"></picture>`+
			`<img class="px-still" src="/img/unit/860217-battle-still.png" alt="Vargas, Fire God, battle sprite" width="8" height="5" loading="lazy" decoding="async"></div>`,
		`<div class="unit-sprite unit-sprite-atk fit-a5"><img src="/img/unit/860217-battle-atk.png" alt="Vargas, Fire God, attack animation" width="16" height="5" loading="lazy" decoding="async"></div>`,
		`<div class="unit-sprite unit-sprite-move fit-a5"><img src="/img/unit/860217-battle-move.png" alt="Vargas, Fire God, move animation" width="8" height="5" loading="lazy" decoding="async"></div>`,
		`<fieldset class="view-switch"><legend class="visually-hidden">View</legend>`,
		`<label class="view-opt"><input type="radio" name="unit-view" id="unit-view-art" value="art" checked><span>Artwork</span></label>`,
		`<label class="view-opt"><input type="radio" name="unit-view" id="unit-view-battle" value="battle"><span>Battle</span></label>`,
		`<fieldset class="seq-switch"><legend class="visually-hidden">Battle animation</legend>`,
		`<label class="seq-opt"><input type="radio" name="unit-seq" id="unit-seq-idle" value="idle" checked><span>Idle</span></label>`,
		`<label class="seq-opt"><input type="radio" name="unit-seq" id="unit-seq-atk" value="atk"><span>Attack</span></label>`,
		`<label class="seq-opt"><input type="radio" name="unit-seq" id="unit-seq-move" value="move"><span>Move</span></label>`,
		"</fieldset>\n    </div>\n    <div class=\"unit-hero-body\">")
	if n := strings.Count(body, `type="radio"`); n != 5 {
		t.Errorf("%d radio buttons", n)
	}
	refuses(t, "unit page with sprite", body, "battle-only", "style=", "<script>")

	wants(t, "unit page with sprite (fr)", f.body("/units/860217?lang=fr", 200),
		`<legend class="visually-hidden">Vue</legend>`, `<span>Illustration</span>`, `<span>Combat</span>`,
		`<legend class="visually-hidden">Animation de combat</legend>`, `<span>Attente</span>`, `<span>Attaque</span>`, `<span>Mouvement</span>`,
		`alt="Vargas, Fire God, sprite de combat"`, `alt="Vargas, Fire God, animation d&#39;attaque"`, `alt="Vargas, Fire God, animation de déplacement"`)

	// Without artwork: the sprite fills the stage, without a view choice; a single sequence:
	// without a sequence choice.
	body = f.body("/units/10017", 200)
	wants(t, "unit page without artwork", body, `<div class="unit-visual battle-only">`, `<span class="unit-stage-fallback" aria-hidden="true">`,
		`<img src="/img/unit/10017-battle.png" alt="Vargas, battle sprite" width="8" height="5" decoding="async" fetchpriority="low">`)
	refuses(t, "unit page without artwork", body, "view-switch", "seq-switch", `type="radio"`, "unit-sprite-atk")

	// Without animation files: the scene alone (the artwork on its circle), no sprite, no choice.
	plain := newFixture(t, "en", nil)
	body = plain.body("/units/860217", 200)
	wants(t, "unit page without sprite", body, `<div class="unit-visual">
    <div class="unit-stage light-el-fire">
      <span class="unit-ring" aria-hidden="true"><span class="unit-ring-disc"></span></span><img class="unit-art" src="/img/unit/860217-full.png" alt="Vargas, Fire God, full illustration" width="640" height="480" decoding="async" fetchpriority="high"></div>
    </div>
    <div class="unit-hero-body">`)
	refuses(t, "unit page without sprite", body, "battle-only", "unit-sprite", "view-switch", "seq-switch", "-battle", `type="radio"`)

	// The geometry is held in memory: a second render reads no file.
	f.site.Invalidate()
	f.body("/units/860217", 200)
	finds := f.finds
	f.site.Invalidate()
	f.body("/units/860217", 200)
	if f.finds != finds {
		t.Errorf("%d file lookups on the second render", f.finds-finds)
	}
	if _, _, n := f.site.battles.stats(); n != 0 {
		t.Errorf("%d compositions to render unit pages", n)
	}
}

func TestSpriteFit(t *testing.T) {
	for _, tc := range []struct {
		w, h int
		want string
	}{
		{8, 5, " fit-a5"},                          // tiny: capped at 5
		{60, 60, " fit-a4 fit-b5"},                 // 274/60 = 4, then 312/60 = 5
		{120, 100, " fit-a2 fit-d3 fit-f4 fit-h5"}, // 274, 380, 495, 672 pixels of room
		{146, 133, " fit-b2 fit-e3 fit-g4"},        // 860978: 2 times from a 360 px phone
		{140, 160, " fit-c2 fit-f3 fit-h4"},        // 10017: the height decides; 2 times at 375 px
		{264, 264, " fit-g2"},                      // at scale 1 up to the 620 stage
		{300, 188, " fit-soft fit-crisp-b fit-h2"}, // an attack: shrunk below 312 pixels of room
		{482, 319, " fit-soft fit-crisp-f"},        // shrunk up to the 516 stage
		{1186, 740, " fit-soft"},                   // the largest: always shrunk
	} {
		if got := spriteFit(tc.w, tc.h); got != tc.want {
			t.Errorf("spriteFit(%d, %d) = %q, want %q", tc.w, tc.h, got, tc.want)
		}
	}
}

func TestSpriteMini(t *testing.T) {
	for _, tc := range []struct {
		w, h int
		want string
	}{
		{8, 5, ""},
		{131, 131, ""},                        // 46 % of 286: fits everywhere
		{146, 133, " mini-soft mini-crisp-b"}, // 860978: fits from 326 (149 pixels)
		{140, 160, " mini-soft mini-crisp-d"}, // 10017: from 396 (182 pixels)
		{320, 200, " mini-soft mini-crisp-h"}, // the widest: from 700 (322 pixels)
		{330, 100, " mini-soft"},              // never at its real size
	} {
		if got := spriteMini(tc.w, tc.h); got != tc.want {
			t.Errorf("spriteMini(%d, %d) = %q, want %q", tc.w, tc.h, got, tc.want)
		}
	}
}

// The tiers of the scale are written twice: in stageTiers and in the container queries of
// public-unit.css. They must stay the same.
func TestStageTiersMatchCSS(t *testing.T) {
	css, err := os.ReadFile("../web/static/css/public-unit.css")
	if err != nil {
		t.Fatal(err)
	}
	var mins []int
	for _, m := range regexp.MustCompile(`@container unit-stage \(min-width: (\d+)px\) \{([^\n]*)\}`).FindAllStringSubmatch(string(css), -1) {
		n, _ := strconv.Atoi(m[1])
		mins = append(mins, n)
		tier := string(rune('a' + len(mins)))
		for z := 2; z <= maxSpriteZoom; z++ {
			if want := fmt.Sprintf(".fit-%s%d { --fit: %d; }", tier, z, z); !strings.Contains(m[2], want) {
				t.Errorf("tier %d px: %q missing", n, want)
			}
		}
		for _, want := range []string{".fit-crisp-" + tier + " { --crisp: pixelated; }", ".mini-crisp-" + tier + " { --mini: pixelated; }"} {
			if !strings.Contains(m[2], want) {
				t.Errorf("tier %d px: %q missing", n, want)
			}
		}
		if strings.Contains(m[2], fmt.Sprintf(".fit-%s%d ", tier, maxSpriteZoom+1)) {
			t.Errorf("tier %d px: scale beyond %d", n, maxSpriteZoom)
		}
	}
	if len(mins) != len(stageTiers)-1 {
		t.Fatalf("%d tiers in public-unit.css, %d in stageTiers", len(mins)+1, len(stageTiers))
	}
	for i, n := range mins {
		if n != stageTiers[i+1] {
			t.Errorf("tier %d: %d px in public-unit.css, %d in stageTiers", i+1, n, stageTiers[i+1])
		}
	}
	for z := 2; z <= maxSpriteZoom; z++ {
		if want := fmt.Sprintf(".fit-a%d { --fit: %d; }", z, z); !strings.Contains(string(css), want) {
			t.Errorf("base tier: %q missing", want)
		}
	}
	// The share of the stage left to the sprite: 2 % margin on each side.
	if !strings.Contains(string(css), "inset: 2%;") || stageInner != 0.96 {
		t.Error("the sprite margin in the stage (2 percent) no longer matches stageInner")
	}
	if !strings.Contains(string(css), "max-width: 46cqw;") || !strings.Contains(string(css), "max-height: 46cqh;") || stageMini != 0.46 {
		t.Error("the share of the stage left to the small sprite (46 percent) no longer matches stageMini")
	}
}
