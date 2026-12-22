package themes

// The page data: the home page (served state, themes, timeline, log, manual switch) and a
// theme's page (form, slots, previews).

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	core "bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// localLayout is a datetime-local field, entered in the server's time.
const localLayout = "2006-01-02T15:04"

// knownSlot returns the id of a known slot (or of the title screen background).
func knownSlot(slot string) (string, bool) {
	if slot == core.WallpaperSlot {
		return core.WallpaperSlot, true
	}
	if sl, ok := core.SlotByID(slot); ok {
		return sl.ID, true
	}
	return "", false
}

// slotLabel returns a slot's label, with a lowercase initial (inside a sentence).
func slotLabel(c *webadmin.Ctx, slot string) string {
	if _, ok := knownSlot(slot); ok {
		return c.Text(core.SlotLabel(slot))
	}
	return c.T("unknown slot")
}

// reasonLabel returns the reason for a switch, in the language of the request (an unknown
// reason code as it is).
func reasonLabel(c *webadmin.Ctx, r string) string {
	switch r {
	case core.ReasonCalendar:
		return c.T("calendar##reason")
	case core.ReasonManual:
		return c.T("manual switch")
	case core.ReasonEdit:
		return c.T("change of the served theme")
	case core.ReasonReload:
		return c.T("forced reload")
	}
	return r
}

// presetLabels are the name and the description of each archived theme (internal/themes
// Presets, which holds them in French), by key.
var presetLabels = map[string][2]i18n.Msg{
	"christmas2016": {tr.N("Christmas 2016"),
		tr.N("Snowy background, holly and bells on the frame, Christmas footer (gumi, December 2016).")},
	"christmas2015":   {tr.N("Christmas 2015"), tr.N("The Christmas 2015 theme (same background and same footer as in 2016).")},
	"halloween2015":   {tr.N("Halloween 2015"), tr.N("The Halloween 2015 theme.")},
	"anniversary2015": {tr.N("2nd anniversary (2015)"), tr.N("The second anniversary theme (November 2015).")},
}

// presetTexts returns the name and the description of preset key in the language of the
// request (ok false: a preset without translated texts, shown as the service holds it).
func presetTexts(c *webadmin.Ctx, key string) (name, desc string, ok bool) {
	l, ok := presetLabels[key]
	if !ok {
		return "", "", false
	}
	return c.Text(l[0]), c.Text(l[1]), true
}

// ---- home ------------------------------------------------------------------------------

type listView struct {
	homeView
	CanWrite bool
	Problem  string
	State    stateView
	Themes   []themeRow
	Timeline timelineView
	// Game is the game over the same period as the timeline (batch T2): what a condition
	// or a link can designate, and the themes that follow it.
	Game     gameView
	Switches []switchRow
	Presets  []presetRow
	// Choices are the themes the manual switch can serve (those that have a file).
	Choices []themeRow
	Force   forceForm
}

// stateView is what the server serves now.
type stateView struct {
	Never        bool // no switch recorded: responses of the C++ server
	ServedName   string
	ServedID     int64
	ServedReason string
	ServedAt     int64
	ReloadID     int64
	ServedFiles  []string
	Wallpaper    string // path of the served title background ("": the server's)
	DesiredName  string
	DesiredID    int64
	Differs      bool // the desired theme is not the one the last switch serves
	Next         time.Time
	Checked      time.Time
	ForceMode    string
	ForceText    string
	ForceUntil   int64
	ForceAt      int64
	ForceBy      string
	TableVersion int32
	TableServed  bool
	// Repair rows of the replacement images found again (extension X25).
	RepairRows   int
	RepairNames  int
	RepairLastID int64
	RepairLastAt time.Time
}

type themeRow struct {
	ID       int64
	Name     string
	Rule     string
	Dated    bool // window or every year: in the timeline
	Priority int64
	Enabled  bool
	Preset   string
	Files    int
	Serves   bool
	Served   bool // served by the last switch
	Thumb    string
	ThumbOf  string
}

// timelineView holds the dated occurrences of the themes over twelve months, in days since From.
type timelineView struct {
	From, To time.Time
	Days     float64
	NowX     float64
	Rows     []timelineRow
	Months   []monthMark
}

type timelineRow struct {
	ID      int64
	Name    string
	Enabled bool
	Start   time.Time
	Last    time.Time // last minute included
	X, W    float64   // in days, bounded to the timeline
	Ongoing bool
	Past    bool
	Days    int
	// Predicted: predicted occurrences of an event condition, not dates of the rule. All on
	// one row: Start and Last give the current or the next one (the last one if all have
	// passed), Count how many, Segs where.
	Predicted bool
	Count     int
	Segs      []timelineSeg
}

// gameView is the game over the timeline's period.
type gameView struct {
	Rows []gameRow
	// Hidden holds the rows left out (a kind with more than gameRowsMax rows only shows
	// those a theme follows or links), by kind.
	Hidden []hiddenKind
}

