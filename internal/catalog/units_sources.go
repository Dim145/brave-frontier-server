package catalog

// "Where to get it now" (batch W12, docs/web/public-site.md): the state of a gate at an
// instant, the offers of an event's Bazaar, and for a unit what gives it, it or an earlier
// form of its evolution line (which is then evolved): gates, Bazaars, missions where it
// can be captured and rewards (units_obtain.go).
//
// Everything is computed with the game's functions (gate and event rotation, rules.json
// windows reloaded live): nothing is written, no response changes.

import (
	"slices"
	"sort"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
)

// horizonWeeks is how far to look for the next run of a gate or an event.
const horizonWeeks = 104

// GateState is the state of a gate at an instant.
type GateState struct {
	Open     bool  // you can summon there now
	Featured bool  // featured this week (rotation pool)
	Rotating bool  // in the rotation pool: open only during its weeks
	Rail     bool  // on the fixed rail
	Until    int64 // featured: the switch that closes it again (Monday 08:00 UTC)
	Next     int64 // in rotation, not featured: the Monday 08:00 UTC of its return; 0: unknown
	// Closed by a rules.json window: its message, and its next opening (0: never).
	Closed  bool
	Message string
	Reopens int64
	// Tutorial marks the tutorial gate. GachaList and UserInfo remove its tile and its
	// GachaInfo row once the tutorial is done (HideTutorialGacha): no player past the tutorial
	// sees it, whatever tile names it.
	Tutorial bool
}

// BazaarOffer is an offer of an event's Bazaar.
type BazaarOffer struct {
	ID         string
	Name       string
	Price      int32
	Limit      int32
	RewardType int32 // 6: a unit
	Target     int32
	Quantity   int32
	Elgif      bool // an Elgif (passive skill), sent to the Presents box
}

// Kinds of UnitSource, in the order a unit page lists them.
const (
	SourceKindGate    = "gate"
	SourceKindBazaar  = "bazaar"
	SourceKindCapture = "capture" // a mission where the unit can be captured
	SourceKindReward  = "reward"  // a reward that gives it
)

// UnitSource is a way to obtain a unit.
type UnitSource struct {
	Kind string // SourceKindGate, SourceKindBazaar, SourceKindCapture, SourceKindReward
	// Unit is the form obtained: the unit itself, or an earlier form of its evolution line.
	Unit int32

	// Gate.
	Gate int32
	// Title is the gate, the Bazaar event, the mission, or the Brave Points bundle.
	Title string
	// Percent is the chance per summon (gate), or per encounter (capture).
	Percent float64
	// First: a capture that is certain until the player's first clear; After is its chance
	// from then on, 0: never again.
	First bool
	After float64
	State GateState

	// Bazaar. Price also holds the cost of a Brave Points bundle.
	Token    int32
	Price    int32
	Limit    int32
	Featured bool  // the event is this week's
	Next     int64 // otherwise, the Monday 08:00 UTC of its return; 0: unknown
	// Permanent marks the permanent Bazaar (Title: the token's name), always on sale.
	Permanent bool

	// Mission capture, and first-clear reward.
	Mission int32
	Place   string // the area and the dungeon ("Mistral · Adventurer's Prairie")
	Energy  int32
	Vortex  bool // a Vortex dungeon
	Keyed   bool // opened by a key
	OffDay  bool // that is not open today

	// Reward.
	Reward    string // RewardFirstClear, RewardLogin, RewardPoints
	Count     int32
	Day       int32 // RewardLogin: the day of the campaign
	Milestone bool  // RewardPoints: a tier (Price is its threshold, nothing is spent)
}

// Now reports whether it is available at the requested instant.
func (u UnitSource) Now() bool {
	switch u.Kind {
	case SourceKindGate:
		return u.State.Open
	case SourceKindCapture:
		return !u.OffDay
	case SourceKindReward:
		return true
	}
	return u.Featured || u.Permanent
}

