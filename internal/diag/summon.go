package diag

// The summon screen as the players will see it: the board of the coming weeks, a change of the
// rotation read back before it is written, the tickets and what they open, the best picture of a
// gate, the checklist of a gate that does not exist yet.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/overlay"
)

// ---- Picture of a gate ------------------------------------------------------------------

// Kinds of picture of a gate.
const (
	PictureTile    = "tile"    // its tile of the rail
	PictureBanner  = "banner"  // the banner of its record
	PictureDefault = "default" // the default tile of the rotation
	PictureUnit    = "unit"    // the thumbnail of its first unit: a square, not a tile
)

// GatePicture is the best picture there is of a gate.
type GatePicture struct {
	Path string `json:"path,omitempty"` // under content/; "": none
	Kind string `json:"kind,omitempty"`
}

// GatePictures returns the best picture of every gate, by id: its own tile, its banner, the default
// tile of the rotation, then its first unit. Only files that exist are named, so a gate without any
// has no entry.
func (s *Service) GatePictures(_ context.Context) (map[int32]GatePicture, error) {
	set, err := s.gates()
	if err != nil {
		return nil, err
	}
	out := make(map[int32]GatePicture, len(set.byID))
	for id, g := range set.byID {
		if p := s.picture(g); p.Path != "" {
			out[int32(id)] = p
		}
	}
	return out, nil
}

func (s *Service) picture(g gateView) GatePicture {
	has := func(name string) string {
		if rel := "gacha/" + strings.TrimPrefix(name, "/"); name != "" && s.cfg.HasFile != nil && s.cfg.HasFile(rel) {
			return rel
		}
		return ""
	}
	tile, kind := has(g.art), PictureTile
	if tile != "" && !g.artOwn {
		kind = PictureDefault
	}
	if tile != "" && kind == PictureTile {
		return GatePicture{tile, kind}
	}
	if b := has(g.banner); b != "" {
		return GatePicture{b, PictureBanner}
	}
	if tile != "" {
		return GatePicture{tile, kind}
	}
	if s.cfg.HasFile == nil {
		return GatePicture{}
	}
	// The unit most likely shown first: the rarest, then the heaviest.
	best, rarity, weight := "", int32(-1), uint32(0)
	for _, p := range g.pool {
		u, ok := s.cfg.Catalog().Unit(int32(p.UnitID))
		if ok && (u.Rarity > rarity || (u.Rarity == rarity && uint32(p.Weight) > weight)) && s.cfg.HasFile(u.Thumb()) {
			best, rarity, weight = u.Thumb(), u.Rarity, uint32(p.Weight)
		}
	}
	if best == "" {
		return GatePicture{}
	}
	return GatePicture{best, PictureUnit}
}

// ---- Board of the weeks -----------------------------------------------------------------

// What is wrong with a tile of the board, or with a week.
const (
	RailUnknownGate = "rail.unknown_gate" // the game has no such gate
	RailNoImage     = "rail.no_image"
	RailEmptyPool   = "rail.empty_pool"
	RailRepeat      = "rail.repeat"  // featured the week before too
	RailStopped     = "rail.stopped" // the rotation gives no gate
)

// RailGate is a featured tile of a week.
type RailGate struct {
	Gate    Ref         `json:"gate"`
	Tile    int32       `json:"tile"` // the slot: the tile that carries it
	Picture GatePicture `json:"picture"`
	Image   string      `json:"image,omitempty"` // as named in the rotation
	Issues  []string    `json:"issues,omitempty"`
}

// RailWeek is a week of the board.
type RailWeek struct {
	Week  int64      `json:"week"`
	Start Time       `json:"start"`
	Gates []RailGate `json:"gates"`
}

// RailBoard is the featured tiles of the coming weeks, in the order of the rail.
type RailBoard struct {
	Weeks []RailWeek `json:"weeks"`
	// Every: the number of weeks after which the rotation starts again.
	Every  int       `json:"every_weeks"`
	Pool   int       `json:"gates_in_rotation"`
	Issues []Finding `json:"issues"`
}

