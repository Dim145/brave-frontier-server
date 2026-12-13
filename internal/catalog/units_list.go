package catalog

// List of units for the public site (batch W12, extended in batch 132): search in the page's
// language and in English, facets (element, rarity, type, gender, origin, skills, final form,
// gate pool, "where to get it", tier and power rating), count per option and sort in both
// directions, in one pass over the in-memory index. The caller splits into pages. No read
// from the database or the disk.

import (
	"slices"
	"sort"
	"time"
)

// Sorts of the unit list.
const (
	SortRarity = "rarity" // descending rarity, then element, then id (default)
	SortName   = "name"
	SortID     = "number" // the unit's number
	SortPower  = "power"  // the power rating (UnitFilter.Rating); units without a rating last
	SortHP     = "hp"
	SortATK    = "atk"
	SortDEF    = "def"
	SortREC    = "rec"
	SortTotal  = "total" // HP + ATK + DEF + REC
	SortCost   = "cost"
	SortMatch  = "match" // best match first (with a search)
)

// UnitSorts lists the offered sorts, in menu order (SortPower only with a rating).
var UnitSorts = []string{SortRarity, SortPower, SortName, SortID, SortHP, SortATK, SortDEF, SortREC, SortTotal, SortCost}

// Direction of a sort; "": the key's natural direction (SortDescending).
const (
	OrderAsc  = "asc"
	OrderDesc = "desc"
)

// SortDescending reports the natural direction of a sort: descending for rarity, rating,
// stats and cost; ascending for name, number and relevance.
func SortDescending(by string) bool {
	switch by {
	case SortName, SortID, SortMatch:
		return false
	}
	return true
}

// Sources of the unit list.
const (
	SourceAny     = ""
	SourceNow     = "now"     // one way or another, now (batch 132)
	SourceSummon  = "summon"  // in a gate open now
	SourceBazaar  = "bazaar"  // in the Bazaar of the week's event
	SourceCapture = "capture" // captured in a mission open today
	SourceReward  = "reward"  // given by a reward
)

// UnitSourceFilters lists the "where to get it" filters of the list, in menu order.
var UnitSourceFilters = []string{SourceNow, SourceSummon, SourceBazaar, SourceCapture, SourceReward}

// Unit types: the kind field of unit_mst, grouped.
const (
	KindBattle    = "battle"    // 0: battle unit
	KindEvolution = "evolution" // 2: evolution material (nymphs, spirits, idols, totems, pots, mecha gods)
	KindFusion    = "fusion"    // 1: fusion material (ghosts, metal kings and gods, frogs, crystals, imps)
	KindOther     = "other"     // the rest: for sale (3), golems and mystery frogs (10000 and above)
)

// UnitKinds lists the types, in menu order.
var UnitKinds = []string{KindBattle, KindEvolution, KindFusion, KindOther}

// KindKey returns a unit's type from kind.
func KindKey(kind int32) string {
	switch kind {
	case 0:
		return KindBattle
	case 1:
		return KindFusion
	case 2:
		return KindEvolution
	}
	return KindOther
}

// Genders: the sex field of unit_mst (some leader skills target a gender).
const (
	GenderMale   = "male"
	GenderFemale = "female"
	GenderOther  = "other" // 0: none (monsters, materials)
)

// UnitGenders lists the genders, in menu order.
var UnitGenders = []string{GenderMale, GenderFemale, GenderOther}

// GenderKey returns a unit's gender from sex.
func GenderKey(sex int32) string {
	switch sex {
	case 1:
		return GenderMale
	case 2:
		return GenderFemale
	}
	return GenderOther
}

// Origin of a unit.
const (
	OriginGame      = "game"      // the game tables
	OriginCommunity = "community" // server/client_units.json (UnitTables.Community)
)

// UnitOrigins lists the origins, in menu order.
var UnitOrigins = []string{OriginGame, OriginCommunity}

// Skills a unit must have (all of those requested).
const (
	KitSBB = "sbb"
	KitUBB = "ubb"
	KitES  = "es"
)

// UnitKits lists the skills, in menu order.
var UnitKits = []string{KitSBB, KitUBB, KitES}

