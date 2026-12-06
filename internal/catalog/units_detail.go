package catalog

// Unit page (batch W12, docs/web/public-site.md): what the /units/{id} page of the public
// site adds to Unit: named skills (leader, BB, SBB, UBB, Extra Skill), evolution line, lore
// text, and a robust scale for the stat gauges.
//
// These tables are not in Sources (catalog.go, batch W2, is not modified): a separate index
// reads them from the server's cache (UnitTables, or a test's hand-written tables) and is
// built on the first question asked of a snapshot. Read-only: nothing here changes a game
// response.

import (
	"sort"
	"strconv"
	"sync"
	"sync/atomic"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme/events"
	"bfserver/internal/packets"
)

// Skill is a named skill.
type Skill struct {
	ID   int32
	Name string
	Desc string
}

// UnitDetail is the page of a unit.
type UnitDetail struct {
	Leader   *Skill // leader_skill_mst; nil: none
	Burst    *Skill // BB (skill_id)
	Super    *Skill // SBB (extra_skill_id)
	Ultimate *Skill // UBB (ultimate_skill_id)
	Extra    *Skill // Extra Skill (extra_passive_skill_mst)
	Lore     string // unit_comment_mst.description
	// Chain: the evolution line, from the first form to the last, the unit included (a
	// single entry without evolution).
	Chain []int32
}

// StatScale is the 99th percentile of each max stat among the game's units. A gauge is
// measured against it (capped at 100 %): otherwise a few outlier units (DEF 9 999) would
// crush all the others.
type StatScale struct {
	HP, ATK, DEF, REC int32
}

// UnitTables is the tables that the unit page and "where to get it" read
// (units_sources.go).
type UnitTables struct {
	Units    []packets.UnitMst // for the skills Unit does not keep (UBB, Extra Skill)
	Skills   []packets.SkillMst
	Leaders  []packets.LeaderSkillMst
	Extras   []packets.ExtraPassiveSkillMst
	Evos     []packets.UnitEvoMst
	Comments []packets.UnitCommentMst
	Offers   []events.ExchangeOffer // the Bazaar offers of each event in the pool
	// Permanent: the offers of the permanent Bazaar (event_exchange.json, tokens outside the
	// event pool), always on sale.
	Permanent []events.ExchangeOffer
	// Community: the units that server/client_units.json publishes (extension X9, community
	// data); the others come from the game tables (batch 132: "source" facet).
	Community []int32
}

// ServerUnitTables returns the tables loaded by the server at startup.
func ServerUnitTables() UnitTables {
	c := cache.Instance()
	if c == nil {
		c = cache.New()
	}
	return UnitTables{Units: c.UnitMst(), Skills: c.SkillMst(), Leaders: c.LeaderSkillMst(),
		Extras: c.InitializeResp().ExtraPassiveSkills, Evos: c.UnitEvoMst(), Comments: c.UnitCommentMst(),
		Offers: events.RotationOffers(), Permanent: permanentOffers(), Community: communityUnits()}
}

// communityUnits returns the units of server/client_units.json, when the file was taken at
// startup (forge.GetClientUnitsStatus); none otherwise.
func communityUnits() []int32 {
	st := forge.GetClientUnitsStatus()
	if !st.Applied {
		return nil
	}
	out := make([]int32, 0, len(st.Units))
	for _, u := range st.Units {
		if n, err := strconv.ParseInt(u, 10, 32); err == nil && n > 0 {
			out = append(out, int32(n))
		}
	}
	return out
}

// permanentOffers returns the offers of the Bazaar catalog whose token is not that of an
// event in the pool: the permanent Bazaar, on sale all year (Rift Token…).
func permanentOffers() []events.ExchangeOffer {
	var out []events.ExchangeOffer
	for _, o := range events.EventExchangeCatalog() {
		if !events.IsRotatingToken(o.TokenID) {
			out = append(out, o)
		}
	}
	return out
}

var unitTablesFunc atomic.Pointer[func() UnitTables]

// SetUnitTables sets where the tables of the unit pages come from (nil: ServerUnitTables).
// The indexes already built are forgotten.
func SetUnitTables(f func() UnitTables) {
	if f == nil {
		unitTablesFunc.Store(nil)
	} else {
		unitTablesFunc.Store(&f)
	}
	unitIndexMu.Lock()
	unitIndexOf = nil
	unitIndexMu.Unlock()
}

