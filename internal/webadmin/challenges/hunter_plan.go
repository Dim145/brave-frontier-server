package challenges

// Choosing the next Frontier Hunter event, step by step (docs/web/challenges.md): which one (the
// events by their quests and their boss), when (a coming Monday at midnight, or the next
// restart; until another one, or for some weeks), check (what it would run into and what each
// place wins, internal/diag/challenges.go), then the write of server/frontier_hunter.json: at
// once, or as a scheduled change of the overlay. The server reads the file when it starts.

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/archive"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const (
	hunterPlanPath = "/challenges/frontier-hunter/plan"
	planPerPage    = 12
	planMondays    = 4
	planTime       = "2006-01-02T15:04"
)

// planState is what the steps carry in the address. From "": at the next restart.
type planState struct {
	Event int32
	From  string // a Monday, planTime
	Weeks int    // 0: until another choice
}

func readHunterPlan(get func(string) string) planState {
	id, _ := strconv.ParseInt(get("event"), 10, 32)
	weeks, _ := strconv.Atoi(get("weeks"))
	return planState{Event: int32(id), From: get("from"), Weeks: min(max(weeks, 0), 26)}
}

func (s planState) href(step string) string {
	q := url.Values{"event": {itoa(int64(s.Event))}, "from": {s.From}, "weeks": {strconv.Itoa(s.Weeks)}}
	return hunterPlanPath + step + "?" + q.Encode()
}

// plan returns the plan of the state at now; false: the date is not one of the coming Mondays.
func (s planState) plan(now int64) (diag.HunterPlan, bool) {
	p := diag.HunterPlan{Event: s.Event}
	if s.From != "" && s.From != "now" {
		t, err := time.ParseInLocation(planTime, s.From, gme.LocalZone())
		if err != nil || t.Unix() <= now || gme.GameWeekStart(gme.GameWeekAt(t.Unix())) != t.Unix() {
			return p, false
		}
		p.From = t.Unix()
	}
	if s.Weeks > 0 && p.From != 0 { // at the next restart, nobody knows when: no way back is planned
		p.Until = gme.GameWeekStart(gme.GameWeekAt(p.From) + int64(s.Weeks))
	}
	return p, true
}

// eventCard is an event of the gallery.
type eventCard struct {
	ID        int32
	Name, Src string
	Boss      string // of the last quest
	Quests    []string
	Rewards   int
	Now, On   bool
	Refusal   string
}

func (m *module) eventCard(row overlay.HunterEventRow) eventCard {
	v := eventCard{ID: row.ID, Name: m.diag.HunterEventName(row.Quests), Rewards: row.RankRewards, Refusal: row.Refusal}
	cat := m.catalog()
	for i := len(row.Quests) - 1; i >= 0 && v.Boss == ""; i-- { // the last quest has the main boss
		if u, ok := cat.Unit(bossOf(row.Quests[i])); ok {
			v.Src, v.Boss = m.picture(u.Thumb()), u.Name
		}
	}
	for _, q := range row.Quests {
		if name := cat.MissionName(q); name != "" {
			v.Quests = append(v.Quests, name)
		}
	}
	return v
}

// bossOf returns the first unit of the boss battle of a mission, 0 without one.
func bossOf(mission int32) int32 {
	a := archive.MissionArchiverInstance()
	if a == nil || mission <= 0 {
		return 0
	}
	rec, ok := a.Lookup(archive.MissionID(mission))
	if !ok {
		return 0
	}
	for _, stage := range slices.Backward(rec.Stages) {
		for _, mon := range stage.BattleMonsters {
			if stage.IsBoss && mon.UnitID != 0 {
				return int32(mon.UnitID)
			}
		}
	}
	return 0
}

type choice struct {
	Value, Title, Text string
	On                 bool
}

type hunterPlanView struct {
	Steps  []web.Step
	Event  eventCard
	Events []eventCard
	Query  string
	Total  int
	Pager  pager

	State   planState
	Mondays []choice
	Length  []choice
	Zone    string

	Read, End i18n.Msg
	Notes     []planNote
	Checks    []web.Check
	Tiers     []tierView
	Extra     string
	Blocked   bool
	Restart   bool // the server restarts by itself at the date
	Direct    bool // written at once, no date
	Report    *overlay.Report
	Back      string
	Announce  string
	About     string // what the form does, for the password page
	Base      string // digest of the event file the page was written from
	News      string // the announcement journey, filled in
	Push      string // the notification, filled in
}

