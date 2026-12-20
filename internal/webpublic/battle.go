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
// Composition is costly (decoding the sheet, dozens of frames): the result is kept in an
// imageStore (imgstore.go), bounded in bytes; the same image is composed only once at a time,
// and the compositions take the site's few build turns, so that the site never takes the
// processor from the game. A unit page cites the animation only if its files can be read.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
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

var errNoBattle = errors.New("animation missing")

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

// battles holds the composed battle animations, kept in its store (bounds maxBattleBytes,
// maxBattleEntry, battleWait; budget battleRate, battleBurst), under keys {unit, kind}.
type battles struct {
	*imageStore
	finder web.ArtFinder
	log    *slog.Logger
	memo   map[int32]battleInfo // guarded by the store's mu
}

// newBattles: sem is the site's build turns.
func newBattles(f web.ArtFinder, log *slog.Logger, sem chan struct{}) *battles {
	return &battles{imageStore: newImageStore(sem, newLimiter(battleRate, battleBurst), maxBattleBytes, maxBattleEntry, battleWait),
		finder: f, log: log, memo: map[int32]battleInfo{}}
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

// get returns the image kind of the unit: from the cache, otherwise composed (only once,
// even when asked for by several). ip: the key of the client's address, whose budget of new
// compositions is debited (errBattleRate beyond it).
func (b *battles) get(ctx context.Context, ip string, id int32, kind int, now time.Time) (*builtImage, error) {
	return b.fetch(ctx, ip, id, kind, now, true)
}

// fetch is get; charge: debit the address's budget for a new composition (the warm-up of the
// home page's party does not: it composes on behalf of no visitor).
func (b *battles) fetch(ctx context.Context, ip string, id int32, kind int, now time.Time, charge bool) (*builtImage, error) {
	v := b.info(id, now)
	seq := kind
	if kind == kindStill {
		seq = seqIdle
	}
	if !v.ok || v.cgs[seq] == "" {
		return nil, errNoBattle
	}
	return b.imageStore.get(ctx, ip, imageKey{id, kind}, imageKey{id, seq}, v.sig, charge, b.wait, now,
		func() ([]*builtImage, error) { return b.compose(id, seq, v) },
		// A game file that the composition does not support: not retried before imageTTL.
		func(err error) {
			b.forget(id, now)
			if b.log != nil {
				b.log.Warn("public site: unreadable battle animation, discarded", "unit", id, "sequence", seqNames[seq], "error", err)
			}
		})
}

// compose reads the files of the unit and returns the sequence seq (and the still image,
// with the idle); run in a build turn.
func (b *battles) compose(id int32, seq int, v battleInfo) ([]*builtImage, error) {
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
	out := []*builtImage{newBuiltImage(imageKey{id, seq}, v.sig, q.APNG())}
	if seq == seqIdle {
		out = append(out, newBuiltImage(imageKey{id, kindStill}, v.sig, q.Still()))
	}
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
	case errors.Is(err, errBuildRate):
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case errors.Is(err, errBuildBusy), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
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

// ---- Warm-up of the home page's party ----
//
// The battle hero of the home page cites up to six idle sprites at once: on a cold cache, the
// first visitor would ask for six new compositions and the per-address budget would answer
// 429. The site composes them itself, in the background: at start, then whenever the home page
// is rendered again (a new party, a new content generation) and every warmEvery. One
// composition at a time, outside any address budget, never blocking a request; stopped with
// the context given to Start.

// warmEvery is the period of the background check of the party's sprites.
const warmEvery = imageTTL

// warm composes the idle (and its still image) and the attack of each unit that are not kept
// yet; returns how many it composed. A unit without animation is skipped.
func (b *battles) warm(ctx context.Context, ids []int32, now func() time.Time) int {
	if b == nil || b.finder == nil {
		return 0
	}
	n := 0
	for _, id := range ids {
		for _, kind := range []int{seqIdle, seqAtk} {
			if ctx.Err() != nil {
				return n
			}
			at := now()
			v := b.info(id, at)
			if !v.ok || v.cgs[kind] == "" {
				continue
			}
			if b.kept(imageKey{id, kind}, v.sig) {
				continue
			}
			if _, err := b.fetch(ctx, "", id, kind, at, false); err == nil {
				n++
			}
		}
	}
	return n
}

// Start runs the warm-up of the party's sprites and of the downscaled artwork the home page
// and the featured gates cite (artsmall.go) until ctx ends, and returns a channel closed
// when it has stopped. Called by the server after New; a site never started simply composes
// on demand. A second call starts nothing and returns the same channel.
func (s *Site) Start(ctx context.Context) <-chan struct{} {
	s.startOnce.Do(func() {
		s.warmDone = make(chan struct{})
		go func() {
			defer close(s.warmDone)
			tick := time.NewTicker(warmEvery)
			defer tick.Stop()
			for {
				w := s.world(ctx, s.cfg.Now())
				ids := s.partyIDs(w)
				if len(ids) > 0 {
					if n := s.battles.warm(ctx, ids, s.cfg.Now); n > 0 {
						s.log.Debug("public site: party sprites composed in advance", "images", n)
					}
				}
				if n := s.small.warm(ctx, s.artIDs(w, ids), s.cfg.Now); n > 0 {
					s.log.Debug("public site: artwork downscaled in advance", "units", n)
				}
				select {
				case <-ctx.Done():
					return
				case <-s.warmKick:
				case <-tick.C:
				}
			}
		}()
	})
	return s.warmDone
}

// kickWarm asks the warm-up to check the party again (without waiting).
func (s *Site) kickWarm() {
	select {
	case s.warmKick <- struct{}{}:
	default:
	}
}

// ---- The unit page ----

// Reference widths of the stage of a unit page (its content box, border removed), in
// pixels: those of the container queries of public-unit.css ("@container unit-stage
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
	// not exceed ("max-width: 46cqw" in public-unit.css).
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
