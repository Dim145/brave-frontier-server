package mcpadmin

// The tool gates: a short list of the summon gates, with what helps to choose one, and on request
// everything the files say of one gate, the whole weekly rotation, or the rows of gacha_mst.json
// that no gate uses. All of it at once is 1.8 million characters on the real tables, more than any
// AI model reads: every list is paged, and says how to get the rest.

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/gme/summon"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
)

type gatesInput struct {
	ID     int64  `json:"id,omitempty" jsonschema:"id of one gate, for its detail: price, texts, images, place, and its pool with the rate of each unit; absent: a list"`
	Query  string `json:"query,omitempty" jsonschema:"keeps the names that hold these words, or this id: names of gates, or, with id, names of the units of its pool"`
	List   string `json:"list,omitempty" jsonschema:"without id, what to list: gates (default), rotation (the whole weekly rotation, in its order, with its settings) or no_pool (the rows of gacha_mst.json without a pool: no gate of this server uses them)"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of lines at most (default 50, or 100 units with id; 200 at most)"`
	Offset int    `json:"offset,omitempty" jsonschema:"number of lines to skip: the next_offset of the previous answer"`
}

// Values of gatesInput.List.
const (
	listGates    = "gates"
	listRotation = "rotation"
	listNoPool   = "no_pool"
)

const (
	linesDefault = 50  // lines of a list
	unitsDefault = 100 // units of a pool
	linesMax     = 200 // lines of a page, at most
	// gatesWeeks: weeks of the rotation in the short list, this one included; rail_board gives more.
	gatesWeeks = 4
	// gatesAhead: how far the next weeks of a gate are searched.
	gatesAhead = 104
	maxLabel   = 80 // characters of a name in a list
)

// Where players find a gate.
const (
	gateFeatured   = "featured"
	gateInRotation = "in_rotation"
	gateOnRail     = "on_rail"
	gateOffRail    = "off_rail"
	gateTutorial   = "tutorial"
	gateRejected   = "rejected"
	gateNoRow      = "no_row"
	gateNoPool     = "no_pool"
	gateUnknown    = "unknown" // the tiles or the rotation cannot be read
)

// colGachaCaption is the caption column of gacha_mst.json (caption_msg).
const colGachaCaption = "3sdHQb69"

// listPage says which part of a list the answer holds.
type listPage struct {
	Total      int    `json:"total"`
	Offset     int    `json:"offset"`
	Shown      int    `json:"shown"`
	NextOffset int    `json:"next_offset,omitempty"`
	Note       string `json:"note,omitempty"`
}

// paged returns the lines of list from offset, limit at most, and what to say of the rest; what
// names the lines.
func paged[T any](list []T, offset, limit int, what string) ([]T, listPage) {
	total := len(list)
	from := min(max(offset, 0), total)
	to := min(from+limit, total)
	p := listPage{Total: total, Offset: from, Shown: to - from}
	switch {
	case total == 0:
		p.Note = "no " + what + " found"
	case from == total:
		p.Note = sprintf("offset is past the end: %d %s in all", total, what)
	case to < total:
		p.NextOffset = to
		p.Note = sprintf("%d more %s: repeat the call with offset=%d", total-to, what, to)
	}
	return append([]T{}, list[from:to]...), p
}

// gateRef names a gate.
type gateRef struct {
	ID   uint32 `json:"id"`
	Name string `json:"name,omitempty"`
	// Title: what players read on the gate, when it is not its name.
	Title string `json:"title,omitempty"`
}

type ticketRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// gateLine is a gate in a list.
type gateLine struct {
	gateRef
	Price   string      `json:"price,omitempty"`
	Tickets []ticketRef `json:"tickets,omitempty"`
	Units   int         `json:"units"`
	State   string      `json:"state"`
	Overlay bool        `json:"overlay,omitempty"`
}

type gateWeek struct {
	From  string    `json:"from"`
	Gates []gateRef `json:"gates"`
}

// rotationShort is the rotation in the short list.
type rotationShort struct {
	Weeks   []gateWeek `json:"weeks"`
	Gates   int        `json:"gates_in_rotation"`
	Problem string     `json:"problem,omitempty"`
}

type gatesAnswer struct {
	listPage
	// NoPool: rows of gacha_mst.json without a pool that match too (list=no_pool).
	NoPool        int            `json:"rows_without_pool"`
	Problems      []string       `json:"problems,omitempty"`
	Rotation      *rotationShort `json:"rotation,omitempty"`
	RotationError string         `json:"rotation_error,omitempty"`
	Gates         []gateLine     `json:"gates"`
	GatesError    string         `json:"gates_error,omitempty"`
}

