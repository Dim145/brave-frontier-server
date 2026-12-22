package calendar

// The coming weeks (internal/diag, WeeksCheck): a timeline with the picture of each thing, and
// what is missing or overlaps, each with the page that fixes it.

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// planWeeks is the number of weeks of the timeline; pickBefore and pickAfter, those the picker
// offers around the current week.
const (
	planWeeks  = 6
	pickBefore = 4
	pickAfter  = 25
)

type planView struct {
	// Weeks are the columns, Rows the lines, Problems what to fix, in order.
	Weeks    []planWeek
	Rows     []planRow
	Problems []web.Todo
	// Pick: the weeks of the picker; Earlier and Later: the addresses around ("": none).
	Pick           []pickWeek
	Earlier, Later string
	// Now: the timeline starts at the current week. Unchecked: a source did not answer.
	Now       bool
	Unchecked bool
	// Missing: the files of the game that a line could not be read from.
	Missing []webadmin.NoGameFile
}

type planWeek struct {
	Label, Note, State string
	Now                bool
}

type planRow struct {
	Label, Icon, Href, Action string
	Cells                     [][]planItem
}

type planItem struct {
	Name, Note, Href, Src, Icon, State string
	Gap                                bool
}

type pickWeek struct {
	Value, Label string
	Selected     bool
}

var shortDays = [7]i18n.Msg{tr.N("Sun##day"), tr.N("Mon##day"), tr.N("Tue##day"), tr.N("Wed##day"), tr.N("Thu##day"), tr.N("Fri##day"), tr.N("Sat##day")}

// dayText writes "Mon 28 Dec", momentText "Fri 25 Dec at 18:00", server time.
func dayText(lang string, unix int64) string {
	t := gme.GameTime(unix)
	return shortDays[t.Weekday()].In(lang) + " " + i18n.DayMonth(t).In(lang)
}

func momentText(lang string, unix int64) string {
	return tr.T(lang, "%s at %s##day, time", dayText(lang, unix), gme.GameTime(unix).Format("15:04"))
}

// endText writes the end of a period: one that ends at midnight ends the day before.
func endText(lang string, unix int64) string {
	if gme.GameTime(unix).Format("15:04") == "00:00" {
		return tr.T(lang, "%s at midnight", dayText(lang, unix-1))
	}
	return momentText(lang, unix)
}

// periodText writes when an item starts and stops; empty: all week.
func periodText(lang string, from, until int64) string {
	switch {
	case from != 0 && until != 0:
		return tr.T(lang, "from %s to %s##period", momentText(lang, from), endText(lang, until))
	case from != 0:
		return tr.T(lang, "from %s##period", momentText(lang, from))
	case until != 0:
		return tr.T(lang, "until %s##period", endText(lang, until))
	}
	return ""
}

// art returns the address of the first picture that exists ("": none).
func (m *module) art(rels ...string) string {
	for _, rel := range rels {
		if rel != "" && m.cfg.HasContent != nil && m.cfg.HasContent(rel) {
			return "/content/" + rel
		}
	}
	return ""
}

func (m *module) gateArt(id string) string {
	n, _ := strconv.Atoi(id)
	g, ok := m.catalog().Gate(int32(n))
	if !ok {
		return ""
	}
	return m.art(g.RotationArt, g.Banner, g.Button)
}

// subjectArt returns the picture of what a window opens.
func (m *module) subjectArt(sub *diag.Subject, banners map[int32]string) string {
	banner := func(id int32) string {
		if b := banners[id]; b != "" {
			return m.art("dungeon/"+b, "area/"+b)
		}
		return ""
	}
	switch sub.Kind {
	case diag.SubjectGate:
		return m.gateArt(strconv.Itoa(int(sub.ID)))
	case diag.SubjectDungeon:
		return banner(sub.ID)
	case diag.SubjectMission:
		x, _ := m.catalog().Mission(sub.ID)
		return banner(x.Dungeon)
	}
	for _, d := range m.catalog().DungeonsOf(sub.ID) {
		if src := banner(d.ID); src != "" {
			return src
		}
	}
	return ""
}

// weekHref is the address of the calendar from the week of start.
func weekHref(start int64) string { return "/calendar?at=" + gme.GameTime(start).Format(time.DateOnly) }