func planSteps(c *webadmin.Ctx, current int, s planState) []web.Step {
	out := []web.Step{{Name: c.T("Which event##step")}, {Name: c.T("When##step")}, {Name: c.T("Check##step")}}
	for i := range out {
		out[i].Done, out[i].Current = i < current, i == current
	}
	if current > 0 {
		out[0].Href = hunterPlanPath + "?event=" + itoa(int64(s.Event))
	}
	if current > 1 {
		out[1].Href = s.href("/when")
	}
	return out
}

func (m *module) planPage(r *http.Request, c *webadmin.Ctx, title string) *web.Page {
	return m.page(r, c, sectionChallenges, title, web.Crumb{Label: "Frontier Hunter", Href: "/challenges/frontier-hunter"}, web.Crumb{Label: c.T("Next event")})
}

// noOverlay answers when no event can be chosen: the overlay is off.
func (m *module) noOverlay(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.overlay() != nil {
		return false
	}
	m.message(w, r, c, sectionChallenges, http.StatusConflict, messageView{Icon: "layers", Title: c.T("The event cannot be changed here"),
		Text: c.T("Whoever hosts the server has not set a folder for the changes (BF_BALANCE_ROOT): the last event of the game stays in service."),
		Href: "/challenges/frontier-hunter", Link: c.T("Back to the Frontier Hunter")})
	return true
}

// hunterPlan is the first step: the events that can be served, by twelve.
func (m *module) hunterPlan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noOverlay(w, r, c) {
		return
	}
	table, err := m.overlay().HunterEvents()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	s := readHunterPlan(r.URL.Query().Get)
	served := int32(admincore.HunterEventNow().ID)
	v := hunterPlanView{Steps: planSteps(c, 0, s), State: s, Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	if s.Event == 0 {
		s.Event = served
	}
	var rows []overlay.HunterEventRow
	at := -1
	for _, row := range slices.Backward(table.Rows) {
		if row.Refusal != "" {
			continue
		}
		if v.Query != "" && !strings.Contains(strings.ToLower(m.diag.HunterEventName(row.Quests)+" "+itoa(int64(row.ID))), strings.ToLower(v.Query)) {
			continue
		}
		if row.ID == s.Event {
			at = len(rows)
		}
		rows = append(rows, row)
	}
	page := pageParam(r)
	if r.URL.Query().Get("page") == "" {
		page = max(at, 0)/planPerPage + 1
	}
	var from, to int
	v.Pager, from, to = paginate(len(rows), planPerPage, page, func(page int) string {
		q := url.Values{"page": {strconv.Itoa(page)}}
		if v.Query != "" {
			q.Set("q", v.Query)
		}
		return hunterPlanPath + "?" + q.Encode()
	})
	v.Total = len(rows)
	for i, row := range rows[from:to] {
		card := m.eventCard(row)
		card.Now, card.On = row.ID == served, row.ID == s.Event || (i == 0 && (at < from || at >= to))
		v.Events = append(v.Events, card)
	}
	p := m.planPage(r, c, c.T("Choose the next Frontier Hunter"))
	p.Lead = c.T("Each event has its quests, its boss and its rewards. Nothing is written before the last step.")
	webadmin.Guide(p, c.T("Pick a boss your players have not met for a while."), web.MoodNeutral)
	p.Data = v
	m.render(w, r, http.StatusOK, "hunter-plan", p)
}

// planned reads the state and its event; nil: the answer is written.
func (m *module) planned(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, get func(string) string) (*hunterPlanView, diag.HunterPlan) {
	if m.noOverlay(w, r, c) {
		return nil, diag.HunterPlan{}
	}
	s := readHunterPlan(get)
	table, err := m.overlay().HunterEvents()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return nil, diag.HunterPlan{}
	}
	row, ok := table.Row(s.Event)
	now := m.now().Unix()
	if s.From == "" {
		s.From = gme.GameTime(gme.GameWeekStart(gme.GameWeekAt(now) + 1)).Format(planTime)
	}
	p, dated := s.plan(now)
	if !ok || !dated {
		seeOther(w, r, hunterPlanPath)
		return nil, p
	}
	v := &hunterPlanView{Event: m.eventCard(row), State: s, Zone: gme.ZoneName(), Base: table.SHA}
	return v, p
}

