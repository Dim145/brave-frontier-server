package missions

// The pages of the wizard "Open or close something" (open.go).

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed open.js
var openJS []byte

var openJSURL = func() string {
	sum := sha256.Sum256(openJS)
	return openPath + "/open.js?v=" + hex.EncodeToString(sum[:4])
}()

func (m *module) openScript(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(openJS)
}

// openCard is something to open or close, on its card.
type openCard struct {
	Key, Name, Kind, Src, Icon string
	Open                       bool
	Why                        string
	Changes                    bool // it will open or close by itself
	Current                    bool
}

type cardGroup struct {
	Title i18n.Msg
	Cards []openCard
}

type openNote struct {
	Kind, Icon, Title, Text string // Kind: "warn", "err" or "info"
	Choices                 []openChoice
}

type openChoice struct {
	Label, Href string
	On          bool
}

// dayBox is a day to tick.
type dayBox struct {
	Value, Name, Day string
	On               bool
}

// weekBar is an opening in the figure of the week: a column (day) and a range of hours.
type weekBar struct{ X, Y, H int }

type weekDay struct {
	X    int
	Name string
}

type openEvent struct {
	When string
	Icon string
	Text string
}

type openView struct {
	Steps   []web.Step
	Script  string
	S       openState
	Subject openCard
	Known   bool // Subject is chosen
	Errors  []fieldErr
	Hidden  []hidden
	Zone    string
	Offset  int // of the server's zone, seconds east of UTC

	// What
	Query  string
	Groups []cardGroup

	// When
	Models   []modelCard
	Days     []dayBox
	Weekdays []dayBox
	Notes    []openNote
	Read     template.HTML
	ReadEnd  template.HTML
	Bars     []weekBar
	BarDays  []weekDay
	Effect   string

	// After
	End   string // when the window ends, "": never
	Usual string
	Back  string

	// Check, done
	Before    string
	Events    []openEvent
	Checks    []web.Check
	Report    *overlay.Report
	IDs       []string
	Base      string
	CanWrite  bool
	Nothing   bool
	Version   int64
	CanUndo   bool
	News      string // the announce journey, prefilled
	Push      string
	Calendar  string
	Again     string
	Announce  string
	Scheduled bool
}

// ErrFor returns the error of the field field ("": none).
func (v openView) ErrFor(field string) string { return ruleView{Errors: v.Errors}.ErrFor(field) }

func (m *module) liveNow() catalog.MissionLive { return m.live }

// diagnose returns the diagnostics as they would answer with these rules.
func (m *module) diagnose(rules *forge.RulesSnapshot) *diag.Service {
	return diag.New(diag.Config{Catalog: m.catalog, Mission: m.liveNow,
		Rules: func() *forge.RulesSnapshot { return rules }, Log: m.log})
}

var openKinds = map[string]struct {
	label i18n.Msg
	icon  string
}{
	diag.SubjectMission: {tr.N("Mission"), "swords"}, diag.SubjectDungeon: {tr.N("Dungeon"), "map"},
	diag.SubjectArea: {tr.N("Area"), "map"}, diag.SubjectGate: {tr.N("Summon gate"), "sparkles"},
}

// picture returns the address of the image of the subject, "" without one.
func (m *module) picture(sub diag.Subject, banners map[int32]string) string {
	cat := m.catalog()
	thumb := func(rel string) string {
		if rel == "" || m.cfg.HasContent == nil || !m.cfg.HasContent(rel) {
			return ""
		}
		return "/content/" + rel
	}
	banner := func(id int32) string {
		if banners[id] == "" || strings.HasPrefix(banners[id], "dungeon_name_frame") { // the same empty frame for all
			return ""
		}
		return thumb("dungeon/" + banners[id])
	}
	switch sub.Kind {
	case diag.SubjectMission:
		mi, _ := cat.Mission(sub.ID)
		return banner(mi.Dungeon)
	case diag.SubjectDungeon:
		return banner(sub.ID)
	case diag.SubjectArea:
		if row := areaRow(sub.ID); row != nil && row.PlateImg != "" { // the plate of its name, or its banner in the Vortex
			if src := cmp.Or(thumb("area/"+row.PlateImg), thumb("dungeon/"+row.PlateImg)); src != "" {
				return src
			}
		}
		for _, d := range cat.DungeonsOf(sub.ID) {
			if src := banner(d.ID); src != "" {
				return src
			}
		}
	case diag.SubjectGate:
		g, _ := cat.Gate(sub.ID)
		for _, rel := range []string{g.RotationArt, g.Banner, g.Button} {
			if src := thumb(rel); src != "" {
				return src
			}
		}
	}
	return ""
}