type noPoolAnswer struct {
	listPage
	Problems []string  `json:"problems,omitempty"`
	Rows     []poolRow `json:"rows"`
}

type poolRow struct {
	gateRef
	Price string `json:"price,omitempty"`
}

// rotationLine is a gate of the rotation, at its place in the file.
type rotationLine struct {
	Place int `json:"place"`
	gateRef
	Image string `json:"image,omitempty"` // "": the default one
}

type rotationAnswer struct {
	listPage
	Path         string         `json:"path"`
	FromOverlay  bool           `json:"from_overlay"`
	Digest       string         `json:"digest,omitempty"`
	Problem      string         `json:"problem,omitempty"`
	About        string         `json:"about,omitempty"`
	FirstWeek    string         `json:"first_week"`
	GraceSeconds int64          `json:"grace_seconds"`
	DefaultImage string         `json:"default_image"`
	AfterTile    int32          `json:"after_tile"`
	SlotTiles    []int32        `json:"slot_tiles"`
	Weeks        []gateWeek     `json:"weeks"`
	Order        []rotationLine `json:"order"`
}

type gatePlace struct {
	Place int    `json:"place"`
	Image string `json:"image"`
	// Weeks: the first days of its next weeks, this one included.
	Weeks []string `json:"weeks"`
}

type gateUnit struct {
	Unit    uint32  `json:"unit_id"`
	Name    string  `json:"name,omitempty"`
	Weight  uint32  `json:"weight"`
	Percent float64 `json:"percent"`
}

// recordTexts is the record of gacha.json without its pool.
type recordTexts struct {
	Priority   uint32  `json:"priority"`
	Button     *string `json:"button,omitempty"`
	Background *string `json:"background,omitempty"`
	Door       *string `json:"door,omitempty"`
	Banner     *string `json:"banner,omitempty"`
	Caption    *string `json:"caption_msg,omitempty"`
	Detail     *string `json:"detail_msg,omitempty"`
	// From: "image", "overlay" or "overlay, instead of the image".
	From string `json:"from"`
}

type gateDetail struct {
	gateLine
	Rejected string `json:"rejected,omitempty"`
	// PlainTickets: the plain summon tickets pay for it too.
	PlainTickets bool              `json:"plain_tickets"`
	Tiles        []string          `json:"tiles,omitempty"`
	Rotation     *gatePlace        `json:"rotation,omitempty"`
	Record       *recordTexts      `json:"record,omitempty"`
	Row          overlay.Row       `json:"row,omitempty"`
	RowFrom      string            `json:"row_from,omitempty"`
	Digests      map[string]string `json:"digests,omitempty"`
	Problems     []string          `json:"problems,omitempty"`
	TotalWeight  uint64            `json:"total_weight"`
	Pool         struct {
		listPage
		Units []gateUnit `json:"units"`
	} `json:"pool"`
}

// gateFiles is what the tool reads: the files of the domain, as the next startup reads them.
type gateFiles struct {
	gates       *overlay.Gates
	rotation    overlay.RotationState
	rotationErr error
	week        int64
	weeks       []summon.OverlayRotationWeek // from this one; nil: the rotation cannot run
	tiles       map[string][]string          // gate: its fixed tiles
	tickets     map[string][]ticketRef       // gate: the tickets that open it only
	unplaced    bool                         // the tiles or the rotation cannot be read
	problems    []string
}