type hiddenKind struct {
	Label i18n.Msg
	N     int
}

// gameRowsMax: beyond it, a kind only shows what a theme follows or links.
const gameRowsMax = 12

// gameRow is a thing of the game on the timeline: its predicted occurrences over twelve months.
type gameRow struct {
	Kind            string
	KindLabel       i18n.Msg
	Ref, Name, Href string
	Segs            []timelineSeg
	Count           int       // occurrences (weeks joined when consecutive)
	Days            int       // days in total
	Start, Last     time.Time // current or next occurrence (Start zero: all passed)
	Ongoing         bool
	Themes          []themeRef // the themes that follow it (condition) or link it
}

type timelineSeg struct{ X, W float64 }

// themeRef is a cited theme, and how it relates to the thing (code "condition" or "link",
// shown by the template).
type themeRef struct {
	ID   int64
	Name string
	How  string
}

// monthMark is the start of a month in the timeline; Label is its short name, in the default
// language of the admin until listView puts it in the language of the request.
type monthMark struct {
	X     float64
	Month time.Month
	Label string
}

type switchRow struct {
	ReloadID int64
	At       int64
	Reason   string
	Name     string
	ThemeID  int64
	Files    []string
	Actor    string
}

type presetRow struct {
	Key, Name, Description, Rule string
	Created                      []themeRow // themes already created from it
}

// forceForm is the manual switch form.
type forceForm struct {
	Mode, Theme, Until string
}

// shortMonths are the abbreviated months of the timeline header (their French text is in the
// core catalog of internal/web).
var shortMonths = []i18n.Msg{tr.N("Jan"), tr.N("Feb"), tr.N("Mar"), tr.N("Apr"), tr.N("May"), tr.N("Jun"), tr.N("Jul"),
	tr.N("Aug"), tr.N("Sep"), tr.N("Oct"), tr.N("Nov"), tr.N("Dec")}

// monthName returns the short name of month m, put in a language by text.
func monthName(text func(i18n.Msg) string, m time.Month) string { return text(shortMonths[m-1]) }

// defaultText puts a message in the default language of the admin (webadmin.DefaultLang).
func defaultText(m i18n.Msg) string { return m.In(webadmin.DefaultLang) }