// landPicture returns the picture of a land: the map of its first area that has one, otherwise the
// picture of an area. cover: the map is a tall one, to be cropped.
func (m *module) landPicture(l catalog.Land, banners map[int32]string) (src string, cover bool) {
	for _, a := range l.Areas {
		// area_sp.jpg is the same background for every area of the Vortex.
		if row := areaRow(a.ID); row != nil && row.Img != "" && row.Img != "area_sp.jpg" && m.cfg.HasContent != nil && m.cfg.HasContent("area/"+row.Img) {
			return "/content/area/" + row.Img, true
		}
	}
	for _, a := range l.Areas {
		if src := m.picture(diag.Subject{Kind: diag.SubjectArea, ID: a.ID}, banners); src != "" {
			return src, false
		}
	}
	return "", false
}

func (m *module) banners() map[int32]string {
	if m.live.Vortex == nil {
		return nil
	}
	return m.live.Vortex().Banners
}

// known returns the subjects of subs that the game has.
func (m *module) known(subs []diag.Subject) []diag.Subject {
	cat := m.catalog()
	return slices.DeleteFunc(slices.Clone(subs), func(sub diag.Subject) bool {
		ok := false
		switch sub.Kind {
		case diag.SubjectMission:
			_, ok = cat.Mission(sub.ID)
		case diag.SubjectDungeon:
			_, ok = cat.Dungeon(sub.ID)
		case diag.SubjectArea:
			_, ok = cat.Area(sub.ID)
		case diag.SubjectGate:
			_, ok = cat.Gate(sub.ID)
		}
		return !ok
	})
}

// openCards returns the cards of the subjects, in order, without those the game does not know.
func (m *module) openCards(r *http.Request, c *webadmin.Ctx, rules *forge.RulesSnapshot, subs []diag.Subject) []openCard {
	return m.openCardsAt(r, c, rules, subs, m.serverNow())
}

func (m *module) openCardsAt(r *http.Request, c *webadmin.Ctx, rules *forge.RulesSnapshot, subs []diag.Subject, now time.Time) []openCard {
	d, banners := m.diagnose(rules), m.banners()
	var out []openCard
	list, err := d.OpeningsExplain(r.Context(), m.known(subs), now)
	if err != nil {
		m.log.Warn("missions: openings", "error", err)
	}
	for _, o := range list {
		sub := o.Subject
		k := openKinds[sub.Kind]
		card := openCard{Key: sub.Kind + "-" + strconv.Itoa(int(sub.ID)), Name: o.Subject.Name, Kind: k.label.In(c.Lang), Icon: k.icon,
			Src: m.picture(sub, banners), Open: o.Open, Why: m.whyText(c.Lang, o, now), Changes: o.Next != nil}
		if card.Name == "" {
			card.Name = "#" + strconv.Itoa(int(sub.ID))
		}
		out = append(out, card)
	}
	return out
}

func (m *module) openSteps(c *webadmin.Ctx, s openState, name string, current int) []web.Step {
	steps := []web.Step{{Name: c.T("What"), Note: name, Href: s.Link("")}, {Name: c.T("When"), Href: s.Link("when")},
		{Name: c.T("And after?"), Href: s.Link("after")}, {Name: c.T("Check##step"), Href: s.Link("check")}}
	if current > 1 {
		steps[1].Note = c.Text(modelTitle(s.Model))
	}
	if current > 2 {
		steps[2].Note = c.T("Nothing to choose")
		if s.Model == modelWeekend || (s.Until != "" && (s.Model == modelEvening || s.Model == modelWeekly)) {
			steps[2].Note = c.T("Back to today's hours")
			if s.After == afterStay {
				steps[2].Note = c.T("Stays closed")
			}
		}
	}
	for i := range steps {
		steps[i].Done, steps[i].Current = i < current, i == current
		if i > current {
			steps[i].Href = ""
		}
		if i == current {
			steps[i].Note = c.T("Current step")
		}
	}
	return steps
}

func (m *module) renderOpen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, name string, v openView, problem, line, mood string) {
	p := m.page(r, c, c.T("Open or close something"), web.Crumb{Label: c.T("Open or close something")})
	p.Path = openPath
	p.Lead = c.T("A mission, a dungeon, an area or a summon gate, at the hours you choose.")
	p.Problem = problem
	webadmin.Guide(p, line, mood)
	v.Script = openJSURL
	now := m.serverNow()
	v.Zone = zoneAt(now)
	_, v.Offset = now.Zone()
	p.Data = v
	m.render(w, r, status, name, p)
}