// plan returns the timeline from the week of at; nil when the diagnostics are absent.
func (m *module) plan(r *http.Request, c *webadmin.Ctx, now, at time.Time) *planView {
	if m.cfg.Diag == nil {
		return nil
	}
	res, err := m.cfg.Diag.WeeksCheck(r.Context(), at, planWeeks, now)
	if err != nil {
		if m.cfg.Log != nil {
			m.cfg.Log.Warn("calendar: weeks", "error", err)
		}
		return nil
	}
	lang := c.Lang
	write := c.Account.Can(adminauth.PermContentWrite)
	present, first := gme.GameWeekAt(now.Unix()), res.Weeks[0].Week
	v := &planView{Now: first == present, Unchecked: len(res.Unchecked) > 0,
		Earlier: weekHref(gme.GameWeekStart(first - planWeeks + 1)), Later: weekHref(gme.GameWeekStart(first + planWeeks - 1))}
	// The week shown is in the list even far from today; the weeks between are not.
	var weeks []int64
	for w := present - pickBefore; w <= present+pickAfter; w++ {
		weeks = append(weeks, w)
	}
	if first < weeks[0] {
		weeks = append([]int64{first}, weeks...)
	} else if first > weeks[len(weeks)-1] {
		weeks = append(weeks, first)
	}
	for _, w := range weeks {
		start := gme.GameWeekStart(w)
		p := pickWeek{Value: gme.GameTime(start).Format(time.DateOnly), Label: c.T("Week of %s", dayText(lang, start)), Selected: w == first}
		if w == present {
			p.Label = c.T("This week, from %s", dayText(lang, start))
		}
		if y := gme.GameTime(start).Year(); y != gme.GameTime(now.Unix()).Year() {
			p.Label += " " + strconv.Itoa(y)
		}
		v.Pick = append(v.Pick, p)
	}

	// What a finding says of an item: the gate or the event it names, in the weeks it touches.
	trouble := map[string]bool{}
	for _, f := range res.Findings {
		v.Problems = append(v.Problems, m.problem(c, f, now.Unix(), write))
		if f.Code == "weeks.gate_closed" || f.Code == "weeks.event_closed" {
			trouble[f.Code+f.Facts.ID] = true
		}
	}

	var banners map[int32]string
	if m.cfg.Banners != nil {
		banners = m.cfg.Banners()
	}
	rows := []planRow{
		{Label: c.T("Summons"), Icon: "sparkles", Href: "/rotation", Action: c.T("Change the rotation")},
		{Label: c.T("Event"), Icon: "party-popper", Href: "/events", Action: c.T("See the events")},
		{Label: c.T("Openings"), Icon: "lock-open", Href: "/missions/open", Action: c.T("Open or close something")},
		{Label: c.T("Gifts"), Icon: "gift", Href: "/gifts/new", Action: c.T("Prepare a gift")},
		{Label: c.T("Theme"), Icon: "palette", Href: "/themes", Action: c.T("See the themes")},
		{Label: c.T("Scheduled changes"), Icon: "clock", Href: "/overlay/scheduled", Action: c.T("See them all")},
	}
	kinds := map[string]int{diag.ItemOpening: 2, diag.ItemGift: 3, diag.ItemTheme: 4, diag.ItemScheduled: 5}
	for i := range rows {
		rows[i].Cells = make([][]planItem, len(res.Weeks))
	}
	// A line whose source could not be read says so: it is not an empty week.
	unread := map[string]bool{}
	for _, u := range res.Unchecked {
		unread[u.Check] = true
		if x, ok := c.NoGameFile(res.Errors[u.Check]); ok {
			v.Missing = append(v.Missing, x)
		}
	}
	gap := func(source, name, note, href string) []planItem {
		if unread[source] {
			name, note = c.T("Could not be read"), c.T("see why")
		}
		return []planItem{{Name: name, Note: note, Href: href, Gap: true}}
	}
	scheduled := false
	for i, w := range res.Weeks {
		start, end := int64(w.Start), int64(w.End)
		col := planWeek{Label: dayText(lang, start), Now: w.Current, State: web.StateScheduled}
		switch {
		case w.Current:
			col.State, col.Label = web.StateLive, c.T("This week")
			col.Note = c.T("today, %s", dayText(lang, now.Unix()))
		case w.Week < present:
			col.State = web.StateEnded
		case w.Week == present+1:
			days := int((start - now.Unix() + 86399) / 86400)
			col.Note = tr.Plural(lang, days, "in %d day", "in %d days", days)
		}
		v.Weeks = append(v.Weeks, col)
		state := func(from, until int64) string {
			switch n := now.Unix(); {
			case until != 0 && until <= n:
				return web.StateEnded
			case w.Current && from > n:
				return web.StateScheduled
			case w.Current && until != 0 && until < end && until-n < 2*86400:
				return web.StateEnding
			}
			return ""
		}
		for _, g := range w.Gates {
			it := planItem{Name: g.Name, Href: "/gates/" + g.ID, Src: m.gateArt(g.ID), Icon: "sparkles"}
			if trouble["weeks.gate_closed"+g.ID] {
				it.State = web.StateFix
			}
			rows[0].Cells[i] = append(rows[0].Cells[i], it)
		}
		if len(w.Gates) == 0 && w.Week >= present {
			rows[0].Cells[i] = gap("gates", c.T("No featured gate"), c.T("fill this week"), "/rotation")
		}
		if e := w.Event; e != nil {
			it := planItem{Name: e.Name, Href: "/events?week=" + gme.GameTime(start).Format(time.DateOnly), Icon: "party-popper", Src: m.art(diag.TokenPicture(e.ID))}
			if trouble["weeks.event_closed"+e.ID] {
				it.State = web.StateFix
			}
			rows[1].Cells[i] = []planItem{it}
		} else if w.Week >= present {
			rows[1].Cells[i] = gap("events", c.T("No event"), c.T("plan one"), "/events")
		}
		for _, x := range w.Items {
			from, until := int64(x.From), int64(x.Until)
			it := planItem{Name: x.Name, Note: periodText(lang, from, until), State: state(from, until)}
			switch x.Kind {
			case diag.ItemOpening:
				it.Icon, it.Src, it.Href = "map", m.subjectArt(x.Subject, banners), "/missions/open?what="+x.ID
				if !c.Opens(it.Href) {
					it.Href = "/missions/rules"
				}
				if x.More > 0 {
					it.Name = tr.Plural(lang, x.More, "%s and %d more", "%s and %d more", x.Name, x.More)
				}
			case diag.ItemGift:
				it.Icon, it.Src, it.Href, it.Note = "gift", m.art("common/gift_thum.png"), "/gifts/campaigns/"+x.ID, momentText(lang, from)
				if from <= now.Unix() {
					it.State = web.StateEnded
				}
			case diag.ItemTheme:
				it.Icon, it.Href = "palette", "/themes/"+x.ID
			default:
				it.Icon, it.Href, it.Note, scheduled = "clock", "/overlay/scheduled", momentText(lang, from), true
			}
			n := kinds[x.Kind]
			rows[n].Cells[i] = append(rows[n].Cells[i], it)
		}
	}
	if !scheduled {
		rows = rows[:5]
	}
	if !write {
		for i := range rows {
			rows[i].Href = ""
		}
	}
	v.Rows = rows
	return v
}