func (m *module) listView(ctx context.Context, s *core.Service, c *webadmin.Ctx) (listView, error) {
	v := listView{CanWrite: c.Account.Can(adminauth.PermContentWrite), Problem: c.Text(s.Problem())}
	if err := m.homeView(ctx, s, c, &v.homeView); err != nil {
		return v, err
	}
	st, err := s.State(ctx)
	if err != nil {
		return v, err
	}
	themes, err := s.List(ctx)
	if err != nil {
		return v, err
	}
	byID := map[int64]*core.Theme{}
	for _, t := range themes {
		byID[t.ID] = t
	}
	names := map[int64]string{}
	name := func(id int64, fallback string) string {
		if id == 0 {
			return c.T("no theme: original files")
		}
		if t := byID[id]; t != nil {
			return t.Name
		}
		if fallback != "" {
			return c.T("%s (deleted)", fallback)
		}
		return c.T("theme no. %d (deleted)", id)
	}

	// State.
	sv := stateView{Never: st.Served == nil, Next: st.Next, Checked: st.Checked, ForceMode: st.Force.Mode,
		ForceUntil: st.Force.Until, ForceAt: st.Force.At, TableVersion: st.Table.Version, TableServed: st.TableServed,
		DesiredID: st.Desired, DesiredName: name(st.Desired, ""),
		RepairRows: st.Repairs.Rows, RepairNames: st.Repairs.Names, RepairLastID: st.Repairs.LastID, RepairLastAt: st.Repairs.LastAt}
	if sw := st.Served; sw != nil {
		sv.ServedID, sv.ServedName, sv.ServedReason, sv.ServedAt, sv.ReloadID = sw.ThemeID, name(sw.ThemeID, sw.ThemeName),
			reasonLabel(c, sw.Reason), sw.At, sw.ReloadID
		sv.ServedFiles = filesOf(c, sw.Files, sw.Wallpaper)
		sv.Wallpaper = sw.Wallpaper.WallpaperPath()
		sv.Differs = sw.ThemeID != st.Desired && s.Problem().IsZero()
	} else {
		sv.Differs = st.Desired != 0 && s.Problem().IsZero()
	}
	switch st.Force.Mode {
	case core.ForceTheme:
		sv.ForceText = c.T("the theme \"%s\" is served manually", name(st.Force.ThemeID, ""))
	case core.ForceNone:
		sv.ForceText = c.T("no theme, manually: the original files are served")
	}
	if st.Force.Mode != core.ForceAuto && st.Force.Mode != "" {
		sv.ForceBy = m.accountName(ctx, c, names, st.Force.By)
		if st.Force.Until != 0 && st.Force.Until <= s.Now().Unix() {
			sv.ForceText += " " + c.T("(expired: the calendar has taken over again)")
		}
	}
	v.State = sv

	// Themes.
	served := int64(-1)
	if st.Served != nil {
		served = st.Served.ThemeID
	}
	for _, t := range themes {
		row := rowOf(c, t)
		row.Served = t.ID == served
		v.Themes = append(v.Themes, row)
		if row.Serves {
			v.Choices = append(v.Choices, row)
		}
	}

	// Timeline: from the first day of the current month, twelve months.
	now := s.Now().In(s.Location())
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, s.Location())
	to := from.AddDate(1, 0, 0)
	cal, err := s.Calendar(ctx, from, to)
	if err != nil {
		return v, err
	}
	v.Timeline = timeline(cal, from, to, now)
	for i := range v.Timeline.Months {
		v.Timeline.Months[i].Label = monthName(c.Text, v.Timeline.Months[i].Month)
	}
	v.Game = gameTimeline(themes, from, to, now)

	// Log.
	sws, err := s.Switches(ctx, 20)
	if err != nil {
		return v, err
	}
	for _, sw := range sws {
		v.Switches = append(v.Switches, switchRow{ReloadID: sw.ReloadID, At: sw.At, Reason: reasonLabel(c, sw.Reason),
			Name: name(sw.ThemeID, sw.ThemeName), ThemeID: sw.ThemeID, Files: filesOf(c, sw.Files, sw.Wallpaper),
			Actor: m.accountName(ctx, c, names, sw.ActorID)})
	}

	// Presets.
	for _, p := range core.Presets {
		pr := presetRow{Key: p.Key, Name: p.Name, Description: p.Description,
			Rule: c.Text(core.DescribeRule(&core.Theme{Rule: core.RuleYearly, Starts: p.Starts, Ends: p.Ends}))}
		if name, desc, ok := presetTexts(c, p.Key); ok {
			pr.Name, pr.Description = name, desc
		}
		for _, t := range themes {
			if t.Preset == p.Key {
				pr.Created = append(pr.Created, rowOf(c, t))
			}
		}
		v.Presets = append(v.Presets, pr)
	}
	v.Force = forceForm{Mode: st.Force.Mode}
	if v.Force.Mode == "" {
		v.Force.Mode = core.ForceAuto
	}
	if st.Force.Mode == core.ForceTheme {
		v.Force.Theme = strconv.FormatInt(st.Force.ThemeID, 10)
	}
	if st.Force.Until != 0 {
		v.Force.Until = time.Unix(st.Force.Until, 0).In(s.Location()).Format(localLayout)
	}
	return v, nil
}

// rowOf returns a theme's row in the lists.
func rowOf(c *webadmin.Ctx, t *core.Theme) themeRow {
	row := themeRow{ID: t.ID, Name: t.Name, Rule: c.Text(core.DescribeRule(t)), Priority: t.Priority, Enabled: t.Enabled,
		Preset: t.Preset, Dated: t.Rule == core.RuleWindow || t.Rule == core.RuleYearly ||
			t.Rule == core.RuleEvent && core.Predictable(t.Condition.Kind)}
	for _, f := range t.Files {
		if !f.Empty() {
			row.Files++
		}
	}
	row.Serves = row.Files > 0 || !t.Wallpaper.Empty()
	base := "/themes/" + strconv.FormatInt(t.ID, 10) + "/file/"
	switch {
	case !t.Files["background"].Empty():
		row.Thumb, row.ThumbOf = base+"background", c.T("menu background")
	case !t.Wallpaper.Empty():
		row.Thumb, row.ThumbOf = base+core.WallpaperSlot, c.T("title screen background")
	}
	return row
}

// filesOf returns the labels of the slots served by a switch.
func filesOf(c *webadmin.Ctx, files map[string]core.File, wallpaper core.File) []string {
	var out []string
	for _, sl := range core.Slots {
		if f, ok := files[sl.ID]; ok && !f.Empty() {
			out = append(out, c.Text(sl.Label))
		}
	}
	if !wallpaper.Empty() {
		out = append(out, c.T("Title screen background"))
	}
	return out
}