// ---- 1. What -----------------------------------------------------------------------------

func (m *module) openWhat(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	m.renderWhat(w, r, c, http.StatusOK, "")
}

func (m *module) renderWhat(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, problem string) {
	file, _, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	rules, cat := snapshotOf(file), m.catalog()
	s := readOpenState(r.URL.Query())
	v := openView{S: s, Hidden: s.fields("what"), Query: r.URL.Query().Get("q")}
	seen := map[string]bool{}
	group := func(title i18n.Msg, limit int, subs []diag.Subject) {
		var cards []openCard
		for _, card := range m.openCards(r, c, rules, subs) {
			// The game lists some dungeons several times under one name.
			if same := card.Kind + card.Name; !seen[same] && len(cards) < limit {
				seen[same] = true
				card.Current = card.Key == s.What
				cards = append(cards, card)
			}
		}
		if len(cards) > 0 {
			v.Groups = append(v.Groups, cardGroup{title, cards})
		}
	}
	if sub, ok := s.subject(); ok {
		if cards := m.openCards(r, c, rules, []diag.Subject{sub}); len(cards) > 0 {
			v.Subject, v.Known = cards[0], true
			group(tr.N("Your choice"), 1, []diag.Subject{sub})
		}
	}
	if q := catalog.ParseQuery(v.Query); !q.Empty() {
		var subs []diag.Subject
		for _, d := range cat.SearchDungeons(q, 8) {
			subs = append(subs, diag.Subject{Kind: diag.SubjectDungeon, ID: d.ID})
		}
		for _, a := range cat.SearchAreas(q, 5) {
			subs = append(subs, diag.Subject{Kind: diag.SubjectArea, ID: a.ID})
		}
		for _, x := range cat.SearchMissions(q, 6) {
			subs = append(subs, diag.Subject{Kind: diag.SubjectMission, ID: x.ID})
		}
		for _, g := range cat.SearchGates(q, 5) {
			subs = append(subs, diag.Subject{Kind: diag.SubjectGate, ID: g.ID})
		}
		group(tr.N("Search results"), 24, subs)
	} else {
		var recent, today []diag.Subject
		for i := len(file.Schedules) - 1; i >= 0 && len(recent) < 12; i-- {
			for _, kind := range []string{diag.SubjectDungeon, diag.SubjectArea, diag.SubjectMission, diag.SubjectGate} {
				for _, id := range *idsOf(&file.Schedules[i], kind) {
					recent = append(recent, diag.Subject{Kind: kind, ID: id})
				}
			}
		}
		if m.live.Vortex != nil {
			t, day := cat.VortexTable(m.live.Vortex()), (int(m.serverNow().Weekday())+6)%7
			for _, list := range [][]catalog.VortexDungeon{t.Rotation, t.Keyed, t.Always} {
				for _, d := range list {
					if d.Keyed || d.OpenOn(day) {
						today = append(today, diag.Subject{Kind: diag.SubjectDungeon, ID: d.ID})
					}
				}
			}
		}
		group(tr.N("Scheduled last"), 3, recent[:min(len(recent), 12)])
		group(tr.N("Open today in the Vortex"), 12, today[:min(len(today), 60)])
	}
	v.Steps = m.openSteps(c, s, "", 0)
	line := c.T("Search by name. Each card says whether it is open now, and why.")
	m.renderOpen(w, r, c, status, "open-what", v, problem, line, web.MoodNeutral)
}

// ---- The state, read ----------------------------------------------------------------------

// openWork is the state of a request, read and planned.
type openWork struct {
	s     openState
	sub   diag.Subject
	now   time.Time
	t     openTimes
	errs  []fieldErr
	file  *overlay.RulesFile
	base  string
	today diag.Opening // with the rules of the file
	plan  openPlan
	next  *diag.Service // with the planned rules
	rule  *forge.ScheduleRule
	card  openCard
}

