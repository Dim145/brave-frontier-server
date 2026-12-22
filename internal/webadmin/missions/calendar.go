package missions

// The "Vortex calendar" page (batch V5, /missions/vortex/calendar): a year of rules.json at a
// glance. One row per Vortex dungeon and per summon gate that the windows and rotations
// reach, grouped as in the game (category › area › dungeon), one column per week; a cell says
// whether the row is open all week, part of it, or not at all, as the game reckons it
// (forge.RulesSnapshot.Plan: the windows of the dungeon and of its area, their rotations,
// the featured week of X35). Then each rotation and its next periods. Read only: windows
// and rotations are written on the Rules page.

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// calendarWeeks is the number of week columns (a year and a week).
const calendarWeeks = 53

// calendarPeriods is the number of periods shown for each rotation.
const calendarPeriods = 8

var monthShort = []i18n.Msg{tr.N("Jan"), tr.N("Feb"), tr.N("Mar"), tr.N("Apr"), tr.N("May"), tr.N("Jun"), tr.N("Jul"),
	tr.N("Aug"), tr.N("Sep"), tr.N("Oct"), tr.N("Nov"), tr.N("Dec")}

// planKinds are the labels of the kinds of windows (forge.PlanRow.Kinds).
var planKinds = map[string]i18n.Msg{"dates": tr.N("dates"), "weekly": tr.N("days of the week"),
	"daily": tr.N("hours of the day"), "monthly": tr.N("days of the month"), "yearly": tr.N("season"),
	"rotation": tr.N("rotation")}

type calWeek struct {
	Start   int64
	Day     string // day of the month of its Monday
	Month   string // the month's short name, on the first week of a month
	Current bool   // holds the instant of the page
}

type calCell struct {
	State string // "full", "part" or "" (codes)
	Hours int64  // open hours in the week
}

type calRow struct {
	Name     string
	Href     string
	ID       int32
	Kinds    []i18n.Msg
	Rules    []string
	Featured bool
	AreaName string // a dungeon's area, when its name differs from the dungeon's
	AreaHref string
	OpenNow  bool
	Change   int64 // the next opening or closing in the period (0: none)
	Cells    []calCell
}

// calGroup is a Vortex category and the rows of its areas (Root: the areas at the root).
type calGroup struct {
	ID       int32
	Category string
	Href     string
	Root     bool
	Rows     []calRow
}

type calPeriod struct {
	From, To int64
	Items    []string
	Current  bool
}

type calRotation struct {
	ID      string
	Every   string
	Slots   int32
	Pool    int
	Periods []calPeriod
}

type calendarView struct {
	Tabs      []tab
	At        instant
	Zone      string
	From      int64
	Weeks     []calWeek
	Groups    []calGroup
	Dungeons  int // rows of the groups
	Gates     []calRow
	Rotations []calRotation
	Prev      string
	Next      string
	Today     string
}

// mondayOf returns the local midnight that starts the Monday of t's week.
func mondayOf(t time.Time) time.Time {
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
}

// cellsOf folds a row's open stretches into the week columns.
func cellsOf(open []forge.Stretch, weeks []calWeek, to int64) []calCell {
	cells := make([]calCell, len(weeks))
	for i, w := range weeks {
		end := to
		if i+1 < len(weeks) {
			end = weeks[i+1].Start
		}
		var covered int64
		for _, s := range open {
			if from, until := max(s.From, w.Start), min(s.To, end); until > from {
				covered += until - from
			}
		}
		switch {
		case covered >= end-w.Start:
			cells[i] = calCell{State: "full", Hours: covered / 3600}
		case covered > 0:
			cells[i] = calCell{State: "part", Hours: covered / 3600}
		}
	}
	return cells
}

// openAt reports whether t is in one of the stretches, and the next edge after t (0: none).
func openAt(open []forge.Stretch, t int64) (bool, int64) {
	for _, s := range open {
		switch {
		case t < s.From:
			return false, s.From
		case t < s.To:
			return true, s.To
		}
	}
	return false, 0
}