// frise returns the occurrences between from and to, placed in days.
func timeline(cal []core.CalendarEntry, from, to, now time.Time) timelineView {
	days := func(t time.Time) float64 { return t.Sub(from).Hours() / 24 }
	v := timelineView{From: from, To: to.Add(-time.Minute), Days: days(to), NowX: days(now)}
	for d := from; d.Before(to); d = d.AddDate(0, 1, 0) {
		v.Months = append(v.Months, monthMark{X: days(d), Month: d.Month(), Label: monthName(defaultText, d.Month())})
	}
	predicted := map[int64]int{} // theme -> its row of predicted occurrences
	for _, e := range cal {
		start, end := e.Interval.Start, e.Interval.End
		a, b := start, end
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		seg := timelineSeg{X: days(a), W: days(b) - days(a)}
		if seg.W < 0.5 {
			seg.W = 0.5 // a one-hour occurrence stays visible
		}
		row := timelineRow{ID: e.Theme.ID, Name: e.Theme.Name, Enabled: e.Theme.Enabled, Start: start, Last: end.Add(-time.Minute),
			X: seg.X, W: seg.W, Ongoing: !now.Before(start) && now.Before(end), Past: !now.Before(end),
			Days: int(end.Sub(start).Hours()/24 + 0.5), Predicted: e.Predicted, Count: 1, Segs: []timelineSeg{seg}}
		if !e.Predicted {
			v.Rows = append(v.Rows, row)
			continue
		}
		i, ok := predicted[e.Theme.ID]
		if !ok {
			predicted[e.Theme.ID] = len(v.Rows)
			v.Rows = append(v.Rows, row)
			continue
		}
		// Occurrences arrive by start: the row shows the current or the next one.
		r := &v.Rows[i]
		r.Count++
		r.Segs = append(r.Segs, seg)
		if r.Past {
			r.Start, r.Last, r.Ongoing, r.Past, r.Days = row.Start, row.Last, row.Ongoing, row.Past, row.Days
		}
	}
	sort.SliceStable(v.Rows, func(i, j int) bool { return v.Rows[i].X < v.Rows[j].X })
	return v
}

// themeRefs returns, for each designated thing (kind and ref), the themes that follow it
// through their condition or link it.
func themeRefs(themes []*core.Theme) map[core.Link][]themeRef {
	out := map[core.Link][]themeRef{}
	for _, t := range themes {
		if t.Rule == core.RuleEvent && t.Condition.Ref != "" {
			k := core.Link(t.Condition)
			out[k] = append(out[k], themeRef{ID: t.ID, Name: t.Name, How: "condition"})
		}
		for _, l := range t.Links {
			out[l] = append(out[l], themeRef{ID: t.ID, Name: t.Name, How: "link"})
		}
	}
	return out
}

// gameTimeline returns the predicted occurrences of each condition kind between from and to, one
// row per designated thing, by kind then by first occurrence.
func gameTimeline(themes []*core.Theme, from, to, now time.Time) gameView {
	days := func(t time.Time) float64 { return t.Sub(from).Hours() / 24 }
	refs := themeRefs(themes)
	var v gameView
	for _, k := range core.ConditionKinds() {
		if k.Timeline == nil {
			continue
		}
		byRef := map[string][]core.Interval{}
		labels := map[string]string{}
		var order []string
		for _, o := range k.Timeline(from, to) {
			if _, ok := byRef[o.Ref]; !ok {
				order = append(order, o.Ref)
			}
			byRef[o.Ref] = append(byRef[o.Ref], o.Interval)
			if labels[o.Ref] == "" {
				labels[o.Ref] = o.Label
			}
		}
		var rows []gameRow
		for _, ref := range order {
			key := core.Link{Kind: k.Kind, Ref: ref}
			info := core.DescribeLink(key)
			row := gameRow{Kind: k.Kind, KindLabel: k.Label, Ref: ref, Name: labels[ref], Href: info.Href, Themes: refs[key]}
			if row.Name == "" {
				row.Name = info.Name
			}
			var total time.Duration
			for _, iv := range core.MergeIntervals(byRef[ref]) {
				a, b := iv.Start, iv.End
				if a.Before(from) {
					a = from
				}
				if b.After(to) {
					b = to
				}
				if !a.Before(b) {
					continue
				}
				seg := timelineSeg{X: days(a), W: days(b) - days(a)}
				if seg.W < 0.5 {
					seg.W = 0.5
				}
				row.Segs = append(row.Segs, seg)
				row.Count++
				total += b.Sub(a)
				if row.Start.IsZero() && iv.End.After(now) {
					row.Start, row.Last, row.Ongoing = iv.Start, iv.End.Add(-time.Minute), !now.Before(iv.Start)
				}
			}
			if row.Count == 0 {
				continue
			}
			row.Days = int(total.Hours()/24 + 0.5)
			rows = append(rows, row)
		}
		if len(rows) > gameRowsMax {
			kept, hidden := rows[:0], 0
			for _, r := range rows {
				if len(r.Themes) > 0 {
					kept = append(kept, r)
				} else {
					hidden++
				}
			}
			rows = kept
			v.Hidden = append(v.Hidden, hiddenKind{Label: k.Label, N: hidden})
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Segs[0].X < rows[j].Segs[0].X })
		v.Rows = append(v.Rows, rows...)
	}
	return v
}

// ---- a theme ---------------------------------------------------------------------------

