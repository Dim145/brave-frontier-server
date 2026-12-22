package missions

// The page of the rules (/missions/rules): each rule as the sentence of what it does, its state
// and its problems from diag.RulesCheck; and the page that says what changes without a rule
// before removing it.

import (
	"cmp"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// ruleProblem is what is wrong with a rule, or good to know of it.
type ruleProblem struct {
	Title, Text string
	Reason      string // the forge's words, in English
	Minor       bool
}

// ruleCard is a rule on the page.
type ruleCard struct {
	Kind, ID, State string
	Src, Icon       string
	Text            template.HTML
	Now             string // "Open now, until…"
	Without         string // how its things would open without it
	Message         string
	Problems        []ruleProblem
	Turns           []ruleTurn
	Edit, Copy      string
	Remove          string
	Raw             string
	Targets         []target
	Needs           []target
}

// ruleTurn is an item of a rotation.
type ruleTurn struct {
	Label   string
	Targets []target
	Open    bool
}

type ruleTab struct {
	Label, Href string
	Count       int
	Current     bool
}

// ruleSection is the rules of a kind.
type ruleSection struct {
	Anchor, Icon, Title, Hint string
	Cards                     []ruleCard
}

type rulesView struct {
	Tabs     []tab
	Filters  []ruleTab
	CanWrite bool
	Enabled  bool
	Files    []overlay.FileState
	Problem  string
	At       instant
	LoadedAt int64
	LiveErr  string
	Total    int
	Sections []ruleSection
	Receipt  string
	Version  int64
	CanUndo  bool
}

type ruleFilter struct {
	Code   string
	Label  i18n.Msg
	States []string
}

// ruleTabs are the filters, by code (?tab=), and the states each shows.
var ruleTabs = []ruleFilter{
	{"", tr.N("All##rules"), nil},
	{"live", tr.N("Live now##rules"), []string{diag.RuleLive, diag.RuleEnding}},
	{"coming", tr.N("Coming##rules"), []string{diag.RuleScheduled}},
	{"ended", tr.N("Ended##rules"), []string{diag.RuleEnded}},
	{"problem", tr.N("With a problem##rules"), []string{diag.RuleFix}},
}

// reviewer returns the diagnostics that review the file of the module's overlay.
func (m *module) reviewer() *diag.Service {
	return diag.New(diag.Config{Catalog: m.catalog, Mission: m.liveNow, Overlay: func() *overlay.Service { return m.s }, Log: m.log})
}

// things writes the names of what a rule is on, three at most, in bold.
func things(lang string, subs []diag.Subject) string {
	if len(subs) == 0 {
		return tr.T(lang, "Nothing##rule")
	}
	var names []string
	for _, sub := range subs[:min(len(subs), 3)] {
		names = append(names, subjectName(sub))
	}
	if more := len(subs) - len(names); more > 0 {
		names = append(names, tr.Plural(lang, more, "%d other", "%d others", more))
	}
	return enumerate(lang, names)
}

// ruleSentence says what a window does, in HTML.
func ruleSentence(lang string, r overlay.ScheduleRule, on []diag.Subject, now time.Time) template.HTML {
	open, close := ruleDates(r)
	names, one := things(lang, on), len(on) == 1
	// Without the point of an abbreviated month. Hours that do not read are copied as the file has them.
	when := template.HTMLEscapeString(strings.TrimSuffix(fullHours(lang, r, now), "."))
	switch bare := len(r.Weekly)+len(r.Daily)+len(r.Monthly)+len(r.Yearly) == 0; {
	case bare && open != 0 && close == 0 && open > now.Unix():
		until := longInstant(lang, open, now)
		if one {
			return template.HTML(tr.T(lang, "%s is <strong>closed until %s</strong>, then open.", names, until))
		}
		return template.HTML(tr.T(lang, "%s are <strong>closed until %s</strong>, then open.", names, until))
	case close != 0 && close <= now.Unix():
		if one {
			return template.HTML(tr.T(lang, "%s was open %s.", names, when))
		}
		return template.HTML(tr.T(lang, "%s were open %s.", names, when))
	case one:
		return template.HTML(tr.T(lang, "%s is open <strong>%s</strong>.", names, when))
	default:
		return template.HTML(tr.T(lang, "%s are open <strong>%s</strong>.", names, when))
	}
}

// problemText turns a finding of diag.RulesCheck into the words of the page.
func (m *module) problemText(lang string, f diag.Finding) ruleProblem {
	x := f.Facts
	switch f.Code {
	case "rules.target_missing":
		var names []string
		for _, it := range x.Items {
			names = append(names, it.ID)
		}
		return ruleProblem{Title: tr.T(lang, "The server ignores this rule"),
			Text: tr.T(lang, "It names something the game does not have: %s. Take it out of the rule, or remove the rule.", strings.Join(names, ", ")), Reason: x.Message}
	case "rules.dropped":
		return ruleProblem{Title: tr.T(lang, "The server ignores this rule"), Text: tr.T(lang, "Its reason, as the server writes it:"), Reason: x.Message}
	case "rules.never_opens":
		p := ruleProblem{Title: tr.T(lang, "Nobody can ever enter during these hours")}
		switch {
		case x.Reason == "own_hours":
			p.Text = tr.T(lang, "The days and hours never fall between the dates. Change one or the other.")
		case x.Reason == diag.LevelDay:
			p.Text = tr.T(lang, "The Vortex opens %s on other days. Choose its days, or change them in the Vortex.", x.Name)
		case x.Reason == diag.LevelBattle:
			p.Text = tr.T(lang, "The server has no battle for %s: the game does not show it.", x.Name)
		case x.Reason == diag.LevelDungeons:
			p.Text = tr.T(lang, "None of the dungeons of %s is open at these hours. Open one first, or choose other hours.", x.Name)
		case x.Message != "":
			p.Text = tr.T(lang, "\"%s\", which holds it, is closed at these hours. Open it first, or choose other hours.", x.Message)
		default:
			p.Text = tr.T(lang, "Something else keeps it closed at these hours. Choose other hours.")
		}
		return p
	case "rules.contradiction":
		return ruleProblem{Title: tr.T(lang, "These hours have no effect"),
			Text: tr.T(lang, "Another rule, %s, keeps %s open all along, and one open rule is enough. Remove one of the two.", x.Items[0].ID, x.Name)}
	case "rules.closed_for_good":
		return ruleProblem{Minor: true, Title: tr.T(lang, "It stays closed"),
			Text: tr.T(lang, "The hours are over and nothing opens %s again. Remove this rule to open it.", x.Name)}
	}
	return ruleProblem{Title: tr.T(lang, "To check"), Reason: f.Text}
}

func rawRule(r any) string {
	b, _ := json.MarshalIndent(r, "", "  ")
	return string(b)
}

// fileRuleID returns the id of the rule i of a kind as the file has it: the review names a rule
// whose id is not valid by its place. False: the file has no such rule any more.
func fileRuleID(f *overlay.RulesFile, kind string, i int) (string, bool) {
	switch {
	case kind == diag.RuleWindow && i < len(f.Schedules):
		return f.Schedules[i].ID, true
	case kind == diag.RuleCondition && i < len(f.Unlocks):
		return f.Unlocks[i].ID, true
	case kind == diag.RuleSquad && i < len(f.Squads):
		return f.Squads[i].ID, true
	case kind == diag.RuleRotation && i < len(f.Rotations):
		return f.Rotations[i].ID, true
	}
	return "", false
}

func ruleRemoval(kind, id string) string {
	return "/missions/rules/remove?" + url.Values{"kind": {kind}, "id": {id}}.Encode()
}

// ruleCards returns a card per rule of the file, in the order of the review.
func (m *module) ruleCards(r *http.Request, c *webadmin.Ctx, f *overlay.RulesFile, review diag.RulesReview, at time.Time) []ruleCard {
	banners, now := m.banners(), m.serverNow()
	// How the first thing of each window opens by itself: its day, its key.
	bare := m.diagnose(snapshotOf(&overlay.RulesFile{Format: 1}))
	usual := map[string]string{}
	usually := func(sub diag.Subject, others []overlay.ScheduleRule) string {
		if len(others) > 0 {
			return m.usualText(c.Lang, others, diag.Opening{}, at)
		}
		key := sub.Kind + strconv.Itoa(int(sub.ID))
		if _, known := usual[key]; !known {
			usual[key] = ""
			if o, err := bare.OpeningExplain(r.Context(), sub, at, nil); err == nil {
				usual[key] = m.usualText(c.Lang, nil, o, at)
			}
		}
		return usual[key]
	}
	var cards []ruleCard
	index := map[string]int{}
	for _, x := range review.Rules {
		i := index[x.Kind]
		index[x.Kind]++
		id, ok := fileRuleID(f, x.Kind, i)
		if !ok { // written between the two readings
			break
		}
		card := ruleCard{Kind: x.Kind, ID: cmp.Or(id, x.ID), State: x.State, Icon: "swords"}
		if len(x.On) > 0 {
			card.Src, card.Icon = m.picture(x.On[0], banners), openKinds[x.On[0].Kind].icon
		}
		for _, f := range x.Findings {
			card.Problems = append(card.Problems, m.problemText(c.Lang, f))
		}
		if x.Kind != diag.RuleRotation && id != "" { // without an id: expert mode
			card.Edit = "/missions/rules/" + x.Kind + "?" + url.Values{"id": {id}}.Encode()
			card.Copy = "/missions/rules/" + x.Kind + "?" + url.Values{"copy": {id}}.Encode()
			card.Remove = ruleRemoval(x.Kind, id)
		}
		switch x.Kind {
		case diag.RuleWindow:
			s := f.Schedules[i]
			card.Text, card.Message, card.Raw = ruleSentence(c.Lang, s, x.On, at), s.Message, rawRule(s)
			card.Targets = m.allTargets(s.Missions, s.Dungeons, s.Areas, s.Gates)
			if x.State != diag.RuleFix || len(x.Findings) > 0 && x.Findings[0].Code == "rules.contradiction" {
				switch {
				case x.Open && x.Until != 0:
					card.Now = c.T("Its hours are open now, until %s.", longInstant(c.Lang, int64(x.Until), at))
				case x.Open:
					card.Now = c.T("Its hours are open now.")
				case x.Next != 0:
					card.Now = c.T("Its hours open next on %s.", longInstant(c.Lang, int64(x.Next), at))
				}
			}
			if len(x.On) == 1 {
				others := slices.DeleteFunc(windowsOf(f, x.On[0]), func(o overlay.ScheduleRule) bool { return o.ID == s.ID })
				if card.Without = usually(x.On[0], others); card.Without != "" {
					card.Without = c.T("Without it: %s.", card.Without)
				}
			}
			if st, ok := stateOf(f, s, now); ok && id != "" {
				card.Edit = st.Link("when")
				st.What, st.Edit, st.Others, st.After = "", "", "", ""
				card.Copy = st.Link("")
			}
		case diag.RuleCondition:
			u := f.Unlocks[i]
			var needs []string
			for _, id := range u.Needs {
				needs = append(needs, "<strong>"+template.HTMLEscapeString(m.catalog().MissionName(id))+"</strong>")
			}
			if u.NeedsMode == "any" {
				card.Text = template.HTML(c.T("To enter %s, a player must have finished one of these missions: %s.", things(c.Lang, x.On), strings.Join(needs, ", ")))
			} else {
				card.Text = template.HTML(c.T("To enter %s, a player must have finished %s.", things(c.Lang, x.On), enumerate(c.Lang, needs)))
			}
			card.Message, card.Raw = u.Message, rawRule(u)
			card.Targets, card.Needs = m.allTargets(u.Missions, u.Dungeons, u.Areas, u.Gates), m.targetsOf("mission", u.Needs)
			card.Without = c.T("Without it: open to every player, as far as the other rules let them in.")
		case diag.RuleSquad:
			s := f.Squads[i]
			limits := template.HTMLEscapeString(strings.Join(squadLimits(c.Lang, m.catalog(), s), " · "))
			if limits == "" {
				limits = c.T("no limit")
			}
			card.Text = template.HTML(c.T("In %s, the squad is limited: <strong>%s</strong>.", things(c.Lang, x.On), limits))
			card.Message, card.Raw, card.Targets = s.Message, rawRule(s), m.allTargets(s.Missions, s.Dungeons, s.Areas, nil)
		case diag.RuleRotation:
			ro := f.Rotations[i]
			card.Text = template.HTML(c.T("%s take turns: %s.", things(c.Lang, x.On), template.HTMLEscapeString(c.Text(rotationPeriod(ro)))))
			card.Message, card.Raw = ro.Message, rawRule(ro)
			card.Turns = m.turnsOf(f, ro, at.Unix())
		}
		cards = append(cards, card)
	}
	return cards
}

// turnsOf returns the items of a rotation, with those whose turn it is.
func (m *module) turnsOf(f *overlay.RulesFile, ro overlay.RuleRotation, at int64) []ruleTurn {
	snap := snapshotOf(f)
	var out []ruleTurn
	for j, item := range ro.Pool {
		t := ruleTurn{Label: item.Label, Targets: m.allTargets(item.Missions, item.Dungeons, item.Areas, item.Gates)}
		if snap != nil {
			entry := ro.ID + "#" + strconv.Itoa(j+1)
			if k := slices.IndexFunc(snap.Schedules, func(x forge.ScheduleRule) bool { return x.ID == entry }); k >= 0 {
				t.Open = forge.IsOpen(&snap.Schedules[k], at)
			}
		}
		out = append(out, t)
	}
	return out
}

func (m *module) rules(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	v := rulesView{Tabs: m.tabs("/missions/rules"), Enabled: m.s.Enabled(), At: m.instantOf(q.Get("at"))}
	v.CanWrite = c.Account.Can(adminauth.PermContentWrite) && v.Enabled
	v.Files = m.fileStates(r, overlay.PathRules)
	if st := forge.RulesStatusNow(); st.Engine {
		v.LoadedAt, v.LiveErr = st.LoadedAt, st.Error
	}
	at := gme.GameTime(v.At.At)
	var cards []ruleCard
	problems := 0
	if v.Enabled {
		f, _, err := m.s.Rules()
		if err != nil {
			v.Problem = c.Localize(err)
		} else {
			review, err := m.reviewer().RulesCheck(r.Context(), at)
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			if review.Rejected != "" {
				v.Problem = c.T("The server rejects this file and keeps the previous rules: %s", review.Rejected)
			}
			problems = review.Problems
			cards = m.ruleCards(r, c, f, review, at)
		}
	}
	v.Total = len(cards)
	code := q.Get("tab")
	if !slices.ContainsFunc(ruleTabs, func(t ruleFilter) bool { return t.Code == code }) {
		code = ""
	}
	var states []string
	for _, t := range ruleTabs {
		l := ruleTab{Label: c.Text(t.Label), Current: t.Code == code, Href: "/missions/rules?" + ruleQuery(t.Code, v.At)}
		for _, card := range cards {
			if t.States == nil || slices.Contains(t.States, card.State) {
				l.Count++
			}
		}
		v.Filters = append(v.Filters, l)
		if l.Current {
			states = t.States
		}
	}
	for _, s := range []struct {
		kind         string
		icon         string
		title, about i18n.Msg
	}{
		{diag.RuleWindow, "calendar-check", tr.N("Opening hours (%d)"), tr.N("A mission, a dungeon, an area or a gate opens at the hours of its rules: when several name it, one open is enough.")},
		{diag.RuleCondition, "lock", tr.N("Missions to finish first (%d)"), i18n.Msg{}},
		{diag.RuleSquad, "users", tr.N("Squad limits (%d)"), tr.N("Checked when a player starts the mission.")},
		{diag.RuleRotation, "refresh-cw", tr.N("Rotations (%d)"), tr.N("A few items of the list open at a time, in order. Rotations are written in expert mode.")},
	} {
		sec := ruleSection{Anchor: "title-" + s.kind + "s", Icon: s.icon}
		for _, card := range cards {
			if card.Kind == s.kind && (states == nil || slices.Contains(states, card.State)) {
				sec.Cards = append(sec.Cards, card)
			}
		}
		if len(sec.Cards) > 0 {
			sec.Title = c.Text(with(s.title, len(sec.Cards)))
			if !s.about.IsZero() {
				sec.Hint = c.Text(s.about)
			}
			v.Sections = append(v.Sections, sec)
		}
	}

	p := m.page(r, c, c.T("Opening rules"), web.Crumb{Label: c.T("Opening rules")})
	p.Lead = c.T("What opens and closes at its own hours, who may enter and with which squad. Without a rule, everything the game offers stays open.")
	if id, _ := strconv.ParseInt(q.Get("version"), 10, 64); id > 0 && p.Notice != "" {
		if versions, err := m.s.Versions(r.Context(), overlay.PathRules, 2); err == nil && len(versions) > 0 && versions[0].ID == id {
			v.Receipt, v.Version, v.CanUndo, p.Notice = p.Notice, id, canUndo(c, versions, id), ""
		}
	}
	switch {
	case problems > 0:
		webadmin.Guide(p, tr.Plural(c.Lang, problems, "%d rule does not do what it says. The \"With a problem\" tab tells you how to fix it.", "%d rules do not do what they say. The \"With a problem\" tab tells you how to fix them.", problems), web.MoodWorried)
	case v.Total == 0:
		webadmin.Guide(p, c.T("No rule yet: everything is open. Open something at chosen hours, I guide you."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("Each line says what a rule does. \"Edit\" takes you back to its hours, already filled in."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "rules", p)
}

func ruleQuery(tab string, at instant) string {
	q := url.Values{}
	if tab != "" {
		q.Set("tab", tab)
	}
	if at.Simulated {
		q.Set("at", at.Value)
	}
	return q.Encode()
}

// toRules goes back to the rules after a write, with its receipt.
func (m *module) toRules(w http.ResponseWriter, r *http.Request, code string, results []overlay.WriteResult) {
	to := "/missions/rules?done=" + code
	if len(results) > 0 {
		to += "&version=" + strconv.FormatInt(results[0].Version, 10)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---- Removing a rule ---------------------------------------------------------------------

// without returns the file without the rule id of a kind, and whether it was there.
func without(f *overlay.RulesFile, kind, id string) (*overlay.RulesFile, bool) {
	next := cloneRules(f)
	switch kind {
	case diag.RuleWindow:
		next.Schedules = slices.DeleteFunc(next.Schedules, func(x overlay.ScheduleRule) bool { return x.ID == id })
	case diag.RuleCondition:
		next.Unlocks = slices.DeleteFunc(next.Unlocks, func(x overlay.UnlockRule) bool { return x.ID == id })
	case diag.RuleSquad:
		next.Squads = slices.DeleteFunc(next.Squads, func(x overlay.SquadRule) bool { return x.ID == id })
	}
	return next, len(next.Schedules)+len(next.Unlocks)+len(next.Squads) < len(f.Schedules)+len(f.Unlocks)+len(f.Squads)
}

// removalLine is a thing of the rule, now and without it.
type removalLine struct {
	Card  openCard // now
	Open  bool     // without the rule
	Usual string
	Why   string
}

type removalView struct {
	Rule  ruleCard
	Base  string
	Lines []removalLine
	More  int
	Edit  string
}

// confirmRemove says what changes without a rule, before its removal.
func (m *module) confirmRemove(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	kind, id := r.URL.Query().Get("kind"), r.URL.Query().Get("id")
	file, sha, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	next, found := without(file, kind, id)
	now := m.serverNow()
	review, err := m.reviewer().RulesCheck(r.Context(), now)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := removalView{Base: sha}
	var on []diag.Subject
	for i, card := range m.ruleCards(r, c, file, review, now) { // in the order of the review
		if card.Kind == kind && card.ID == id {
			v.Rule, on = card, review.Rules[i].On
		}
	}
	if !found || v.Rule.ID == "" {
		m.notFound(w, r, c, c.T("This rule is not in rules.json."))
		return
	}
	if kind == diag.RuleWindow {
		shown := on[:min(len(on), 6)]
		v.More = len(on) - len(shown)
		after := m.diagnose(snapshotOf(next))
		for _, card := range m.openCards(r, c, snapshotOf(file), shown) {
			sub, _ := openState{What: card.Key}.subject()
			o, err := after.OpeningExplain(r.Context(), sub, now, nil)
			if err != nil {
				continue
			}
			v.Lines = append(v.Lines, removalLine{Card: card, Open: o.Open, Why: m.whyText(c.Lang, o, now), Usual: m.usualText(c.Lang, windowsOf(next, sub), o, now)})
		}
	}
	title := c.T("Remove this rule?")
	p := m.page(r, c, title, web.Crumb{Label: c.T("Opening rules"), Href: "/missions/rules"}, web.Crumb{Label: title})
	p.Lead = c.T("Read what players will find once it is gone, then confirm.")
	webadmin.NoGuide(p)
	p.Data = v
	m.render(w, r, http.StatusOK, "rule-remove", p)
}

func (m *module) removeRule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	kind, id := r.PostFormValue("kind"), r.PostFormValue("id")
	if _, ok := ruleKinds[kind]; !ok {
		m.notFound(w, r, c, c.T("This kind of rule does not exist."))
		return
	}
	file, _, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	next, _ := without(file, kind, id)
	change, err := m.s.RulesChange(next, r.PostFormValue("base"))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	results, _, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("rules: removal of \"%s\"", id)), []overlay.Change{change})
	if err != nil {
		if msg := writeError(c, err); msg != "" {
			m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs("/missions/rules"), Icon: "git-compare",
				Title: c.T("Rule not removed"), Text: msg, Href: "/missions/rules", Link: c.T("Back to the rules")})
			return
		}
		m.fail(w, r, c, err)
		return
	}
	m.toRules(w, r, "removed", results)
}