func unitTables() UnitTables {
	if f := unitTablesFunc.Load(); f != nil {
		return (*f)()
	}
	return ServerUnitTables()
}

// unitSkillIDs is the skills of a unit, by id.
type unitSkillIDs struct {
	leader, burst, super, ultimate, extra int32
}

// unitIndex is the index of a snapshot's unit pages.
type unitIndex struct {
	snap    *Snapshot
	ids     map[int32]unitSkillIDs
	skills  map[int32]Skill
	leaders map[int32]Skill
	extras  map[int32]Skill
	next    map[int32]int32 // unit -> its evolution
	prev    map[int32]int32 // unit -> the previous form
	lore    map[int32]string
	scale   StatScale
	offers  map[int32][]BazaarOffer // token -> Bazaar offers
	// permanent: unit -> unit offers of the permanent Bazaar.
	permanent map[int32][]events.ExchangeOffer
	// kit: the skills a unit really has (kitSBB, kitUBB, kitES: named or described, as the
	// page shows them); community: the units of server/client_units.json (batch 132).
	kit       map[int32]uint8
	community map[int32]bool
}

var (
	unitIndexMu sync.Mutex
	unitIndexOf *unitIndex // the one of the last snapshot queried
)

// unitIndex returns the index of this snapshot, built on the first question. Only one is
// kept: a replaced snapshot (Refresh) releases its own.
func (s *Snapshot) unitIndex() *unitIndex {
	unitIndexMu.Lock()
	defer unitIndexMu.Unlock()
	if unitIndexOf != nil && unitIndexOf.snap == s {
		return unitIndexOf
	}
	unitIndexOf = buildUnitIndex(s, unitTables())
	return unitIndexOf
}

func buildUnitIndex(s *Snapshot, t UnitTables) *unitIndex {
	x := &unitIndex{snap: s, ids: map[int32]unitSkillIDs{}, skills: map[int32]Skill{}, leaders: map[int32]Skill{},
		extras: map[int32]Skill{}, next: map[int32]int32{}, prev: map[int32]int32{}, lore: map[int32]string{},
		offers: map[int32][]BazaarOffer{}, permanent: map[int32][]events.ExchangeOffer{}, kit: map[int32]uint8{},
		community: map[int32]bool{}}
	wantSkill, wantLeader, wantExtra := map[int32]bool{}, map[int32]bool{}, map[int32]bool{}
	for _, row := range t.Units {
		id := int32(row.ID)
		if _, known := s.unitIdx[id]; !known {
			continue
		}
		if _, seen := x.ids[id]; seen {
			continue // the first row of an id wins, like buildUnits
		}
		ids := unitSkillIDs{leader: int32(row.LeaderSkillID), burst: int32(row.SkillID), super: int32(row.ExtraSkillID),
			ultimate: int32(row.UltimateSkillID), extra: int32(row.ExtraPassiveSkillID)}
		x.ids[id] = ids
		wantLeader[ids.leader] = true
		wantExtra[ids.extra] = true
		wantSkill[ids.burst], wantSkill[ids.super], wantSkill[ids.ultimate] = true, true, true
	}
	// Only the skills a unit names are kept (skill_mst is very large).
	for _, row := range t.Skills {
		id := int32(row.ID)
		if _, seen := x.skills[id]; id != 0 && wantSkill[id] && !seen {
			x.skills[id] = Skill{ID: id, Name: row.SkillName, Desc: row.Description}
		}
	}
	for _, row := range t.Leaders {
		id := int32(row.LeaderSkillID)
		if _, seen := x.leaders[id]; id != 0 && wantLeader[id] && !seen {
			x.leaders[id] = Skill{ID: id, Name: row.Name, Desc: row.Description}
		}
	}
	for _, row := range t.Extras {
		id := int32(row.ID)
		if _, seen := x.extras[id]; id != 0 && wantExtra[id] && !seen {
			x.extras[id] = Skill{ID: id, Name: row.SkillName, Desc: row.Description}
		}
	}
	for _, row := range t.Evos {
		from, to := int32(row.UnitID), int32(row.EvoUnitID)
		_, okFrom := s.unitIdx[from]
		_, okTo := s.unitIdx[to]
		if !okFrom || !okTo || from == to {
			continue
		}
		if _, seen := x.next[from]; !seen {
			x.next[from] = to
		}
		if _, seen := x.prev[to]; !seen {
			x.prev[to] = from
		}
	}
	for _, row := range t.Comments {
		id := int32(row.UnitID)
		if _, seen := x.lore[id]; !seen && row.Description != "" {
			x.lore[id] = row.Description
		}
	}
	x.scale = statScale(s.units)
	for _, o := range t.Offers {
		x.offers[o.TokenID] = append(x.offers[o.TokenID], BazaarOffer{ID: o.ID, Name: o.Name, Price: o.Price, Limit: o.Limit,
			RewardType: o.RewardType, Target: o.TargetID, Quantity: o.Quantity, Elgif: o.ExtraSkill != 0})
	}
	for _, o := range t.Permanent {
		if o.RewardType == 6 && o.ExtraSkill == 0 {
			x.permanent[o.TargetID] = append(x.permanent[o.TargetID], o)
		}
	}
	for id, ids := range x.ids {
		var k uint8
		if pick(x.skills, ids.super) != nil {
			k |= kitSBB
		}
		if pick(x.skills, ids.ultimate) != nil {
			k |= kitUBB
		}
		if pick(x.extras, ids.extra) != nil {
			k |= kitES
		}
		x.kit[id] = k
	}
	for _, id := range t.Community {
		if _, known := s.unitIdx[id]; known {
			x.community[id] = true
		}
	}
	return x
}