// themeForm is a theme's form, as entered.
type themeForm struct {
	Name, Description string
	Enabled           bool
	Priority          string
	Rule              string
	WinStart, WinEnd  string // datetime-local
	YearStart         string // "12-01 00:00"
	YearEnd           string
	Condition         string // "kind|ref"
	CondFree          string
	Links             []string // "kind|ref", in order
	Revision          int64
}

func newThemeForm() themeForm {
	return themeForm{Priority: "0", Rule: core.RuleWindow}
}

// themeFormOf returns the form filled with the values of theme t.
func themeFormOf(t *core.Theme) themeForm {
	f := themeForm{Name: t.Name, Description: t.Description, Enabled: t.Enabled, Priority: strconv.FormatInt(t.Priority, 10),
		Rule: t.Rule, Revision: t.Revision}
	switch t.Rule {
	case core.RuleWindow:
		f.WinStart, f.WinEnd = strings.Replace(t.Starts, " ", "T", 1), strings.Replace(t.Ends, " ", "T", 1)
	case core.RuleYearly:
		f.YearStart, f.YearEnd = t.Starts, t.Ends
	case core.RuleEvent:
		f.Condition = t.Condition.Kind + "|" + t.Condition.Ref
		if k, ok := conditionKind(t.Condition.Kind); ok && k.Options == nil {
			f.Condition, f.CondFree = t.Condition.Kind+"|", t.Condition.Ref
		}
	}
	for _, l := range t.Links {
		f.Links = append(f.Links, l.Kind+"|"+l.Ref)
	}
	return f
}

// formOf returns the submitted form.
func formOf(r *http.Request) themeForm {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	return themeForm{Name: v("name"), Description: v("description"), Enabled: v("active") == "1", Priority: v("priority"),
		Rule: v("rule"), WinStart: v("window_start"), WinEnd: v("window_end"), YearStart: v("yearly_start"),
		YearEnd: v("yearly_end"), Condition: v("condition"), CondFree: v("free_condition"), Links: linksOf(r.PostForm["link"])}
}