// cycle returns the number of weeks after which a rotation starts again.
func cycle(r overlay.Rotation) int {
	a, b := len(r.Pool), len(r.SlotTiles)
	if a == 0 || b == 0 {
		return 0
	}
	for b != 0 {
		a, b = b, a%b
	}
	return len(r.Pool) / a
}

// RailBoard returns the featured tiles of the n weeks from the one of at, with what is wrong.
func (s *Service) RailBoard(_ context.Context, at time.Time, n int) (RailBoard, error) {
	set, err := s.gates()
	if err != nil {
		return RailBoard{}, err
	}
	if !set.nextStart {
		return RailBoard{}, fmt.Errorf("the overlay is off, the rotation cannot be changed: %w", ErrInput)
	}
	return s.railBoard(set, gme.GameWeekAt(at.Unix()), max(1, min(n, 52))), nil
}

func (s *Service) railBoard(set *gateSet, week int64, n int) RailBoard {
	r := set.rotation
	out := RailBoard{Every: cycle(r), Pool: len(r.Pool)}
	rows, ok := overlay.RotationWeeks(r, week-1, n+1)
	if !ok || len(rows) < 2 {
		out.Issues = []Finding{{Code: RailStopped, Severity: Urgent, Module: "gates",
			Text:   "The rotation cannot run: its first week is not a Monday, or it has fewer gates than tiles to fill.",
			Action: &Action{"edit_rotation", "Fill the rotation", "/rotation/pool"}}}
		return out
	}
	seen := map[string]bool{}
	for i, row := range rows[1:] {
		w := RailWeek{Week: row.Week, Start: Time(row.Start)}
		for slot, id := range row.Gates {
			g, known := set.byID[id]
			tile := RailGate{Gate: Ref{itoa(id), g.name}, Tile: r.SlotTiles[slot], Image: g.art, Picture: s.picture(g)}
			issue := func(code string, sev Severity, text, action, label string) {
				tile.Issues = append(tile.Issues, code)
				if seen[code+tile.Gate.ID] {
					return
				}
				seen[code+tile.Gate.ID] = true
				if i > 1 && sev == Urgent {
					sev = Soon
				}
				out.Issues = append(out.Issues, Finding{Code: code, Severity: sev, Module: "gates", Text: text,
					Facts:  Facts{ID: tile.Gate.ID, Name: g.name, At: w.Start, Until: Time(gme.GameWeekStart(row.Week + 1))},
					Action: &Action{action, label, "/rotation?gate=" + tile.Gate.ID}})
			}
			name := "Gate " + quoted(g.name, itoa(id))
			switch {
			case !known || !g.sold:
				issue(RailUnknownGate, Urgent, name+" is featured from "+stamp(row.Start)+" but the game has no such gate.", "edit_rotation", "Replace it")
			case s.checkImage(g).State == CheckFailed:
				issue(RailNoImage, Urgent, name+" is featured from "+stamp(row.Start)+" without a tile image: players see an empty tile.", "choose_gate_image", "Choose an image")
			}
			if known && s.checkPool(g).State == CheckFailed {
				issue(RailEmptyPool, Urgent, name+" is featured from "+stamp(row.Start)+" but gives no unit.", "edit_gate", "Add units")
			}
			if slices.Contains(rows[i].Gates, id) {
				issue(RailRepeat, Info, name+" is featured two weeks in a row, up to the week of "+stamp(row.Start)+".", "edit_rotation", "Swap it")
			}
			w.Gates = append(w.Gates, tile)
		}
		out.Weeks = append(out.Weeks, w)
	}
	sortFindings(out.Issues)
	return out
}

// ---- Change of the rotation -------------------------------------------------------------

// Changes of the rotation.
const (
	RotationSwapGates = "swap_gates" // two featured gates trade their places
	RotationSwapWeeks = "swap_weeks" // two weeks trade all their gates
	RotationReplace   = "replace"    // a gate takes the place of another one
	RotationImage     = "image"      // the image of a featured tile
)

