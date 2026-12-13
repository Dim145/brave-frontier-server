package missions

// The editor of server/rules.json: the list of rules with their state at an instant (now or
// a simulated date), and the form of a window, a condition or a squad rule. The proposed
// file is validated by the forge before any write: a rejected file, or a rule the server
// would drop, is not written, and the forge's message is shown as is.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// ruleKind is a rule kind: its list in rules.json and its texts (New: title of a new rule;
// Named, Summary: with the rule id).
type ruleKind struct {
	List                       string
	Label, New, Named, Summary i18n.Msg
}

// Rule kinds (URL segment) and their list in rules.json.
var ruleKinds = map[string]ruleKind{
	"window": {"schedules", tr.N("Window"), tr.N("New window"), tr.N("Window \"%s\""), tr.N("rules: the window \"%s\"")},
	"condition": {"unlocks", tr.N("Condition"), tr.N("New condition"), tr.N("Condition \"%s\""),
		tr.N("rules: the condition \"%s\"")},
	"squad": {"squads", tr.N("Squad rule"), tr.N("New squad rule"), tr.N("Squad rule \"%s\""),
		tr.N("rules: the squad rule \"%s\"")},
}

// labeled is a code and its label (select options).
type labeled struct {
	Code  string
	Label i18n.Msg
}

var weekdays = []labeled{{"mon", tr.N("Monday")}, {"tue", tr.N("Tuesday")}, {"wed", tr.N("Wednesday")}, {"thu", tr.N("Thursday")},
	{"fri", tr.N("Friday")}, {"sat", tr.N("Saturday")}, {"sun", tr.N("Sunday")}}

var elementNames = []i18n.Msg{{}, tr.N("Fire"), tr.N("Water"), tr.N("Earth"), tr.N("Thunder"), tr.N("Light"), tr.N("Dark")}

var helperLabels = []labeled{{"any", tr.N("any helper")}, {"none", tr.N("no helper")},
	{"own_units", tr.N("a unit of the player only")}, {"friends_only", tr.N("a helper from the friend list only")}}

// target is a named target (mission, dungeon, area, gate, unit).
type target struct {
	Kind string // mission, donjon, zone, portail, unité (codes)
	// Label is the kind, shown.
	Label i18n.Msg
	ID    int32
	Name  string
	Href  string
}

// targetLabels are the labels of the target kinds.
var targetLabels = map[string]i18n.Msg{"mission": tr.N("mission##kind"), "dungeon": tr.N("dungeon"), "zone": tr.N("area"),
	"gate": tr.N("gate"), "unit": tr.N("unit")}

func (m *module) targetsOf(kind string, ids []int32) []target {
	cat := m.catalog()
	out := make([]target, 0, len(ids))
	for _, id := range ids {
		t := target{Kind: kind, Label: targetLabels[kind], ID: id}
		n := strconv.Itoa(int(id))
		switch kind {
		case "mission":
			t.Name = cat.MissionName(id)
			if _, ok := cat.Mission(id); ok { // otherwise its page answers 404
				t.Href = "/missions/" + n
			}
		case "dungeon":
			t.Name = cat.DungeonName(id)
			if d, ok := cat.Dungeon(id); ok {
				if _, ok := cat.Area(d.Area); ok { // otherwise the missions tree cannot show it
					t.Href = "/missions?zone=" + strconv.Itoa(int(d.Area)) + "&dungeon=" + n + "#d" + n
				}
			}
		case "zone":
			t.Name = "#" + n
			if a, ok := cat.Area(id); ok {
				t.Name, t.Href = a.Name, "/missions?zone="+n
			}
		case "gate":
			t.Name, t.Href = cat.GateTitle(id), "/gates/"+n
		case "unit":
			t.Name = cat.UnitName(id)
		}
		out = append(out, t)
	}
	return out
}

func (m *module) allTargets(missions, dungeons, areas, gates []int32) []target {
	out := m.targetsOf("mission", missions)
	out = append(out, m.targetsOf("dungeon", dungeons)...)
	out = append(out, m.targetsOf("zone", areas)...)
	return append(out, m.targetsOf("gate", gates)...)
}

// dayName turns "sat 08:00" into "Saturday 08:00", in the language lang.
func dayName(lang, s string) string {
	for _, d := range weekdays {
		if len(s) > 3 && strings.EqualFold(s[:3], d.Code) {
			return d.Label.In(lang) + s[3:]
		}
	}
	return s
}

// ---- List ----------------------------------------------------------------------------------

type windowLine struct {
	ID      string
	Targets []target
	Open    string
	Close   string
	Weekly  []string
	// Calendar spans, server time (extension X33).
	Calendar []i18n.Msg
	Message  string
	Dropped  string
	Known    bool
	State    catalog.WindowState
}

