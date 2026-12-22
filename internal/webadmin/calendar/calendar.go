// Package calendar is the "Calendar" module of the web admin (batch W6,
// docs/web/missions.md): the unified calendar of the game (game weeks as rows, sources as
// columns: featured gates and event, Frontier Hunter, Colosseum, login campaign, windows of
// rules.json, announcements, seasonal themes) and the "view the game at …" tool, which shows
// everything active at a given instant. Read-only: every clock is the game's (catalog.At),
// nothing is recomputed alongside; the themes come from their service (dated windows and
// planned occurrences of their conditions, batch T4).
//
//	GET /calendar            the coming weeks (plan.go) and the details; ?at=: from this date on;
//	                         ?details=1: the details open
package calendar

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// catalogFR is the French catalog of the module's texts (templates and Go): English text ->
// French text.
//
//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the module: also the namespace of its templates.
var tr = i18n.Domain("calendar")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// Catalog is the catalog in service; nil: catalog.Current.
	Catalog func() *catalog.Snapshot
	// Schedules are the windows of rules.json in service; nil: those of the game.
	Schedules func() []forge.ScheduleRule
	// Themes is the seasonal themes service (nil, or returning nil: no column).
	Themes func() *themes.Service
	// Diag gives the coming weeks with what is missing (plan.go); nil: only the details.
	Diag *diag.Service
	// HasContent reports whether content/<rel> exists; Banners is the picture of each Vortex
	// dungeon. nil: no pictures.
	HasContent func(rel string) bool
	Banners    func() map[int32]string
	Log        *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg Config
	now func() time.Time
	mux *webadmin.Mux
}

// Module is the "Calendar" module, registered by cmd/bfserver/web_calendar.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, now: cfg.Now}
	if m.now == nil {
		m.now = time.Now
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/calendar/templates"); err != nil {
			panic("calendar module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "calendar", Group: webadmin.GroupGame, Label: tr.N("Calendar"), Icon: "calendar-days",
		Path: "/calendar", Order: 10, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 10, Guide: "missions"}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/calendar", adminauth.PermView, m.calendar)
}

func (m *module) catalog() *catalog.Snapshot {
	if m.cfg.Catalog != nil {
		if s := m.cfg.Catalog(); s != nil {
			return s
		}
	}
	return catalog.Current()
}

func (m *module) schedules() []forge.ScheduleRule {
	if m.cfg.Schedules != nil {
		return m.cfg.Schedules()
	}
	return forge.Rules().Schedules
}

const inputTime = "2006-01-02T15:04"

// WindowCell is a window of rules.json during a week.
type WindowCell struct {
	ID      string
	All     bool // open the whole week
	Periods []catalog.Interval
}

// RuleHref is the page of the window (template).
func (c WindowCell) RuleHref() string { return ruleHref(c.ID) }

// ruleHref is the page where a window is edited; the item of a rotation has none, its rotation
// is listed on the rules page.
func ruleHref(id string) string {
	if forge.IsRotationItem(id) {
		return "/missions/rules#title-rotations"
	}
	return "/missions/rules/window?id=" + url.QueryEscape(id)
}

// WeekRow is a game week of the calendar.
type WeekRow struct {
	catalog.Moment
	Offset  int // 0: the week being viewed
	Current bool
	Past    bool
	Windows []WindowCell
	Closed  int // windows closed the whole week
	Href    string
}

// WindowLine is a window of rules.json at the viewed instant, and its state.
type WindowLine struct {
	catalog.Window
	State catalog.WindowState
}

// RuleHref is the page of the window (template).
func (l WindowLine) RuleHref() string { return ruleHref(l.ID) }

// View is the unified calendar and the game at an instant (Compute).
type View struct {
	At        int64
	Value     string // At for the datetime-local field, in server time
	Simulated bool
	Moment    catalog.Moment
	Day       i18n.Msg // day of the Vortex (the page writes it in its language)
	Windows   []WindowLine
	Weeks     []WeekRow
	Before    int
	After     int
}

// dayNames are the days of the Vortex.
var dayNames = []i18n.Msg{tr.N("Monday"), tr.N("Tuesday"), tr.N("Wednesday"), tr.N("Thursday"), tr.N("Friday"),
	tr.N("Saturday"), tr.N("Sunday")}