func readGateFiles(s *overlay.Service, now time.Time) (*gateFiles, error) {
	f := &gateFiles{week: gme.GameWeekAt(now.Unix()), tiles: map[string][]string{}, tickets: map[string][]ticketRef{}}
	if f.rotation, f.rotationErr = s.SummonRotation(); f.rotationErr != nil {
		f.unplaced = true
	} else {
		f.weeks, _ = overlay.RotationWeeks(f.rotation.Rotation, f.week, gatesAhead)
	}
	var err error
	if f.gates, err = s.SummonGates(); err != nil {
		return f, err
	}
	for _, p := range []struct {
		path, text string
	}{{overlay.PathGacha, f.gates.Problem.String()}, {overlay.PathGachaMst, f.gates.MstIssue.String()}} {
		if p.text != "" {
			f.problems = append(f.problems, p.path+": "+p.text)
		}
	}
	if t, err := s.SummonTable("gacha_category_mst.json"); err != nil {
		f.unplaced = true
		f.problems = append(f.problems, err.Error())
	} else {
		for _, r := range t.Rows {
			for _, id := range strings.Split(r.Text(overlay.ColTileGates), ",") {
				f.tiles[id] = append(f.tiles[id], r.Text(overlay.ColTileID))
			}
		}
	}
	if t, err := s.SummonTable("summon_ticket_v2_mst.json"); err != nil {
		f.problems = append(f.problems, err.Error())
	} else {
		for _, r := range t.Rows {
			id := r.Text(overlay.ColTicketGate)
			f.tickets[id] = append(f.tickets[id], ticketRef{r.Text(overlay.ColTicketID), r.Text(overlay.ColTicketName)})
		}
	}
	return f, nil
}

// label is a name for a list, cut if it is very long.
func label(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxLabel {
		return string(r[:maxLabel]) + "…"
	}
	return s
}

func refOf(id uint32, row overlay.Row, caption *string) gateRef {
	ref := gateRef{ID: id, Name: label(row.Text(overlay.ColGachaName))}
	text := row.Text(colGachaCaption)
	if caption != nil {
		text = *caption
	}
	if t := label(summon.CaptionTitle(text)); t != ref.Name {
		ref.Title = t
	}
	return ref
}

// ref names the gate id; its id alone if the game does not have it.
func (f *gateFiles) ref(id uint32) gateRef {
	if f.gates != nil {
		if g, ok := f.gates.Gate(id); ok {
			return refOf(id, g.Row, g.Record.CaptionMsg)
		}
	}
	return gateRef{ID: id}
}

func priceText(row overlay.Row) string {
	if row == nil {
		return ""
	}
	if n := row.Text(overlay.ColGachaGems); n != "" && n != "0" {
		if n == "1" {
			return "1 gem"
		}
		return n + " gems"
	}
	if n := row.Text(overlay.ColGachaHonor); n != "" && n != "0" {
		return n + " honor"
	}
	return "free"
}

// place returns the index of the gate in the rotation, -1 outside it.
func (f *gateFiles) place(id uint32) int {
	return slices.IndexFunc(f.rotation.Rotation.Pool, func(e overlay.RotationGate) bool { return e.Gate == id })
}

func (f *gateFiles) state(g overlay.SummonGate) string {
	switch {
	case g.Rejected != "":
		return gateRejected
	case g.Row == nil:
		return gateNoRow
	case g.ID == summon.KTutorialGachaID:
		return gateTutorial
	case len(f.weeks) > 0 && slices.Contains(f.weeks[0].Gates, g.ID):
		return gateFeatured
	case f.place(g.ID) >= 0: // the rail leaves these out of the fixed tiles
		return gateInRotation
	case len(f.tiles[itoa(int64(g.ID))]) > 0:
		return gateOnRail
	case f.unplaced:
		return gateUnknown
	}
	return gateOffRail
}

func (f *gateFiles) line(g overlay.SummonGate) gateLine {
	return gateLine{gateRef: refOf(g.ID, g.Row, g.Record.CaptionMsg), Price: priceText(g.Row), Tickets: f.tickets[itoa(int64(g.ID))],
		Units: len(g.Record.Pool), State: f.state(g), Overlay: g.RecordOverlay || g.RowOverlay}
}

// weekList returns the n weeks from this one, with the names of their gates.
func (f *gateFiles) weekList(n int) []gateWeek {
	out := []gateWeek{}
	for _, w := range f.weeks[:min(n, len(f.weeks))] {
		v := gateWeek{From: weekDate(w.Start), Gates: []gateRef{}}
		for _, id := range w.Gates {
			v.Gates = append(v.Gates, f.ref(id))
		}
		out = append(out, v)
	}
	return out
}

func weekDate(at int64) string { return gme.GameTime(at).Format(time.DateOnly) }

// rotationProblem says what is wrong with the rotation, "" when it runs.
func (f *gateFiles) rotationProblem() string {
	var out []string
	if p := f.rotation.Problem.String(); p != "" {
		out = append(out, p)
	}
	if len(f.weeks) == 0 {
		out = append(out, "the rotation cannot run: its first week is not a Monday, or it has fewer gates than tiles to fill")
	}
	return strings.Join(out, "; ")
}