// rotationLine is a rotation of rules.json in the list (extension X34).
type rotationLine struct {
	ID      string
	Period  i18n.Msg
	Items   []rotationItemLine
	Message string
	Dropped string
	Known   bool
}

type rotationItemLine struct {
	Label   string
	Targets []target
	Open    bool
}

type unlockLine struct {
	ID      string
	Targets []target
	Needs   []target
	All     bool
	Message string
	Dropped string
}

type squadLine struct {
	ID      string
	Targets []target
	Limits  []string
	Message string
	Dropped string
}

type rulesView struct {
	Tabs      []tab
	CanWrite  bool
	Enabled   bool
	Files     []overlay.FileState
	Problem   string
	Base      string
	At        instant
	LoadedAt  int64
	LiveErr   string
	Windows   []windowLine
	Unlocks   []unlockLine
	Squads    []squadLine
	Rotations []rotationLine
}

// verdictOf returns the forge's verdict on the file, and the reason for each dropped rule.
func verdictOf(data []byte) (forge.RulesParse, map[string]string) {
	parsed := forge.ValidateRules(data)
	dropped := map[string]string{}
	for _, e := range parsed.RuleErrors {
		if _, seen := dropped[e.Rule]; !seen {
			dropped[e.Rule] = e.Message
		}
	}
	return parsed, dropped
}

func squadLimits(lang string, cat *catalog.Snapshot, r overlay.SquadRule) []string {
	var out []string
	if len(r.Elements) > 0 {
		out = append(out, tr.T(lang, "elements: %s", elementList(lang, r.Elements)))
	}
	if r.OneElement {
		out = append(out, tr.T(lang, "a single element in the squad"))
	}
	if r.MaxCost != nil {
		out = append(out, tr.T(lang, "cost ≤ %d", *r.MaxCost))
	}
	if r.MaxUnits != nil {
		out = append(out, tr.T(lang, "%d unit(s) at most", *r.MaxUnits))
	}
	names := func(ids []int32) string {
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, cat.UnitName(id))
		}
		return strings.Join(parts, ", ")
	}
	if len(r.BannedUnits) > 0 {
		out = append(out, tr.T(lang, "banned: %s", names(r.BannedUnits)))
	}
	if len(r.RequiredUnits) > 0 {
		out = append(out, tr.T(lang, "required: %s", names(r.RequiredUnits)))
	}
	for _, h := range helperLabels {
		if h.Code == r.Helper && h.Code != "any" {
			out = append(out, tr.T(lang, "helper: %s", h.Label.In(lang)))
		}
	}
	if len(r.HelperElements) > 0 {
		out = append(out, tr.T(lang, "helper elements: %s", elementList(lang, r.HelperElements)))
	}
	return out
}

func elementList(lang string, ids []int32) string {
	parts := make([]string, 0, len(ids))
	for _, e := range ids {
		if e >= 1 && int(e) < len(elementNames) {
			parts = append(parts, elementNames[e].In(lang))
		} else {
			parts = append(parts, strconv.Itoa(int(e)))
		}
	}
	return strings.Join(parts, ", ")
}