func (m *module) calendar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	now := m.now().UTC()
	at, simulated := ParseAtIn(r.URL.Query().Get("at"), gme.LocalZone())
	if !simulated {
		at = now
	}
	v := Compute(m.catalog(), m.schedules(), now, at, simulated, 2, 10)
	pv := pageView{View: v}
	if m.cfg.Themes != nil {
		if svc := m.cfg.Themes(); svc != nil {
			pv.HasThemes = true
			if err := pv.addThemes(r.Context(), svc); err != nil && m.cfg.Log != nil {
				m.cfg.Log.Warn("calendar: themes", "error", err)
			}
		}
	}
	p := m.mux.NewPage(r, c, c.T("Calendar"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Calendar")})
	p.Path = "/calendar"
	p.Lead = c.T("What the players will find in the coming weeks, and what is still missing.")
	if pv.Plan = m.plan(r, c, now, at); pv.Plan != nil {
		line, mood := pv.Plan.guide(c)
		webadmin.Guide(p, line, mood)
	}
	pv.Details = pv.Plan == nil || r.URL.Query().Get("details") != ""
	p.Data = pv
	m.mux.Render(w, r, http.StatusOK, "calendar/calendar", p)
}

// pageView is the calendar of the page: that of the MCP server (View), plus the themes.
type pageView struct {
	View
	// Plan: the timeline (plan.go), nil without the diagnostics. Details: the section with the
	// tables is open.
	Plan      *planView
	Details   bool
	HasThemes bool
	// WeekThemes are the themes of each week (same order as Weeks); AtThemes, those of the
	// viewed instant; Served, the theme the last switch serves (now).
	WeekThemes [][]ThemeCell
	AtThemes   []ThemeCell
	Served     *ThemeCell
	Never      bool // no switch recorded: original files (responses of the C++ server)
}

// ThemeCell is a theme in the calendar: an occurrence that touches the week (or the
// instant), dated by its rule or planned for an event condition.
type ThemeCell struct {
	ID        int64
	Name      string
	Enabled   bool
	Priority  int64
	Predicted bool
}

// addThemes adds the themes of the weeks and of the instant, and the served theme.
func (v *pageView) addThemes(ctx context.Context, svc *themes.Service) error {
	v.WeekThemes = make([][]ThemeCell, len(v.Weeks))
	if len(v.Weeks) == 0 {
		return nil
	}
	from := time.Unix(min(v.Weeks[0].Starts, v.At), 0)
	to := time.Unix(max(v.Weeks[len(v.Weeks)-1].Ends, v.At+1), 0)
	entries, err := svc.Calendar(ctx, from, to)
	if err != nil {
		return err
	}
	cells := func(a, b int64) []ThemeCell {
		var out []ThemeCell
		seen := map[int64]bool{}
		for _, e := range entries {
			if seen[e.Theme.ID] || !e.Interval.End.After(time.Unix(a, 0)) || !e.Interval.Start.Before(time.Unix(b, 0)) {
				continue
			}
			seen[e.Theme.ID] = true
			out = append(out, ThemeCell{ID: e.Theme.ID, Name: e.Theme.Name, Enabled: e.Theme.Enabled, Priority: e.Theme.Priority,
				Predicted: e.Predicted})
		}
		// Enabled themes first, then by priority: the first is the one the calendar
		// would serve (on a tie, the most recent: see the themes page).
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Enabled != out[j].Enabled {
				return out[i].Enabled
			}
			return out[i].Priority > out[j].Priority
		})
		return out
	}
	for i, w := range v.Weeks {
		v.WeekThemes[i] = cells(w.Starts, w.Ends)
	}
	v.AtThemes = cells(v.At, v.At+1)
	st, err := svc.State(ctx)
	if err != nil {
		return err
	}
	v.Never = st.Served == nil
	if st.Served != nil && st.Served.ThemeID != 0 {
		v.Served = &ThemeCell{ID: st.Served.ThemeID, Name: st.Served.ThemeName}
	}
	return nil
}

// ParseAt parses the date of "view the game at …" in UTC (YYYY-MM-DDTHH:MM, with seconds, or
// the day alone), as the MCP server reads it; false: empty or unreadable.
func ParseAt(raw string) (time.Time, bool) { return ParseAtIn(raw, time.UTC) }

// ParseAtIn is ParseAt in the time zone loc; the page reads it in the server's time zone, as
// it writes Value and the week links.
func ParseAtIn(raw string, loc *time.Location) (time.Time, bool) {
	if raw = strings.TrimSpace(raw); raw != "" {
		for _, layout := range []string{inputTime, "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// Compute returns the unified calendar and the game at the instant at (simulated: a requested
// date, not now), before weeks before the week of at and after weeks after it. The clocks are
// the game's (catalog.At, catalog.WindowAt, catalog.WindowIntervals); the page and the MCP
// server (batch 131b) both read it from here.
func Compute(cat *catalog.Snapshot, rules []forge.ScheduleRule, now, at time.Time, simulated bool, before, after int) View {
	now, at = now.UTC(), at.UTC()
	v := View{Before: before, After: after, Simulated: simulated}
	// Value and the week links: the server time, that of the page's field.
	v.At, v.Value = at.Unix(), at.In(gme.LocalZone()).Format(inputTime)
	v.Moment = cat.At(at)
	if d := v.Moment.Vortex.Day; d >= 0 && d < 7 {
		v.Day = dayNames[d]
	}
	for i := range rules {
		rule := &rules[i]
		line := WindowLine{State: catalog.WindowAt(rule, v.At)}
		for _, win := range v.Moment.Windows {
			if win.ID == rule.ID {
				line.Window = win
			}
		}
		line.ID = rule.ID
		v.Windows = append(v.Windows, line)
	}
	week := gme.GameWeekAt(v.At)
	thisWeek := gme.GameWeekAt(now.Unix())
	for off := -v.Before; off <= v.After; off++ {
		start := gme.GameWeekStart(week + int64(off))
		row := WeekRow{Moment: cat.At(time.Unix(start+3600, 0).UTC()), Offset: off, Current: week+int64(off) == thisWeek,
			Past: week+int64(off) < thisWeek, Href: "/calendar?at=" + time.Unix(start, 0).In(gme.LocalZone()).Format(inputTime)}
		for i := range rules {
			rule := &rules[i]
			periods := catalog.WindowIntervals(rule, row.Starts, row.Ends, 4)
			if len(periods) == 0 {
				row.Closed++
				continue
			}
			cell := WindowCell{ID: rule.ID, Periods: periods}
			cell.All = len(periods) == 1 && periods[0].From <= row.Starts && periods[0].To >= row.Ends
			row.Windows = append(row.Windows, cell)
		}
		v.Weeks = append(v.Weeks, row)
	}
	return v
}