// RotationAsk is a change of the rotation, as asked.
type RotationAsk struct {
	Change string
	Gate   uint32 // the gate that moves, is replaced, or whose image changes
	With   uint32 // the other gate
	Week   int64  // swap_weeks: the two weeks; otherwise the week Gate is looked at (0: its next one)
	To     int64
	Image  string // image of the tile, for the gate that comes in
	// Once: the change holds for its week only; the rotation goes back to what it was afterwards.
	Once bool
}

// RotationWeekChange is a week a change touches.
type RotationWeekChange struct {
	Week   int64 `json:"week"`
	Start  Time  `json:"start"`
	Before []Ref `json:"before"`
	After  []Ref `json:"after"`
}

// RotationPlan is a change of the rotation, ready to be read back then written.
type RotationPlan struct {
	Weeks []RotationWeekChange `json:"weeks"` // of the coming year (up to Back for a change made once)
	Every int                  `json:"every_weeks"`
	// Out: gates that leave the rotation; In: those that enter it.
	Out []Ref `json:"out"`
	In  []Ref `json:"in"`
	// ThisWeek: the tiles players see now change.
	ThisWeek bool `json:"this_week"`
	// Back: when the rotation goes back to what it was (Once).
	Back     Time              `json:"back,omitempty"`
	Text     string            `json:"text"`
	Rotation overlay.Rotation  `json:"rotation"` // the file to write (server/archive/summon_rotation.json)
	Before   overlay.Rotation  `json:"-"`
	SHA      string            `json:"base_sha"`
	Names    map[uint32]string `json:"-"`
}

const planHorizon = 52

