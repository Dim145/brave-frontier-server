package events

// The featured event rotation (event_rotation.json, whole file): the week's event and the
// following ones, the pool whose order is the calendar (move up, move down, remove; an
// event is added through its editor), the settings. Each move shows the weeks that change,
// before the dry-run validation and the write.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// Weeks shown: two past, the current week, ten upcoming.
const (
	weeksBefore = 2
	weeksAfter  = 10
)

type poolEntry struct {
	Index, Base     int // place in the draft, place in the written rotation
	Name            string
	Token           int32
	TokenName       string
	Payouts, Offers int
	First, Last     bool
}

type weekRow struct {
	Label                  string
	Start                  int64
	Past, Current, Changed bool
	Name, Before           string
	Token                  int32
}

type rotationView struct {
	Tabs     []tab
	CanWrite bool
	Files    []fileView
	Pending  bool
	// Folder: the event of a week (folder.go); nil: only the rotation. Open: the rotation is
	// unfolded.
	Folder         *folderView
	Open           bool
	FromOverlay    bool
	Problem        string
	Live, LiveNext *catalog.EventRef
	Entries        []poolEntry
	Weeks          []weekRow
	Changed        int
	Dirty, CanRun  bool
	Base           string
	FirstWeek      string
	Grace          string
	Report         *overlay.Report
	Errors         errList
}