// matches reports whether the query keeps this id and one of these names (no query: all).
func matches(q catalog.Query, id uint32, names ...string) bool {
	if q.Empty() {
		return true
	}
	return slices.ContainsFunc(names, func(name string) bool { _, ok := q.Score(int64(id), name); return ok })
}

// noPoolRows returns the rows of gacha_mst.json without a record in gacha.json that match q.
func (f *gateFiles) noPoolRows(q catalog.Query) []poolRow {
	var out []poolRow
	for _, r := range f.gates.Mst.Rows {
		id, err := strconv.ParseUint(r.Text(overlay.ColGachaID), 10, 32)
		if err != nil {
			continue
		}
		if _, ok := f.gates.Gate(uint32(id)); ok {
			continue
		}
		if ref := refOf(uint32(id), r, nil); matches(q, ref.ID, ref.Name, ref.Title) {
			out = append(out, poolRow{ref, priceText(r)})
		}
	}
	return out
}

func (f *gateFiles) listGates(q catalog.Query, in gatesInput, gatesErr error) gatesAnswer {
	out := gatesAnswer{Problems: f.problems, Gates: []gateLine{}}
	switch {
	case !q.Empty() || in.Offset > 0: // the first answer gave the weeks
	case f.rotationErr != nil:
		out.RotationError = f.rotationErr.Error()
	default:
		out.Rotation = &rotationShort{Weeks: f.weekList(gatesWeeks), Gates: len(f.rotation.Rotation.Pool), Problem: f.rotationProblem()}
	}
	if gatesErr != nil {
		out.GatesError = gatesErr.Error()
		return out
	}
	var lines []gateLine
	for _, g := range f.gates.List {
		if l := f.line(g); matches(q, l.ID, l.Name, l.Title) {
			lines = append(lines, l)
		}
	}
	out.Gates, out.listPage = paged(lines, in.Offset, clamp(in.Limit, linesDefault, linesMax), "gates")
	out.NoPool = len(f.noPoolRows(q))
	return out
}

func (f *gateFiles) listRotation(q catalog.Query, in gatesInput) rotationAnswer {
	r := f.rotation.Rotation
	out := rotationAnswer{Path: overlay.PathRotation, FromOverlay: f.rotation.FromOverlay, Digest: f.rotation.SHA, Problem: f.rotationProblem(),
		About: r.About, FirstWeek: r.FirstWeek, GraceSeconds: r.GraceSeconds, DefaultImage: r.DefaultArt, AfterTile: r.AfterTile,
		SlotTiles: r.SlotTiles, Weeks: f.weekList(gatesWeeks)}
	var lines []rotationLine
	for i, e := range r.Pool {
		if ref := f.ref(e.Gate); matches(q, ref.ID, ref.Name, ref.Title) {
			lines = append(lines, rotationLine{i + 1, ref, e.Art})
		}
	}
	out.Order, out.listPage = paged(lines, in.Offset, clamp(in.Limit, linesDefault, linesMax), "gates")
	return out
}

// source says where a record or a row comes from.
func source(changed, inImage bool) string {
	switch {
	case changed && inImage:
		return "overlay, instead of the image"
	case changed:
		return "overlay"
	}
	return "image"
}