// linksOf returns the submitted links, without the empty rows.
func linksOf(values []string) []string {
	var out []string
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// input returns what the service receives; field and bad give a rejection made here (priority).
func (f themeForm) input(loc *time.Location) (in core.Input, field string, bad i18n.Msg) {
	in = core.Input{Name: f.Name, Description: f.Description, Enabled: f.Enabled, Rule: f.Rule}
	p, err := strconv.ParseInt(strings.TrimSpace(f.Priority), 10, 64)
	if f.Priority == "" {
		p, err = 0, nil
	}
	if err != nil {
		return in, "priority", tr.N("The priority is a whole number, from -1000 to 1000.")
	}
	in.Priority = p
	switch f.Rule {
	case core.RuleWindow:
		in.Starts, in.Ends = strings.Replace(f.WinStart, "T", " ", 1), strings.Replace(f.WinEnd, "T", " ", 1)
	case core.RuleYearly:
		in.Starts, in.Ends = f.YearStart, f.YearEnd
	case core.RuleEvent:
		kind, ref, _ := strings.Cut(f.Condition, "|")
		if ref == "" {
			ref = f.CondFree
		}
		in.Condition = core.Condition{Kind: kind, Ref: strings.TrimSpace(ref)}
	}
	for _, l := range f.Links {
		kind, ref, _ := strings.Cut(l, "|")
		in.Links = append(in.Links, core.Link{Kind: kind, Ref: ref})
	}
	return in, "", i18n.Msg{}
}

// fieldOf returns the field a service rejection targets ("": the whole form), from its msgid.
func fieldOf(msg, rule string) string {
	start, end := "window_start", "window_end"
	if rule == core.RuleYearly {
		start, end = "yearly_start", "yearly_end"
	}
	switch {
	case strings.HasPrefix(msg, "Give the theme a name"), strings.HasPrefix(msg, "The name"):
		return "name"
	case strings.HasPrefix(msg, "The description"):
		return "description"
	case strings.HasPrefix(msg, "The priority"):
		return "priority"
	case strings.HasPrefix(msg, "Start"), strings.HasPrefix(msg, "The start and the end"):
		return start
	case strings.HasPrefix(msg, "End"), strings.HasPrefix(msg, "The end"):
		return end
	case strings.HasPrefix(msg, "Choose"):
		return "condition"
	case strings.HasPrefix(msg, "Unknown rule"):
		return "rule"
	case strings.HasPrefix(msg, "Link"):
		return "links"
	}
	return ""
}

type themeView struct {
	New      bool
	Theme    *core.Theme
	Form     themeForm
	Field    string // field of the rejection ("": none or the form)
	Error    string
	CanWrite bool
	Rules    []ruleChoice
	// Conditions holds the event condition kinds and their choices; Free: those entered
	// freely (Options nil).
	Conditions []condGroup
	Free       []condChoice
	// LinkGroups holds the link choices (same kinds as the conditions); LinkRows: one list
	// per link, plus empty rows.
	LinkGroups []condGroup
	LinkRows   []linkRow
	MaxLinks   int
	// Links holds the saved links, their page and their occurrences within the year; Cond:
	// the condition of a "during an event" theme, likewise.
	Links     []linkView
	Cond      *linkView
	Slots     []slotView
	Wallpaper slotView
	Footer    *footerView
	Served    bool // this theme is served by the last switch
	Desired   bool // this theme is the one the rules want
	Rule      string
	Zone      string
	// Changed is the slot the last write touched (?slot=).
	Changed string

	// The theme read by the diagnostics (home.go): its state, its dates, its checklist.
	Card   dressCard
	Checks []web.Check
	Notes  []dressNote
	Own    []slotView // the pictures it changes, the title screen first
	Others []slotView // the places where the game's picture stays
	Gone   map[string]bool
}

// ErrFor returns the message of field name ("": none).
func (v themeView) ErrFor(name string) string {
	if v.Field == name {
		return v.Error
	}
	return ""
}

type ruleChoice struct {
	Value       string
	Label, Help i18n.Msg
}

var rules = []ruleChoice{
	{core.RuleWindow, tr.N("Date window"), tr.N("From the start to the end, once, to the minute.")},
	{core.RuleYearly, tr.N("Every year"), tr.N("From the same day to the same day, every year; across the new year is possible.")},
	{core.RuleEvent, tr.N("During an event"), tr.N("While the chosen event is ongoing (re-examined every 30 seconds).")},
	{core.RuleManual, tr.N("Manual"), tr.N("Active as soon as it is enabled and has a file, without dates.")},
}

type condGroup struct {
	Kind, Label string
	Options     []condChoice
}

type condChoice struct {
	Value, Label string
}

// linkRow is a link list of the form.
type linkRow struct {
	N     int    // starting at 1
	Value string // "kind|ref", "": empty
}

// linkView is what a link (or the condition) designates, and its occurrences within the year.
type linkView struct {
	core.LinkInfo
	Predictable bool
	Count       int       // occurrences in the coming year
	Start, Last time.Time // current or next (Start zero: none)
	Ongoing     bool
	Upcoming    []occView // the following ones, three at most
}

type occView struct{ Start, Last time.Time }

// linkViewOf returns l and its occurrences between now and one year later.
func linkViewOf(l core.Link, now time.Time) linkView {
	v := linkView{LinkInfo: core.DescribeLink(l), Predictable: core.Predictable(l.Kind)}
	for _, iv := range core.LinkOccurrences(l, now, now.AddDate(1, 0, 0)) {
		if !iv.End.After(now) {
			continue
		}
		v.Count++
		switch {
		case v.Start.IsZero():
			v.Start, v.Last, v.Ongoing = iv.Start, iv.End.Add(-time.Minute), !now.Before(iv.Start)
		case len(v.Upcoming) < 3:
			v.Upcoming = append(v.Upcoming, occView{Start: iv.Start, Last: iv.End.Add(-time.Minute)})
		}
	}
	return v
}

// linkRows returns the form's lists: one per link, then empty ones (two more, three at least),
// core.MaxLinks at most.
func linkRows(values []string) []linkRow {
	n := max(min(max(len(values)+2, 3), core.MaxLinks), len(values))
	rows := make([]linkRow, n)
	for i := range rows {
		rows[i].N = i + 1
		if i < len(values) {
			rows[i].Value = values[i]
		}
	}
	return rows
}

// linkChoices returns the choices of the link lists: the kinds that offer a list, and in front,
// the current values that are no longer offered.
func linkChoices(c *webadmin.Ctx, current []string) []condGroup {
	offered := map[string]bool{}
	var groups []condGroup
	for _, k := range core.ConditionKinds() {
		if k.Options == nil {
			continue
		}
		g := condGroup{Kind: k.Kind, Label: c.Text(k.Label)}
		for _, o := range k.Options() {
			val := k.Kind + "|" + o.Ref
			g.Options = append(g.Options, condChoice{Value: val, Label: o.Label})
			offered[val] = true
		}
		groups = append(groups, g)
	}
	var gone []condChoice
	for _, val := range current {
		if offered[val] {
			continue
		}
		kind, ref, _ := strings.Cut(val, "|")
		info := core.DescribeLink(core.Link{Kind: kind, Ref: ref})
		gone = append(gone, condChoice{Value: val, Label: c.T("%s: %s (no longer offered)", info.KindLabel, info.Name)})
		offered[val] = true
	}
	if len(gone) > 0 {
		groups = append([]condGroup{{Kind: "", Label: c.T("Current values"), Options: gone}}, groups...)
	}
	return groups
}

// slotView is a slot on a theme's page.
type slotView struct {
	ID, Label, Help, Path string
	Kind                  string
	W, H                  int
	Exact                 bool
	File                  core.File
	Has                   bool
	Source                string // "uploaded" or "from the game: content/…"
	ThemeSrc, GameSrc     string
	GamePath              string // original file under content/ ("": none)
	Warning               string
	Accept                string
	Pick                  string // data-pick of the image picker
	Value                 string // path suggested in the "game file" field
	Archives              []string
	Small                 bool // small image: shown at its own size
	Changed               bool
}

// footerView is the footer sprite sheet and its frame layout.
type footerView struct {
	Src     string
	Of      string // "the theme's" or "the game's"
	W, H    int
	Frames  []plistFrame
	Problem string
}

func conditionKind(kind string) (core.ConditionKind, bool) {
	for _, k := range core.ConditionKinds() {
		if k.Kind == kind {
			return k, true
		}
	}
	return core.ConditionKind{}, false
}

// conditionChoices returns the choices of the conditions list, the current value included even
// when it is no longer offered (an event out of the rotation).
func conditionChoices(c *webadmin.Ctx, current string) ([]condGroup, []condChoice) {
	var groups []condGroup
	var free []condChoice
	found := current == ""
	for _, k := range core.ConditionKinds() {
		if k.Options == nil {
			free = append(free, condChoice{Value: k.Kind + "|", Label: c.Text(k.Label)})
			if current == k.Kind+"|" {
				found = true
			}
			continue
		}
		g := condGroup{Kind: k.Kind, Label: c.Text(k.Label)}
		for _, o := range k.Options() {
			val := k.Kind + "|" + o.Ref
			g.Options = append(g.Options, condChoice{Value: val, Label: o.Label})
			if val == current {
				found = true
			}
		}
		groups = append(groups, g)
	}
	if !found {
		kind, ref, _ := strings.Cut(current, "|")
		label := c.T("%s (no longer offered)", core.DescribeCondition(core.Condition{Kind: kind, Ref: ref}))
		groups = append([]condGroup{{Kind: kind, Label: c.T("Current value"), Options: []condChoice{{Value: current, Label: label}}}}, groups...)
	}
	return groups, free
}

// warningFor returns the service's warning for a file whose dimensions differ from the game's
// on a slot that tolerates it (same text as themes.CheckImage).
func warningMsg(sl core.Slot, f core.File) i18n.Msg {
	if sl.Exact || f.Empty() || f.W == 0 || (f.W == sl.W && f.H == sl.H) {
		return i18n.Msg{}
	}
	return tr.M("The image is %d × %d, the game's %d × %d: check its place on the emulator.", f.W, f.H, sl.W, sl.H)
}

// warningFor is warningMsg in the default language of the admin (webadmin.DefaultLang), ""
// for none.
func warningFor(sl core.Slot, f core.File) string {
	if m := warningMsg(sl, f); !m.IsZero() {
		return defaultText(m)
	}
	return ""
}

func sourceOf(c *webadmin.Ctx, f core.File) string {
	if f.Source == core.SourceGame {
		return c.T("from the game: content/%s", f.Ref)
	}
	return c.T("uploaded")
}

// slotViews returns the slots of theme t (nil: new theme, none).
func (m *module) slotViews(c *webadmin.Ctx, t *core.Theme, changed string) ([]slotView, slotView) {
	if t == nil {
		return nil, slotView{}
	}
	base := "/themes/" + strconv.FormatInt(t.ID, 10) + "/file/"
	var out []slotView
	for _, sl := range core.Slots {
		v := slotView{ID: sl.ID, Label: c.Text(sl.Label), Help: c.Text(sl.Help), Path: sl.Path, Kind: sl.Kind, W: sl.W, H: sl.H, Exact: sl.Exact,
			Accept: "image/png", Small: sl.W <= 200, Changed: changed == sl.ID, Value: sl.Path}
		if sl.Kind == "jpg" {
			v.Accept = "image/jpeg"
		}
		v.Pick = "images:" + dirOf(sl.Path)
		if f, ok := t.Files[sl.ID]; ok && !f.Empty() {
			v.File, v.Has, v.ThemeSrc, v.Source, v.Warning = f, true, base+sl.ID, sourceOf(c, f), ""
			if m := warningMsg(sl, f); !m.IsZero() {
				v.Warning = c.Text(m)
			}
			if f.Source == core.SourceGame {
				v.Value = f.Ref
			}
		}
		if m.gameHas(sl.Path) {
			v.GamePath, v.GameSrc = sl.Path, "/themes/game/file/"+sl.ID
		}
		for _, p := range core.Presets {
			if rel, ok := p.Files[sl.ID]; ok && !contains(v.Archives, rel) {
				v.Archives = append(v.Archives, rel)
			}
		}
		out = append(out, v)
	}
	wp := slotView{ID: core.WallpaperSlot, Label: c.T("Title screen background"), Kind: "jpg", W: core.WallpaperW, H: core.WallpaperH,
		Exact: true, Accept: "image/jpeg", Pick: "images:wallpaper", Changed: changed == core.WallpaperSlot,
		Help: c.T("Title screen background, named by /dls: an uploaded 640 × 1136 JPEG (served under a new name), or a game background under wallpaper/ chosen as it is.")}
	if !t.Wallpaper.Empty() {
		wp.File, wp.Has, wp.ThemeSrc, wp.Source = t.Wallpaper, true, base+core.WallpaperSlot, sourceOf(c, t.Wallpaper)
		wp.Path = t.Wallpaper.WallpaperPath()
		if t.Wallpaper.Source == core.SourceGame {
			wp.Value = t.Wallpaper.Ref
		}
	}
	if rel, ok := m.originPath(core.WallpaperSlot); ok && m.gameHas(rel) {
		wp.GamePath, wp.GameSrc = rel, "/themes/game/file/"+core.WallpaperSlot
	}
	for _, p := range core.Presets {
		if p.Wallpaper != "" && !contains(wp.Archives, p.Wallpaper) {
			wp.Archives = append(wp.Archives, p.Wallpaper)
		}
	}
	return out, wp
}

func dirOf(p string) string {
	if i := strings.LastIndex(p, "/"); i > 0 {
		return p[:i]
	}
	return ""
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// footerView returns the footer sprite sheet (the theme's, otherwise the game's) and the game's
// frame layout.
func (m *module) footerView(c *webadmin.Ctx, s *core.Service, t *core.Theme) *footerView {
	if t == nil {
		return nil
	}
	sl, _ := core.SlotByID("footer")
	v := &footerView{W: sl.W, H: sl.H}
	switch {
	case !t.Files["footer"].Empty():
		v.Src, v.Of = "/themes/"+strconv.FormatInt(t.ID, 10)+"/file/footer", c.T("of the theme")
		if f := t.Files["footer"]; f.W > 0 {
			v.W, v.H = f.W, f.H
		}
	case m.gameHas(sl.Path):
		v.Src, v.Of = "/themes/game/file/footer", c.T("of the game")
	}
	frames, err := m.footerFrames(s)
	if err != nil {
		v.Problem = c.T("The game's frame layout (content/%s) is unreadable: %s.", footerPlist, err)
	}
	v.Frames = frames
	return v
}

func (m *module) themePage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, s *core.Service, status int, t *core.Theme,
	f themeForm, field, msg string) {
	v := themeView{New: t == nil, Theme: t, Form: f, Field: field, CanWrite: c.Account.Can(adminauth.PermContentWrite), Rules: rules,
		Zone: s.Location().String()}
	if field != "" {
		v.Error = msg
	}
	v.Conditions, v.Free = conditionChoices(c, f.Condition)
	v.LinkGroups, v.LinkRows, v.MaxLinks = linkChoices(c, f.Links), linkRows(f.Links), core.MaxLinks
	if t != nil {
		now := s.Now()
		for _, l := range t.Links {
			v.Links = append(v.Links, linkViewOf(l, now))
		}
		if t.Rule == core.RuleEvent && t.Condition.Ref != "" {
			c := linkViewOf(core.Link(t.Condition), now)
			v.Cond = &c
		}
	}
	changed, _ := knownSlot(r.URL.Query().Get("slot"))
	v.Slots, v.Wallpaper = m.slotViews(c, t, changed)
	v.Footer = m.footerView(c, s, t)
	if t != nil {
		v.Rule = c.Text(core.DescribeRule(t))
		if st, err := s.State(r.Context()); err == nil {
			v.Served = st.Served != nil && st.Served.ThemeID == t.ID
			v.Desired = st.Desired == t.ID
		}
	}
	if t != nil {
		if err := m.reviewTheme(r.Context(), s, c, t, &v); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	title, crumb := c.T("New theme"), web.Crumb{Label: c.T("New##crumb")}
	if t != nil {
		title, crumb = t.Name, web.Crumb{Label: t.Name}
	}
	p := m.page(r, c, title, crumb)
	p.Lead = c.T("Give it a name and a rule. Its pictures are chosen once it is created.")
	if t != nil {
		p.Lead = c.T("A look for the game: its pictures, and when players see it.")
		line, mood := c.T("One thing at a time: the pictures first, then the dates."), web.MoodNeutral
		if v.Card.State == diag.ThemeFix {
			line, mood = c.T("Something is missing in this theme. The checklist says what."), web.MoodWorried
		}
		webadmin.Guide(p, line, mood)
	}
	if msg != "" && field == "" {
		p.Problem = msg
	}
	if msg != "" {
		p.Notice = ""
	}
	p.Data = v
	m.render(w, r, status, "theme", p)
}