func identity(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func eventName(c *webadmin.Ctx, name string) string {
	if name == "" {
		return c.T("none")
	}
	return name
}

// keepCurrent returns the first week that keeps, this week, the event the written rotation
// puts there; "" if it puts none or if that event has left the pool.
func keepCurrent(written, draft overlay.EventRotationFile, week int64) string {
	rows, ok := overlay.EventWeeks(written, week, 1)
	if !ok || len(rows) == 0 || rows[0].Token == 0 {
		return ""
	}
	j := slices.IndexFunc(draft.Pool, func(e overlay.RotationEvent) bool { return e.Token == rows[0].Token })
	if j < 0 {
		return ""
	}
	return web.InZone(gme.GameWeekStart(week - int64(j))).Format("2006-01-02")
}

// rotationDraft returns the rotation the form carries (the pool order by the places of the
// written rotation, the settings), and its errors.
func rotationDraft(r *http.Request, c *webadmin.Ctx, st overlay.EventRotationState) (overlay.EventRotationFile, []int, errList, string) {
	var errs errList
	d := st.Rotation
	var order []int
	seen := map[int]bool{}
	for _, v := range r.PostForm["ev"] {
		i, err := strconv.Atoi(v)
		if err != nil || i < 0 || i >= len(st.Rotation.Pool) || seen[i] {
			continue
		}
		seen[i] = true
		order = append(order, i)
	}
	d.FirstWeek = strings.TrimSpace(r.PostFormValue("first_week"))
	if t, err := time.Parse("2006-01-02", d.FirstWeek); err != nil || t.Weekday() != time.Monday {
		errs.add("first_week", c.T("The first week is a Monday, in the YYYY-MM-DD format."))
	}
	grace := strings.TrimSpace(r.PostFormValue("grace_seconds"))
	if n, err := strconv.ParseInt(grace, 10, 64); err == nil && n >= 0 && n <= 86400 {
		d.GraceSeconds = n
	} else {
		errs.add("grace_seconds", c.T("The grace period is a number of seconds, from 0 to 86,400."))
	}
	return d, order, errs, grace
}

// rotationPage builds the page for draft d, whose pool follows order.
func (m *module) rotationPage(r *http.Request, c *webadmin.Ctx, st overlay.EventRotationState, d overlay.EventRotationFile, order []int, v rotationView) rotationView {
	v.Tabs, v.CanWrite = tabs(sectionEvents, "/events"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files, v.Pending = m.fileStates(r, overlay.PathEventRotation)
	v.FromOverlay, v.Problem, v.Base, v.FirstWeek = st.FromOverlay, c.Text(st.Problem), st.SHA, d.FirstWeek
	if v.Grace == "" {
		v.Grace = strconv.FormatInt(d.GraceSeconds, 10)
	}
	cat := m.catalog()
	wk := cat.Week(m.now())
	v.Live, v.LiveNext = wk.Event, wk.NextEvent
	d.Pool = make([]overlay.RotationEvent, 0, len(order))
	for i, idx := range order {
		e := st.Rotation.Pool[idx]
		d.Pool = append(d.Pool, e)
		v.Entries = append(v.Entries, poolEntry{Index: i, Base: idx, Name: e.Name, Token: e.Token, TokenName: cat.TokenName(e.Token),
			Payouts: len(e.Payouts), Offers: len(e.Offers), First: i == 0, Last: i == len(order)-1})
	}
	week := gme.GameWeekAt(m.now().Unix())
	from, n := week-weeksBefore, weeksBefore+1+weeksAfter
	after, okA := overlay.EventWeeks(d, from, n)
	before, okB := overlay.EventWeeks(st.Rotation, from, n)
	v.CanRun = okA
	for i := 0; okA && i < len(after); i++ {
		wk := after[i]
		row := weekRow{Label: weekLabel(c, wk.Week-week, wk.Start), Start: wk.Start, Past: wk.Week < week, Current: wk.Week == week,
			Name: eventName(c, wk.Name), Token: wk.Token}
		if okB && (before[i].Token != wk.Token || before[i].Name != wk.Name) {
			row.Changed, row.Before = true, eventName(c, before[i].Name)
			if !row.Past {
				v.Changed++
			}
		}
		v.Weeks = append(v.Weeks, row)
	}
	v.Dirty = d.FirstWeek != st.Rotation.FirstWeek || d.GraceSeconds != st.Rotation.GraceSeconds || !slices.Equal(order, identity(len(st.Rotation.Pool)))
	return v
}

func (m *module) rotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.s.EventRotation()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	week, ok := weekOf(r.URL.Query().Get("week"))
	if !ok {
		week = gme.GameWeekAt(m.now().Unix())
	}
	v := rotationView{Folder: m.folder(r, c, st, week)}
	if v.Folder != nil {
		v.Folder.SwappedWith = r.URL.Query().Get("swapped")
		v.Folder.Done = m.swapReceipt(c, st, week, v.Folder.SwappedWith)
	}
	v.Open = v.Folder == nil || r.URL.Query().Get("rotation") != ""
	m.renderRotation(w, r, c, http.StatusOK, m.rotationPage(r, c, st, st.Rotation, identity(len(st.Rotation.Pool)), v), "")
}

func (m *module) renderRotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v rotationView, problem string) {
	title := c.T("Event rotation")
	if v.Folder != nil {
		title = c.T("Event of the week")
	}
	p := m.page(r, c, sectionEvents, title)
	p.Lead = c.T("Each week puts one event forward: its dungeons, its token, its Bazaar.")
	p.Problem = problem
	if v.Folder != nil {
		line, mood := v.Folder.guide(c)
		webadmin.Guide(p, line, mood)
	}
	v.Open = v.Open || v.Folder == nil
	p.Data = v
	m.render(w, r, status, "rotation", p)
}