func (m *module) rules(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v := rulesView{Tabs: m.tabs("/missions/rules"), Enabled: m.s.Enabled(), At: m.instantOf(r.URL.Query().Get("at"))}
	v.CanWrite = c.Account.Can(adminauth.PermContentWrite) && v.Enabled
	v.Files = m.fileStates(r, overlay.PathRules)
	f, sha, err := m.s.Rules()
	if err != nil {
		v.Problem, f = c.Localize(err), &overlay.RulesFile{}
	}
	v.Base = sha
	if st := forge.RulesStatusNow(); st.Engine {
		v.LoadedAt, v.LiveErr = st.LoadedAt, st.Error
	}
	var parsed forge.RulesParse
	dropped := map[string]string{}
	if data, present, _ := m.s.ReadFile(overlay.PathRules); present {
		parsed, dropped = verdictOf(data)
		if parsed.Snapshot == nil && v.Problem == "" {
			v.Problem = c.T("The server rejects this file and keeps the previous rules: %s", parsed.Error)
		}
	}
	cat := m.catalog()
	taken := map[string]bool{}
	// why returns "" if the forge takes the rule (the first with this id), otherwise its reason.
	why := func(id, list string, i int, accepted bool) string {
		if accepted && !taken[id] {
			taken[id] = true
			return ""
		}
		if parsed.Snapshot == nil {
			return ""
		}
		if reason := dropped[overlay.RuleLabel(id, list, i)]; reason != "" {
			return reason
		}
		return "The server dropped this rule."
	}
	for i, s := range f.Schedules {
		line := windowLine{ID: s.ID, Targets: m.allTargets(s.Missions, s.Dungeons, s.Areas, s.Gates), Message: s.Message}
		if s.Open != nil {
			line.Open = *s.Open
		}
		if s.Close != nil {
			line.Close = *s.Close
		}
		for _, sp := range s.Weekly {
			line.Weekly = append(line.Weekly, dayName(c.Lang, sp.From)+" → "+dayName(c.Lang, sp.To))
		}
		line.Calendar = calendarLines(s)
		var rule *forge.ScheduleRule
		if parsed.Snapshot != nil {
			if j := slices.IndexFunc(parsed.Snapshot.Schedules, func(x forge.ScheduleRule) bool { return x.ID == s.ID }); j >= 0 {
				rule = &parsed.Snapshot.Schedules[j]
			}
		}
		line.Dropped = why(s.ID, "schedules", i, rule != nil)
		if rule != nil && line.Dropped == "" {
			line.Known, line.State = true, catalog.WindowAt(rule, v.At.At)
		}
		v.Windows = append(v.Windows, line)
	}
	for i, u := range f.Unlocks {
		ok := parsed.Snapshot != nil && slices.ContainsFunc(parsed.Snapshot.Unlocks, func(x forge.UnlockRule) bool { return x.ID == u.ID })
		v.Unlocks = append(v.Unlocks, unlockLine{ID: u.ID, Targets: m.allTargets(u.Missions, u.Dungeons, u.Areas, u.Gates),
			Needs: m.targetsOf("mission", u.Needs), All: u.NeedsMode != "any", Message: u.Message, Dropped: why(u.ID, "unlocks", i, ok)})
	}
	for i, s := range f.Squads {
		ok := parsed.Snapshot != nil && slices.ContainsFunc(parsed.Snapshot.Squads, func(x forge.SquadRule) bool { return x.ID == s.ID })
		v.Squads = append(v.Squads, squadLine{ID: s.ID, Targets: m.allTargets(s.Missions, s.Dungeons, s.Areas, nil),
			Limits: squadLimits(c.Lang, cat, s), Message: s.Message, Dropped: why(s.ID, "squads", i, ok)})
	}
	for i, ro := range f.Rotations {
		var known *forge.RotationRule
		if parsed.Snapshot != nil {
			known = parsed.Snapshot.RotationOf(ro.ID)
		}
		line := rotationLine{ID: ro.ID, Period: rotationPeriod(ro), Message: ro.Message, Dropped: why(ro.ID, "rotations", i, known != nil)}
		line.Known = known != nil && line.Dropped == ""
		for j, item := range ro.Pool {
			it := rotationItemLine{Label: item.Label, Targets: m.allTargets(item.Missions, item.Dungeons, item.Areas, item.Gates)}
			if line.Known {
				entry := ro.ID + "#" + strconv.Itoa(j+1)
				if k := slices.IndexFunc(parsed.Snapshot.Schedules, func(x forge.ScheduleRule) bool { return x.ID == entry }); k >= 0 {
					it.Open = forge.IsOpen(&parsed.Snapshot.Schedules[k], v.At.At)
				}
			}
			line.Items = append(line.Items, it)
		}
		v.Rotations = append(v.Rotations, line)
	}
	p := m.page(r, c, c.T("Rules"), web.Crumb{Label: c.T("Rules")})
	p.Data = v
	m.render(w, r, http.StatusOK, "rules", p)
}

// ---- Form ----------------------------------------------------------------------------------

type slotForm struct{ FromDay, FromTime, ToDay, ToTime string }

// pairForm is a calendar span as typed (extension X33): "HH:MM", day numbers or "MM-DD HH:MM".
type pairForm struct{ From, To string }

// nthForm is a monthly span by weekday as typed: nth ("1" to "5", "-1"), weekday code, days.
type nthForm struct{ Nth, Day, Days string }

type elemOpt struct {
	N     int
	Label i18n.Msg
	On    bool
}

// ruleForm is a rule as the form carries it (typed texts).
type ruleForm struct {
	Kind                             string
	New                              bool
	Origin                           string
	ID                               string
	Missions, Dungeons, Areas, Gates string
	Open, Close                      string
	Slots                            []slotForm
	Daily, MonthDays, Yearly         []pairForm
	MonthNth                         []nthForm
	Message                          string
	Needs, Mode                      string
	Elements, HelperElements         []int32
	OneElement                       bool
	MaxCost, MaxUnits                string
	Banned, Required, Helper         string
}

type windowPreview struct {
	State   catalog.WindowState
	Periods []catalog.Interval
}

type ruleView struct {
	Tabs      []tab
	Title     string
	CanWrite  bool
	Label     string
	F         ruleForm
	Base      string
	At        instant
	Errors    []fieldErr
	Report    *overlay.Report
	Targets   []target
	NeedNames []target
	Banned    []target
	Required  []target
	Preview   *windowPreview
	Days      []labeled
	Nths      []labeled
	Zone      string
	Helpers   []labeled
	Elements  []elemOpt
	HelperEl  []elemOpt
	Files     []overlay.FileState
}