// openWork reads the state in v; false when it has answered (nothing chosen, file unreadable).
func (m *module) openWork(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v url.Values) (*openWork, bool) {
	k := &openWork{s: readOpenState(v), now: m.serverNow()}
	k.s.complete(k.now)
	var err error
	if k.file, k.base, err = m.s.Rules(); err != nil {
		m.fail(w, r, c, err)
		return nil, false
	}
	sub, ok := k.s.subject()
	if ok {
		rules := snapshotOf(k.file)
		if cards := m.openCards(r, c, rules, []diag.Subject{sub}); len(cards) > 0 {
			k.card = cards[0]
			k.today, err = m.diagnose(rules).OpeningExplain(r.Context(), sub, k.now, nil)
		}
	}
	if err != nil {
		m.fail(w, r, c, err)
		return nil, false
	}
	if !ok || k.card.Key == "" {
		m.renderWhat(w, r, c, http.StatusUnprocessableEntity, c.T("Choose what to open or close first."))
		return nil, false
	}
	k.sub = k.today.Subject
	if k.s.Edit != "" { // everything after this is told as if the window being changed were not there
		var known bool
		if k.file, known = withoutEdited(k.file, k.s.Edit, k.sub); !known {
			k.s.Edit = ""
		}
	}
	k.t, k.errs = k.s.read(c.Lang, k.now)
	if len(k.errs) > 0 {
		k.plan.others = windowsOf(k.file, k.sub)
		return k, true
	}
	k.plan = k.s.plan(k.file, k.sub, k.t, k.now)
	if snap := snapshotOf(k.plan.file); snap != nil {
		k.next = m.diagnose(snap)
		if i := slices.IndexFunc(snap.Schedules, func(x forge.ScheduleRule) bool { return x.ID == k.plan.main }); i >= 0 && k.plan.main != "" {
			k.rule = &snap.Schedules[i]
		}
	}
	return k, true
}

// openAt answers with the planned rules.
func (k *openWork) openAt(r *http.Request, at int64) diag.Opening {
	o, _ := k.next.OpeningExplain(r.Context(), k.sub, gme.GameTime(at), nil)
	return o
}

// stretch is an opening [From, To).
type stretch struct{ From, To int64 }

// stretches returns when the subject is really open between from and to, everything counted
// (Vortex day, windows of its area…).
func (k *openWork) stretches(r *http.Request, from, to int64) []stretch {
	var out []stretch
	o, at := k.openAt(r, from), from
	for n := 0; n < 40; n++ {
		end := to
		if o.Next != nil {
			end = min(to, int64(o.Next.At))
		}
		if o.Open {
			out = append(out, stretch{at, end})
		}
		if end >= to {
			break
		}
		at = end
		o = k.openAt(r, at)
	}
	return out
}

// neverOpens reports whether something else keeps the subject closed during the whole window,
// and what.
func (k *openWork) neverOpens(r *http.Request) (diag.Opening, bool) {
	if k.rule == nil || k.next == nil || k.s.Model == modelClosed {
		return diag.Opening{}, false
	}
	now := k.now.Unix()
	var first diag.Opening
	for i, x := range catalog.WindowIntervals(k.rule, now, now+366*86400, 10) {
		o := k.openAt(r, x.From)
		if o.Open || (o.Next != nil && o.Next.Opens && int64(o.Next.At) < x.To) {
			return o, false
		}
		if i == 0 {
			first = o
		}
	}
	return first, first.At != 0
}