// RotationPlan prepares a change of the rotation; ErrInput says why it cannot be made.
func (s *Service) RotationPlan(_ context.Context, ask RotationAsk, at time.Time) (RotationPlan, error) {
	var out RotationPlan
	refuse := func(why string) (RotationPlan, error) { return out, fmt.Errorf("%s: %w", why, ErrInput) }
	set, err := s.gates()
	if err != nil {
		return out, err
	}
	o := s.overlay()
	if o == nil {
		return refuse("the overlay is off, the rotation cannot be changed")
	}
	st, err := o.SummonRotation()
	if err != nil {
		return out, err
	}
	now := gme.GameWeekAt(at.Unix())
	r := st.Rotation
	r.Pool = slices.Clone(r.Pool)
	place := func(id uint32) int {
		return slices.IndexFunc(r.Pool, func(e overlay.RotationGate) bool { return e.Gate == id })
	}
	before, ok := overlay.RotationWeeks(st.Rotation, now, planHorizon)
	if !ok {
		return refuse("the rotation cannot run: repair it first")
	}
	next := func(id uint32) int64 { // the next week of a gate
		for _, w := range before {
			if slices.Contains(w.Gates, id) {
				return w.Week
			}
		}
		return 0
	}
	switch ask.Change {
	case RotationSwapGates:
		a, b := place(ask.Gate), place(ask.With)
		if a < 0 || b < 0 {
			return refuse("both gates must be in the rotation")
		}
		if a == b {
			return refuse("choose two different gates")
		}
		r.Pool[a], r.Pool[b] = r.Pool[b], r.Pool[a]
	case RotationSwapWeeks:
		if ask.Week < now || ask.To < now {
			return refuse("a past week cannot change")
		}
		if ask.Week == ask.To || ask.Week >= now+planHorizon || ask.To >= now+planHorizon {
			return refuse("choose two different weeks of the coming year")
		}
		wa, wb := before[ask.Week-now].Gates, before[ask.To-now].Gates
		for i := range wa {
			if slices.Contains(wb, wa[i]) {
				return refuse("the two weeks have a gate in common, they cannot be swapped")
			}
		}
		for i := range wa {
			a, b := place(wa[i]), place(wb[i])
			r.Pool[a], r.Pool[b] = r.Pool[b], r.Pool[a]
		}
	case RotationReplace:
		a, b := place(ask.Gate), place(ask.With)
		g, known := set.byID[ask.With]
		switch {
		case a < 0:
			return refuse("the gate to replace is not in the rotation")
		case a == b:
			return refuse("choose two different gates")
		case !known || !g.sold:
			return refuse("gate " + itoa(ask.With) + " does not exist")
		case b >= 0:
			r.Pool[a], r.Pool[b] = r.Pool[b], r.Pool[a]
		default:
			r.Pool[a] = overlay.RotationGate{Gate: ask.With}
		}
		if ask.Image != "" {
			r.Pool[a].Art = ask.Image
		}
	case RotationImage:
		a := place(ask.Gate)
		if a < 0 {
			return refuse("this gate is not in the rotation")
		}
		if r.Pool[a].Art == ask.Image {
			return refuse("this image is already the one of the tile")
		}
		r.Pool[a].Art = ask.Image
	default:
		return refuse("expected change: swap_gates, swap_weeks, replace or image")
	}
	if ask.Once && ask.Change != RotationReplace {
		return refuse("only a replacement can last one week")
	}
	ref := func(id uint32) Ref { return Ref{itoa(id), set.byID[id].name} }
	refs := func(ids []uint32) []Ref {
		l := make([]Ref, 0, len(ids))
		for _, id := range ids {
			l = append(l, ref(id))
		}
		return l
	}
	out.Rotation, out.Before, out.SHA, out.Every = r, st.Rotation, st.SHA, cycle(r)
	until := now + planHorizon
	if ask.Once {
		week := cmp.Or(ask.Week, next(ask.Gate))
		if week < now || week >= until || !slices.Contains(before[week-now].Gates, ask.Gate) {
			return refuse("the gate to replace is not featured that week")
		}
		until = week + 1
		out.Back = Time(gme.GameWeekStart(until))
	}
	after, _ := overlay.RotationWeeks(r, now, int(until-now))
	for i, w := range after {
		if !slices.Equal(w.Gates, before[i].Gates) {
			out.Weeks = append(out.Weeks, RotationWeekChange{Week: w.Week, Start: Time(w.Start), Before: refs(before[i].Gates), After: refs(w.Gates)})
		}
	}
	for _, e := range st.Rotation.Pool {
		if place(e.Gate) < 0 {
			out.Out = append(out.Out, ref(e.Gate))
		}
	}
	for _, e := range r.Pool {
		if !slices.ContainsFunc(st.Rotation.Pool, func(x overlay.RotationGate) bool { return x.Gate == e.Gate }) {
			out.In = append(out.In, ref(e.Gate))
		}
	}
	out.ThisWeek = len(out.Weeks) > 0 && out.Weeks[0].Week == now || ask.Change == RotationImage && slices.Contains(before[0].Gates, ask.Gate)
	out.Text = rotationText(ask, out, ref)
	return out, nil
}

func rotationText(ask RotationAsk, p RotationPlan, ref func(uint32) Ref) string {
	names := func(l []Ref) string {
		var s []string
		for _, r := range l {
			s = append(s, quoted(r.Name, r.ID))
		}
		return strings.Join(s, ", ")
	}
	var parts []string
	if ask.Change == RotationImage {
		g := ref(ask.Gate)
		parts = append(parts, "The tile of "+quoted(g.Name, g.ID)+" shows another image. The calendar does not move.")
	}
	for i, w := range p.Weeks {
		if i == 2 {
			parts = append(parts, count(int64(len(p.Weeks)-2), "other week")+" of the coming year change too.")
			break
		}
		parts = append(parts, "From "+stamp(int64(w.Start))+" the featured tiles are "+names(w.After)+" instead of "+names(w.Before)+".")
	}
	if len(p.Out) > 0 && p.Back == 0 {
		parts = append(parts, names(p.Out)+" leaves the rotation.")
	}
	if p.Back != 0 {
		parts = append(parts, "On "+stamp(int64(p.Back))+" the rotation must go back to what it is today: schedule it.")
	} else if len(p.Weeks) > 0 {
		parts = append(parts, "The rotation starts again every "+count(int64(p.Every), "week")+": the change comes back at each turn.")
	}
	return strings.Join(parts, " ")
}