// review fills the sentence, the checks and the rewards of a plan.
func (m *module) review(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v *hunterPlanView, p diag.HunterPlan) (diag.HunterReview, bool) {
	rev, err := m.diag.HunterReview(r.Context(), p, m.now())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return rev, false
	}
	o := m.overlay()
	name := eventName(c, rev.Event)
	v.Event.Name = name
	v.Direct = p.From == 0
	v.Restart = !v.Direct && o.RestartEnabled() && c.Account.Can(adminauth.PermRestart)
	switch {
	case p.From != 0:
		v.Read = tr.M("On <strong>%s</strong>, <strong>%s</strong> becomes the Frontier Hunter of the week.", c.Moment(p.From), name)
	default:
		v.Read = tr.M("At the <strong>next restart of the server</strong>, <strong>%s</strong> becomes the Frontier Hunter.", name)
	}
	v.End = tr.N("It then comes back every week, until you choose another one.")
	if p.Until != 0 {
		v.End = tr.M("It stays until <strong>%s</strong>, then %s comes back.", c.Moment(p.Until), eventName(c, rev.Now))
	}
	v.Blocked, v.Notes = rev.Blocked, m.planNotes(c, rev.Points)
	if !v.Direct && !v.Restart {
		v.Notes = append(v.Notes, planNote{Kind: "info", Icon: "info", Title: c.T("Somebody will have to restart the server"),
			Text: c.T("The file will be written on that date, but the server only reads it when it starts. Without a restart, the present event stays.")})
	}
	if total := boardOf(rev.Rewards, admincore.HunterRankTotal); total != nil {
		v.Tiers, v.Extra = m.tierViews(c, total.Tiers), extraPlaces(c, total.Extra)
	}
	has := func(codes ...string) bool {
		return slices.ContainsFunc(rev.Points, func(p diag.Finding) bool { return slices.Contains(codes, p.Code) })
	}
	v.Checks = []web.Check{
		{Label: c.T("The server can serve this event"), OK: !rev.Blocked},
		{Label: c.T("Every place has a reward"), OK: !has("hunter.no_rewards", "hunter.places_gap")},
		{Label: c.T("The game knows every reward"), OK: !has("hunter.reward_unknown"), Href: "/challenges/frontier-hunter/rewards"},
		{Label: c.T("The change falls on a Monday at midnight"), OK: !has("hunter.mid_week")},
		{Label: c.T("No other change is planned"), OK: !has("hunter.other_change"), Href: "/overlay/scheduled"},
	}
	return rev, true
}

type planNote struct{ Kind, Icon, Title, Text, Href, Link string }

func (m *module) planNotes(c *webadmin.Ctx, points []diag.Finding) (out []planNote) {
	for _, p := range points {
		x := p.Facts
		n := planNote{Kind: "warn", Icon: "triangle-alert"}
		switch p.Severity {
		case diag.Urgent:
			n.Kind, n.Icon = "err", "octagon-alert"
		case diag.Info:
			n.Kind, n.Icon = "info", "info"
		}
		switch p.Code {
		case "hunter.event_refused":
			n.Title, n.Text = c.T("The server would refuse this event"), c.T("A quest or its battle is missing. Choose another event.")
		case "hunter.rotation_stops":
			n.Title = c.T("Events run in turn at the moment")
			n.Text = tr.Plural(c.Lang, int(x.Count), "%d event is in the turn: this one alone would replace it.", "%d events take turns: this one alone would replace them.", x.Count)
			n.Href, n.Link = hunterEventPath, c.T("See the events in turn")
		case "hunter.same_event":
			n.Title, n.Text = c.T("It is already in service"), c.T("Choosing it again changes nothing.")
		case "hunter.mid_week":
			n.Title = c.T("The week would be cut in two")
			n.Text = c.T("The points of both events would mix in the same ranking. A Monday at midnight avoids it.")
			if x.Count > 0 {
				n.Text += " " + tr.Plural(c.Lang, int(x.Count), "%d player is already ranked this week.", "%d players are already ranked this week.", x.Count)
			}
		case "hunter.unclaimed_weeks":
			n.Title = tr.Plural(c.Lang, int(x.Count), "%d reward is still to be claimed", "%d rewards are still to be claimed", x.Count)
			n.Text = c.T("Players who claim after the change receive the rewards of the new event, not those of the week they played.")
		case "hunter.other_change":
			n.Title = c.T("Another change waits for %s", c.Moment(int64(x.At)))
			n.Text = c.T("\"%s\" writes the same file: whichever comes second would not be made. Cancel it first.", x.Name)
			n.Href, n.Link = "/overlay/scheduled", c.T("See the scheduled changes")
		case "hunter.places_gap":
			n.Title = c.T("Places %d to %d win nothing", x.Count, x.Total)
			n.Text = c.T("The reward rows leave a hole between them.")
		default:
			t := webadmin.FindingRow(c, p, m.now().Unix())
			n.Title, n.Text = t.What, t.Why
			if p.Action != nil {
				n.Href, n.Link = t.Href, t.Action
			}
		}
		out = append(out, n)
	}
	return out
}