// notes returns what the operator should know before going on, each with its choices.
func (m *module) openNotes(r *http.Request, c *webadmin.Ctx, k *openWork) ([]openNote, error) {
	var out []openNote
	choice := func(label string, on bool, change func(*openState)) openChoice {
		s := k.s
		change(&s)
		return openChoice{Label: label, On: on, Href: s.Link("when")}
	}
	if o, never := k.neverOpens(r); never {
		out = append(out, openNote{Kind: "err", Icon: "octagon-alert", Title: c.T("Nobody could enter at these hours"),
			Text: m.blockerText(c.Lang, o)})
	}
	if n := len(k.plan.others); n > 0 {
		note := openNote{Kind: "warn", Icon: "calendar-check", Title: c.T("It already has hours"),
			Text: c.T("Today: %s.", m.usualText(c.Lang, k.plan.others, k.today, k.now))}
		if k.s.Model != modelAlways && k.s.Model != modelClosed {
			note.Choices = []openChoice{
				choice(c.T("Replace them"), k.s.Others == "replace", func(s *openState) { s.Others = "replace" }),
				choice(c.T("Keep both: the hours add up"), k.s.Others == "keep", func(s *openState) { s.Others = "keep" }),
				{Label: c.T("Only remove its hours"), Href: noHours(k.s.What)}}
		}
		out = append(out, note)
	}
	for _, l := range k.today.Levels {
		switch {
		case l.Code == diag.LevelDay && k.s.Model == modelAlways:
			out = append(out, openNote{Kind: "warn", Icon: "calendar-days", Title: c.T("The Vortex opens it every %s only", m.vortexDayNames(c.Lang, k.sub)),
				Text:    c.T("Without hours, it stays closed the other days. To open it every day, change its days in the Vortex."),
				Choices: []openChoice{{Label: c.T("Change its days in the Vortex"), Href: m.vortexEditPath(k.sub)}}})
		case l.Code == diag.LevelDay && k.s.Model != modelClosed:
			out = append(out, openNote{Kind: "warn", Icon: "calendar-days", Title: c.T("The Vortex opens it every %s only", m.vortexDayNames(c.Lang, k.sub)),
				Text: c.T("Your hours count on those days only. The week below shows the real openings.")})
		case l.On != nil && k.s.Model != modelClosed:
			out = append(out, openNote{Kind: "warn", Icon: "map", Title: c.T("\"%s\", which holds it, has its own hours", l.On.Name),
				Text: c.T("Both must be open for a player to enter. The week below shows the real openings.")})
		case l.Code == diag.LevelRotation && k.s.Model != modelClosed:
			out = append(out, openNote{Kind: "warn", Icon: "rotate-ccw", Title: c.T("It takes turns with others in a rotation"),
				Text:    c.T("It opens only when your hours and its turn come together."),
				Choices: []openChoice{{Label: c.T("See the rotation"), Href: "/missions/rules#title-rotations"}}})
		}
	}
	if k.s.Model == modelWeekly {
		if at := clockChange(k.now); at != 0 {
			out = append(out, openNote{Kind: "info", Icon: "clock", Title: c.T("These hours will move by one hour when the clocks change"),
				Text: c.T("Weekly hours are kept in universal time. After the clock change around %s, come back here to set them again.", longInstant(c.Lang, at, k.now))})
		}
	}
	keys, err := m.keyHolders(r, k)
	if err != nil {
		return nil, err
	}
	for _, f := range keys {
		note := openNote{Kind: "warn", Icon: "key-round", Title: m.holdersText(c.Lang, f)}
		note.Text = c.T("Outside the hours you choose, it opens nothing for them.")
		end := k.t.over
		switch {
		case k.s.Ack:
			note.Kind, note.Text = "info", c.T("You chose to go on. You can tell them in the news.")
		case end != 0 && k.s.Model != modelClosed && k.s.Others != "keep":
			note.Choices = []openChoice{
				choice(c.T("Close it only until %s", longInstant(c.Lang, end, k.now)), k.s.After == afterBack, func(s *openState) { s.After, s.Ack = afterBack, true }),
				choice(c.T("Go on anyway"), false, func(s *openState) { s.Ack = true })}
		default:
			note.Choices = []openChoice{choice(c.T("Go on anyway"), false, func(s *openState) { s.Ack = true })}
		}
		out = append(out, note)
	}
	return out, nil
}

func (m *module) vortexEditPath(sub diag.Subject) string {
	d, _ := m.vortexOf(sub)
	return "/missions/vortex/edit?dungeon=" + strconv.Itoa(int(d.ID))
}

func (m *module) blockerText(lang string, o diag.Opening) string {
	switch l := o.DecidedBy; {
	case l.Code == diag.LevelDay:
		return tr.T(lang, "The Vortex opens it every %s, never at the hours you chose. Choose one of these days.", m.vortexDayNames(lang, o.Subject))
	case l.Code == diag.LevelBattle:
		return tr.T(lang, "The server has no battle for this mission: the game does not show it, whatever its hours.")
	case l.On != nil:
		return tr.T(lang, "\"%s\", which holds it, is closed at these hours. Open it first, or choose other hours.", l.On.Name)
	case l.Code == diag.LevelDungeons:
		return tr.T(lang, "None of its dungeons is open at these hours. Open one first, or choose other hours.")
	case l.Code == diag.LevelRotation:
		return tr.T(lang, "Its turn in the rotation never comes at these hours. Choose other dates.")
	}
	return tr.T(lang, "Something else keeps it closed at these hours. Choose other hours.")
}

// keyHolders returns the players whose key or ticket opens nothing outside the window.
func (m *module) keyHolders(r *http.Request, k *openWork) ([]diag.Finding, error) {
	if m.cfg.Diag == nil || k.s.Model == modelAlways {
		return nil, nil
	}
	now := k.now.Unix()
	o, err := m.cfg.Diag.OpeningExplain(r.Context(), diag.Subject{Kind: k.sub.Kind, ID: k.sub.ID}, k.now, &diag.Proposal{Open: now, Close: now + 3600})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(o.Conflicts, func(f diag.Finding) bool { return f.Code != "window.key_holders" && f.Code != "window.ticket_holders" }), nil
}

