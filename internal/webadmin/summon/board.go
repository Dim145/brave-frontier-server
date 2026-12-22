package summon

// The weekly rotation as a board (/rotation): the coming weeks, their tiles as the players will see
// them, and the guided changes (swap two gates, swap two weeks, replace a gate every time or for one
// week, choose an image), each read back in a sentence before it is written. The board and the
// changes are computed by internal/diag (RailBoard, RotationPlan), which the MCP tools rail_board
// and rotation_change answer too.
//
//	GET  /rotation          ?gate= &week= what can be done with a gate or a week
//	GET  /rotation/plan     a change, read back
//	POST /rotation/plan     written
//	POST /rotation/undo     what the receipt undoes (single-use token)

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// boardWeeks is the number of weeks shown; boardMore, on demand.
const (
	boardWeeks = 8
	boardMore  = 26
)

// picture returns the best picture of a gate for a page: the address, and whether it is a unit
// (a square) rather than a tile.
type picture struct {
	Src  string
	Unit bool
}

func pictureOf(p diag.GatePicture) picture {
	if p.Path == "" {
		return picture{}
	}
	return picture{Src: "/content/" + p.Path, Unit: p.Kind == diag.PictureUnit}
}

// pictures returns the best picture of every gate.
func (m *module) pictures(ctx context.Context) map[int32]diag.GatePicture {
	if m.cfg.Diag == nil {
		return nil
	}
	out, err := m.cfg.Diag.GatePictures(ctx)
	if err != nil {
		m.log.Warn("gates: pictures unavailable", "error", err)
	}
	return out
}

type boardTile struct {
	ID       string
	Name     string
	Art      picture
	Href     string
	Selected bool
	Problem  string
	Soft     bool // the problem is only good to know
}

type boardWeek struct {
	Label, Day string
	Now        bool
	Tiles      []boardTile
	Href       string // what can be done with the week
	Selected   bool
}

// gateAct is the panel of the gate or of the week chosen on the board.
type gateAct struct {
	ID, Name string
	Art      picture
	Day      string
	Week     int64
	Image    string
	Others   []tileOpt // the other gates of the rotation
	Weeks    []tileOpt // the weeks this one can be swapped with
}

// Date returns the Monday of the week, as the forms carry it.
func (g gateAct) Date() string { return weekDate(g.Week) }

type boardView struct {
	Tabs     []tab
	CanWrite bool
	Files    []overlay.FileState
	Pending  bool
	Weeks    []boardWeek
	Every    int
	More     bool
	Problems []web.Todo
	Gate     *gateAct
	Week     *gateAct
	Receipt  string
	Note     string
	Undo     string // token
}

func dayMonth(unix int64) i18n.DayMonth { return i18n.DayMonth(web.InZone(unix)) }

// dayText returns "28 Dec" in the reader's language.
func dayText(lang string, unix int64) string { return tr.T(lang, "%s##day", dayMonth(unix)) }

func (m *module) railProblem(c *webadmin.Ctx, code string) (string, bool) {
	switch code {
	case diag.RailUnknownGate:
		return c.T("The game has no such gate"), false
	case diag.RailNoImage:
		return c.T("No image: players see an empty tile"), false
	case diag.RailEmptyPool:
		return c.T("No unit can come out"), false
	}
	return c.T("Also featured the week before"), true
}

