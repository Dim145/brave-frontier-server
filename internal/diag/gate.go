package diag

// The publication checklist of a summon gate.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/gme/summon"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

// Points of the checklist, in order.
const (
	PointName  = "name_price"
	PointImage = "tile_image"
	PointPool  = "pool"
	PointText  = "rates_text"
	PointUnits = "units_known"
	PointRail  = "rail"
)

// States of a point.
const (
	CheckOK      = "ok"
	CheckFailed  = "failed"
	CheckUnknown = "unknown" // the server cannot tell
)

// Check is a point of a checklist.
type Check struct {
	Code   string  `json:"code"`
	State  string  `json:"state"`
	Text   string  `json:"text"`
	Facts  Facts   `json:"facts"`
	Action *Action `json:"action,omitempty"`
}

// GateCheck is the checklist of a gate.
type GateCheck struct {
	ID     int32   `json:"id"`
	Name   string  `json:"name"`
	Checks []Check `json:"checks"`
	Passed int     `json:"passed"`
	Total  int     `json:"total"`
	// Summary: "5 of 6". Ready: every point passes.
	Summary string `json:"summary"`
	Ready   bool   `json:"ready"`
	// NextStart: the gate is read as the next startup of the server will read it (overlay
	// included); otherwise as the server in service has it.
	NextStart bool `json:"as_of_next_startup"`
}

// gateView is a gate, from the overlay (as the next startup reads it) or from the catalog.
type gateView struct {
	id       uint32
	name     string
	gems     int64
	honor    int64
	detail   string
	pool     []packets.GachaPull
	art      string // image of its tile, as named
	artOwn   bool   // the image is the gate's, not the default one of the rotation
	banner   string // image of its record
	rotating bool
	tiles    []string // fixed tiles that name it
	ticket   string   // a summon ticket that opens it
	sold     bool     // has a gacha_mst row
	rejected string
}

type gateSet struct {
	byID      map[uint32]gateView
	nextStart bool
	rotation  overlay.Rotation
	cat       *catalog.Snapshot
}

// weeks returns the featured gates of the n weeks from week; false when none is featured.
func (g *gateSet) weeks(week int64, n int) ([][]uint32, bool) {
	out := make([][]uint32, n)
	any := false
	if g.nextStart {
		rows, ok := overlay.RotationWeeks(g.rotation, week, n)
		if !ok {
			return out, false
		}
		for i, r := range rows {
			out[i], any = r.Gates, any || len(r.Gates) > 0
		}
		return out, any
	}
	for i := range out {
		for _, ref := range g.cat.Week(time.Unix(gme.GameWeekStart(week+int64(i))+3600, 0)).Featured {
			out[i], any = append(out[i], uint32(ref.ID)), true
		}
	}
	return out, any
}

// gates reads the gates: through the overlay when it is on, otherwise from the catalog.
func (s *Service) gates() (*gateSet, error) {
	set := &gateSet{byID: map[uint32]gateView{}, cat: s.cfg.Catalog()}
	o := s.overlay()
	if o == nil {
		rot := set.cat.Rotation()
		for _, g := range set.cat.Gates() {
			v := gateView{id: uint32(g.ID), name: g.Name, gems: int64(g.Gems), honor: int64(g.Honor), detail: g.Detail, sold: true,
				rotating: slices.Contains(rot.Pool, g.ID)}
			for _, u := range g.Pool {
				v.pool = append(v.pool, packets.GachaPull{UnitID: packets.U32Int(u.UnitID), Weight: packets.U32Int(u.Weight), Name: u.Name})
			}
			if v.rotating {
				v.art, v.artOwn = strings.TrimPrefix(g.RotationArt, "gacha/"), true
			}
			for _, t := range set.cat.Tiles() {
				if slices.Contains(t.Gates, g.ID) {
					v.tiles = append(v.tiles, itoa(t.ID))
					if v.art == "" {
						v.art, v.artOwn = strings.TrimPrefix(t.Art, "gacha/"), true
					}
				}
			}
			set.byID[v.id] = v
		}
		return set, nil
	}
	set.nextStart = true
	gates, err := o.SummonGates()
	if err != nil {
		return nil, err
	}
	tiles, err := o.SummonTable("gacha_category_mst.json")
	if err != nil {
		return nil, err
	}
	rot, err := o.SummonRotation()
	if err != nil {
		return nil, err
	}
	set.rotation = rot.Rotation
	// Without the table of the tickets, a ticket gate only looks free of charge.
	tickets := map[string]string{}
	if t, err := o.SummonTable("summon_ticket_v2_mst.json"); err == nil {
		for _, r := range t.Rows {
			tickets[r.Text(overlay.ColTicketGate)] = r.Text(overlay.ColTicketID)
		}
	}
	for _, g := range gates.List {
		v := gateView{id: g.ID, pool: g.Record.Packet().Pool, rejected: g.Rejected, ticket: tickets[itoa(g.ID)]}
		if g.Row != nil {
			v.sold = true
			v.name = g.Row.Text(overlay.ColGachaName)
			v.gems, _ = strconv.ParseInt(g.Row.Text(overlay.ColGachaGems), 10, 64)
			v.honor, _ = strconv.ParseInt(g.Row.Text(overlay.ColGachaHonor), 10, 64)
			v.detail = g.Row.Text("W2c9g0Je") // detail_msg
		}
		if g.Record.DetailMsg != nil {
			v.detail = *g.Record.DetailMsg
		}
		if g.Record.Banner != nil {
			v.banner = *g.Record.Banner
		}
		for _, e := range rot.Rotation.Pool {
			if e.Gate == g.ID {
				v.rotating, v.art, v.artOwn = true, e.Art, e.Art != ""
				if e.Art == "" {
					v.art = rot.Rotation.DefaultArt
				}
			}
		}
		for _, r := range tiles.Rows {
			if slices.Contains(strings.Split(r.Text(overlay.ColTileGates), ","), itoa(g.ID)) {
				v.tiles = append(v.tiles, r.Text(overlay.ColTileID))
				if v.art == "" {
					v.art, v.artOwn = r.Text(overlay.ColTileImg), true
				}
			}
		}
		set.byID[g.ID] = v
	}
	return set, nil
}

