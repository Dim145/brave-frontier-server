package webpublic

// Battle animation of the units. The game has no ready-made image of it: each unit has a
// sheet of pieces, the composition of its frames (CGG) and its sequences (CGS).
// internal/unitanim composes an animated PNG (APNG) from them, which the site serves itself,
// like the other unit images: without a cookie, from the content (disk or bucket), never
// written to disk nor versioned.
//
//	/img/unit/<id>-battle.png          the idle sequence, looped
//	/img/unit/<id>-battle-atk.png      the attack
//	/img/unit/<id>-battle-move.png     the movement
//	/img/unit/<id>-battle-still.png    the still image: the first step of the idle
//
// Composition is costly (decoding the sheet, dozens of frames): the result is kept in
// memory, bounded in bytes; the same image is composed only once at a time, and the number
// of simultaneous compositions is capped, so that the site never takes the processor from
// the game. A unit page cites the animation only if its files can be read.

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/unitanim"
	"bfserver/internal/web"
)

// Sequences of a unit, in the order of the unit page.
const (
	seqIdle = iota
	seqAtk
	seqMove
	seqCount
	// kindStill: the still image, composed with the idle.
	kindStill = seqCount
)

var seqNames = [seqCount]string{"idle", "atk", "move"}

const (
	// maxBattleMemo: units whose geometry is held in memory (reset beyond that).
	maxBattleMemo = 4096
	// maxBattleBytes: bytes of composed images kept; maxBattleEntry: beyond that, an image
	// is served without being kept.
	maxBattleBytes = 32 << 20
	maxBattleEntry = 4 << 20
	// battleWait: longest wait for a composition turn; beyond that, 503.
	battleWait = 8 * time.Second
	// battleRate, battleBurst: new compositions per second and per address (web.RateKey), and
	// their burst (batch 128, review 5-02: a client browsing more animations than the cache
	// keeps triggered a composition on every request). A unit page in "Battle" view asks for
	// three; an image kept or already being composed does not count.
	battleRate  = 1
	battleBurst = 12
	// attackPause: the pause added at the end of an attack, in sixtieths of a second (0.7 s):
	// the game plays it once, the site in a loop.
	attackPause = 42
	// Sizes read at most: a CSV of the game weighs 110 KiB at most, a sheet 1.2 MiB.
	maxBattleCSV   = 2 << 20
	maxBattleSheet = 16 << 20
)

var (
	errNoBattle   = errors.New("animation missing")
	errBattleBusy = errors.New("too many compositions in progress")
	errBattleRate = errors.New("too many compositions requested by this address")
)

func animeRel(id int32) string { return "unit/img/unit_anime_" + strconv.Itoa(int(id)) + ".png" }
func cggRel(id int32) string   { return "unit/cgg/unit_cgg_" + strconv.Itoa(int(id)) + ".csv" }
func cgsRel(seq int, id int32) string {
	return "unit/cgs/unit_" + seqNames[seq] + "_cgs_" + strconv.Itoa(int(id)) + ".csv"
}

// battleSrc returns the address of the sequence seq; battleStillSrc that of the still image.
func battleSrc(id int32, seq int) string {
	if seq == seqIdle {
		return "/img/unit/" + strconv.Itoa(int(id)) + "-battle.png"
	}
	return "/img/unit/" + strconv.Itoa(int(id)) + "-battle-" + seqNames[seq] + ".png"
}
func battleStillSrc(id int32) string {
	return "/img/unit/" + strconv.Itoa(int(id)) + "-battle-still.png"
}

// battleKind returns the kind of image the end of a name "<id>-battle…" designates, false if
// it is not one.
func battleKind(suffix string) (int, bool) {
	switch suffix {
	case "":
		return seqIdle, true
	case "-still":
		return kindStill, true
	}
	for seq := seqAtk; seq < seqCount; seq++ {
		if suffix == "-"+seqNames[seq] {
			return seq, true
		}
	}
	return 0, false
}

// battleInfo is what the site knows of a unit's animation without composing it.
type battleInfo struct {
	at     time.Time
	ok     bool // sheet, composition and idle sequence readable
	sheet  string
	cgg    string
	cgs    [seqCount]string // "": sequence missing or unreadable
	layout [seqCount]unitanim.Layout
	sig    string // identity of the files: a composed image is valid only for it
}

type battleKey struct {
	id   int32
	kind int
}

// battleImage is a composed image.
type battleImage struct {
	key  battleKey
	sig  string
	body []byte
	etag string
}

// battleJob is a composition in progress; those who ask for the same image wait for it.
type battleJob struct {
	done   chan struct{}
	images []*battleImage
	err    error
}

