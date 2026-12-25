package webpublic

// world is everything the rendering of a page depends on at a given instant, apart from the
// state counters: the catalog snapshot, the game calendar (week, rollovers, windows of
// rules.json), the visible announcements, the editable texts. It is recomputed at most once
// per second and shared by the requests of that second.
//
// Its fingerprint (gen) serves as the generation of the render cache: a rollover, a hot
// reload of the rules or the announcements, a modified text or a replaced catalog change it,
// and the kept pages are redone; so does a modified bounty.

import (
	"context"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"bfserver/internal/catalog"
)

type world struct {
	at     time.Time
	gen    uint64
	snap   *catalog.Snapshot
	moment catalog.Moment
	texts  *textSet
	posts  []Post
	// daily: the daily tasks (rotation seeded on the day, labels from daily_task_mst: nothing
	// is read from the database).
	daily catalog.DailyTasks

	statesOnce sync.Once
	states     map[int32]catalog.GateState

	namedOnce sync.Once
	named     int

	bazaarOnce sync.Once
	bazaar     map[int32]bool

	obtainOnce sync.Once
	obtain     catalog.Availability

	// community: the named units that come from server/client_units.json (batch 132).
	communityOnce sync.Once
	community     int

	// bounties: the bounties (bounty.go); nil: the page is disabled.
	bounties *bountySet
	// gaps: what the server knows of what it lacks (gaps.go), collected if the page asks.
	gapsOnce sync.Once
	gaps     *gapSet
}

// snapshot returns the snapshot in service (empty without a catalog).
func (s *Site) snapshot() *catalog.Snapshot {
	if s.cfg.Catalog != nil {
		if snap := s.cfg.Catalog(); snap != nil {
			return snap
		}
	}
	return s.empty
}

// world returns the world at the instant now.
func (s *Site) world(ctx context.Context, now time.Time) *world {
	snap := s.snapshot()
	s.worldMu.Lock()
	defer s.worldMu.Unlock()
	if w := s.cur; w != nil && w.snap == snap && !now.Before(w.at) && now.Sub(w.at) < time.Second {
		return w
	}
	w := &world{at: now, snap: snap, moment: snap.At(now), texts: s.textsNow(ctx, now), daily: snap.DailyTasks(now)}
	if s.flagIn(w.texts, keyBounty) {
		w.bounties = s.bountiesNow(ctx, now)
	}
	if s.cfg.News != nil {
		w.posts = s.cfg.News(now)
	}
	w.gen = w.fingerprint()
	s.cur = w
	return w
}

// Invalidate forgets the world and the kept pages: the next request reloads the texts and
// redoes the render (the admin calls it after modifying a text).
func (s *Site) Invalidate() {
	s.worldMu.Lock()
	s.cur = nil
	s.worldMu.Unlock()
	s.textsMu.Lock()
	s.textsTime = time.Time{}
	s.textsMu.Unlock()
	s.statusMu.Lock()
	s.statusTime = time.Time{}
	s.statusMu.Unlock()
	s.bountyMu.Lock()
	s.bountyTime = time.Time{}
	s.bountyMu.Unlock()
	s.cache.clear()
}

// fingerprint returns the fingerprint of what decides the content of the pages.
func (w *world) fingerprint() uint64 {
	h := fnv.New64a()
	m := &w.moment
	fmt.Fprintf(h, "%p|%d|%d|", w.snap, w.snap.Built().UnixNano(), w.texts.stamp)
	fmt.Fprintf(h, "w%d|d%d|", m.Number, m.NextDaily)
	for _, g := range m.Featured {
		fmt.Fprintf(h, "f%d,", g.ID)
	}
	for _, g := range m.Next {
		fmt.Fprintf(h, "n%d,", g.ID)
	}
	if m.Event != nil {
		fmt.Fprintf(h, "e%d|", m.Event.Index)
	}
	if m.NextEvent != nil {
		fmt.Fprintf(h, "ne%d|", m.NextEvent.Index)
	}
	fmt.Fprintf(h, "v%d:%d:%s|", m.Vortex.Day, len(m.Vortex.Always), m.Vortex.Zone)
	for _, d := range m.Vortex.Dungeons {
		fmt.Fprintf(h, "%d,", d.ID)
	}
	fmt.Fprintf(h, "s%d|", m.Selector.Week)
	for _, u := range m.Selector.Units {
		fmt.Fprintf(h, "%d,", u.ID)
	}
	fmt.Fprintf(h, "h%d|c%s|", m.Hunter.Number, m.Colosseum.ID)
	if m.Login != nil {
		fmt.Fprintf(h, "l%d|", m.Login.Number)
	}
	for _, win := range m.Windows {
		fmt.Fprintf(h, "r%s:%t:%d:%s:%v|", win.ID, win.Open, win.Next, win.Message, win.Gates)
	}
	for _, p := range w.posts {
		fmt.Fprintf(h, "p%d:%d:%s:%s:%s:%s|", p.ID, p.Start, p.Title, p.Body, p.TitleFR, p.BodyFR)
	}
	fmt.Fprintf(h, "t%d:%d|", w.daily.Day, w.daily.Bonus)
	for _, t := range w.daily.Tasks {
		fmt.Fprintf(h, "%s:%d:%d,", t.Key, t.Count, t.Points)
	}
	if w.bounties != nil {
		fmt.Fprintf(h, "|b%d:%d", len(w.bounties.notices), w.bounties.stamp)
	}
	return h.Sum64()
}

// gateStates returns the state of each gate that has a pool, computed once per world.
func (w *world) gateStates() map[int32]catalog.GateState {
	w.statesOnce.Do(func() {
		w.states = map[int32]catalog.GateState{}
		for _, g := range w.snap.Gates() {
			if len(g.Pool) > 0 {
				w.states[g.ID] = w.snap.GateState(g.ID, w.at)
			}
		}
	})
	return w.states
}

// openGates returns in how many gates open now the unit is found.
func (w *world) openGates(u catalog.Unit) int {
	states := w.gateStates()
	n := 0
	for _, id := range u.Gates {
		if states[id].Open {
			n++
		}
	}
	return n
}

// namedUnits returns the number of named units (those the list shows).
func (w *world) namedUnits() int {
	w.namedOnce.Do(func() {
		for _, u := range w.snap.Units() {
			if !catalog.PlaceholderName(u.Name) {
				w.named++
			}
		}
	})
	return w.named
}