func (m *module) holdersText(lang string, f diag.Finding) string {
	n := int(f.Facts.Count)
	if f.Code == "window.ticket_holders" {
		return tr.Plural(lang, n, "%d player holds a ticket of this gate", "%d players hold a ticket of this gate", n)
	}
	return tr.Plural(lang, n, "%d player holds a key: %s", "%d players hold a key: %s", n, f.Facts.Name)
}

// ---- 2. When -----------------------------------------------------------------------------

func (m *module) openWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	if k, ok := m.openWork(w, r, c, r.URL.Query()); ok {
		m.renderWhen(w, r, c, k, http.StatusOK)
	}
}

func (m *module) renderWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, k *openWork, status int) {
	v := openView{S: k.s, Subject: k.card, Models: modelCards, Errors: k.errs,
		Hidden: k.s.fields("model", "day", "wd", "allday", "from", "to", "start", "stop", "until"),
		Steps:  m.openSteps(c, k.s, k.card.Name, 1)}
	for _, d := range nextDays(k.now) {
		iso := d.Format(time.DateOnly)
		v.Days = append(v.Days, dayBox{iso, dayShort[(int(d.Weekday())+6)%7].In(c.Lang), strconv.Itoa(d.Day()), slices.Contains(k.s.Days, iso)})
	}
	for i, d := range weekdays {
		v.Weekdays = append(v.Weekdays, dayBox{Value: d.Code, Name: dayShort[i].In(c.Lang), On: slices.Contains(k.s.Weekdays, d.Code)})
	}
	line, mood := c.T("Type the server's time. Yours shows below each hour."), web.MoodNeutral
	if len(k.errs) == 0 {
		v.Read, v.ReadEnd = k.s.readback(c.Lang, k.sub, k.t, k.now)
		var err error
		if v.Notes, err = m.openNotes(r, c, k); err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Bars, v.BarDays = k.week(r, c.Lang)
		if len(v.Notes) > 0 {
			line, mood = c.T("Read the points below before you go on: each one tells you what to do."), web.MoodWorried
		}
	}
	m.renderOpen(w, r, c, status, "open-when", v, "", line, mood)
}

// week returns the figure of seven days from the first opening: 700 × 192, one column of 100
// per day, 8 per hour.
func (k *openWork) week(r *http.Request, lang string) ([]weekBar, []weekDay) {
	if k.next == nil {
		return nil, nil
	}
	first := k.now
	if k.rule != nil && k.s.Model != modelClosed {
		if next, ok := forge.NextOpening(k.rule, k.now.Unix()); ok && next > k.now.AddDate(0, 0, 6).Unix() {
			first = gme.GameTime(next)
		}
	}
	days := nextDays(first)
	last := days[6].AddDate(0, 0, 1)
	open := k.stretches(r, max(days[0].Unix(), k.now.Unix()), last.Unix())
	var bars []weekBar
	var names []weekDay
	for i, d := range days {
		names = append(names, weekDay{i*100 + 50, dayList(lang, []time.Time{d})})
		from, to := d.Unix(), d.AddDate(0, 0, 1).Unix()
		for _, x := range open {
			if a, b := max(x.From, from), min(x.To, to); a < b {
				y := int((a - from) * 192 / (to - from))
				bars = append(bars, weekBar{i*100 + 2, y, max(int((b-from)*192/(to-from))-y, 2)})
			}
		}
	}
	return bars, names
}

// ---- 3. And after? -----------------------------------------------------------------------

func (m *module) openAfter(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	k, ok := m.openWork(w, r, c, r.URL.Query())
	if !ok {
		return
	}
	if len(k.errs) > 0 {
		m.renderWhen(w, r, c, k, http.StatusUnprocessableEntity)
		return
	}
	v := openView{S: k.s, Subject: k.card, Hidden: k.s.fields("after"), Steps: m.openSteps(c, k.s, k.card.Name, 2),
		Usual: m.usualText(c.Lang, k.plan.others, k.today, k.now), Back: k.s.Link("when")}
	if k.t.over != 0 {
		v.End = longInstant(c.Lang, k.t.over, k.now)
	}
	v.Read, v.ReadEnd = k.s.readback(c.Lang, k.sub, k.t, k.now)
	m.renderOpen(w, r, c, http.StatusOK, "open-after", v, "", c.T("Decide now what happens at the end: you will not have to come back that day."), web.MoodNeutral)
}

// ---- 4. Check ----------------------------------------------------------------------------