func (m *module) rotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	v := boardView{Tabs: m.tabs(c, "/rotation"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(), More: q.Get("more") == "1"}
	if m.cfg.Diag == nil || !m.s.Enabled() {
		m.rotationPool(w, r, c) // without the diagnostics, or read only: the list
		return
	}
	n, now := boardWeeks, m.now()
	if v.More {
		n = boardMore
	}
	b, err := m.cfg.Diag.RailBoard(r.Context(), now, n)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Files = m.fileStates(r, overlay.PathRotation)
	v.Pending, v.Every = anyPending(v.Files), b.Every
	week := gme.GameWeekAt(now.Unix())
	gate, chosenWeek := q.Get("gate"), int64(0)
	if t, err := time.ParseInLocation(time.DateOnly, q.Get("week"), gme.LocalZone()); err == nil {
		chosenWeek = gme.GameWeekAt(t.Unix())
	}
	for _, wk := range b.Weeks {
		day := dayText(c.Lang, int64(wk.Start))
		row := boardWeek{Label: day, Now: wk.Week == week, Href: "/rotation?week=" + weekDate(wk.Week) + "#edit",
			Selected: gate == "" && chosenWeek == wk.Week}
		switch wk.Week {
		case week:
			row.Label, row.Day = c.T("This week"), c.T("since %s##day", dayMonth(int64(wk.Start)))
		case week + 1:
			row.Label, row.Day = c.T("Next week"), c.T("from %s##day", dayMonth(int64(wk.Start)))
		}
		for _, g := range wk.Gates {
			t := boardTile{ID: g.Gate.ID, Name: cmp.Or(g.Gate.Name, "#"+g.Gate.ID), Art: pictureOf(g.Picture),
				Href: "/rotation?gate=" + g.Gate.ID + "&week=" + weekDate(wk.Week) + "#edit"}
			t.Selected = gate == g.Gate.ID && (chosenWeek == 0 || chosenWeek == wk.Week)
			if len(g.Issues) > 0 {
				t.Problem, t.Soft = m.railProblem(c, g.Issues[0])
			}
			if t.Selected && v.Gate == nil {
				v.Gate = &gateAct{ID: t.ID, Name: t.Name, Art: t.Art, Day: day, Week: wk.Week}
			}
			row.Tiles = append(row.Tiles, t)
		}
		if row.Selected {
			v.Week = &gateAct{Name: day, Week: wk.Week}
		}
		v.Weeks = append(v.Weeks, row)
	}
	for _, f := range b.Issues {
		v.Problems = append(v.Problems, m.railTodo(c, f))
	}
	m.fillPanel(c, &v, gate, b)

	p := m.page(r, c, c.T("Weekly rotation"), webCrumb(c.T("Rotation")))
	p.Path = "/rotation"
	p.Lead = c.T("Each Monday, other gates come to the front of the summon screen. This is what players will see.")
	urgent := slices.ContainsFunc(b.Issues, func(f diag.Finding) bool { return f.Severity != diag.Info })
	switch {
	case len(b.Weeks) == 0:
		webadmin.Guide(p, c.T("The rotation is stopped: no gate comes to the front. Fill its list first."), web.MoodWorried)
	case urgent:
		webadmin.Guide(p, c.T("One of these tiles will not work for players. Start with the first line."), web.MoodWorried)
	case v.Gate != nil || v.Week != nil:
		webadmin.Guide(p, c.T("Choose a change. I read it back to you, with every week it moves, before anything is written."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("The coming weeks are full and every tile has its picture. Click a gate or a week to change it."), web.MoodHappy)
	}
	if done := q.Get("done"); done == "plan" || done == "undone" {
		p.Notice = ""
		v.Receipt = c.T("The rotation is changed. Players will see it after a server restart.")
		if done == "undone" {
			v.Receipt = c.T("The rotation is back to what it was.")
		}
		if t, ok := m.pending.peek(q.Get("undo"), c.Account.ID); ok && done == "plan" {
			v.Undo, v.Note = q.Get("undo"), t.note.In(c.Lang)
		}
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "rotation", p)
}

// weekDate returns the Monday of a week, as an address carries it.
func weekDate(week int64) string { return web.InZone(gme.GameWeekStart(week)).Format(time.DateOnly) }

// fillPanel completes the panel: what the gate, or the week, can be exchanged with.
func (m *module) fillPanel(c *webadmin.Ctx, v *boardView, gate string, b diag.RailBoard) {
	st, err := m.s.SummonRotation()
	if err != nil {
		return
	}
	titles := m.titles()
	if gate != "" && v.Gate == nil { // in the rotation, further than the weeks shown
		if id, ok := parseUint(gate); ok && slices.ContainsFunc(st.Rotation.Pool, func(e overlay.RotationGate) bool { return e.Gate == id }) {
			v.Gate = &gateAct{ID: gate, Name: titles(id)}
		}
	}
	if v.Gate != nil {
		for _, e := range st.Rotation.Pool {
			id := strconv.FormatUint(uint64(e.Gate), 10)
			if id == v.Gate.ID {
				v.Gate.Image = e.Art
				if a := m.gachaArt(cmp.Or(e.Art, st.Rotation.DefaultArt)); a != "" {
					v.Gate.Art = picture{Src: "/content/" + a}
				}
				continue
			}
			v.Gate.Others = append(v.Gate.Others, tileOpt{ID: id, Label: titles(e.Gate)})
		}
		slices.SortFunc(v.Gate.Others, func(a, b tileOpt) int { return strings.Compare(a.Label, b.Label) })
	}
	if v.Week == nil {
		return
	}
	var own []string
	for _, wk := range b.Weeks {
		if wk.Week == v.Week.Week {
			for _, g := range wk.Gates {
				own = append(own, g.Gate.ID)
			}
		}
	}
	for _, wk := range b.Weeks {
		var names []string
		shared := false
		for _, g := range wk.Gates {
			names = append(names, cmp.Or(g.Gate.Name, "#"+g.Gate.ID))
			shared = shared || slices.Contains(own, g.Gate.ID)
		}
		if !shared {
			v.Week.Weeks = append(v.Week.Weeks, tileOpt{ID: weekDate(wk.Week), Label: c.T("%s: %s##week, gates", dayText(c.Lang, int64(wk.Start)), strings.Join(names, ", "))})
		}
	}
}

// titles returns the name of a gate, "#id" for one the game does not have.
func (m *module) titles() func(uint32) string {
	gates, _ := m.s.SummonGates()
	return func(id uint32) string {
		if gates != nil {
			if g, ok := gates.Gate(id); ok {
				return gateTitle(g)
			}
		}
		return "#" + strconv.FormatUint(uint64(id), 10)
	}
}

func (m *module) railTodo(c *webadmin.Ctx, f diag.Finding) web.Todo {
	name := cmp.Or(f.Facts.Name, "#"+f.Facts.ID)
	t := web.Todo{Severity: string(f.Severity), Icon: "sparkles", Href: "/rotation?gate=" + f.Facts.ID + "#edit"}
	if f.Facts.At != 0 {
		t.When = c.T("from %s##day", dayMonth(int64(f.Facts.At)))
	}
	switch f.Code {
	case diag.RailUnknownGate:
		t.What, t.Why, t.Action = c.T("Gate %s does not exist in the game", name), c.T("Players would meet a tile that opens nothing."), c.T("Replace it")
	case diag.RailNoImage:
		t.What, t.Why, t.Action = c.T("The tile of \"%s\" has no image", name), c.T("Players would see an empty tile."), c.T("Choose an image")
	case diag.RailEmptyPool:
		t.What, t.Why, t.Action = c.T("\"%s\" gives no unit", name), c.T("A summon there would fail."), c.T("Add units")
		t.Href = "/gates/" + f.Facts.ID + "#pool-add"
	case diag.RailRepeat:
		t.What, t.Why, t.Action = c.T("\"%s\" stays two weeks in a row", name), c.T("Players see no novelty that Monday."), c.T("Swap it")
	default:
		t.What, t.Why, t.Action, t.Href = c.T("The rotation is stopped"), c.T("Its first week is not a Monday, or it has fewer gates than tiles to fill."), c.T("Open the list"), "/rotation/pool"
	}
	return t
}

// ---- A change, read back ------------------------------------------------------------------

type planWeek struct {
	Day           string
	Before, After []boardTile
}

type planView struct {
	Title    string
	CanWrite bool
	Fields   map[string]string
	Lines    []string // the sentences to read back
	Weeks    []planWeek
	More     int
	Art      picture // of a change of image
	ThisWeek bool
	NoArt    string // the gate that comes in without a tile image
	Once     string // the day the rotation goes back
	Restart  bool   // the server restarts by itself then
	AskOwner bool   // it could, but this account may not ask for it
	Cancel   string
	Report   *overlay.Report
}

// planAsk reads a change from the address or from the form.
func planAsk(get func(string) string) diag.RotationAsk {
	gate, _ := parseUint(get("gate"))
	with, ok := parseUint(get("with"))
	if !ok {
		with, _ = parseUint(get("with_text"))
	}
	ask := diag.RotationAsk{Change: get("change"), Gate: gate, With: with, Image: strings.TrimSpace(get("image")), Once: get("once") == "1"}
	for name, to := range map[string]*int64{"week": &ask.Week, "to": &ask.To} {
		if t, err := time.ParseInLocation(time.DateOnly, get(name), gme.LocalZone()); err == nil {
			*to = gme.GameWeekAt(t.Unix())
		}
	}
	return ask
}

// refusals are the reasons a change cannot be made, in the words of the page (diag answers in
// English, for the MCP tools).
var refusals = []struct {
	Is   string
	Text i18n.Msg
}{
	{"choose two different", tr.N("Choose another gate, or another week, than the one you start from.")},
	{"have a gate in common", tr.N("These two weeks feature the same gate: they cannot be swapped.")},
	{"does not exist", tr.N("Choose the gate that comes in, from the list or by its number.")},
	{"not in the rotation", tr.N("This gate is not in the rotation any more.")},
	{"must be in the rotation", tr.N("Both gates must be in the rotation.")},
	{"already the one", tr.N("The tile already has this image.")},
	{"not featured that week", tr.N("This gate is not featured that week.")},
	{"past week", tr.N("A past week cannot change.")},
}

func refusalText(c *webadmin.Ctx, err error) string {
	for _, x := range refusals {
		if strings.Contains(err.Error(), x.Is) {
			return c.Text(x.Text)
		}
	}
	return c.T("This change cannot be made. Go back to the board and start again.")
}

// preparePlan reads the change; false: the answer has been written.
func (m *module) preparePlan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, get func(string) string) (diag.RotationAsk, diag.RotationPlan, bool) {
	ask := planAsk(get)
	if m.disabled(w, r, c) {
		return ask, diag.RotationPlan{}, false
	}
	p, err := diag.RotationPlan{}, error(diag.ErrInput)
	if m.cfg.Diag != nil {
		p, err = m.cfg.Diag.RotationPlan(r.Context(), ask, m.now())
	}
	problem := ""
	switch {
	case errors.Is(err, diag.ErrInput):
		problem = refusalText(c, err)
	case err != nil:
		m.fail(w, r, c, err)
		return ask, p, false
	case ask.Image != "" && !m.imageOK(ask.Image):
		problem = c.T("\"%s\" is not an image of content/gacha/: choose an existing file.", ask.Image)
	}
	if problem == "" {
		return ask, p, true
	}
	back := "/rotation"
	if ask.Gate != 0 {
		back += "?gate=" + strconv.FormatUint(uint64(ask.Gate), 10) + "#edit"
	}
	m.message(w, r, c, http.StatusUnprocessableEntity, messageView{Tabs: m.tabs(c, "/rotation"), Icon: "rotate-ccw", Title: c.T("Nothing to change"), Text: problem,
		Href: back, Link: c.T("Back to the rotation")})
	return ask, p, false
}