const (
	kitSBB uint8 = 1 << iota
	kitUBB
	kitES
)

func kitBit(k string) uint8 {
	switch k {
	case KitSBB:
		return kitSBB
	case KitUBB:
		return kitUBB
	case KitES:
		return kitES
	}
	return 0
}

// Rating returns a unit's rating (0 to 100) and its tier (index in the tier list, 0 the
// best); ok is false for a unit without a rating.
type Rating func(id int32) (score, tier int, ok bool)

// PowerRange is a pair of rating bounds, inclusive.
type PowerRange struct{ Min, Max int }

// UnitFilter is what the list asks for.
type UnitFilter struct {
	Query string
	// Names is the page's language; the search also covers its names, and sorting by name
	// follows them. Zero value: English only.
	Names    Names
	Elements []string // fire, water…; empty: all
	Rarities []int32  // 1 to 8 (8: Omni); empty: all
	Kinds    []string // UnitKinds; empty: all
	Genders  []string // UnitGenders; empty: all
	Origins  []string // UnitOrigins; empty: all
	Kits     []string // UnitKits, all required
	Final    bool     // only the final form of its evolution line
	AltArt   bool     // only the units with an alternate artwork (Unit.AltArt)
	Gate     int32    // in this gate's pool; 0: all
	Source   string   // SourceAny, or one of UnitSourceFilters
	// Avail is "where to get it" already computed for the requested instant (nil: computed
	// here).
	Avail *Availability
	// Rating is the units' rating (nil: none; Tiers, Power and SortPower are then ignored).
	Rating Rating
	Tiers  []int       // tiers (indices); empty: all
	Power  *PowerRange // nil: no bound
	Sort   string      // SortRarity by default; SortMatch by default with a search
	Order  string      // OrderAsc, OrderDesc; "": the natural direction (SortDescending)
}

// UnitCounts holds, for each option of a facet, the units that match all the other
// filters and that option (disjunctive facets: checking the option would give this number,
// on top of the options of the same facet already checked).
type UnitCounts struct {
	Element map[string]int
	Rarity  map[int32]int
	Kind    map[string]int
	Gender  map[string]int
	Origin  map[string]int
	Kit     map[string]int // with the skill, other requested skills included
	Final   int            // final forms
	AltArt  int            // units with an alternate artwork
	Source  map[string]int // SourceAny: all, regardless of the source
	Tier    map[int]int
}

// UnitList is the result of a request.
type UnitList struct {
	Units  []Unit
	Counts UnitCounts
}

// PlaceholderName reports whether the name is empty, or a translation key left as is in
// the game tables ("MST_UNIT_10696_NAME", "MST_EXTRAPASSIVESKILL_830809_DESCRIPTION").
// A unit so named has no name to show: the list leaves it out.
func PlaceholderName(name string) bool {
	if name == "" {
		return true
	}
	if len(name) < 5 || name[:4] != "MST_" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') && c != '_' {
			return false
		}
	}
	return true
}

var elementOrder = map[string]int{"fire": 0, "water": 1, "earth": 2, "thunder": 3, "light": 4, "dark": 5, "": 6}

// UnitFinal reports whether the unit is the final form of its evolution line (no known
// evolution).
func (s *Snapshot) UnitFinal(id int32) bool {
	_, next := s.unitIndex().next[id]
	return !next
}

// UnitHas returns the skills the unit has (SBB, UBB, extra skill), as its page shows
// them.
func (s *Snapshot) UnitHas(id int32) (sbb, ubb, es bool) {
	k := s.unitIndex().kit[id]
	return k&kitSBB != 0, k&kitUBB != 0, k&kitES != 0
}

// UnitCommunity reports whether the unit comes from server/client_units.json.
func (s *Snapshot) UnitCommunity(id int32) bool { return s.unitIndex().community[id] }

// ListUnits returns the units that match the filter at instant t, sorted (FacetUnits
// without the counts).
func (s *Snapshot) ListUnits(f UnitFilter, t time.Time) []Unit { return s.FacetUnits(f, t).Units }