// detail returns everything the files say of the gate id, with a page of its pool; false if they do
// not have it.
func (f *gateFiles) detail(id uint32, q catalog.Query, in gatesInput) (gateDetail, bool) {
	key := itoa(int64(id))
	g, ok := f.gates.Gate(id)
	if !ok {
		row, found := f.gates.Mst.Row(key)
		if !found {
			return gateDetail{}, false
		}
		g = overlay.SummonGate{ID: id, Row: row, RowOverlay: f.gates.Mst.Overlay[key]}
	}
	out := gateDetail{gateLine: f.line(g), Rejected: g.Rejected, Tiles: f.tiles[key], Row: g.Row, Problems: f.problems, Digests: map[string]string{}}
	if slices.Contains(f.gates.Mst.Deleted, key) {
		out.RowFrom = "removed by the overlay"
	} else if g.Row != nil {
		out.RowFrom = source(g.RowOverlay, f.gates.Mst.Base[key])
		if kind, err := strconv.ParseInt(g.Row.Text(overlay.ColGachaType), 10, 32); err == nil && ok {
			out.PlainTickets = summon.SummonTicketsAccepted(id, int32(kind))
		}
	}
	for path, sum := range map[string]string{overlay.PathGacha: f.gates.SHA, overlay.PathGachaMst: f.gates.MstSHA} {
		if sum != "" {
			out.Digests[path] = sum
		}
	}
	if i := f.place(id); i >= 0 {
		p := &gatePlace{Place: i + 1, Image: f.rotation.Rotation.Pool[i].Art, Weeks: []string{}}
		if p.Image == "" {
			p.Image = f.rotation.Rotation.DefaultArt
		}
		for _, w := range f.weeks {
			if slices.Contains(w.Gates, id) && len(p.Weeks) < gatesWeeks {
				p.Weeks = append(p.Weeks, weekDate(w.Start))
			}
		}
		out.Rotation = p
	}
	if !ok {
		out.State, out.Pool.Units, out.Pool.Note = gateNoPool, []gateUnit{}, "no pool in gacha.json: no gate of this server uses this row"
		return out, true
	}
	r := g.Record
	out.Record = &recordTexts{Priority: r.Priority, Button: r.Button, Background: r.Background, Door: r.Door, Banner: r.Banner,
		Caption: r.CaptionMsg, Detail: r.DetailMsg, From: source(g.RecordOverlay, g.InImage)}
	for _, p := range r.Pool {
		out.TotalWeight += uint64(p.Weight)
	}
	var units []gateUnit
	for _, p := range r.Pool {
		if !matches(q, p.UnitID, p.Name) {
			continue
		}
		u := gateUnit{Unit: p.UnitID, Name: p.Name, Weight: p.Weight}
		if out.TotalWeight > 0 {
			u.Percent = math.Round(1e6*float64(p.Weight)/float64(out.TotalWeight)) / 1e4
		}
		units = append(units, u)
	}
	out.Pool.Units, out.Pool.listPage = paged(units, in.Offset, clamp(in.Limit, unitsDefault, linesMax), "units")
	return out, true
}

func (h *Handler) gatesTool() tool {
	return add(h, spec{Name: "gates", Title: "Summon gates", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
		Desc: "The summon gates, in short: id, name (title: what players read on it, when it differs), price, tickets that open it only, number of units in its pool, state; " +
			"and, on the first page, the featured gates of this week and the next three. total says how many gates there are, next_offset where the next page starts, query keeps some names, " +
			"rows_without_pool counts the rows of gacha_mst.json that no gate uses (list=no_pool). " +
			"For more, call it again: id gives one gate in full, with every unit of its pool and its rate in percent; list=rotation the whole weekly rotation. " +
			"state: featured (this week), in_rotation (its week will come), on_rail (a tile of its own, all year round), off_rail (on no tile: only a ticket or a selector a player owns opens it), " +
			"tutorial, rejected (the server discards it) or no_row (no price: no row in gacha_mst.json). " +
			"Read as the next startup of the server will read it. gate_check says whether a gate is ready, opening_explain whether it is open at a given time."},
		func(_ context.Context, c *call, in gatesInput) (any, error) {
			s, err := h.overlay()
			if err != nil {
				return nil, err
			}
			switch {
			case in.ID < 0 || in.ID > math.MaxUint32:
				return nil, refusal{"id of a gate expected"}
			case in.ID > 0 && in.List != "":
				return nil, refusal{"give either id (one gate) or list, not both"}
			case !slices.Contains([]string{"", listGates, listRotation, listNoPool}, in.List):
				return nil, refusal{"unknown list \"" + in.List + "\": gates, rotation or no_pool"}
			}
			q := catalog.ParseQuery(in.Query)
			f, err := readGateFiles(s, h.now())
			switch {
			case in.List == listRotation:
				if f.rotationErr != nil {
					return nil, refusal{f.rotationErr.Error()}
				}
				return f.listRotation(q, in), nil
			case in.ID == 0 && in.List != listNoPool:
				return f.listGates(q, in, err), nil
			case err != nil:
				return nil, refusal{err.Error()}
			case in.List == listNoPool:
				out := noPoolAnswer{Problems: f.problems}
				out.Rows, out.listPage = paged(f.noPoolRows(q), in.Offset, clamp(in.Limit, linesDefault, linesMax), "rows")
				return out, nil
			}
			c.target = itoa(in.ID)
			out, ok := f.detail(uint32(in.ID), q, in)
			if !ok {
				return nil, refusal{"no gate " + c.target + ": call gates without id for the list, or with query to search a name"}
			}
			return out, nil
		})
}