// percentile99 returns the 99th percentile of the positive values; 0 without a value.
func percentile99(values []int32) int32 {
	kept := values[:0:0]
	for _, v := range values {
		if v > 0 {
			kept = append(kept, v)
		}
	}
	if len(kept) == 0 {
		return 0
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i] < kept[j] })
	i := (len(kept)*99+99)/100 - 1 // rank of the 99th percentile, rounded up
	if i < 0 {
		i = 0
	}
	if i >= len(kept) {
		i = len(kept) - 1
	}
	return kept[i]
}

func statScale(units []Unit) StatScale {
	hp := make([]int32, 0, len(units))
	atk := make([]int32, 0, len(units))
	def := make([]int32, 0, len(units))
	rec := make([]int32, 0, len(units))
	for _, u := range units {
		hp, atk, def, rec = append(hp, u.HP), append(atk, u.ATK), append(def, u.DEF), append(rec, u.REC)
	}
	return StatScale{HP: percentile99(hp), ATK: percentile99(atk), DEF: percentile99(def), REC: percentile99(rec)}
}

// StatScale returns the scale of the stat gauges of this snapshot.
func (s *Snapshot) StatScale() StatScale { return s.unitIndex().scale }

func pick(m map[int32]Skill, id int32) *Skill {
	if sk, ok := m[id]; ok && (sk.Name != "" || sk.Desc != "") {
		return &sk
	}
	return nil
}

// UnitDetail returns the page of unit id; false if it is unknown.
func (s *Snapshot) UnitDetail(id int32) (UnitDetail, bool) {
	if _, ok := s.unitIdx[id]; !ok {
		return UnitDetail{}, false
	}
	x := s.unitIndex()
	ids := x.ids[id]
	return UnitDetail{Leader: pick(x.leaders, ids.leader), Burst: pick(x.skills, ids.burst), Super: pick(x.skills, ids.super),
		Ultimate: pick(x.skills, ids.ultimate), Extra: pick(x.extras, ids.extra), Lore: x.lore[id], Chain: x.chain(id)}, true
}

// chain returns the unit's evolution line, from the first form to the last. A loop in the
// table (which does not happen in the game data) stops the walk.
func (x *unitIndex) chain(id int32) []int32 {
	seen := map[int32]bool{id: true}
	out := []int32{id}
	for cur := id; ; { // toward the previous forms
		p, ok := x.prev[cur]
		if !ok || seen[p] {
			break
		}
		seen[p] = true
		out = append([]int32{p}, out...)
		cur = p
	}
	for cur := id; ; { // then toward the next ones
		n, ok := x.next[cur]
		if !ok || seen[n] {
			break
		}
		seen[n] = true
		out = append(out, n)
		cur = n
	}
	return out
}