func (m *module) saveRotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionEvents) {
		return
	}
	st, err := m.s.EventRotation()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if r.PostFormValue("base") != st.SHA {
		m.renderRotation(w, r, c, http.StatusConflict, m.rotationPage(r, c, st, st.Rotation, identity(len(st.Rotation.Pool)), rotationView{}), staleMsg(c))
		return
	}
	d, order, errs, grace := rotationDraft(r, c, st)
	v := rotationView{Grace: grace}
	op := r.PostFormValue("op")
	verb, arg, _ := strings.Cut(op, ":")
	i, convErr := strconv.Atoi(arg)
	if convErr != nil {
		i = -1
	}
	moved := true
	switch verb {
	case "up":
		if i > 0 && i < len(order) {
			order[i-1], order[i] = order[i], order[i-1]
		}
	case "down":
		if i >= 0 && i < len(order)-1 {
			order[i+1], order[i] = order[i], order[i+1]
		}
	case "remove":
		if i >= 0 && i < len(order) {
			order = slices.Delete(order, i, i+1)
		}
	case "realign":
		draft := d
		draft.Pool = nil
		for _, idx := range order {
			draft.Pool = append(draft.Pool, st.Rotation.Pool[idx])
		}
		errs = slices.DeleteFunc(errs, func(e fieldErr) bool { return e.Field == "first_week" })
		if fw := keepCurrent(st.Rotation, draft, gme.GameWeekAt(m.now().Unix())); fw != "" {
			d.FirstWeek = fw
		} else {
			d.FirstWeek = st.Rotation.FirstWeek
			errs.add("first_week", c.T("Nothing to realign: the written rotation features no event this week, or it has left the pool."))
		}
	case "image":
		rep, problem, code, err := m.commit(r, c, true, tr.N("event rotation: back to the image"),
			[]overlay.Change{{Path: overlay.PathEventRotation, Delete: true, BaseSHA: st.SHA}})
		if err != nil {
			m.fail(w, r, c, sectionEvents, err)
			return
		}
		if code != "" {
			if code == "saved" {
				code = "image"
			}
			http.Redirect(w, r, "/events?done="+code, http.StatusSeeOther)
			return
		}
		v.Report = rep
		m.renderRotation(w, r, c, http.StatusConflict, m.rotationPage(r, c, st, d, order, v), problem)
		return
	default:
		moved = false
	}
	v.Errors = errs
	if moved || len(errs) > 0 || op == "preview" {
		m.renderRotation(w, r, c, statusOf(errs), m.rotationPage(r, c, st, d, order, v), "")
		return
	}
	d.Pool = nil
	for _, idx := range order {
		d.Pool = append(d.Pool, st.Rotation.Pool[idx])
	}
	change, err := m.s.EventRotationChange(d, st.SHA)
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	rep, problem, code, err := m.commit(r, c, op == "save", tr.M("event rotation: %d event(s)", len(d.Pool)), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if code != "" {
		http.Redirect(w, r, "/events?done="+code, http.StatusSeeOther)
		return
	}
	v.Report = rep
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.renderRotation(w, r, c, status, m.rotationPage(r, c, st, d, order, v), problem)
}

// ---- An event of the pool ----------------------------------------------------------------

// payoutModes are the modes of a paying mission (the labels are in the editor's template).
var payoutModes = []string{"each", "daily", "run"}

type tokenOption struct {
	ID   int32
	Name string
	Used string // the event that already holds it
}

type payoutRow struct {
	Index       int
	Mission     uint32
	MissionName string
	Known       bool
	Amount      int32
	Mode        string
}

type offerRow struct {
	Index     int
	O         overlay.EventOffer
	Target    catalog.Target
	Src       string // its picture
	TypeLabel i18n.Msg
}

type eventView struct {
	Tabs     []tab
	CanWrite bool
	Files    []fileView
	Pending  bool
	New      bool
	Title    string
	N        string
	Base     string
	Name     string
	Token    int32
	Tokens   []tokenOption
	Payouts  []payoutRow
	Offers   []offerRow
	Keep     bool
	NP       payoutForm
	NO       offerForm
	// The page's folds: the two tables beyond foldAbove lines, the two add forms. Verb is the
	// current action ("p-add", "o-remove"…): it keeps its fold open, like an error or an
	// entry to redo.
	Verb                                    string
	OpenPayouts, OpenOffers, OpenNP, OpenNO bool
	Report                                  *overlay.Report
	Errors                                  errList
}

type payoutForm struct{ Mission, Amount, Mode string }

// eventIndex returns place {n} in the written rotation (-1: "new"), false if unknown.
func eventIndex(r *http.Request, st overlay.EventRotationState) (int, bool) {
	n := r.PathValue("n")
	if n == "new" {
		return -1, true
	}
	i, err := strconv.Atoi(n)
	return i, err == nil && i >= 0 && i < len(st.Rotation.Pool)
}