// ---- Tickets ----------------------------------------------------------------------------

// What is wrong with a ticket.
const (
	TicketNoGate = "ticket.no_gate" // opens a gate the game does not have
	TicketNoName = "ticket.no_name"
	TicketNoIcon = "ticket.no_icon"
)

// TicketView is a summon ticket: what it opens and who holds it.
type TicketView struct {
	ID     string   `json:"id"`
	Name   string   `json:"name,omitempty"`
	Gate   Ref      `json:"gate"`     // zero: every gate
	Any    bool     `json:"any_gate"` // opens every gate
	Icon   string   `json:"icon"`     // under content/; "": none
	Each   int64    `json:"per_pull"` // tickets for one summon
	Held   int64    `json:"held"`     // tickets the players hold
	Owned  int64    `json:"players"`  // players who hold some
	OnRail bool     `json:"on_rail"`  // its gate is on the rail this week (or it opens every gate)
	Issues []string `json:"issues,omitempty"`
}

// TicketsView is every ticket. Universal: the plain summon tickets of the players, which are not in
// the table.
type TicketsView struct {
	Tickets          []TicketView `json:"tickets"`
	Universal        int64        `json:"universal_held"`
	UniversalPlayers int64        `json:"universal_players"`
}

// Tickets returns the summon tickets, what each opens and who holds it. icon tells whether an icon
// of content/summon_ticket_v2/ exists (nil: the game files).
func (s *Service) Tickets(ctx context.Context, at time.Time) (TicketsView, error) {
	var out TicketsView
	o := s.overlay()
	if o == nil {
		return out, fmt.Errorf("the overlay is off: %w", ErrInput)
	}
	set, err := s.gates()
	if err != nil {
		return out, err
	}
	t, err := o.SummonTable("summon_ticket_v2_mst.json")
	if err != nil {
		return out, err
	}
	type holders struct{ players, count int64 }
	held := map[string]holders{}
	res, err := s.cfg.DB.Exec(ctx, "SELECT ticket_id, COUNT(*) AS players, CAST(SUM(count) AS BIGINT) AS held FROM user_summon_tickets_v2 WHERE count > 0 GROUP BY ticket_id;")
	if err != nil {
		return out, err
	}
	for _, row := range res.Rows() {
		held[strconv.FormatInt(row.Int64("ticket_id"), 10)] = holders{row.Int64("players"), row.Int64("held")}
	}
	if res, err = s.cfg.DB.Exec(ctx, "SELECT COUNT(*) AS players, COALESCE(CAST(SUM(summon_tickets) AS BIGINT), 0) AS held FROM user_info WHERE summon_tickets > 0;"); err != nil {
		return out, err
	}
	for _, row := range res.Rows() {
		out.UniversalPlayers, out.Universal = row.Int64("players"), row.Int64("held")
	}
	week, _ := set.weeks(gme.GameWeekAt(at.Unix()), 1)
	for _, row := range t.Rows {
		v := TicketView{ID: row.Text(overlay.ColTicketID), Name: strings.TrimSpace(row.Text(overlay.ColTicketName)), Each: 1}
		if n, err := strconv.ParseInt(row.Text(overlay.ColTicketNeed), 10, 64); err == nil && n > 0 {
			v.Each = n
		}
		v.Owned, v.Held = held[v.ID].players, held[v.ID].count
		if img := row.Text(overlay.ColTicketImg); img != "" {
			if rel := "summon_ticket_v2/" + img; s.cfg.HasFile == nil || s.cfg.HasFile(rel) {
				v.Icon = rel
			}
		}
		if gate := strings.TrimSpace(row.Text(overlay.ColTicketGate)); gate == "" || gate == "0" {
			v.Any, v.OnRail = true, true
		} else {
			n, _ := strconv.ParseUint(gate, 10, 32)
			g, ok := set.byID[uint32(n)]
			v.Gate = Ref{gate, g.name}
			if !ok || !g.sold {
				v.Issues = append(v.Issues, TicketNoGate)
			}
			v.OnRail = ok && (slices.Contains(week[0], g.id) || len(g.tiles) > 0 && !g.rotating)
		}
		if v.Name == "" {
			v.Issues = append(v.Issues, TicketNoName)
		}
		if v.Icon == "" {
			v.Issues = append(v.Issues, TicketNoIcon)
		}
		out.Tickets = append(out.Tickets, v)
	}
	return out, nil
}