func (m *module) openCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	k, ok := m.openWork(w, r, c, r.URL.Query())
	if !ok {
		return
	}
	if len(k.errs) > 0 {
		m.renderWhen(w, r, c, k, http.StatusUnprocessableEntity)
		return
	}
	chk, err := m.checkRules(r, k.plan.file, k.base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderCheck(w, r, c, k, chk, http.StatusOK, "")
}

// refusal returns why the game would refuse the planned rules, "" if it takes them.
func (chk rulesCheck) refusal(ids []string) string {
	if chk.parsed.Snapshot == nil {
		return chk.parsed.Error
	}
	for _, id := range ids {
		if why := chk.dropped[id]; why != "" {
			return why
		}
	}
	return ""
}

func (m *module) renderCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, k *openWork, chk rulesCheck, status int, problem string) {
	v := openView{S: k.s, Subject: k.card, Hidden: k.s.fields(), Steps: m.openSteps(c, k.s, k.card.Name, 3), Back: k.s.Link("after"),
		Before: m.usualText(c.Lang, k.plan.others, k.today, k.now), Report: chk.report, IDs: k.plan.ids, Base: k.base}
	v.Read, v.ReadEnd = k.s.readback(c.Lang, k.sub, k.t, k.now)
	v.Nothing = len(chk.report.Changed()) == 0
	why := chk.refusal(k.plan.ids)
	v.CanWrite = why == "" && !v.Nothing
	if why != "" {
		v.Errors = append(v.Errors, fieldErr{Field: "oc-check", Msg: why, Forge: true})
	}

	check := func(ok bool, label, note, href string) {
		v.Checks = append(v.Checks, web.Check{Label: label, Note: note, Href: href, OK: ok})
	}
	if why == "" {
		check(true, c.T("The game accepts this rule"), c.T("Dry run done: nothing is written yet."), "")
	} else {
		check(false, c.T("The game refuses this rule"), "", "")
	}
	switch n := len(k.plan.others); {
	case n == 0:
		check(true, c.T("No other hours on it"), "", "")
	case k.s.Others == "keep":
		check(true, c.T("Its other hours stay"), v.Before, "/missions/rules")
	case k.s.After == afterBack && k.t.over != 0:
		check(true, c.T("Its present hours stop, then come back"), v.Before, "/missions/rules")
	default:
		check(true, c.T("Its present hours are replaced"), v.Before, "/missions/rules")
	}
	if o, never := k.neverOpens(r); never {
		check(false, c.T("Nobody could enter at these hours"), m.blockerText(c.Lang, o), k.s.Link("when"))
	}
	if total, missing := m.battles(k.sub); missing > 0 {
		check(false, c.T("%d of its %d missions have no battle", missing, total), c.T("The game does not show them."), "/missions/battles")
	} else if total > 0 {
		check(true, c.T("All its missions have a battle"), "", "")
	}
	keys, err := m.keyHolders(r, k)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, f := range keys {
		check(k.s.Ack, m.holdersText(c.Lang, f), c.T("Outside the hours you choose, it opens nothing for them."), k.s.Link("when"))
	}
	if why == "" && k.next != nil {
		v.Events = m.openEvents(r, c, k)
	}
	line, mood := c.T("Read the sentence once more. Nothing changes before you press \"Schedule\"."), web.MoodNeutral
	if !v.CanWrite {
		mood = web.MoodWorried
		line = c.T("There is nothing to schedule here: go back and change the hours.")
	}
	m.renderOpen(w, r, c, status, "open-check", v, problem, line, mood)
}

// battles counts the missions of the subject, and those without a battle.
func (m *module) battles(sub diag.Subject) (total, missing int) {
	cat := m.catalog()
	var ids []int32
	switch sub.Kind {
	case diag.SubjectMission:
		ids = []int32{sub.ID}
	case diag.SubjectDungeon:
		d, _ := cat.Dungeon(sub.ID)
		ids = d.Missions
	case diag.SubjectArea:
		for _, d := range cat.DungeonsOf(sub.ID) {
			ids = append(ids, d.Missions...)
		}
	}
	for _, id := range ids {
		if m.live.Archived != nil && !m.live.Archived(id) {
			missing++
		}
	}
	return len(ids), missing
}