// kindOrder returns a kind's rank in a unit page.
func kindOrder(kind string) int {
	switch kind {
	case SourceKindGate:
		return 0
	case SourceKindBazaar:
		return 1
	case SourceKindCapture:
		return 2
	}
	return 3
}

// Visible reports whether the public site shows this gate. What the game hides, the site
// hides: a gate that is neither on the rail nor in the rotation (opened only by a ticket or
// a campaign), a gate that a rules.json window closes (the game then hides its tile), and
// the tutorial gate (the game removes it from the rail once the tutorial is done). A
// rotation gate stays visible outside its week: the rotation is announced
// (summonRotation.php, calendar).
func (st GateState) Visible() bool {
	return !st.Closed && !st.Tutorial && (st.Featured || st.Rotating || st.Rail)
}

// gateWindows returns the rules.json windows that target a gate.
func (s *Snapshot) gateWindows(id int32) []forge.ScheduleRule {
	var out []forge.ScheduleRule
	for _, r := range s.live.Schedules() {
		if slices.Contains(r.Targets.Gates, id) {
			out = append(out, r)
		}
	}
	return out
}

// GateState returns the state of gate id at instant t.
func (s *Snapshot) GateState(id int32, t time.Time) GateState {
	g, ok := s.Gate(id)
	if !ok {
		return GateState{}
	}
	if s.tutorialGate != 0 && id == s.tutorialGate {
		return GateState{Tutorial: true} // neither on the rail nor open, outside the tutorial
	}
	now := t.Unix()
	week := gme.GameWeekAt(now)
	st := GateState{Rotating: g.Rotating, Rail: len(g.Tiles) > 0}
	if g.Rotating {
		for _, f := range s.live.FeaturedGates(week) {
			if int32(f) == id {
				st.Featured = true
				st.Until = gme.GameWeekStart(week + 1)
			}
		}
		if !st.Featured {
			st.Next = s.nextFeaturedGate(id, week)
		}
	}
	st.Open = len(g.Pool) > 0 && (st.Featured || (!g.Rotating && st.Rail))
	for _, r := range s.gateWindows(id) {
		rule := r
		if forge.IsOpen(&rule, now) {
			continue
		}
		st.Closed, st.Open, st.Message = true, false, rule.Message
		if next, ok := forge.NextOpening(&rule, now); ok && (st.Reopens == 0 || next > st.Reopens) {
			st.Reopens = next
		}
	}
	return st
}

// nextFeaturedGate returns the Monday 08:00 UTC of the next week in which the gate is
// featured, after week week; 0 if it does not come back within the horizon.
func (s *Snapshot) nextFeaturedGate(id int32, week int64) int64 {
	for w := week + 1; w <= week+horizonWeeks; w++ {
		for _, f := range s.live.FeaturedGates(w) {
			if int32(f) == id {
				return gme.GameWeekStart(w)
			}
		}
	}
	return 0
}

// nextFeaturedEvent does the same for the event at index index of the pool.
func (s *Snapshot) nextFeaturedEvent(index int, week int64) int64 {
	for w := week + 1; w <= week+horizonWeeks; w++ {
		if i, ok := s.live.FeaturedEvent(w); ok && i == index {
			return gme.GameWeekStart(w)
		}
	}
	return 0
}

// BazaarOffers returns the offers of the Bazaar of the event whose token is token, in
// file order.
func (s *Snapshot) BazaarOffers(token int32) []BazaarOffer { return s.unitIndex().offers[token] }