// battles holds the composed battle animations, kept in memory.
type battles struct {
	finder web.ArtFinder
	log    *slog.Logger
	sem    chan struct{} // simultaneous compositions
	budget *limiter      // new compositions per address (battleRate, battleBurst)
	// Bounds (maxBattleBytes, maxBattleEntry, battleWait); the tests tighten them.
	maxBytes, maxEntry int
	wait               time.Duration

	mu    sync.Mutex
	memo  map[int32]battleInfo
	cache map[battleKey]*list.Element // value: *battleImage
	order *list.List                  // from the most recently served to the oldest
	bytes int
	jobs  map[battleKey]*battleJob

	composed int // compositions made (tests, log)
}

func newBattles(f web.ArtFinder, log *slog.Logger) *battles {
	slots := 1
	if runtime.GOMAXPROCS(0) >= 4 {
		slots = 2
	}
	return &battles{finder: f, log: log, sem: make(chan struct{}, slots), budget: newLimiter(battleRate, battleBurst), maxBytes: maxBattleBytes, maxEntry: maxBattleEntry, wait: battleWait,
		memo: map[int32]battleInfo{}, cache: map[battleKey]*list.Element{}, order: list.New(), jobs: map[battleKey]*battleJob{}}
}

// readSmall reads a file of the content if it does not exceed max bytes.
func readSmall(p string, max int64) ([]byte, fs.FileInfo, error) {
	st, err := storage.Stat(p)
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > max {
		return nil, nil, errNoBattle
	}
	b, err := storage.ReadFile(p)
	return b, st, err
}

// info returns the geometry of the unit's sequences, recorded on demand and held imageTTL.
func (b *battles) info(id int32, now time.Time) battleInfo {
	if b == nil || b.finder == nil {
		return battleInfo{}
	}
	b.mu.Lock()
	if v, ok := b.memo[id]; ok && !now.Before(v.at) && now.Sub(v.at) < imageTTL {
		b.mu.Unlock()
		return v
	}
	b.mu.Unlock()
	v := b.measure(id)
	v.at = now
	b.mu.Lock()
	if len(b.memo) >= maxBattleMemo {
		b.memo = map[int32]battleInfo{}
	}
	b.memo[id] = v
	b.mu.Unlock()
	return v
}

// measure reads the composition and the sequences of the unit (not the sheet, of which only
// the presence is recorded).
func (b *battles) measure(id int32) battleInfo {
	var v battleInfo
	sheet, ok := b.finder.Find(animeRel(id))
	if !ok {
		return v
	}
	cggPath, ok := b.finder.Find(cggRel(id))
	if !ok {
		return v
	}
	sig := sha256.New()
	stamp := func(p string, st fs.FileInfo) {
		sig.Write([]byte(p + "\x00" + strconv.FormatInt(st.Size(), 10) + "\x00" + strconv.FormatInt(st.ModTime().UnixNano(), 10) + "\x00" + storage.ETag(st) + "\n"))
	}
	st, err := storage.Stat(sheet)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxBattleSheet {
		return v
	}
	stamp(sheet, st)
	cgg, st, err := readSmall(cggPath, maxBattleCSV)
	if err != nil {
		return v
	}
	stamp(cggPath, st)
	frames, err := unitanim.ParseCGG(cgg)
	if err != nil {
		return v
	}
	for seq := 0; seq < seqCount; seq++ {
		p, ok := b.finder.Find(cgsRel(seq, id))
		if !ok {
			continue
		}
		cgs, st, err := readSmall(p, maxBattleCSV)
		if err != nil {
			continue
		}
		l, err := unitanim.Measure(frames, cgs)
		// A sequence none of whose steps lasts (the walk of 10011): a still image, which the
		// unit page does not show as an animation (batch UN3: nothing changes for the site).
		if err != nil || l.Ticks == 0 {
			continue
		}
		stamp(p, st)
		v.cgs[seq], v.layout[seq] = p, l
	}
	if v.cgs[seqIdle] == "" {
		return battleInfo{}
	}
	v.ok, v.sheet, v.cgg, v.sig = true, sheet, cggPath, hex.EncodeToString(sig.Sum(nil)[:12])
	return v
}

// forget: the unit has no renderable animation (unreadable sheet); we do not retry before
// imageTTL.
func (b *battles) forget(id int32, now time.Time) {
	b.mu.Lock()
	b.memo[id] = battleInfo{at: now}
	b.mu.Unlock()
}

// lookup returns the image kept under key, if it is still valid for these files.
func (b *battles) lookup(key battleKey, sig string) *battleImage {
	el := b.cache[key]
	if el == nil {
		return nil
	}
	img := el.Value.(*battleImage)
	if img.sig != sig {
		b.drop(el)
		return nil
	}
	b.order.MoveToFront(el)
	return img
}