// openEvents tells what will happen, as the game will answer.
func (m *module) openEvents(r *http.Request, c *webadmin.Ctx, k *openWork) []openEvent {
	now := k.now.Unix()
	o := k.openAt(r, now)
	first := openEvent{When: c.T("As soon as you schedule"), Icon: "lock", Text: c.T("It closes")}
	switch {
	case o.Open && k.today.Open:
		first.Icon, first.Text = "circle-check", c.T("It stays open")
	case o.Open:
		first.Icon, first.Text = "circle-check", c.T("It opens##event")
	case !k.today.Open:
		first.Text = c.T("It stays closed")
	}
	out := []openEvent{first}
	ended := k.t.over == 0
	end := func() {
		if ended {
			return
		}
		ended = true
		e := openEvent{When: longInstant(c.Lang, k.t.over, k.now), Icon: "rotate-ccw", Text: c.T("It goes back to today's hours: %s", m.usualText(c.Lang, k.plan.others, k.today, k.now))}
		if k.s.After == afterStay {
			e.Icon, e.Text = "lock", c.T("It closes and stays closed")
		}
		out = append(out, e)
	}
	for o.Next != nil && len(out) < 7 {
		at := int64(o.Next.At)
		if !ended && at >= k.t.over {
			end()
			break
		}
		o = k.openAt(r, at)
		if o.Open {
			e := openEvent{When: longInstant(c.Lang, at, k.now), Icon: "circle-check", Text: c.T("It opens##event")}
			if o.Next != nil {
				e.Text = c.T("It opens until %s", longInstant(c.Lang, int64(o.Next.At), k.now))
			}
			out = append(out, e)
		}
	}
	end()
	return out
}

// ---- The write ---------------------------------------------------------------------------

func (m *module) openSchedule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	k, ok := m.openWork(w, r, c, r.PostForm)
	if !ok {
		return
	}
	if len(k.errs) > 0 {
		m.renderWhen(w, r, c, k, http.StatusUnprocessableEntity)
		return
	}
	base := r.PostFormValue("base")
	chk, err := m.checkRules(r, k.plan.file, base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	// The page is drawn again from the rules of now: its sentence and its base are fresh.
	conflict := c.T("The rules changed while you were here (another tab or another account). Nothing was written. Read this page again, then schedule.")
	switch {
	case base != k.base:
		m.renderCheck(w, r, c, k, chk, http.StatusConflict, conflict)
		return
	case chk.refusal(k.plan.ids) != "":
		m.renderCheck(w, r, c, k, chk, http.StatusUnprocessableEntity, "")
		return
	}
	read, _ := k.s.readback(i18n.Source, k.sub, k.t, k.now)
	summary := i18n.Encode(tr.M("rules, open or close: %s", plainText(read)))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, summary, []overlay.Change{chk.change})
	if err != nil {
		if rep != nil {
			chk.report = rep
		}
		if msg := writeError(c, err); msg != "" {
			m.renderCheck(w, r, c, k, chk, http.StatusConflict, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	q := k.s.values()
	if len(results) > 0 {
		q.Set("version", strconv.FormatInt(results[0].Version, 10))
	}
	http.Redirect(w, r, openPath+"/done?"+q.Encode(), http.StatusSeeOther)
}

// ---- And now? ----------------------------------------------------------------------------

func (m *module) openDone(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	// The receipt is that of a version of rules.json; without one, there is nothing to tell.
	id, _ := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	versions, err := m.s.Versions(r.Context(), overlay.PathRules, 0)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	i := slices.IndexFunc(versions, func(x overlay.Version) bool { return x.ID == id })
	s := readOpenState(r.URL.Query())
	sub, ok := s.subject()
	if !ok || i < 0 {
		http.Redirect(w, r, openPath, http.StatusSeeOther)
		return
	}
	// Read at the time of the write: the sentence is the one that was confirmed.
	now := gme.GameTime(versions[i].CreatedAt)
	s.complete(now)
	t, errs := s.read(c.Lang, now)
	file, _, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	cards := m.openCards(r, c, snapshotOf(file), []diag.Subject{sub})
	if len(errs) > 0 || len(cards) == 0 {
		http.Redirect(w, r, openPath, http.StatusSeeOther)
		return
	}
	sub.Name = cards[0].Name
	v := openView{S: s, Subject: cards[0], Version: id, Calendar: "/missions/vortex/calendar"}
	v.Read, v.ReadEnd = s.readback(c.Lang, sub, t, now)
	v.Announce = s.announceText(c.Lang, sub, t, now)
	title := c.T("%s is open", sub.Name)
	if s.Model == modelClosed {
		title = c.T("%s is closed", sub.Name)
	}
	v.News, v.Push = announceLinks(title, v.Announce, t.over)
	v.CanUndo = canUndo(c, versions, id)
	again := s
	again.What, again.Edit, again.Ack = "", "", false
	v.Again = again.Link("")
	m.renderOpen(w, r, c, http.StatusOK, "open-done", v, "", c.T("Well done. Tell your players: a dungeon nobody hears about stays empty."), web.MoodHappy)
}