// todoTickets: tickets that players hold and that open nothing.
func (s *Service) todoTickets(ctx context.Context, now int64) ([]Finding, error) {
	if s.overlay() == nil {
		return nil, errOff
	}
	if _, err := s.gates(); err != nil {
		return nil, errOff // the check of the gates says so
	}
	all, err := s.Tickets(ctx, time.Unix(now, 0))
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, t := range all.Tickets {
		if t.Held == 0 || !slices.Contains(t.Issues, TicketNoGate) {
			continue
		}
		out = append(out, Finding{Code: TicketNoGate, Severity: Soon, Module: "gates",
			Facts: Facts{ID: t.ID, Name: t.Name, Count: t.Owned, Total: t.Held, Reason: "unknown_gate"},
			Text: count(t.Owned, "player") + " hold the summon ticket " + quoted(t.Name, t.ID) + ", which opens gate " + t.Gate.ID +
				": the game has no such gate.",
			Action: &Action{"edit_ticket", "Choose its gate", "/gates/tickets?id=" + t.ID}})
	}
	return out, nil
}

// ---- A gate that does not exist yet -----------------------------------------------------

// GateProposal is a gate about to be created, with its place.
type GateProposal struct {
	Record   overlay.GachaRecord
	Row      overlay.Row
	Rotation *overlay.Rotation // the rotation with the gate in it; nil: not in it
	Tile     string            // a fixed tile that will carry it
	Image    string            // the image of that tile
}

// GateReview returns the checklist of a gate that has not been written.
func (s *Service) GateReview(_ context.Context, p GateProposal, at time.Time) (GateCheck, error) {
	set, err := s.gates()
	if err != nil {
		return GateCheck{}, err
	}
	g := gateView{id: p.Record.ID, pool: p.Record.Packet().Pool, sold: true, name: p.Row.Text(overlay.ColGachaName), detail: p.Row.Text("W2c9g0Je")}
	g.gems, _ = strconv.ParseInt(p.Row.Text(overlay.ColGachaGems), 10, 64)
	g.honor, _ = strconv.ParseInt(p.Row.Text(overlay.ColGachaHonor), 10, 64)
	if p.Record.DetailMsg != nil {
		g.detail = *p.Record.DetailMsg
	}
	switch {
	case p.Rotation != nil:
		set.rotation, g.rotating = *p.Rotation, true
		for _, e := range p.Rotation.Pool {
			if e.Gate == g.id {
				g.art, g.artOwn = cmp.Or(e.Art, p.Rotation.DefaultArt), e.Art != ""
			}
		}
	case p.Tile != "":
		g.tiles, g.art, g.artOwn = []string{p.Tile}, p.Image, true
	}
	set.byID[g.id] = g
	return s.gateCheck(set, g, at), nil
}

// HasGateImage reports whether content/gacha/<name> exists; true when the game files cannot be read.
func (s *Service) HasGateImage(name string) bool {
	return s.cfg.HasFile == nil || !strings.Contains(name, "..") && s.cfg.HasFile("gacha/"+strings.TrimPrefix(name, "/"))
}