// ErrFor returns the error of the field field ("": none).
func (v ruleView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

func joinIDs(ids []int32) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(int(id)))
	}
	return strings.Join(parts, ", ")
}

// splitIDs parses a typed list of ids (commas, spaces, semicolons, line ends).
func splitIDs(s string) ([]int32, bool) {
	var out []int32
	ok := true
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		n, good := parseInt32(part)
		if !good {
			ok = false
			continue
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, ok
}

// inputOf turns "2026-10-27 08:00:00" into a datetime-local field value (seconds kept if
// they are not zero); an unreadable date stays as is.
func inputOf(s *string) string {
	if s == nil {
		return ""
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", *s, time.UTC)
	if err != nil {
		return *s
	}
	if t.Second() != 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format(inputTime)
}

// ruleTime turns a date input into "YYYY-MM-DD HH:MM:SS"; an unreadable input passes as is,
// so that the forge rejects it with its message.
func ruleTime(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if t, ok := parseInstant(s, time.UTC); ok {
		s = t.Format("2006-01-02 15:04:05")
	}
	return &s
}

func splitSlot(s string) (day, clock string) {
	if len(s) >= 4 && s[3] == ' ' {
		return strings.ToLower(s[:3]), s[4:]
	}
	return "mon", s
}

func formOfSchedule(r overlay.ScheduleRule) ruleForm {
	f := ruleForm{Kind: "window", Origin: r.ID, ID: r.ID, Missions: joinIDs(r.Missions), Dungeons: joinIDs(r.Dungeons),
		Areas: joinIDs(r.Areas), Gates: joinIDs(r.Gates), Open: inputOf(r.Open), Close: inputOf(r.Close), Message: r.Message}
	for _, sp := range r.Weekly {
		var s slotForm
		s.FromDay, s.FromTime = splitSlot(sp.From)
		s.ToDay, s.ToTime = splitSlot(sp.To)
		f.Slots = append(f.Slots, s)
	}
	for _, sp := range r.Daily {
		f.Daily = append(f.Daily, pairForm{sp.From, sp.To})
	}
	for _, sp := range r.Yearly {
		f.Yearly = append(f.Yearly, pairForm{sp.From, sp.To})
	}
	num := func(p *int32) string {
		if p == nil {
			return ""
		}
		return strconv.Itoa(int(*p))
	}
	for _, sp := range r.Monthly {
		if sp.Nth != nil || sp.Weekday != "" {
			f.MonthNth = append(f.MonthNth, nthForm{num(sp.Nth), strings.ToLower(sp.Weekday), num(sp.Days)})
		} else {
			f.MonthDays = append(f.MonthDays, pairForm{num(sp.From), num(sp.To)})
		}
	}
	return f
}

// calendarLines describes the calendar spans of a window for the list.
func calendarLines(s overlay.ScheduleRule) []i18n.Msg {
	var out []i18n.Msg
	for _, sp := range s.Daily {
		out = append(out, tr.M("every day, %s → %s", sp.From, sp.To))
	}
	for _, sp := range s.Monthly {
		switch {
		case sp.Nth != nil:
			days := int32(1)
			if sp.Days != nil {
				days = *sp.Days
			}
			out = append(out, tr.M("every month, %s %s, %d day(s)", nthLabel(*sp.Nth), weekdayLabel(sp.Weekday), days))
		case sp.From != nil && sp.To != nil:
			out = append(out, tr.M("every month, days %d → %d", *sp.From, *sp.To))
		}
	}
	for _, sp := range s.Yearly {
		out = append(out, tr.M("every year, %s → %s", sp.From, sp.To))
	}
	return out
}

// rotationPeriod describes the period of a rotation: "every 2 weeks from 2026-12-14 00:00,
// 2 at a time".
func rotationPeriod(ro overlay.RuleRotation) i18n.Msg {
	slots := int32(1)
	if ro.Slots != nil {
		slots = *ro.Slots
	}
	n, unit := 0, byte(0)
	if len(ro.Every) >= 2 {
		n, _ = strconv.Atoi(ro.Every[:len(ro.Every)-1])
		unit = ro.Every[len(ro.Every)-1]
	}
	var every i18n.Msg
	switch unit {
	case 'd':
		every = tr.M("every %d day(s)", n)
	case 'w':
		every = tr.M("every %d week(s)", n)
	case 'm':
		every = tr.M("every %d month(s)", n)
	default:
		return tr.M("period %s", ro.Every)
	}
	return tr.M("%s from %s (server time), %d at a time", every, ro.Anchor, slots)
}

// nths are the choices of a monthly span by weekday.
var nths = []labeled{{"1", tr.N("1st")}, {"2", tr.N("2nd")}, {"3", tr.N("3rd")}, {"4", tr.N("4th")}, {"5", tr.N("5th")}, {"-1", tr.N("last")}}

func nthLabel(n int32) i18n.Msg {
	for _, l := range nths {
		if l.Code == strconv.Itoa(int(n)) {
			return l.Label
		}
	}
	return i18n.Msg{}
}

func weekdayLabel(code string) i18n.Msg {
	for _, d := range weekdays {
		if strings.EqualFold(d.Code, code) {
			return d.Label
		}
	}
	return i18n.Msg{}
}

func formOfUnlock(r overlay.UnlockRule) ruleForm {
	return ruleForm{Kind: "condition", Origin: r.ID, ID: r.ID, Missions: joinIDs(r.Missions), Dungeons: joinIDs(r.Dungeons),
		Areas: joinIDs(r.Areas), Gates: joinIDs(r.Gates), Needs: joinIDs(r.Needs), Mode: r.NeedsMode, Message: r.Message}
}

func formOfSquad(r overlay.SquadRule) ruleForm {
	f := ruleForm{Kind: "squad", Origin: r.ID, ID: r.ID, Missions: joinIDs(r.Missions), Dungeons: joinIDs(r.Dungeons),
		Areas: joinIDs(r.Areas), Elements: r.Elements, HelperElements: r.HelperElements, OneElement: r.OneElement,
		Banned: joinIDs(r.BannedUnits), Required: joinIDs(r.RequiredUnits), Helper: r.Helper, Message: r.Message}
	if r.MaxCost != nil {
		f.MaxCost = strconv.Itoa(int(*r.MaxCost))
	}
	if r.MaxUnits != nil {
		f.MaxUnits = strconv.Itoa(int(*r.MaxUnits))
	}
	return f
}

// picked returns the typed list, plus the entity chosen by the picker (hidden field), or the
// id typed in its field.
func picked(r *http.Request, list, add string) string {
	text := strings.TrimSpace(r.PostFormValue(list))
	extra := strings.TrimSpace(r.PostFormValue(add + "_chosen"))
	if extra == "" {
		extra = strings.TrimSpace(r.PostFormValue(add + "_add"))
	}
	if _, ok := parseInt32(extra); ok {
		if text != "" {
			text += ", "
		}
		text += extra
	}
	return text
}

func readForm(r *http.Request, kind string) ruleForm {
	v := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	f := ruleForm{Kind: kind, Origin: v("origin"), New: v("origin") == "", ID: v("id"),
		Missions: picked(r, "missions", "mission"), Dungeons: picked(r, "dungeons", "dungeon"), Areas: picked(r, "zones", "zone"),
		Gates: picked(r, "gates", "gate"), Open: v("open"), Close: v("close"),
		Message: strings.ReplaceAll(r.PostFormValue("message"), "\r\n", "\n"),
		Needs:   picked(r, "required", "require"), Mode: v("mode"), OneElement: v("one_element") != "",
		MaxCost: v("cost_max"), MaxUnits: v("units_max"), Banned: picked(r, "banned", "ban"),
		Required: picked(r, "required", "require"), Helper: v("help")}
	for _, e := range r.PostForm["elements"] {
		if n, ok := parseInt32(e); ok {
			f.Elements = append(f.Elements, n)
		}
	}
	for _, e := range r.PostForm["element_help"] {
		if n, ok := parseInt32(e); ok {
			f.HelperElements = append(f.HelperElements, n)
		}
	}
	fd, ft, td, tt := r.PostForm["day_from"], r.PostForm["time_from"], r.PostForm["day_to"], r.PostForm["time_to"]
	for i := range fd {
		if i >= len(ft) || i >= len(td) || i >= len(tt) {
			break
		}
		if strings.TrimSpace(ft[i]) == "" && strings.TrimSpace(tt[i]) == "" {
			continue // empty line: no slot
		}
		f.Slots = append(f.Slots, slotForm{fd[i], strings.TrimSpace(ft[i]), td[i], strings.TrimSpace(tt[i])})
	}
	pairs := func(from, to string) []pairForm {
		var out []pairForm
		a, b := r.PostForm[from], r.PostForm[to]
		for i := range a {
			if i >= len(b) {
				break
			}
			p := pairForm{strings.TrimSpace(a[i]), strings.TrimSpace(b[i])}
			if p.From != "" || p.To != "" {
				out = append(out, p)
			}
		}
		return out
	}
	f.Daily, f.MonthDays, f.Yearly = pairs("daily_from", "daily_to"), pairs("mday_from", "mday_to"), pairs("yearly_from", "yearly_to")
	nn, nd, nl := r.PostForm["mnth_nth"], r.PostForm["mnth_day"], r.PostForm["mnth_days"]
	for i := range nn {
		if i >= len(nd) || i >= len(nl) || strings.TrimSpace(nn[i]) == "" {
			continue // "—": no span
		}
		f.MonthNth = append(f.MonthNth, nthForm{strings.TrimSpace(nn[i]), nd[i], strings.TrimSpace(nl[i])})
	}
	return f
}

// apply sets the form's rule in the file (replaced in place, or appended at the end).
// Returns its name in the forge's report and the input errors (in the language of c).
func (f ruleForm) apply(c *webadmin.Ctx, file *overlay.RulesFile) (label string, errs []fieldErr) {
	ids := func(text, field, what string) []int32 {
		out, ok := splitIDs(text)
		if !ok {
			errs = append(errs, fieldErr{Field: field, Msg: c.T("%s: numeric ids, separated by commas.", what)})
		}
		return out
	}
	missions, dungeons := ids(f.Missions, "rule-missions", c.T("Missions")), ids(f.Dungeons, "rule-dungeons", c.T("Dungeons"))
	areas, gates := ids(f.Areas, "rule-zones", c.T("Areas")), ids(f.Gates, "rule-gates", c.T("Gates"))
	list := ruleKinds[f.Kind].List
	index := -1
	switch f.Kind {
	case "window":
		rule := overlay.ScheduleRule{ID: f.ID, Missions: missions, Dungeons: dungeons, Areas: areas, Gates: gates,
			Open: ruleTime(f.Open), Close: ruleTime(f.Close), Message: f.Message}
		for _, s := range f.Slots {
			rule.Weekly = append(rule.Weekly, overlay.RuleWeekly{From: s.FromDay + " " + s.FromTime, To: s.ToDay + " " + s.ToTime})
		}
		for _, s := range f.Daily {
			rule.Daily = append(rule.Daily, overlay.RuleWeekly{From: s.From, To: s.To})
		}
		for _, s := range f.Yearly {
			rule.Yearly = append(rule.Yearly, overlay.RuleWeekly{From: s.From, To: s.To})
		}
		number := func(text, field, what string) *int32 {
			if text == "" {
				return nil
			}
			n, ok := parseInt32(text)
			if !ok {
				errs = append(errs, fieldErr{Field: field, Msg: c.T("%s: a whole number.", what)})
				return nil
			}
			return &n
		}
		for _, s := range f.MonthDays {
			rule.Monthly = append(rule.Monthly, overlay.RuleMonthly{
				From: number(s.From, "rule-monthly", c.T("Days of the month")), To: number(s.To, "rule-monthly", c.T("Days of the month"))})
		}
		for _, s := range f.MonthNth {
			rule.Monthly = append(rule.Monthly, overlay.RuleMonthly{Nth: number(s.Nth, "rule-monthly-nth", c.T("Weekday of the month")),
				Weekday: s.Day, Days: number(s.Days, "rule-monthly-nth", c.T("Number of days"))})
		}
		if !f.New {
			index = slices.IndexFunc(file.Schedules, func(x overlay.ScheduleRule) bool { return x.ID == f.Origin })
		}
		if index < 0 {
			file.Schedules, index = append(file.Schedules, rule), len(file.Schedules)
		} else {
			file.Schedules[index] = rule
		}
	case "condition":
		rule := overlay.UnlockRule{ID: f.ID, Missions: missions, Dungeons: dungeons, Areas: areas, Gates: gates,
			Needs: ids(f.Needs, "rule-required", c.T("Required missions")), NeedsMode: f.Mode, Message: f.Message}
		if rule.Needs == nil {
			rule.Needs = []int32{}
		}
		if !f.New {
			index = slices.IndexFunc(file.Unlocks, func(x overlay.UnlockRule) bool { return x.ID == f.Origin })
		}
		if index < 0 {
			file.Unlocks, index = append(file.Unlocks, rule), len(file.Unlocks)
		} else {
			file.Unlocks[index] = rule
		}
	case "squad":
		rule := overlay.SquadRule{ID: f.ID, Missions: missions, Dungeons: dungeons, Areas: areas, Elements: f.Elements,
			OneElement: f.OneElement, BannedUnits: ids(f.Banned, "rule-banned", c.T("Banned units")),
			RequiredUnits: ids(f.Required, "rule-mandatory", c.T("Required units")), Helper: f.Helper,
			HelperElements: f.HelperElements, Message: f.Message}
		for _, n := range []struct {
			text, field, what string
			slot              **int32
		}{{f.MaxCost, "rule-cost", c.T("Maximum cost"), &rule.MaxCost}, {f.MaxUnits, "rule-units", c.T("Number of units"), &rule.MaxUnits}} {
			if n.text == "" {
				continue
			}
			v, ok := parseInt32(n.text)
			if !ok {
				errs = append(errs, fieldErr{Field: n.field, Msg: c.T("%s: a whole number.", n.what)})
				continue
			}
			*n.slot = &v
		}
		if !f.New {
			index = slices.IndexFunc(file.Squads, func(x overlay.SquadRule) bool { return x.ID == f.Origin })
		}
		if index < 0 {
			file.Squads, index = append(file.Squads, rule), len(file.Squads)
		} else {
			file.Squads[index] = rule
		}
	}
	return overlay.RuleLabel(f.ID, list, index), errs
}

func cloneRules(f *overlay.RulesFile) *overlay.RulesFile {
	return &overlay.RulesFile{Format: 1, Squads: slices.Clone(f.Squads), Unlocks: slices.Clone(f.Unlocks), Schedules: slices.Clone(f.Schedules),
		Rotations: slices.Clone(f.Rotations)}
}

func elemOpts(on []int32) []elemOpt {
	out := make([]elemOpt, 0, 6)
	for n := 1; n <= 6; n++ {
		out = append(out, elemOpt{N: n, Label: elementNames[n], On: slices.Contains(on, int32(n))})
	}
	return out
}

// ruleView returns the form page; content is the file the window preview is drawn from (the
// current one, or the proposed one).
func (m *module) ruleView(r *http.Request, c *webadmin.Ctx, f ruleForm, base string, content []byte, at instant) ruleView {
	v := ruleView{Tabs: m.tabs("/missions/rules"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(),
		Label: c.Text(ruleKinds[f.Kind].Label), F: f, Base: base, At: at, Days: weekdays, Helpers: helperLabels,
		Elements: elemOpts(f.Elements), HelperEl: elemOpts(f.HelperElements), Files: m.fileStates(r, overlay.PathRules)}
	if v.F.Mode == "" {
		v.F.Mode = "all"
	}
	if v.F.Helper == "" {
		v.F.Helper = "any"
	}
	// Two more empty lines, to add slots without a script.
	v.F.Slots = append(slices.Clone(f.Slots), slotForm{FromDay: "mon", ToDay: "mon"}, slotForm{FromDay: "mon", ToDay: "mon"})
	v.F.Daily = append(slices.Clone(f.Daily), pairForm{}, pairForm{})
	v.F.MonthDays = append(slices.Clone(f.MonthDays), pairForm{})
	v.F.MonthNth = append(slices.Clone(f.MonthNth), nthForm{Day: "sat"})
	v.F.Yearly = append(slices.Clone(f.Yearly), pairForm{}, pairForm{})
	v.Nths, v.Zone = nths, time.Local.String()
	ids := func(s string) []int32 { out, _ := splitIDs(s); return out }
	v.Targets = m.allTargets(ids(f.Missions), ids(f.Dungeons), ids(f.Areas), ids(f.Gates))
	v.NeedNames = m.targetsOf("mission", ids(f.Needs))
	v.Banned, v.Required = m.targetsOf("unit", ids(f.Banned)), m.targetsOf("unit", ids(f.Required))
	if f.Kind == "window" && len(content) > 0 && f.ID != "" {
		if snap := forge.ValidateRules(content).Snapshot; snap != nil {
			if i := slices.IndexFunc(snap.Schedules, func(x forge.ScheduleRule) bool { return x.ID == f.ID }); i >= 0 {
				rule := &snap.Schedules[i]
				v.Preview = &windowPreview{State: catalog.WindowAt(rule, at.At),
					Periods: catalog.WindowIntervals(rule, at.At, at.At+56*86400, 8)}
			}
		}
	}
	return v
}

func (m *module) renderRule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v ruleView, problem string) {
	k := ruleKinds[v.F.Kind]
	title := c.Text(k.New)
	if !v.F.New {
		title = c.Text(with(k.Named, v.F.Origin))
	}
	v.Title = title
	p := m.page(r, c, title, web.Crumb{Label: c.T("Rules"), Href: "/missions/rules"}, web.Crumb{Label: title})
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "rule", p)
}

func (m *module) rule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	kind := r.PathValue("kind")
	if _, ok := ruleKinds[kind]; !ok {
		m.notFound(w, r, c, c.T("This kind of rule does not exist."))
		return
	}
	file, sha, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	q := r.URL.Query()
	f := ruleForm{Kind: kind, New: true, Mode: "all", Helper: "any"}
	if id := q.Get("id"); id != "" {
		found := false
		switch kind {
		case "window":
			if i := slices.IndexFunc(file.Schedules, func(x overlay.ScheduleRule) bool { return x.ID == id }); i >= 0 {
				f, found = formOfSchedule(file.Schedules[i]), true
			}
		case "condition":
			if i := slices.IndexFunc(file.Unlocks, func(x overlay.UnlockRule) bool { return x.ID == id }); i >= 0 {
				f, found = formOfUnlock(file.Unlocks[i]), true
			}
		case "squad":
			if i := slices.IndexFunc(file.Squads, func(x overlay.SquadRule) bool { return x.ID == id }); i >= 0 {
				f, found = formOfSquad(file.Squads[i]), true
			}
		}
		if !found {
			m.notFound(w, r, c, c.T("This rule is not in rules.json."))
			return
		}
	} else {
		// Targets proposed by another page (gate, mission, dungeon, area).
		f.Missions, f.Dungeons, f.Areas, f.Gates = q.Get("mission"), q.Get("dungeon"), q.Get("zone"), q.Get("gate")
	}
	content, _, _ := m.s.ReadFile(overlay.PathRules)
	m.renderRule(w, r, c, http.StatusOK, m.ruleView(r, c, f, sha, content, m.instantOf(q.Get("at"))), "")
}