// hunterWhen is the second step.
func (m *module) hunterWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, p := m.planned(w, r, c, r.URL.Query().Get)
	if v == nil {
		return
	}
	if _, ok := m.review(w, r, c, v, p); !ok {
		return
	}
	week := gme.GameWeekAt(m.now().Unix())
	for i := int64(1); i <= planMondays; i++ {
		at := gme.GameWeekStart(week + i)
		x := choice{Value: gme.GameTime(at).Format(planTime), Title: c.Moment(at), Text: tr.Plural(c.Lang, int(i), "in %d week", "in %d weeks", i)}
		if i == 1 {
			x.Text = c.T("the next change of week")
		}
		x.On = x.Value == v.State.From
		v.Mondays = append(v.Mondays, x)
	}
	v.Mondays = append(v.Mondays, choice{Value: "now", Title: c.T("At the next restart"), Text: c.T("to try an event, or when nobody has played this week"), On: v.State.From == "now"})
	if !slices.ContainsFunc(v.Mondays, func(x choice) bool { return x.On }) {
		v.Mondays = append(v.Mondays, choice{Value: v.State.From, Title: c.Moment(p.From), On: true})
	}
	for _, n := range []int{0, 1, 2, 4} {
		x := choice{Value: strconv.Itoa(n), Title: tr.Plural(c.Lang, n, "%d week", "%d weeks", n), On: n == v.State.Weeks}
		if n == 0 {
			x.Title = c.T("Until I choose another")
		}
		v.Length = append(v.Length, x)
	}
	v.Steps, v.Back = planSteps(c, 1, v.State), hunterPlanPath+"?event="+itoa(int64(v.State.Event))
	pg := m.planPage(r, c, c.T("When does %s start?", v.Event.Name))
	pg.Lead = c.T("The Frontier Hunter changes week on Monday at midnight, server time (%s).", v.Zone)
	webadmin.Guide(pg, c.T("Monday at midnight is the best moment: no hunter loses points."), web.MoodNeutral)
	pg.Data = v
	m.render(w, r, http.StatusOK, "hunter-when", pg)
}

// hunterCheck is the last step before the write.
func (m *module) hunterCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, p := m.planned(w, r, c, r.URL.Query().Get)
	if v == nil {
		return
	}
	m.renderHunterCheck(w, r, c, http.StatusOK, v, p, "")
}

func (m *module) renderHunterCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v *hunterPlanView, p diag.HunterPlan, problem string) {
	if _, ok := m.review(w, r, c, v, p); !ok {
		return
	}
	v.Steps, v.Back = planSteps(c, 2, v.State), v.State.href("/when")
	v.About = v.Event.Name
	if p.From != 0 {
		v.About = c.T("%s, from %s", v.Event.Name, c.Moment(p.From))
	}
	pg := m.planPage(r, c, c.T("Check before you schedule"))
	pg.Problem = problem
	pg.Lead = c.T("Read the sentence, then what each place wins.")
	switch {
	case v.Blocked:
		webadmin.Guide(pg, c.T("The server cannot serve this one. Let us choose another."), web.MoodWorried)
	case slices.ContainsFunc(v.Notes, func(n planNote) bool { return n.Kind != "info" }):
		webadmin.Guide(pg, c.T("It can be done, but have a look at what I noticed."), web.MoodWorried)
	default:
		webadmin.Guide(pg, c.T("Everything is in order. You can go ahead."), web.MoodHappy)
	}
	pg.Data = v
	m.render(w, r, status, "hunter-check", pg)
}