// parseEvent returns the event the form carries (existing lines only).
func parseEvent(r *http.Request) overlay.RotationEvent {
	e := overlay.RotationEvent{Name: strings.TrimSpace(r.PostFormValue("name"))}
	e.Token, _ = atoi32(r.PostFormValue("token"))
	col := func(name string, i int) string {
		if v := r.PostForm[name]; i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	num := func(name string, i int) int32 { n, _ := atoi32(col(name, i)); return n }
	for i := range r.PostForm["p_mission"] {
		mission, _ := strconv.ParseUint(col("p_mission", i), 10, 32)
		e.Payouts = append(e.Payouts, overlay.EventPayout{Mission: uint32(mission), Amount: num("p_amount", i), Mode: col("p_mode", i)})
	}
	for i := range r.PostForm["o_id"] {
		e.Offers = append(e.Offers, overlay.EventOffer{ID: col("o_id", i), Name: col("o_name", i), Price: num("o_price", i),
			Limit: num("o_limit", i), RewardType: num("o_type", i), TargetID: num("o_target", i), Quantity: num("o_qty", i),
			ExtraSkill: num("o_skill", i), Source: col("o_source", i)})
	}
	return e
}

// checkEvent runs the field checks, the loader's ones stated in the language of the request
// before the dry-run validation: known and free token, mission_mst missions that pay only
// once, payable offers with free ids.
func (m *module) checkEvent(c *webadmin.Ctx, e overlay.RotationEvent, others []overlay.RotationEvent, taken map[string]string) errList {
	var errs errList
	cat := m.catalog()
	if e.Name == "" || len([]rune(e.Name)) > 64 {
		errs.add("name", c.T("The name of the event is 1 to 64 characters long."))
	}
	if !cat.KnownToken(e.Token) {
		errs.add("token", c.T("Choose a token of event_token_mst: the client can only name those."))
	}
	paying := map[uint32]string{}
	for _, o := range others {
		if o.Token == e.Token {
			errs.add("token", c.T("Token %d already belongs to \"%s\": a token belongs to one event only.", e.Token, o.Name))
		}
		for _, p := range o.Payouts {
			paying[p.Mission] = c.T("\"%s\"", o.Name)
		}
	}
	for i, p := range e.Payouts {
		id := strconv.Itoa(i)
		if _, ok := cat.Mission(int32(p.Mission)); !ok {
			errs.add("p_amount-"+id, c.T("Mission %d is not in mission_mst.", p.Mission))
		}
		if p.Amount < 1 {
			errs.add("p_amount-"+id, c.T("Mission %d: the payout is at least 1 token.", p.Mission))
		}
		if !slices.Contains(payoutModes, p.Mode) {
			errs.add("p_mode-"+id, c.T("Mission %d: the mode is each, daily or run.", p.Mission))
		}
		if where, dup := paying[p.Mission]; dup {
			errs.add("p_amount-"+id, c.T("Mission %d already pays in %s: a mission pays only once.", p.Mission, where))
		}
		paying[p.Mission] = c.T("this event")
	}
	seen := map[string]bool{}
	for i, o := range e.Offers {
		id := strconv.Itoa(i)
		m.checkOffer(c, o, func(field, msg string) { errs.add("o_"+field+"-"+id, msg) })
		if where, dup := taken[o.ID]; dup {
			errs.add("o_id-"+id, c.T("The id \"%s\" already belongs to an offer of %s.", o.ID, where))
		} else if seen[o.ID] {
			errs.add("o_id-"+id, c.T("The id \"%s\" appears twice in this event.", o.ID))
		}
		seen[o.ID] = true
	}
	return errs
}

// takenOfferIDs returns the ids of the offers of the other pool events and of the permanent
// Bazaar (at the next startup), and whom they belong to (in the language of the request).
func (m *module) takenOfferIDs(c *webadmin.Ctx, pool []overlay.RotationEvent, skip int) map[string]string {
	taken := map[string]string{}
	if bz, err := m.s.Bazaar(); err == nil {
		for _, o := range bz.Live() {
			taken[o.ID] = c.T("the permanent Bazaar (event_exchange.json)")
		}
	}
	for i, e := range pool {
		if i == skip {
			continue
		}
		for _, o := range e.Offers {
			taken[o.ID] = c.T("\"%s\"", e.Name)
		}
	}
	return taken
}

func (m *module) eventPage(r *http.Request, c *webadmin.Ctx, st overlay.EventRotationState, index int, e overlay.RotationEvent, v eventView) eventView {
	v.Tabs, v.CanWrite = tabs(sectionEvents, ""), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files, v.Pending = m.fileStates(r, overlay.PathEventRotation)
	v.New, v.N, v.Base, v.Name, v.Token = index < 0, r.PathValue("n"), st.SHA, e.Name, e.Token
	cat := m.catalog()
	owner := map[int32]string{}
	for i, o := range st.Rotation.Pool {
		if i != index {
			owner[o.Token] = o.Name
		}
	}
	for _, t := range cat.Tokens() {
		v.Tokens = append(v.Tokens, tokenOption{ID: t.ID, Name: t.Name, Used: owner[t.ID]})
	}
	for i, p := range e.Payouts {
		ms, ok := cat.Mission(int32(p.Mission))
		name := ms.Name
		if ok && ms.DungeonName != "" {
			name += " · " + ms.DungeonName
		}
		v.Payouts = append(v.Payouts, payoutRow{Index: i, Mission: p.Mission, MissionName: name, Known: ok, Amount: p.Amount, Mode: p.Mode})
	}
	for i, o := range e.Offers {
		t := cat.OfferTarget(o.RewardType, o.TargetID)
		v.Offers = append(v.Offers, offerRow{Index: i, O: o, Target: t, Src: m.contentURL(t.Thumb), TypeLabel: catalog.RewardTypeLabel(o.RewardType)})
	}
	v.OpenPayouts = len(e.Payouts) <= foldAbove || strings.HasPrefix(v.Verb, "p-") || v.Errors.hasPrefix("p_")
	v.OpenOffers = len(e.Offers) <= foldAbove || strings.HasPrefix(v.Verb, "o-") || v.Errors.hasPrefix("o_")
	v.OpenNP = v.Verb == "p-add" || v.NP.Mission != "" || v.NP.Amount != "" || v.Errors.hasPrefix("np_")
	v.OpenNO = v.Verb == "o-add" || v.NO.Name != "" || v.NO.Target != "" || v.Errors.hasPrefix("no_")
	if v.NP.Mode == "" {
		v.NP.Mode = "each"
	}
	if v.NO.Type == "" {
		v.NO.Type, v.NO.Qty = "6", "1"
	}
	return v
}

func (m *module) event(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.s.EventRotation()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	index, ok := eventIndex(r, st)
	if !ok {
		m.message(w, r, c, sectionEvents, http.StatusNotFound, messageView{Icon: "party-popper", Title: c.T("Event not found"),
			Text: c.T("This place does not exist in the pool of the written rotation."), Href: "/events", Link: c.T("Back to the rotation")})
		return
	}
	var e overlay.RotationEvent
	if index >= 0 {
		e = st.Rotation.Pool[index]
	}
	m.renderEvent(w, r, c, http.StatusOK, m.eventPage(r, c, st, index, e, eventView{Keep: true}), "")
}

func (m *module) renderEvent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v eventView, problem string) {
	title := c.T("New featured event")
	if !v.New {
		title = c.T("Event \"%s\"", v.Name)
	}
	v.Title = title
	p := m.page(r, c, sectionEvents, title, web.Crumb{Label: title})
	p.Lead = c.T("Its token, the missions that pay it and what it buys: all of it only during its week.")
	switch {
	case len(v.Errors) > 0:
		webadmin.Guide(p, c.T("One thing at a time: the first line to fix is just below."), web.MoodWorried)
	case v.New:
		webadmin.Guide(p, c.T("A name, a token, two or three missions, a good prize: that is an event."), web.MoodHappy)
	default:
		webadmin.Guide(p, c.T("Players keep the tokens they have earned: think before you raise a price."), web.MoodNeutral)
	}
	p.Problem = problem
	p.Data = v
	m.render(w, r, status, "event", p)
}