func (m *module) plan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if ask, p, ok := m.preparePlan(w, r, c, r.URL.Query().Get); ok {
		m.renderPlan(w, r, c, http.StatusOK, ask, p, nil, "")
	}
}

// restartsBack reports whether the return of a gate of one week restarts the server: as for every
// planned change, only an account that may restart it can ask for that.
func (m *module) restartsBack(c *webadmin.Ctx, ask diag.RotationAsk) bool {
	return ask.Once && m.s.RestartEnabled() && c.Account.Can(adminauth.PermRestart)
}

func (m *module) renderPlan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, ask diag.RotationAsk, p diag.RotationPlan, rep *overlay.Report, problem string) {
	v := planView{CanWrite: c.Account.Can(adminauth.PermContentWrite), ThisWeek: p.ThisWeek, Report: rep, Restart: m.restartsBack(c, ask), Cancel: "/rotation"}
	v.AskOwner = ask.Once && m.s.RestartEnabled() && !v.Restart
	id := func(n uint32) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatUint(uint64(n), 10)
	}
	v.Fields = map[string]string{"base": p.SHA, "change": ask.Change, "gate": id(ask.Gate), "with": id(ask.With), "image": ask.Image}
	if ask.Week != 0 {
		v.Fields["week"] = weekDate(ask.Week)
	}
	if ask.To != 0 {
		v.Fields["to"] = weekDate(ask.To)
	}
	if ask.Once {
		v.Fields["once"] = "1"
	}
	if ask.Gate != 0 {
		v.Cancel += "?gate=" + id(ask.Gate) + "#edit"
	}
	arts := m.pictures(r.Context())
	tiles := func(l []diag.Ref) (out []boardTile) {
		for _, g := range l {
			n, _ := parseUint(g.ID)
			t := boardTile{ID: g.ID, Name: cmp.Or(g.Name, "#"+g.ID), Art: pictureOf(arts[int32(n)])}
			for _, e := range p.Rotation.Pool {
				if a := m.gachaArt(e.Art); e.Gate == n && a != "" {
					t.Art = picture{Src: "/content/" + a}
				}
			}
			out = append(out, t)
		}
		return out
	}
	names := func(l []diag.Ref) string {
		var s []string
		for _, g := range l {
			s = append(s, cmp.Or(g.Name, "#"+g.ID))
		}
		if len(s) < 2 {
			return strings.Join(s, "")
		}
		return c.T("%s and %s##list", strings.Join(s[:len(s)-1], ", "), s[len(s)-1])
	}
	for i, x := range p.Weeks {
		if i == 6 {
			v.More = len(p.Weeks) - i
			break
		}
		v.Weeks = append(v.Weeks, planWeek{dayText(c.Lang, int64(x.Start)), tiles(x.Before), tiles(x.After)})
	}
	title := m.titles()
	switch ask.Change {
	case diag.RotationImage:
		v.Title = c.T("Change the image of a tile")
		v.Lines = append(v.Lines, c.T("The tile of %s shows this image each time the gate is featured. The calendar does not move.", title(ask.Gate)))
		if a := m.gachaArt(cmp.Or(ask.Image, p.Rotation.DefaultArt)); a != "" {
			v.Art = picture{Src: "/content/" + a}
		}
	case diag.RotationSwapWeeks:
		v.Title = c.T("Swap two weeks")
	case diag.RotationReplace:
		v.Title = c.T("Replace a gate")
	default:
		v.Title = c.T("Swap two gates")
	}
	for i, x := range p.Weeks {
		if i == 2 {
			break
		}
		gone := slices.DeleteFunc(slices.Clone(x.Before), func(g diag.Ref) bool { return slices.Contains(x.After, g) })
		if len(gone) == 0 {
			v.Lines = append(v.Lines, c.T("From %s the featured tiles are, in this order, %s.", dayMonth(int64(x.Start)), names(x.After)))
			continue
		}
		v.Lines = append(v.Lines, c.T("From %s the featured tiles are %s; %s leaves the front that week.", dayMonth(int64(x.Start)), names(x.After), names(gone)))
	}
	switch {
	case p.Back != 0:
		v.Once = dayText(c.Lang, int64(p.Back))
		v.Lines = append(v.Lines, c.T("On %s the rotation goes back to what it is today.", v.Once))
	case len(p.Out) > 0:
		v.Lines = append(v.Lines, c.T("%s leaves the rotation for good, %s takes its place at each turn.", names(p.Out), names(p.In)))
	case len(p.Weeks) > 0:
		v.Lines = append(v.Lines, tr.Plural(c.Lang, p.Every, "The rotation starts again every week, so the change comes back at each turn.", "The rotation starts again every %d weeks, so the change comes back at each turn.", p.Every))
	}
	if ask.Change == diag.RotationReplace {
		for _, e := range p.Rotation.Pool {
			if e.Gate == ask.With && !m.imageOK(cmp.Or(e.Art, p.Rotation.DefaultArt)) {
				v.NoArt = title(ask.With)
			}
		}
	}
	page := m.page(r, c, v.Title, web.Crumb{Label: c.T("Rotation"), Href: "/rotation"}, webCrumb(v.Title))
	page.Path, page.Problem = "/rotation", problem
	page.Lead = c.T("Read it once, then confirm. Nothing is written yet.")
	if p.ThisWeek {
		webadmin.Guide(page, c.T("This changes the week in progress: players may be saving their gems for a gate that leaves."), web.MoodWorried)
	} else {
		webadmin.Guide(page, c.T("The week in progress does not move. You can undo right after."), web.MoodNeutral)
	}
	page.Data = v
	m.render(w, r, status, "plan", page)
}