// saveHunterPlan writes the event at once, or keeps it as a scheduled change.
func (m *module) saveHunterPlan(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, p := m.planned(w, r, c, r.PostFormValue)
	if v == nil {
		return
	}
	s := m.overlay()
	refuse := func(status int, problem string) { m.renderHunterCheck(w, r, c, status, v, p, problem) }
	table, err := s.HunterEvents()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	// Another event put in service since the page was opened: what it says is no longer true.
	if r.PostFormValue("base") != table.SHA {
		v.Base = table.SHA
		refuse(http.StatusConflict, hunterEventConflict(c))
		return
	}
	if table.FileError != "" {
		refuse(http.StatusConflict, c.T("The present file of the event cannot be read: put the original event back on the detailed page first."))
		return
	}
	change, err := s.HunterEventChange(v.State.Event, table.SHA)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	rep, err := s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if rep.Blocked {
		refuse(http.StatusUnprocessableEntity, dryRunRefused(c))
		return
	}
	actor := overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
	restart := p.From != 0 && s.RestartEnabled() && c.Account.Can(adminauth.PermRestart)
	if p.From == 0 {
		_, _, err := s.Write(r.Context(), actor, overlay.OriginAdmin, i18n.Encode(tr.M("Frontier Hunter event in service: %d", v.State.Event)), []overlay.Change{change})
		var conflict *overlay.ConflictError
		if errors.As(err, &conflict) {
			refuse(http.StatusConflict, hunterEventConflict(c))
			return
		} else if err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
	} else {
		// A restart at the date asks for the password, as on the page of the scheduled changes.
		if restart && !m.mux.Reauth(w, r, c) {
			return
		}
		at, until := time.Unix(p.From, 0), time.Time{}
		if p.Until != 0 {
			until = time.Unix(p.Until, 0)
		}
		label := c.T("Frontier Hunter: %s", v.Event.Name)
		if _, _, err := s.Schedule(r.Context(), actor, rep.Token, at, until, label, restart); err != nil {
			if text := c.Localize(err); text != "" {
				refuse(http.StatusUnprocessableEntity, text)
				return
			}
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
	}
	seeOther(w, r, v.State.href("/done"))
}

// hunterPlanned is the page after the write: "And now?".
func (m *module) hunterPlanned(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, p := m.planned(w, r, c, r.URL.Query().Get)
	if v == nil {
		return
	}
	if _, ok := m.review(w, r, c, v, p); !ok {
		return
	}
	// The page confirms what exists, not what its address says.
	if ok, err := m.planExists(r, v.State.Event, p); err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	} else if !ok {
		seeOther(w, r, v.State.href("/check"))
		return
	}
	title := c.T("The next Frontier Hunter is planned")
	v.Announce = c.T("A new Frontier Hunter opens on %s: %s. Climb the ranking to win its rewards!", c.Moment(p.From), v.Event.Name)
	if v.Direct {
		title = c.T("The event is saved")
		v.Announce = c.T("A new Frontier Hunter opens soon: %s. Climb the ranking to win its rewards!", v.Event.Name)
	}
	q := url.Values{"title": {c.T("Frontier Hunter: %s", v.Event.Name)}, "text": {v.Announce}, "category": {"event"}}
	v.Push = "/notifications?" + q.Encode()
	if p.From != 0 {
		q.Set("end", gme.GameTime(p.From).Format("2006-01-02T15:04"))
	}
	q.Set("push", "1")
	v.News = "/news/announce?" + q.Encode()
	pg := m.planPage(r, c, title)
	pg.Lead = c.T("Tell your players, so that they build their squads in time.")
	webadmin.Guide(pg, c.T("Well done! A hunt is better with company: announce it."), web.MoodHappy)
	pg.Data = v
	m.render(w, r, http.StatusOK, "hunter-done", pg)
}

// planExists reports whether the plan is written: the file names the event, or a change of the
// file waits for that date.
func (m *module) planExists(r *http.Request, event int32, p diag.HunterPlan) (bool, error) {
	if p.From == 0 {
		table, err := m.overlay().HunterEvents()
		return table.File == event, err
	}
	pending, _, err := m.overlay().ScheduledChanges(r.Context())
	return slices.ContainsFunc(pending, func(x overlay.ScheduledChange) bool {
		return int64(x.At) == p.From && slices.Contains(x.Paths, overlay.PathHunterEvent)
	}), err
}
