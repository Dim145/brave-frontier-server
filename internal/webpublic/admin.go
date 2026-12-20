package webpublic

// What the admin reads from the site ("Public site" page, internal/webadmin/publicsite):
// the site in service, what it shows at the moment, its caches, and the means to flush them.
// Nothing here serves a page.

import (
	"context"
	"sync/atomic"

	"bfserver/internal/bounty"
	"bfserver/internal/catalog"
)

// current is the last site prepared by New (only one per process outside tests).
var current atomic.Pointer[Site]

// Current returns the public site in service; nil if it is disabled (BF_WEB_PUBLIC=false).
func Current() *Site { return current.Load() }

// GateShown is a gate that has a pool, and its state: the site shows it if it is Visible
// (what the game hides, the site hides).
type GateShown struct {
	ID    int32
	Title string
	State catalog.GateState
}

// Overview is the site at an instant, for the admin.
type Overview struct {
	Lang    string // default language (BF_WEB_LANG)
	BaseURL string // public address (BF_WEB_BASE_URL), without a trailing slash; "": unknown
	// Indexing: indexing is open; IndexingForced: by the configuration, and not by the text
	// site.indexing.
	Indexing       bool
	IndexingForced bool

	Gates      []GateShown // in the order of the catalog
	Units      int         // named units: those the list shows
	UnitsTotal int
	Posts      int      // visible announcements
	FreePages  []string // free pages served under /p/: the fixed ones, then those in the database

	Cached   int // pages kept by the render cache
	CacheMax int
	// Battle animations: composed images kept, their bytes, the bound, and the number of
	// compositions made since startup.
	BattleImages   int
	BattleBytes    int
	BattleMax      int
	BattleComposed int
	// Downscaled artwork: copies kept (SmallPinned of them pinned by the warm-up), their
	// bytes, the bound of the copies not pinned, and the builds made since startup.
	SmallImages int
	SmallPinned int
	SmallBytes  int
	SmallMax    int
	SmallBuilt  int

	// Obtain: the "where to get it" index of captures and rewards (size, cost).
	Obtain catalog.ObtainStats

	// Bounty: the bounties page is enabled; BountyAuto: its automatic section too. The numbers
	// of bounties per state are known only if the page is enabled (disabled, the site does
	// not read the bounties).
	Bounty        bool
	BountyAuto    bool
	Bounties      int
	BountyWanted  int
	BountyPartial int
	BountyFound   int
}

// Overview returns what the site shows now and the state of its caches. Reads the world of
// the moment (texts reloaded at most every 30 s): no extra query per call.
func (s *Site) Overview(ctx context.Context) Overview {
	now := s.cfg.Now()
	w := s.world(ctx, now)
	c := &pageCtx{s: s, w: w, lang: s.cfg.Lang, now: now}
	o := Overview{Lang: s.cfg.Lang, BaseURL: s.cfg.BaseURL, Indexing: c.indexing(), IndexingForced: s.cfg.Indexing,
		Units: w.namedUnits(), UnitsTotal: len(w.snap.Units()), Posts: len(w.posts), Cached: s.cache.len(), CacheMax: maxCached,
		BattleMax: maxBattleBytes, SmallMax: maxSmallBytes}
	states := w.gateStates()
	for _, g := range w.snap.Gates() {
		if st, ok := states[g.ID]; ok {
			o.Gates = append(o.Gates, GateShown{ID: g.ID, Title: g.Title, State: st})
		}
	}
	for _, slug := range append(append([]string(nil), fixedPages...), w.texts.free...) {
		if _, _, _, ok := c.text("page." + slug); ok {
			o.FreePages = append(o.FreePages, slug)
		}
	}
	if s.battles != nil {
		o.BattleMax = s.battles.maxBytes
		o.BattleImages, o.BattleBytes, o.BattleComposed = s.battles.stats()
	}
	if s.small != nil {
		o.SmallMax = s.small.maxBytes
		o.SmallImages, o.SmallBytes, o.SmallBuilt = s.small.stats()
		o.SmallPinned, _ = s.small.pinStats()
	}
	o.Obtain = w.snap.ObtainStats(now)
	if w.bounties != nil {
		o.Bounty, o.BountyAuto, o.Bounties = true, s.flagIn(w.texts, keyBountyAuto), len(w.bounties.notices)
		for _, n := range w.bounties.notices {
			switch n.State {
			case bounty.StateFound:
				o.BountyFound++
			case bounty.StatePartial:
				o.BountyPartial++
			default:
				o.BountyWanted++
			}
		}
	}
	return o
}

// PageSlugs returns the pages served under /p/: the fixed pages (those that have a default
// text), then the free pages named by the database keys keys ("page.<address>"), sorted;
// neither the in-game pages nor an invalid address.
func PageSlugs(keys []string) []string {
	rows := make([]StoredText, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, StoredText{Key: k, Lang: "en"})
	}
	return append(append([]string(nil), fixedPages...), newTextSet(rows).free...)
}

// Flush empties everything the site keeps in memory: the world, the texts, the state
// counters, the rendered pages (Invalidate), and also what it knows of the content images,
// the composed battle animations, the downscaled artwork and the "where to get it" index of the catalog. The next
// request reloads everything: a change (text, announcement, replaced file, hand-made
// battle) shows at once. The files are not touched.
func (s *Site) Flush() {
	s.Invalidate()
	s.images.reset()
	s.battles.reset()
	s.small.reset()
	catalog.ResetObtain()
	s.kickWarm() // the party's sprites and the pinned copies, built again at once
}

// reset forgets the recorded files (presence, dimensions).
func (im *images) reset() {
	if im == nil {
		return
	}
	im.mu.Lock()
	im.memo = map[string]imageInfo{}
	im.mu.Unlock()
}

// reset forgets the recorded geometries and the composed images; a composition in progress
// finishes and keeps its own. The count of compositions is not reset to zero.
func (b *battles) reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.memo = map[int32]battleInfo{}
	b.mu.Unlock()
	b.clear()
}