// GateCheck returns the publication checklist of gate id at instant at; ErrNotFound if the
// game has no such gate.
func (s *Service) GateCheck(_ context.Context, id int32, at time.Time) (GateCheck, error) {
	set, err := s.gates()
	if err != nil {
		return GateCheck{}, err
	}
	g, ok := set.byID[uint32(id)]
	if !ok {
		return GateCheck{}, fmt.Errorf("gate %d: %w", id, ErrNotFound)
	}
	return s.gateCheck(set, g, at), nil
}

// GateChecks returns the checklist of every gate, by id: one reading of the files for all of them.
func (s *Service) GateChecks(_ context.Context, at time.Time) (map[int32]GateCheck, error) {
	set, err := s.gates()
	if err != nil {
		return nil, err
	}
	out := make(map[int32]GateCheck, len(set.byID))
	for id, g := range set.byID {
		out[int32(id)] = s.gateCheck(set, g, at)
	}
	return out, nil
}

func (s *Service) gateCheck(set *gateSet, g gateView, at time.Time) GateCheck {
	out := GateCheck{ID: int32(g.id), Name: g.name, NextStart: set.nextStart,
		Checks: []Check{checkName(g), s.checkImage(g), s.checkPool(g), s.checkText(g), s.checkUnits(g), s.checkRail(set, g, at.Unix())}}
	out.Total = len(out.Checks)
	for _, c := range out.Checks {
		if c.State == CheckOK {
			out.Passed++
		}
	}
	out.Ready = out.Passed == out.Total
	out.Summary = fmt.Sprintf("%d of %d", out.Passed, out.Total)
	return out
}

// point builds a check of g, with the action that fixes it when it fails.
func point(g gateView, code, state, text string, facts Facts, action, label string) Check {
	c := Check{Code: code, State: state, Text: text, Facts: facts}
	if state == CheckFailed {
		c.Action = &Action{action, label, "/gates/" + itoa(g.id)}
	}
	return c
}

func checkName(g gateView) Check {
	fail := func(reason, text string) Check {
		return point(g, PointName, CheckFailed, text, Facts{Reason: reason}, "edit_gate", "Set the name and the price")
	}
	switch {
	case !g.sold:
		return fail("no_row", "The gate has no name nor price in the game tables: it is not on sale.")
	case g.rejected != "":
		return fail("rejected", "The server rejects the edited gate: "+g.rejected)
	case strings.TrimSpace(g.name) == "":
		return fail("no_name", "The gate has no name.")
	case g.gems > 0:
		return point(g, PointName, CheckOK, "Named, "+count(g.gems, "gem")+" per summon.", Facts{Name: g.name, Reason: "gems", Count: g.gems}, "", "")
	case g.honor > 0:
		return point(g, PointName, CheckOK, "Named, "+count(g.honor, "honor point")+" per summon.", Facts{Name: g.name, Reason: "honor", Count: g.honor}, "", "")
	case g.ticket != "":
		return point(g, PointName, CheckOK, "Named, opened by a summon ticket.", Facts{Name: g.name, Reason: "ticket", ID: g.ticket}, "", "")
	}
	return fail("no_price", "The gate has no price, and no summon ticket opens it.")
}

func (s *Service) checkImage(g gateView) Check {
	if g.art == "" {
		return point(g, PointImage, CheckFailed, "No tile gives the gate an image.", Facts{Reason: "none"}, "choose_gate_image", "Choose an image")
	}
	rel := "gacha/" + strings.TrimPrefix(g.art, "/")
	facts := Facts{Name: g.art, Paths: []string{rel}}
	switch {
	case s.cfg.HasFile == nil:
		return point(g, PointImage, CheckUnknown, "The game files cannot be read here: whether "+rel+" exists is unknown.", facts, "", "")
	case !s.cfg.HasFile(rel):
		facts.Reason = "missing"
		return point(g, PointImage, CheckFailed, "The tile image "+rel+" is missing from the game files.", facts, "choose_gate_image", "Choose an image")
	case !g.artOwn:
		facts.Reason = "default"
		return point(g, PointImage, CheckOK, "The tile shows the default image of the rotation.", facts, "", "")
	}
	return point(g, PointImage, CheckOK, "The tile image exists.", facts, "", "")
}