func (m *module) saveEvent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionEvents) {
		return
	}
	st, err := m.s.EventRotation()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	index, ok := eventIndex(r, st)
	if r.PostFormValue("base") != st.SHA {
		// The file changed since the editor was opened: the draft is abandoned and that is
		// said. Place {n} shows the event that is there now; if it no longer exists, or for a
		// new event, the current rotation is shown.
		if ok && index >= 0 {
			m.renderEvent(w, r, c, http.StatusConflict, m.eventPage(r, c, st, index, st.Rotation.Pool[index], eventView{}), staleMsg(c))
		} else {
			m.renderRotation(w, r, c, http.StatusConflict, m.rotationPage(r, c, st, st.Rotation, identity(len(st.Rotation.Pool)), rotationView{}), staleMsg(c))
		}
		return
	}
	if !ok {
		http.Redirect(w, r, "/events", http.StatusSeeOther)
		return
	}
	e := parseEvent(r)
	op := r.PostFormValue("op")
	verb, arg, _ := strings.Cut(op, ":")
	v := eventView{Keep: r.PostFormValue("keep") != "", Verb: verb}
	i, convErr := strconv.Atoi(arg)
	if convErr != nil {
		i = -1
	}
	final := op == "check" || op == "save"
	var errs errList
	switch verb {
	case "p-remove":
		if i >= 0 && i < len(e.Payouts) {
			e.Payouts = slices.Delete(e.Payouts, i, i+1)
		}
	case "o-remove":
		if i >= 0 && i < len(e.Offers) {
			e.Offers = slices.Delete(e.Offers, i, i+1)
		}
	}
	// The filled "to add" lines: added by their button, and also by "Validate as a dry run"
	// and "Write" (nothing entered is lost).
	np := payoutForm{Mission: firstNonEmpty(r.PostFormValue("np_mission"), r.PostFormValue("np_mission_text")),
		Amount: strings.TrimSpace(r.PostFormValue("np_amount")), Mode: r.PostFormValue("np_mode")}
	if verb == "p-add" || final && np.Mission != "" {
		mission, perr := strconv.ParseUint(np.Mission, 10, 32)
		amount, _ := atoi32(np.Amount)
		if perr != nil || mission == 0 {
			errs.add("np_mission_text", c.T("Choose a mission in the list, or type its id."))
			v.NP = np
		} else {
			e.Payouts = append(e.Payouts, overlay.EventPayout{Mission: uint32(mission), Amount: amount, Mode: np.Mode})
		}
	}
	no, noForm := readOfferForm(r, "no")
	if verb == "o-add" || final && (noForm.Name != "" || noForm.Target != "") {
		no.TokenID = e.Token
		if no.ID == "" {
			no.ID = suggestOfferID(no)
		}
		if no.TargetID == 0 {
			errs.add("no_unit_text", c.T("Choose the target of the prize: a unit (type 6) or an item (types 4, 5 and 7), or type its id."))
			v.NO = noForm
		} else {
			e.Offers = append(e.Offers, no)
		}
	}
	pool := slices.Clone(st.Rotation.Pool)
	if final || verb == "p-add" || verb == "o-add" {
		var others []overlay.RotationEvent
		for i, o := range pool {
			if i != index {
				others = append(others, o)
			}
		}
		errs = append(errs, m.checkEvent(c, e, others, m.takenOfferIDs(c, pool, index))...)
	}
	v.Errors = errs
	if !final || len(errs) > 0 {
		m.renderEvent(w, r, c, statusOf(errs), m.eventPage(r, c, st, index, e, v), "")
		return
	}
	d := st.Rotation
	if index >= 0 {
		pool[index] = e
	} else {
		pool = append(pool, e)
	}
	d.Pool = pool
	if index < 0 && v.Keep {
		if fw := keepCurrent(st.Rotation, d, gme.GameWeekAt(m.now().Unix())); fw != "" {
			d.FirstWeek = fw
		}
	}
	change, err := m.s.EventRotationChange(d, st.SHA)
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	summary := tr.M("event \"%s\" (token %d): %d paying mission(s), %d offer(s)", e.Name, e.Token, len(e.Payouts), len(e.Offers))
	rep, problem, code, err := m.commit(r, c, op == "save", summary, []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if code != "" {
		http.Redirect(w, r, "/events?done="+code, http.StatusSeeOther)
		return
	}
	v.Report = rep
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.renderEvent(w, r, c, status, m.eventPage(r, c, st, index, e, v), problem)
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}