func (b *battles) drop(el *list.Element) {
	img := b.order.Remove(el).(*battleImage)
	delete(b.cache, img.key)
	b.bytes -= len(img.body)
}

// keep keeps the image; the least recently served ones go to stay under maxBattleBytes.
func (b *battles) keep(img *battleImage) {
	if len(img.body) > b.maxEntry {
		return
	}
	if el := b.cache[img.key]; el != nil {
		b.drop(el)
	}
	b.cache[img.key] = b.order.PushFront(img)
	b.bytes += len(img.body)
	for b.bytes > b.maxBytes {
		b.drop(b.order.Back())
	}
}

// get returns the image kind of the unit: from the cache, otherwise composed (only once,
// even when asked for by several). ip: the key of the client's address, whose budget of new
// compositions is debited (errBattleRate beyond it).
func (b *battles) get(ctx context.Context, ip string, id int32, kind int, now time.Time) (*battleImage, error) {
	v := b.info(id, now)
	seq := kind
	if kind == kindStill {
		seq = seqIdle
	}
	if !v.ok || v.cgs[seq] == "" {
		return nil, errNoBattle
	}
	key, jobKey := battleKey{id, kind}, battleKey{id, seq}
	b.mu.Lock()
	if img := b.lookup(key, v.sig); img != nil {
		b.mu.Unlock()
		return img, nil
	}
	job := b.jobs[jobKey]
	lead := job == nil
	if lead {
		if !b.budget.allow(ip, now) {
			b.mu.Unlock()
			return nil, errBattleRate
		}
		job = &battleJob{done: make(chan struct{})}
		b.jobs[jobKey] = job
	}
	b.mu.Unlock()

	if lead {
		func() {
			// Whatever happens, those waiting are released: a game file that the composition
			// would not support must not block anyone.
			defer func() {
				if p := recover(); p != nil {
					job.images, job.err = nil, fmt.Errorf("composition interrupted: %v", p)
				}
				b.mu.Lock()
				delete(b.jobs, jobKey)
				for _, img := range job.images {
					b.keep(img)
				}
				b.mu.Unlock()
				if job.err != nil && !errors.Is(job.err, errBattleBusy) {
					b.forget(id, now)
					if b.log != nil {
						b.log.Warn("public site: unreadable battle animation, discarded", "unit", id, "sequence", seqNames[seq], "error", job.err)
					}
				}
				close(job.done)
			}()
			job.images, job.err = b.compose(id, seq, v)
		}()
	} else {
		select {
		case <-job.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if job.err != nil {
		return nil, job.err
	}
	for _, img := range job.images {
		if img.key == key {
			return img, nil
		}
	}
	return nil, errNoBattle
}

// compose reads the files of the unit and returns the sequence seq (and the still image,
// with the idle), in its turn.
func (b *battles) compose(id int32, seq int, v battleInfo) ([]*battleImage, error) {
	wait := time.NewTimer(b.wait)
	defer wait.Stop()
	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	case <-wait.C:
		return nil, errBattleBusy
	}
	start := time.Now()
	sheet, err := storage.ReadFile(v.sheet)
	if err != nil {
		return nil, err
	}
	cgg, err := storage.ReadFile(v.cgg)
	if err != nil {
		return nil, err
	}
	cgs, err := storage.ReadFile(v.cgs[seq])
	if err != nil {
		return nil, err
	}
	sprite, err := unitanim.New(sheet, cgg)
	if err != nil {
		return nil, err
	}
	q, err := sprite.Sequence(cgs)
	if err != nil {
		return nil, err
	}
	if seq == seqAtk {
		q.Pause(attackPause)
	}
	image := func(kind int, body []byte) *battleImage {
		sum := sha256.Sum256(body)
		return &battleImage{key: battleKey{id, kind}, sig: v.sig, body: body, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
	}
	out := []*battleImage{image(seq, q.APNG())}
	if seq == seqIdle {
		out = append(out, image(kindStill, q.Still()))
	}
	b.mu.Lock()
	b.composed++
	b.mu.Unlock()
	if b.log != nil {
		b.log.Debug("public site: battle animation composed", "unit", id, "sequence", seqNames[seq], "steps", q.Len(),
			"width", q.Layout.W, "height", q.Layout.H, "bytes", len(out[0].body), "ms", time.Since(start).Milliseconds())
	}
	return out, nil
}

// serve handles /img/unit/<id>-battle….png. 404 without a body if the unit does not have
// this animation, 503 if too many compositions are already waiting, 429 if the address ip
// has used up its budget of new compositions.
func (b *battles) serve(w http.ResponseWriter, r *http.Request, ip string, id int32, kind int, now time.Time) {
	h := w.Header()
	if b == nil || b.finder == nil {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	img, err := b.get(r.Context(), ip, id, kind, now)
	switch {
	case err == nil:
	case errors.Is(err, errBattleRate):
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case errors.Is(err, errBattleBusy), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Retry-After", "2")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	default:
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", "public, max-age=86400")
	h.Set("ETag", img.etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(img.body))
}

// stats returns images kept, their bytes, compositions made (tests).
func (b *battles) stats() (images, bytes, composed int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.cache), b.bytes, b.composed
}

// ---- The unit page ----

// Reference widths of the stage of a unit page (its content box, border removed), in
// pixels: those of the container queries of public.css ("@container unit-stage
// (min-width: …)"), in the same order. The first one is the assumed floor (a 320 px phone);
// the following ones fall just under the common stages: phones of 360, 375 and 430 px, two
// columns, 1280 px screen, 768 px tablet.
var stageTiers = [...]int{286, 326, 340, 396, 460, 516, 620, 700}

const (
	// stageInner: the share of the square stage left to the sprite between its margins (2 % on
	// each side: the frame of a sprite already has its transparent edges).
	stageInner = 0.96
	// maxSpriteZoom: the strongest enlargement.
	maxSpriteZoom = 5
	// stageMini: the share of the stage that the small sprite, placed on the artwork, does
	// not exceed ("max-width: 46cqw" in public.css).
	stageMini = 0.46
)

// spriteFit returns the classes that give the sprite of w x h pixels, for each stage width,
// the largest integer scale that fits ("fit-<tier><scale>", written only when the scale
// changes). A sprite that does not fit even at scale 1 is shrunk, hence smoothed:
// "fit-soft", up to the tier "fit-crisp-<tier>" where it fits.
func spriteFit(w, h int) string {
	var b strings.Builder
	prev, soft := 1, false
	for i, side := range stageTiers {
		room := int(float64(side) * stageInner)
		n := min(room/w, room/h, maxSpriteZoom)
		tier := string(rune('a' + i))
		if n == 0 {
			if i == 0 {
				soft = true
				b.WriteString(" fit-soft")
			}
			continue
		}
		if soft {
			soft = false
			b.WriteString(" fit-crisp-" + tier)
		}
		if n != prev {
			b.WriteString(" fit-" + tier + strconv.Itoa(n))
			prev = n
		}
	}
	return b.String()
}

// spriteMini returns the classes of the small sprite placed on the artwork. At its real
// size, it is sharp; larger than its share of the stage, it is shrunk, hence smoothed:
// "mini-soft", up to the tier "mini-crisp-<tier>" where it fits.
func spriteMini(w, h int) string {
	for i, side := range stageTiers {
		if room := int(float64(side) * stageMini); w <= room && h <= room {
			if i == 0 {
				return ""
			}
			return " mini-soft mini-crisp-" + string(rune('a'+i))
		}
	}
	return " mini-soft"
}

// spriteView is a sequence on the unit page.
type spriteView struct {
	Seq   string // idle, atk, move
	Label string
	Src   string
	Alt   string
	W, H  int
	Fit   string // scale classes, preceded by a space
}

// battleView is the battle animation on the page of a unit.
type battleView struct {
	Idle   spriteView
	Still  string       // still image, shown to whoever asks for less motion
	Others []spriteView // attack, movement
	Seqs   []spriteView // all of them, for the choice of the sequence (empty if there is only the idle)
}

// battle returns the battle animation of the unit, nil if its files are missing or cannot be
// read.
func (c *pageCtx) battle(id int32, name string) *battleView {
	info := c.s.battles.info(id, c.now)
	if !info.ok {
		return nil
	}
	v := &battleView{Still: battleStillSrc(id)}
	for seq := 0; seq < seqCount; seq++ {
		if info.cgs[seq] == "" {
			continue
		}
		l := info.layout[seq]
		s := spriteView{Seq: seqNames[seq], Label: c.t("unit.seq." + seqNames[seq]), Src: battleSrc(id, seq),
			Alt: c.t("unit.sprite."+seqNames[seq], name), W: l.W, H: l.H, Fit: spriteFit(l.W, l.H)}
		if seq == seqIdle {
			s.Fit += spriteMini(l.W, l.H)
			v.Idle = s
		} else {
			v.Others = append(v.Others, s)
		}
		v.Seqs = append(v.Seqs, s)
	}
	if len(v.Others) == 0 {
		v.Seqs = nil
	}
	return v
}