func (m *module) saveRule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	kind := r.PathValue("kind")
	if _, ok := ruleKinds[kind]; !ok {
		m.notFound(w, r, c, c.T("This kind of rule does not exist."))
		return
	}
	if m.disabled(w, r, c) {
		return
	}
	file, _, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	f := readForm(r, kind)
	base := r.PostFormValue("base")
	at := m.instantOf(r.PostFormValue("at"))
	next := cloneRules(file)
	label, errs := f.apply(c, next)
	change, err := m.s.RulesChange(next, base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	// The forge's verdict on the proposed file: a rejected file, or this rule dropped,
	// blocks the write with its message.
	parsed, dropped := verdictOf(change.Content)
	switch {
	case parsed.Snapshot == nil:
		errs = append(errs, fieldErr{Field: "rule-id", Msg: parsed.Error, Forge: true})
	case dropped[label] != "":
		errs = append(errs, fieldErr{Field: "rule-id", Msg: dropped[label], Forge: true})
	}
	v := m.ruleView(r, c, f, base, change.Content, at)
	v.Errors = errs
	rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Report = rep
	if len(errs) > 0 {
		m.renderRule(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if r.PostFormValue("op") != "save" {
		m.renderRule(w, r, c, http.StatusOK, v, "")
		return
	}
	summary := i18n.Encode(with(ruleKinds[kind].Summary, f.ID))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, summary, []overlay.Change{change})
	if err != nil {
		if rep != nil {
			v.Report = rep
		}
		if msg := writeError(c, err); msg != "" {
			m.renderRule(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/missions/rules?done="+code, http.StatusSeeOther)
}

func (m *module) removeRule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	kind, id := r.PostFormValue("kind"), r.PostFormValue("id")
	file, _, err := m.s.Rules()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	next := cloneRules(file)
	switch kind {
	case "window":
		next.Schedules = slices.DeleteFunc(next.Schedules, func(x overlay.ScheduleRule) bool { return x.ID == id })
	case "condition":
		next.Unlocks = slices.DeleteFunc(next.Unlocks, func(x overlay.UnlockRule) bool { return x.ID == id })
	case "squad":
		next.Squads = slices.DeleteFunc(next.Squads, func(x overlay.SquadRule) bool { return x.ID == id })
	default:
		m.notFound(w, r, c, c.T("This kind of rule does not exist."))
		return
	}
	change, err := m.s.RulesChange(next, r.PostFormValue("base"))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if _, _, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("rules: removal of \"%s\"", id)), []overlay.Change{change}); err != nil {
		if msg := writeError(c, err); msg != "" {
			m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs("/missions/rules"), Icon: "git-compare",
				Title: c.T("Rule not removed"), Text: msg, Href: "/missions/rules", Link: c.T("Back to the rules")})
			return
		}
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/missions/rules?done=removed", http.StatusSeeOther)
}

// ---- Pickers: dungeons and areas -----------------------------------------------------------

type pickItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Sub   string `json:"sub,omitempty"`
}

// search returns the dungeons or the areas that match ?q=, in the format of the entity
// pickers (data-picker); the missions, gates and units have /search/….
func (m *module) search(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	cat := m.catalog()
	q := catalog.ParseQuery(r.URL.Query().Get("q"))
	items := []pickItem{}
	switch r.PathValue("kind") {
	case "dungeons":
		if !q.Empty() {
			for _, d := range cat.SearchDungeons(q, 20) {
				sub := strconv.Itoa(int(d.ID))
				if a, ok := cat.Area(d.Area); ok {
					sub = a.Name + " · " + sub
				}
				items = append(items, pickItem{ID: strconv.Itoa(int(d.ID)), Label: d.Name, Sub: sub})
			}
		}
	case "zones":
		if !q.Empty() {
			for _, a := range cat.SearchAreas(q, 20) {
				items = append(items, pickItem{ID: strconv.Itoa(int(a.ID)), Label: a.Name, Sub: c.T("land %d", a.Land) + " · " + strconv.Itoa(int(a.ID))})
			}
		}
	default:
		m.notFound(w, r, c, c.T("This search does not exist."))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(items)
}
