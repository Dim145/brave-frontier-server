package webpublic

// The week as a route: one stop per day of the game week, then the weekly rollover.
// A reusable part (template "p-route" in _route.html, style in public-week.css): the home page
// shows it, and /week as its centrepiece, each day leading to that day in the Vortex
// section below. The position of today comes from a class on the list (at-0 to at-7), never
// from an inline style.

import (
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/web"
)

// routeStopView is a stop of the route.
type routeStopView struct {
	Class string // done, today, quiet, next (combined: "done quiet")
	ISO   string // the day, for <time datetime>
	Day   string // "Mon 14"
	Title string
	Text  string
	Href  string // "": no link
	// Sprite: the small idle sprite standing on today (the first unit of the party); nil: none.
	Sprite *spriteRef
	Still  string
	Here   string // "You are here", on today
	Door   bool   // the rollover: a sealed door
}

// routeView is the route of a week.
type routeView struct {
	Label string // accessible name of the list
	At    string // "at-3": the gold line runs to this stop
	Class string // "route-lg" on /week: larger, the line drawn once on load
	Stops []routeStopView
}

// routeDungeons is the most dungeon names a stop lists.
const routeDungeons = 2

// weekDay returns day (0: Monday) of the current game week: the middle of that server local
// day, its date and its label ("Mon 14"), the same on the route and in the Vortex of /week.
func (c *pageCtx) weekDay(day int) (at int64, iso, label string) {
	m := c.w.moment
	at = m.Vortex.Next - 43200 + int64(day-m.Vortex.Day)*86400 // the middle of the day
	local := web.InZone(at)
	return at, local.Format("2006-01-02"), c.t("day."+strconv.Itoa(day)) + " " + strconv.Itoa(local.Day())
}

// dayDungeons returns the names of the Vortex dungeons open on day (0: Monday) of the current
// week, in the page language; computed once per page for the route and the Vortex section.
func (c *pageCtx) dayDungeons(day int) []string {
	if !c.daysDone {
		for d := range c.days {
			at, _, _ := c.weekDay(d)
			for _, dg := range c.w.snap.Week(time.Unix(at, 0)).Vortex.Dungeons {
				c.days[d] = append(c.days[d], c.names().Dungeon(dg.ID, dg.Name))
			}
		}
		c.daysDone = true
	}
	return c.days[day]
}

// selectorOn reports whether the 6★ picker changes during the day whose middle is at, after
// Monday (the new week already says it).
func (c *pageCtx) selectorOn(day int, at int64) bool {
	sel := c.w.moment.Selector.Next
	return day > 0 && sel > 0 && sel >= at-43200 && sel < at+43200
}

// alwaysDungeons returns the Vortex dungeons open every day, maxAlways at most, and "and N
// more" beyond.
func (c *pageCtx) alwaysDungeons() (names []string, more string) {
	always := c.w.moment.Vortex.Always
	for i, d := range always {
		if i == maxAlways {
			return names, c.t("week.vortex.more", c.num(len(always)-maxAlways))
		}
		names = append(names, c.names().Dungeon(d.ID, d.Name))
	}
	return names, ""
}

// dayID is the id of the part of the Vortex section of /week for day (0: Monday).
func dayID(day int) string { return "vx-" + strconv.Itoa(day) }

// route returns the route of the current week (home page). lead: the unit standing on today
// (0: none).
func (c *pageCtx) route(lead int32) routeView { return c.routeOf(lead, false) }

// routeOf returns the route of the current week. onWeek: the route of /week, where each day
// leads to its part of the Vortex section and the rollover to the next week's section, on the
// same page.
func (c *pageCtx) routeOf(lead int32, onWeek bool) routeView {
	m := c.w.moment
	today := m.Vortex.Day
	v := routeView{Label: c.t("route.label"), At: "at-" + strconv.Itoa(today)}
	if onWeek {
		v.Class = "route-lg"
	}
	for day := 0; day < 7; day++ {
		at, iso, label := c.weekDay(day)
		s := routeStopView{ISO: iso, Day: label}
		names := c.dayDungeons(day)
		names = names[:min(len(names), routeDungeons)]
		var notes []string
		if day == 0 {
			s.Title = c.t("route.newweek")
			if n := len(c.featuredGates()); n > 0 {
				notes = append(notes, c.count(n, "route.gates1", "route.gates"))
			}
			if m.Event != nil {
				notes = append(notes, m.Event.Name)
			}
			s.Href = c.href("/week#gates")
			if len(names) > 0 {
				notes = append(notes, strings.Join(names, ", "))
			}
		} else if len(names) > 0 {
			s.Title = strings.Join(names, ", ")
			notes = append(notes, c.t("route.vortex"))
			s.Href = c.href("/week#vortex")
		}
		if c.selectorOn(day, at) {
			if s.Title == "" {
				s.Title = c.t("route.selector")
				s.Href = c.href("/week#resets")
			} else {
				notes = append(notes, c.t("route.selector"))
			}
		}
		s.Text = strings.Join(notes, dot)
		var cls []string
		switch {
		case day < today:
			cls = append(cls, "done")
		case day == today:
			cls = append(cls, "today")
			s.Here = c.t("route.here")
			if lead != 0 {
				if info := c.s.battles.info(lead, c.now); info.ok {
					l := info.layout[seqIdle]
					s.Sprite, s.Still = &spriteRef{Src: battleSrc(lead, seqIdle), W: l.W, H: l.H}, battleStillSrc(lead)
				}
			}
		}
		// Today without a Vortex dungeon: the daily tasks of the day.
		if day == today && s.Title == "" && len(c.w.daily.Tasks) > 0 {
			var tasks []string
			for _, t := range c.w.daily.Tasks {
				tasks = append(tasks, t.Title)
			}
			s.Title, s.Href = c.count(len(tasks), "route.tasks1", "route.tasks"), c.href("/week#daily")
			s.Text = strings.Join(tasks, ", ")
		}
		if s.Title == "" {
			cls = append(cls, "quiet")
			if day != today {
				s.Title = c.t("route.quiet")
			} else {
				s.Title = c.t("route.today")
			}
		}
		s.Class = strings.Join(cls, " ")
		if onWeek {
			s.Href = "#" + dayID(day)
		}
		v.Stops = append(v.Stops, s)
	}
	roll := c.rolloverStop(m.Week)
	if onWeek {
		roll.Href = "#next"
	}
	v.Stops = append(v.Stops, roll)
	return v
}

// rolloverStop is the last stop: the weekly rollover, next week's gates behind a door.
func (c *pageCtx) rolloverStop(w catalog.Week) routeStopView {
	t := time.Unix(w.Ends, 0).UTC()
	local := web.InZone(w.Ends)
	s := routeStopView{Class: "next", ISO: t.Format(time.RFC3339), Day: c.weekday(local) + " " + strconv.Itoa(local.Day()), Door: true, Href: c.href("/week#next")}
	s.Title = c.t("route.rollover")
	var notes []string
	if len(w.Next) > 0 {
		s.Title = w.Next[0].Title
		if more := len(w.Next) - 1; more > 0 {
			notes = append(notes, c.t("gate.more", c.num(more)))
		}
	}
	if e := w.NextEvent; e != nil {
		notes = append(notes, e.Name)
	}
	if len(notes) == 0 {
		notes = append(notes, c.t("route.rollover"))
	}
	s.Text = strings.Join(notes, dot)
	return s
}