var problemIcons = map[string]string{"gates": "sparkles", "events": "party-popper", "gifts": "gift", "themes": "palette"}

var problemActions = map[string]i18n.Msg{
	"edit_rotation": tr.N("Fill the rotation"), "open_gate": tr.N("Open this gate"), "edit_events": tr.N("Plan an event"),
	"see_event": tr.N("See the event"), "see_campaign": tr.N("Move one"), "edit_theme": tr.N("Change the dates"),
}

// problem writes a finding of the weeks in the reader's language.
func (m *module) problem(c *webadmin.Ctx, f diag.Finding, now int64, write bool) web.Todo {
	lang, x := c.Lang, f.Facts
	at := int64(x.At)
	t := web.Todo{Severity: string(f.Severity), Icon: problemIcons[f.Module], What: f.Text, When: c.T("from %s##period", dayText(lang, at))}
	if at <= now {
		t.When = c.T("now##when")
	}
	if f.Action != nil && write {
		t.Href, t.Action = f.Action.Path, f.Action.Label
		if a, ok := problemActions[f.Action.ID]; ok {
			t.Action = c.Text(a)
		}
	}
	n := int(x.Count)
	switch f.Code {
	case "weeks.no_gate":
		t.What = tr.Plural(lang, n, "%d week without a featured gate", "%d weeks without a featured gate", n)
		t.Why = c.T("Players will only have the gates that are there all year round.")
	case "weeks.no_event":
		t.What = tr.Plural(lang, n, "%d week without an event", "%d weeks without an event", n)
		t.Why = c.T("Players will have no event token to earn and no event Bazaar.")
	case "weeks.gate_closed":
		t.What = c.T("“%s” is featured, but closed", x.Name)
		t.Why = c.T("The window “%s” closes it all week: nobody will be able to summon there.", x.Message)
		if x.Reason == "partly" {
			t.Why = c.T("The window “%s” closes it part of the week.", x.Message)
		}
	case "weeks.event_closed":
		t.What = c.T("Nobody will be able to play “%s”", x.Name)
		switch x.Reason {
		case "no_mission":
			t.Why = c.T("No mission pays its token.")
		case "unknown":
			t.Why = c.T("Its missions do not exist in the game.")
		default:
			t.Why = c.T("All the missions that pay its token are closed that week.")
		}
	case "weeks.themes_overlap":
		if len(x.Items) == 2 {
			t.What = c.T("“%s” and “%s” have the same dates", x.Items[0].Name, x.Items[1].Name)
		}
		t.Why = c.T("They have the same priority: the game will show the one that started last.")
		if x.Name != "" {
			t.Why = c.T("The game will only show “%s”, which has the higher priority.", x.Name)
		}
	case "weeks.gifts_same_day":
		names := make([]string, len(x.Items))
		for i, it := range x.Items {
			names[i] = it.Name
		}
		t.What = c.T("%d gifts go out on the same day", n)
		t.Why, t.When = strings.Join(names, ", "), dayText(lang, at)
	}
	return t
}

// guide returns what Karl says of the weeks shown.
func (v *planView) guide(c *webadmin.Ctx) (line, mood string) {
	for _, p := range v.Problems {
		if p.Severity != web.SeverityInfo {
			return c.T("Start with this: %s.", p.What), web.MoodWorried
		}
	}
	if v.Unchecked {
		return c.T("I could not read everything: look at the details below."), web.MoodNeutral
	}
	return c.T("These weeks are in order. Prepare the next ones without hurry."), web.MoodHappy
}