// The filters of a request, one bit each: a unit is counted for an option of a facet if
// it passes all the others.
const (
	fQuery = 1 << iota
	fElement
	fRarity
	fKind
	fGender
	fOrigin
	fSBB
	fUBB
	fES
	fFinal
	fAltArt
	fGate
	fSource
	fTier
	fPower
	fAll = 1<<iota - 1
)

// FacetUnits returns the units that match the filter at instant t, sorted, and the count
// of each facet option. Rows of unit_mst without a name (empty, or a translation key left
// as is) are left out. One pass over the units, then sorting of the kept ones.
func (s *Snapshot) FacetUnits(f UnitFilter, t time.Time) UnitList {
	q := ParseQuery(f.Query)
	x := s.unitIndex()
	avail := f.Avail
	if avail == nil {
		a := s.Availability(t)
		avail = &a
	}
	if f.Rating == nil {
		f.Tiers, f.Power = nil, nil
		if f.Sort == SortPower {
			f.Sort = ""
		}
	}
	var need uint8
	for _, k := range f.Kits {
		need |= kitBit(k)
	}
	c := UnitCounts{Element: map[string]int{}, Rarity: map[int32]int{}, Kind: map[string]int{}, Gender: map[string]int{},
		Origin: map[string]int{}, Kit: map[string]int{}, Source: map[string]int{}, Tier: map[int]int{}}
	available := func(src string, id int32) bool {
		switch src {
		case SourceSummon:
			return avail.Summon[id]
		case SourceBazaar:
			return avail.Bazaar[id]
		case SourceCapture:
			return avail.Capture[id]
		case SourceReward:
			return avail.Reward[id]
		case SourceNow:
			return avail.Summon[id] || avail.Bazaar[id] || avail.Capture[id] || avail.Reward[id]
		}
		return true
	}
	type hit struct {
		u     Unit
		score int
	}
	var hits []hit
	for _, u := range s.units {
		if PlaceholderName(u.Name) {
			continue
		}
		pass := 0
		score := 0
		if q.Empty() {
			pass |= fQuery
		} else if sc, ok := q.Score(int64(u.ID), u.Name); ok {
			pass, score = pass|fQuery, sc
			if f.Names.Translated() {
				if sc2, ok := q.Score(-1, f.Names.Unit(u.ID, u.Name)); ok && sc2 < score {
					score = sc2
				}
			}
		} else if f.Names.Translated() {
			if sc, ok := q.Score(-1, f.Names.Unit(u.ID, u.Name)); ok {
				pass, score = pass|fQuery, sc
			}
		}
		if len(f.Elements) == 0 || slices.Contains(f.Elements, u.Element) {
			pass |= fElement
		}
		if len(f.Rarities) == 0 || slices.Contains(f.Rarities, u.Rarity) {
			pass |= fRarity
		}
		kind, gender := KindKey(u.Kind), GenderKey(u.Sex)
		if len(f.Kinds) == 0 || slices.Contains(f.Kinds, kind) {
			pass |= fKind
		}
		if len(f.Genders) == 0 || slices.Contains(f.Genders, gender) {
			pass |= fGender
		}
		origin := OriginGame
		if x.community[u.ID] {
			origin = OriginCommunity
		}
		if len(f.Origins) == 0 || slices.Contains(f.Origins, origin) {
			pass |= fOrigin
		}
		kit := x.kit[u.ID]
		if need&kitSBB == 0 || kit&kitSBB != 0 {
			pass |= fSBB
		}
		if need&kitUBB == 0 || kit&kitUBB != 0 {
			pass |= fUBB
		}
		if need&kitES == 0 || kit&kitES != 0 {
			pass |= fES
		}
		_, hasNext := x.next[u.ID]
		if !f.Final || !hasNext {
			pass |= fFinal
		}
		if !f.AltArt || u.AltArt {
			pass |= fAltArt
		}
		if f.Gate == 0 || slices.Contains(u.Gates, f.Gate) {
			pass |= fGate
		}
		if available(f.Source, u.ID) {
			pass |= fSource
		}
		score100, tier, rated := 0, 0, false
		if f.Rating != nil {
			score100, tier, rated = f.Rating(u.ID)
		}
		if len(f.Tiers) == 0 || (rated && slices.Contains(f.Tiers, tier)) {
			pass |= fTier
		}
		if f.Power == nil || (rated && score100 >= f.Power.Min && score100 <= f.Power.Max) {
			pass |= fPower
		}

		// The counts: each facet counts the units that pass all the other filters.
		others := func(bit int) bool { return pass|bit == fAll }
		if others(fElement) {
			c.Element[u.Element]++
		}
		if others(fRarity) {
			c.Rarity[u.Rarity]++
		}
		if others(fKind) {
			c.Kind[kind]++
		}
		if others(fGender) {
			c.Gender[gender]++
		}
		if others(fOrigin) {
			c.Origin[origin]++
		}
		if others(fSBB) && kit&kitSBB != 0 {
			c.Kit[KitSBB]++
		}
		if others(fUBB) && kit&kitUBB != 0 {
			c.Kit[KitUBB]++
		}
		if others(fES) && kit&kitES != 0 {
			c.Kit[KitES]++
		}
		if others(fFinal) && !hasNext {
			c.Final++
		}
		if others(fAltArt) && u.AltArt {
			c.AltArt++
		}
		if others(fSource) {
			c.Source[SourceAny]++
			for _, src := range UnitSourceFilters {
				if available(src, u.ID) {
					c.Source[src]++
				}
			}
		}
		if others(fTier) && rated {
			c.Tier[tier]++
		}
		if pass == fAll {
			hits = append(hits, hit{u: u, score: score})
		}
	}

	by := f.Sort
	if by == "" || (by == SortMatch && q.Empty()) {
		by = SortRarity
		if !q.Empty() {
			by = SortMatch
		}
	}
	desc := SortDescending(by)
	switch f.Order {
	case OrderAsc:
		desc = false
	case OrderDesc:
		desc = true
	}
	key := func(u Unit) int64 {
		switch by {
		case SortHP:
			return int64(u.HP)
		case SortATK:
			return int64(u.ATK)
		case SortDEF:
			return int64(u.DEF)
		case SortREC:
			return int64(u.REC)
		case SortTotal:
			return int64(u.HP) + int64(u.ATK) + int64(u.DEF) + int64(u.REC)
		case SortCost:
			return int64(u.Cost)
		case SortID:
			return int64(u.ID)
		case SortRarity:
			return int64(u.Rarity)
		}
		return 0
	}
	var folded map[int32]string
	if by == SortName {
		folded = make(map[int32]string, len(hits))
		for _, h := range hits {
			folded[h.u.ID] = Fold(f.Names.Unit(h.u.ID, h.u.Name))
		}
	}
	var power map[int32]int // -1: no rating
	if by == SortPower {
		power = make(map[int32]int, len(hits))
		for _, h := range hits {
			p, _, ok := f.Rating(h.u.ID)
			if !ok {
				p = -1
			}
			power[h.u.ID] = p
		}
	}
	// cmp is the order of the requested key, in its direction (0: tie).
	cmp := func(a, b hit) int {
		var r int
		switch by {
		case SortMatch:
			r = a.score - b.score
		case SortName:
			switch fa, fb := folded[a.u.ID], folded[b.u.ID]; {
			case fa < fb:
				r = -1
			case fa > fb:
				r = 1
			}
		case SortPower:
			pa, pb := power[a.u.ID], power[b.u.ID]
			if (pa < 0) != (pb < 0) { // no rating: last, in both directions
				if pa < 0 {
					return 1
				}
				return -1
			}
			r = pa - pb
		default:
			ka, kb := key(a.u), key(b.u)
			switch {
			case ka < kb:
				r = -1
			case ka > kb:
				r = 1
			}
		}
		if desc {
			r = -r
		}
		return r
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if r := cmp(a, b); r != 0 {
			return r < 0
		}
		// On a tie: descending rarity, then element, then id.
		if a.u.Rarity != b.u.Rarity {
			return a.u.Rarity > b.u.Rarity
		}
		if elementOrder[a.u.Element] != elementOrder[b.u.Element] {
			return elementOrder[a.u.Element] < elementOrder[b.u.Element]
		}
		return a.u.ID < b.u.ID
	})
	out := make([]Unit, len(hits))
	for i, h := range hits {
		out[i] = h.u
	}
	return UnitList{Units: out, Counts: c}
}