func (s *Service) checkPool(g gateView) Check {
	units, total := map[uint32]bool{}, uint64(0)
	for _, p := range g.pool {
		if p.Weight > 0 {
			units[uint32(p.UnitID)], total = true, total+uint64(p.Weight)
		}
	}
	// The chance of a unit is its weight over the total: a pool with a positive weight always
	// adds up to 100 %.
	if total == 0 {
		return point(g, PointPool, CheckFailed, "The pool gives no unit.", Facts{Total: int64(len(g.pool))}, "edit_gate", "Add units")
	}
	return point(g, PointPool, CheckOK, "The pool holds "+count(int64(len(units)), "unit")+"; the rates add up to 100 %.", Facts{Count: int64(len(units))}, "", "")
}

func (s *Service) checkText(g gateView) Check {
	want, ok := s.cfg.Catalog().RatesText(g.pool)
	switch {
	case !ok:
		return point(g, PointText, CheckUnknown, "The rates text cannot be computed: the pool is empty or has units the server does not know.", Facts{Reason: "no_rates"}, "", "")
	case strings.TrimSpace(g.detail) == "":
		return point(g, PointText, CheckFailed, "The gate shows no rates.", Facts{Reason: "none"}, "update_rates_text", "Write the rates")
	case !catalog.IsRatesText(g.detail):
		return point(g, PointText, CheckUnknown, "The text was written by hand: compare it with the rates.", Facts{Reason: "handwritten"}, "", "")
	case g.detail != want:
		return point(g, PointText, CheckFailed, "The rates shown to the players are not those of the pool.", Facts{Reason: "stale"}, "update_rates_text", "Update the rates")
	}
	return point(g, PointText, CheckOK, "The rates shown are those of the pool.", Facts{}, "", "")
}

func (s *Service) checkUnits(g gateView) Check {
	cat := s.cfg.Catalog()
	var refs []Ref
	var names []string
	seen := map[uint32]bool{}
	reason := ""
	for _, p := range g.pool {
		id := uint32(p.UnitID)
		if p.Weight == 0 || seen[id] {
			continue
		}
		seen[id] = true
		_, known := cat.Unit(int32(id))
		if known && !s.cfg.ClientLacksUnit(id) {
			continue
		}
		if !known {
			reason = "server"
		} else if reason == "" {
			reason = "client"
		}
		refs, names = append(refs, Ref{itoa(id), p.Name}), append(names, quoted(p.Name, itoa(id)))
	}
	if len(refs) == 0 {
		return point(g, PointUnits, CheckOK, "The game knows every unit of the pool.", Facts{Count: int64(len(seen))}, "", "")
	}
	return point(g, PointUnits, CheckFailed, count(int64(len(refs)), "unit")+" of the pool unknown to the game: "+listed(names)+".",
		Facts{Reason: reason, Count: int64(len(refs)), Total: int64(len(seen)), Items: refs}, "edit_gate", "Remove these units")
}

func (s *Service) checkRail(set *gateSet, g gateView, now int64) Check {
	fail := func(facts Facts, text, action, label, path string) Check {
		return Check{Code: PointRail, State: CheckFailed, Text: text, Facts: facts, Action: &Action{action, label, path}}
	}
	if g.id == summon.KTutorialGachaID {
		return fail(Facts{Reason: "tutorial"}, "This is the gate of the tutorial: no player sees it afterwards.", "edit_tiles", "See the tiles", "/gates/tiles")
	}
	// The rail leaves the gates of the rotation out of its fixed tiles.
	if !g.rotating {
		if len(g.tiles) > 0 {
			return point(g, PointRail, CheckOK, "The gate has its own tile, all year round.", Facts{Reason: "fixed", ID: g.tiles[0]}, "", "")
		}
		return fail(Facts{Reason: "nowhere"}, "The gate is on no tile and not in the rotation: players cannot reach it.", "edit_rotation", "Put it in the rotation", "/rotation")
	}
	week := gme.GameWeekAt(now)
	const ahead = 104
	weeks, _ := set.weeks(week, ahead)
	for i, gates := range weeks {
		if !slices.Contains(gates, g.id) {
			continue
		}
		at := gme.GameWeekStart(week + int64(i))
		facts := Facts{Reason: "this_week", At: Time(at), Until: Time(gme.GameWeekStart(week + int64(i) + 1))}
		switch i {
		case 0:
			return point(g, PointRail, CheckOK, "Featured this week.", facts, "", "")
		case 1:
			facts.Reason = "next_week"
			return point(g, PointRail, CheckOK, "Featured next week, from "+stamp(at)+".", facts, "", "")
		}
		facts.Reason = "later"
		return fail(facts, "Neither this week nor next: featured from "+stamp(at)+".", "edit_rotation", "Move it in the rotation", "/rotation")
	}
	return fail(Facts{Reason: "never"}, "The gate is in the rotation but comes up in none of the next two years.", "edit_rotation", "Move it in the rotation", "/rotation")
}