func (m *module) vortexCalendar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	zone := gme.LocalZone()
	v := calendarView{Tabs: m.tabs("/missions/vortex/calendar"), At: m.instantOf(q.Get("at")), Zone: zone.String()}
	start := mondayOf(time.Unix(v.At.At, 0).In(zone))
	if raw := q.Get("from"); raw != "" {
		if d, err := time.ParseInLocation("2006-01-02", raw, zone); err == nil {
			start = mondayOf(d)
		}
	}
	link := func(t time.Time) string {
		href := "/missions/vortex/calendar?from=" + t.Format("2006-01-02")
		if v.At.Simulated {
			href += v.At.Amp
		}
		return href
	}
	v.From = start.Unix()
	v.Prev, v.Next = link(start.AddDate(0, 0, -91)), link(start.AddDate(0, 0, 91))
	v.Today = link(mondayOf(time.Unix(v.At.At, 0).In(zone)))
	end := start.AddDate(0, 0, 7*calendarWeeks)
	for i := 0; i < calendarWeeks; i++ {
		d := start.AddDate(0, 0, 7*i)
		wk := calWeek{Start: d.Unix(), Day: strconv.Itoa(d.Day())}
		if i == 0 || d.Day() <= 7 {
			wk.Month = monthShort[d.Month()-1].In(c.Lang)
		}
		wk.Current = v.At.At >= d.Unix() && v.At.At < d.AddDate(0, 0, 7).Unix()
		v.Weeks = append(v.Weeks, wk)
	}

	rules := forge.Rules
	if m.live.Rules != nil {
		rules = m.live.Rules
	}
	snap := rules()
	cat := m.catalog()
	row := func(p forge.PlanRow) calRow {
		out := calRow{ID: p.ID, Rules: p.Rules, Featured: p.Featured, Cells: cellsOf(p.Open, v.Weeks, end.Unix())}
		out.OpenNow, out.Change = openAt(p.Open, v.At.At)
		for _, k := range p.Kinds {
			out.Kinds = append(out.Kinds, planKinds[k])
		}
		kind := "dungeon"
		if p.Gate {
			kind = "gate"
		}
		if t := m.targetsOf(kind, []int32{p.ID}); len(t) == 1 {
			out.Name, out.Href = t[0].Name, t[0].Href
		}
		return out
	}
	byCategory := map[int32]int{}
	for _, p := range snap.Plan(start.Unix(), end.Unix()) {
		if p.Gate {
			v.Gates = append(v.Gates, row(p))
			continue
		}
		i, ok := byCategory[p.Parent]
		if !ok {
			g := calGroup{ID: p.Parent, Root: p.Parent == 0}
			if a, ok := cat.Area(p.Parent); ok && !g.Root {
				g.Category, g.Href = a.Name, "/missions?zone="+strconv.Itoa(int(p.Parent))
			} else if !g.Root {
				g.Category = "#" + strconv.Itoa(int(p.Parent))
			}
			i = len(v.Groups)
			byCategory[p.Parent] = i
			v.Groups = append(v.Groups, g)
		}
		cr := row(p)
		if a, ok := cat.Area(p.Area); ok && a.Name != cr.Name {
			cr.AreaName, cr.AreaHref = a.Name, "/missions?zone="+strconv.Itoa(int(p.Area))
		}
		v.Groups[i].Rows = append(v.Groups[i].Rows, cr)
		v.Dungeons++
	}
	// The root first, then the categories in the order of their ids.
	slices.SortStableFunc(v.Groups, func(a, b calGroup) int {
		switch {
		case a.Root != b.Root:
			if a.Root {
				return -1
			}
			return 1
		}
		return int(a.ID) - int(b.ID)
	})

	if snap != nil {
		for _, rot := range snap.Rotations {
			cr := calRotation{ID: rot.ID, Every: everyText(c, rot.Unit, rot.Every), Slots: rot.Slots, Pool: len(rot.Pool)}
			for _, p := range snap.RotationPeriods(rot.ID, v.At.At, calendarPeriods) {
				cp := calPeriod{From: p.From, To: p.To, Current: v.At.At >= p.From && v.At.At < p.To}
				for _, i := range p.Items {
					cp.Items = append(cp.Items, rotationItemName(m, rot.Pool[i], i))
				}
				cr.Periods = append(cr.Periods, cp)
			}
			v.Rotations = append(v.Rotations, cr)
		}
	}
	p := m.page(r, c, c.T("Vortex calendar"), web.Crumb{Label: c.T("Vortex"), Href: "/missions/vortex"}, web.Crumb{Label: c.T("Vortex calendar")})
	p.Lead = c.T("When each dungeon of the Vortex and each gate with hours opens, week by week.")
	webadmin.Guide(p, c.T("Look for the empty weeks: they are the ones where players get bored."), web.MoodNeutral)
	p.Data = v
	m.render(w, r, http.StatusOK, "vortex-calendar", p)
}

// everyText is the length of a rotation's period, in the language of the request.
func everyText(c *webadmin.Ctx, unit byte, n int32) string {
	switch unit {
	case 'w':
		return c.T("%d week(s)", n)
	case 'm':
		return c.T("%d month(s)", n)
	}
	return c.T("%d day(s)", n)
}

// rotationItemName names an item of a rotation's pool: its label, otherwise its first target.
func rotationItemName(m *module, item forge.RotationItem, i int) string {
	if item.Label != "" {
		return item.Label
	}
	t := item.Targets
	for _, kind := range []struct {
		code string
		ids  []int32
	}{{"zone", t.Areas}, {"dungeon", t.Dungeons}, {"gate", t.Gates}, {"mission", t.Missions}} {
		if len(kind.ids) > 0 {
			return m.targetsOf(kind.code, kind.ids[:1])[0].Name
		}
	}
	return "#" + strconv.Itoa(i+1)
}