// UnitSources returns where to obtain unit id at instant t: itself first, then the earlier
// forms of its evolution line (nearest to farthest). What the game hides is not there: a
// gate off the rail and the rotation or closed (GateState.Visible), a mission that a window
// closes. What is available now comes first: gates (best chance first), Bazaar, captures
// (best chance first), rewards; then what will come back, soonest first.
func (s *Snapshot) UnitSources(id int32, t time.Time) []UnitSource {
	if _, ok := s.unitIdx[id]; !ok {
		return nil
	}
	x := s.unitIndex()
	week := gme.GameWeekAt(t.Unix())
	featured, hasEvent := s.live.FeaturedEvent(week)

	// The unit, then its earlier forms.
	forms := []int32{id}
	seen := map[int32]bool{id: true}
	for cur := id; ; {
		p, ok := x.prev[cur]
		if !ok || seen[p] {
			break
		}
		seen[p] = true
		forms = append(forms, p)
		cur = p
	}
	rank := map[int32]int{}
	for i, f := range forms {
		rank[f] = i
	}

	var out []UnitSource
	obtain := s.obtainEval(t)
	for _, form := range forms {
		u, _ := s.Unit(form)
		for _, gid := range u.Gates {
			g, ok := s.Gate(gid)
			if !ok {
				continue
			}
			st := s.GateState(gid, t)
			if !st.Visible() {
				continue // hidden in the game: hidden here too
			}
			for _, p := range g.Pool {
				if p.UnitID == form {
					out = append(out, UnitSource{Kind: SourceKindGate, Unit: form, Gate: gid, Title: g.Title, Percent: p.Percent, State: st})
					break
				}
			}
		}
		for i, ev := range s.events {
			for _, o := range x.offers[ev.Token] {
				if o.RewardType != 6 || o.Target != form {
					continue
				}
				src := UnitSource{Kind: SourceKindBazaar, Unit: form, Title: ev.Name, Token: ev.Token, Price: o.Price, Limit: o.Limit,
					Featured: hasEvent && featured == i}
				if !src.Featured {
					src.Next = s.nextFeaturedEvent(i, week)
				}
				out = append(out, src)
			}
		}
		// The permanent Bazaar: always on sale.
		for _, o := range x.permanent[form] {
			out = append(out, UnitSource{Kind: SourceKindBazaar, Unit: form, Title: s.TokenName(o.TokenID), Token: o.TokenID,
				Price: o.Price, Limit: o.Limit, Permanent: true})
		}
		out = append(out, s.obtainSources(obtain, form)...)
	}
	when := func(u UnitSource) int64 { // the date that orders what is not available
		next := u.Next
		if u.Kind == SourceKindGate {
			next = u.State.Next
			if u.State.Closed {
				next = u.State.Reopens
			}
		}
		if next == 0 {
			return 1 << 62 // no date: last
		}
		return next
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Now() != b.Now() {
			return a.Now()
		}
		if a.Now() {
			if a.Kind != b.Kind {
				return kindOrder(a.Kind) < kindOrder(b.Kind)
			}
			if a.Percent != b.Percent {
				return a.Percent > b.Percent
			}
		} else if when(a) != when(b) {
			return when(a) < when(b)
		} else if a.Kind != b.Kind {
			return kindOrder(a.Kind) < kindOrder(b.Kind)
		}
		return rank[a.Unit] < rank[b.Unit]
	})
	return out
}

// Availability holds the units that can be obtained at instant t, by way: an open gate
// (Summon), the Bazaar of the week's event (Bazaar), a mission open today where it can be
// captured (Capture), a reward (Reward). The form itself, not its evolutions.
type Availability struct {
	Summon  map[int32]bool
	Bazaar  map[int32]bool
	Capture map[int32]bool
	Reward  map[int32]bool
}

// Availability returns what can be obtained at instant t.
func (s *Snapshot) Availability(t time.Time) Availability {
	a := Availability{Summon: map[int32]bool{}, Bazaar: map[int32]bool{}}
	a.Capture, a.Reward = s.obtainEval(t).obtainable()
	for _, g := range s.gates {
		if len(g.Pool) == 0 || !s.GateState(g.ID, t).Open {
			continue
		}
		for _, p := range g.Pool {
			a.Summon[p.UnitID] = true
		}
	}
	if i, ok := s.live.FeaturedEvent(gme.GameWeekAt(t.Unix())); ok && i >= 0 && i < len(s.events) {
		for _, o := range s.unitIndex().offers[s.events[i].Token] {
			if o.RewardType == 6 {
				a.Bazaar[o.Target] = true
			}
		}
	}
	return a
}