func (m *module) savePlan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ask, p, ok := m.preparePlan(w, r, c, r.PostFormValue)
	if !ok {
		return
	}
	if r.PostFormValue("base") != p.SHA {
		m.renderPlan(w, r, c, http.StatusConflict, ask, p, nil, c.T("The rotation changed since this page was opened: read the sentences again, they are up to date."))
		return
	}
	restart := m.restartsBack(c, ask)
	if restart && !m.mux.Reauth(w, r, c) {
		return
	}
	change, err := m.s.RotationChange(p.Rotation, p.SHA)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	summary := tr.N("two gates trade their places")
	switch ask.Change {
	case diag.RotationSwapWeeks:
		summary = tr.N("two weeks trade their gates")
	case diag.RotationReplace:
		summary = tr.N("a gate replaces another one")
		if ask.Once {
			summary = tr.N("a gate replaces another one for a week")
		}
	case diag.RotationImage:
		summary = tr.N("image of a tile")
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("gate rotation: %s", summary)), []overlay.Change{change})
	if err != nil {
		if msg := writeError(c.Lang, err); msg != "" {
			m.renderPlan(w, r, c, http.StatusConflict, ask, p, rep, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	if len(results) == 0 {
		http.Redirect(w, r, "/rotation?done=unchanged", http.StatusSeeOther)
		return
	}
	// The way back: the file as it was, or none.
	back := overlay.Change{Path: overlay.PathRotation, Delete: true, BaseSHA: results[0].SHA}
	if p.SHA != "" {
		if back, err = m.s.RotationChange(p.Before, results[0].SHA); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	undo := pendingImport{changes: []overlay.Change{back}, summary: tr.N("gate rotation: change undone")}
	if ask.Once {
		undo.schedule, undo.note = m.scheduleBack(r, c, back, p, ask, restart)
	}
	q := url.Values{"done": {"plan"}, "undo": {m.pending.put(c.Account.ID, undo)}}
	http.Redirect(w, r, "/rotation?"+q.Encode(), http.StatusSeeOther)
}

// scheduleBack plans the return of the rotation after a replacement of one week, and says so. A
// return that could not be planned is said too: the rotation has to be put back by hand.
func (m *module) scheduleBack(r *http.Request, c *webadmin.Ctx, back overlay.Change, p diag.RotationPlan, ask diag.RotationAsk, restart bool) (int64, i18n.Msg) {
	day := dayMonth(int64(p.Back))
	rep, err := m.s.Validate(r.Context(), []overlay.Change{back})
	var id int64
	if err == nil {
		label := c.T("The rotation goes back after a week of %s", m.titles()(ask.With))
		if x := []rune(label); len(x) > overlay.ScheduleLabelMax {
			label = string(x[:overlay.ScheduleLabelMax])
		}
		id, _, err = m.s.Schedule(r.Context(), actorOf(c), rep.Token, time.Unix(int64(p.Back), 0), time.Time{}, label, restart)
	}
	switch {
	case err != nil:
		m.log.Warn("gates: the return of the rotation was not planned", "request", c.RequestID, "error", err)
		return 0, tr.M("The return could not be planned: undo this change yourself on %s.", day)
	case !restart && m.s.RestartEnabled(): // this account may not plan a restart
		return id, tr.M("Its return is planned on %s, without a restart: ask an owner to restart the server that day.", day)
	case !restart:
		return id, tr.M("Its return is planned on %s. Restart the server that day: it does not restart by itself here.", day)
	}
	return id, tr.M("Its return is planned on %s, with a restart of the server.", day)
}

func (m *module) undoPlan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	expired := func(status int, text string) {
		m.message(w, r, c, status, messageView{Tabs: m.tabs(c, "/rotation"), Icon: "rotate-ccw", Title: c.T("Not undone"), Text: text,
			Href: "/overlay/file/" + overlay.PathRotation, Link: c.T("See its versions")})
	}
	u, ok := m.pending.take(r.PostFormValue("token"), c.Account.ID)
	if !ok {
		expired(http.StatusGone, c.T("This change was already undone, or too long ago. Every version of the rotation is kept: you can bring one back."))
		return
	}
	if _, _, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(u.summary), u.changes); err != nil {
		if msg := writeError(c.Lang, err); msg != "" {
			expired(http.StatusConflict, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	if u.schedule != 0 {
		if err := m.s.CancelScheduled(r.Context(), actorOf(c), u.schedule); err != nil {
			m.log.Warn("gates: the planned return stays", "request", c.RequestID, "error", err)
		}
	}
	http.Redirect(w, r, "/rotation?done=undone", http.StatusSeeOther)
}
