package webpublic

// "This week": featured gates, featured event (missions that pay, Bazaar), Vortex over seven
// days, daily tasks, server clocks, 6★ picker, next week.

import (
	"html/template"
	"strconv"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/gme"
)

type payoutView struct {
	Name   string
	Energy string
	Amount string
	Mode   string
}

type offerView struct {
	Name  string
	Price string
	Limit string
}

type eventView struct {
	Name    string
	Token   string
	Lead    template.HTML
	Caption string
	Payouts []payoutView
	Offers  []offerView
	Count   string // "28 offers"
	More    string // "and 22 more offers"
	Hint    string
}

// vxNoteView is a line under a day of the Vortex: what else happens that day.
type vxNoteView struct {
	Text string
	Href string
}

// vxDayView is a day of the Vortex section: the same days, order and labels as the
// route above it, each the target of its stop.
type vxDayView struct {
	ID       string // "vx-3"
	Class    string // done, today; "quiet" without a dungeon
	ISO      string
	Day      string // "Thu 17"
	Today    bool
	Dungeons []string
	Notes    []vxNoteView
}

type vortexView struct {
	Lead string
	Days []vxDayView
	Has  bool // a dungeon rotates this week
}

// dailyTaskView is a daily task.
type dailyTaskView struct {
	Title  string
	Desc   string
	Note   string // what the game's sentence does not say (the Quest Explorer areas)
	Points string
	// Lang: "en" in a page of another language: the catalogue has the game's English title
	// and sentence only.
	Lang string
}

// dailyView holds today's tasks and their rollover.
type dailyView struct {
	Eyebrow string
	Count   string
	Tasks   []dailyTaskView
	Bonus   string
	Reset   resetView
}

type weekView struct {
	Lang string
	Lead string

	// The route: the days of the week, the rollover countdown, the dungeons open
	// every day and the countdown to the next game day.
	RouteEyebrow string
	Plate        template.HTML
	Route        routeView
	Always       []string
	AlwaysMore   string
	DailyLeft    template.HTML

	Anchors []anchorView

	GatesEyebrow string
	Gates        []versusRowView

	Event  *eventView
	Vortex vortexView
	Daily  dailyView

	Resets   []resetView
	Selector []unitRowView

	NextEyebrow string
	NextLead    template.HTML
	Sealed      *sealedView
	Next        []gateCardView
	Calendar    string
}

// maxOffers and maxAlways are what the page shows before "and N more".
const (
	maxOffers = 8
	maxAlways = 12
)

// zoneLabel returns the server time zone at the next Vortex midnight, by its abbreviation
// ("UTC", "CET", "CEST"; otherwise "UTC+0530").
func zoneLabel(nextMidnight int64) string {
	abbr, _ := gme.ZoneAbbrev(nextMidnight)
	return abbr
}

// eventOf returns the featured event, its missions that pay and its Bazaar.
func (c *pageCtx) eventOf(e *catalog.EventRef) *eventView {
	if e == nil {
		return nil
	}
	v := &eventView{Name: e.Name, Token: e.TokenName, Lead: c.rich("week.event.lead", e.TokenName),
		Caption: c.t("week.payouts.caption", e.TokenName), Hint: c.t("week.bazaar.hint", e.TokenName)}
	for _, p := range e.Payouts {
		row := payoutView{Name: c.names().Mission(p.Mission, p.MissionName), Amount: c.num(p.Amount), Mode: c.t("week.mode." + p.Mode), Energy: "—"}
		if m, ok := c.w.snap.Mission(p.Mission); ok && m.Energy > 0 {
			row.Energy = c.num(m.Energy)
		}
		if p.Mode != "each" && p.Mode != "daily" && p.Mode != "run" {
			row.Mode = p.Mode
		}
		v.Payouts = append(v.Payouts, row)
	}
	offers := c.w.snap.BazaarOffers(e.Token)
	for i, o := range offers {
		if i == maxOffers {
			break
		}
		row := offerView{Name: c.names().Offer(o), Price: c.num(o.Price)}
		if o.Limit > 0 {
			row.Limit = "×" + c.num(o.Limit)
		}
		v.Offers = append(v.Offers, row)
	}
	if n := len(offers); n > 0 {
		v.Count = c.count(n, "week.bazaar.offer1", "week.bazaar.offers")
		if n > maxOffers {
			v.More = c.t("week.bazaar.more", c.num(n-maxOffers))
		}
	}
	return v
}

// vortexOf returns the Vortex over the seven days of the week (server local day), one part
// per day as on the route.
func (c *pageCtx) vortexOf(today catalog.VortexDay) vortexView {
	v := vortexView{Lead: c.t("week.vortex.lead", zoneLabel(today.Next))}
	for day := 0; day < 7; day++ {
		at, iso, label := c.weekDay(day)
		d := vxDayView{ID: dayID(day), ISO: iso, Day: label, Today: day == today.Day}
		d.Dungeons = c.dayDungeons(day)
		v.Has = v.Has || len(d.Dungeons) > 0
		switch {
		case day < today.Day:
			d.Class = "done"
		case day == today.Day:
			d.Class = "today"
		}
		if len(d.Dungeons) == 0 {
			d.Class = strings.TrimSpace(d.Class + " quiet")
		}
		if day == 0 {
			d.Notes = append(d.Notes, vxNoteView{Text: c.t("route.newweek"), Href: "#gates"})
		}
		if day == today.Day && len(c.w.daily.Tasks) > 0 {
			d.Notes = append(d.Notes, vxNoteView{Text: c.count(len(c.w.daily.Tasks), "route.tasks1", "route.tasks"), Href: "#daily"})
		}
		if c.selectorOn(day, at) {
			d.Notes = append(d.Notes, vxNoteView{Text: c.t("route.selector"), Href: "#resets"})
		}
		v.Days = append(v.Days, d)
	}
	return v
}

// dailyOf returns the daily tasks, as the world collected them (no read here).
func (c *pageCtx) dailyOf(d catalog.DailyTasks) dailyView {
	v := dailyView{Eyebrow: c.t("week.gates.eyebrow", c.whenText(d.Next)),
		Reset: c.reset(c.t("reset.tasks"), d.Next, c.t("reset.tasks.what"))}
	for _, t := range d.Tasks {
		row := dailyTaskView{Title: t.Title, Desc: strings.TrimSpace(t.Desc), Points: c.t("week.daily.points", c.num(t.Points)), Lang: c.gameTextLang(false)}
		if t.Key == catalog.DailyTaskQuest {
			row.Note = c.t("week.daily.quest")
		}
		v.Tasks = append(v.Tasks, row)
	}
	if n := len(v.Tasks); n > 0 {
		v.Count = c.count(n, "week.daily.count1", "week.daily.count")
		if d.Bonus > 0 {
			v.Bonus = c.t("week.daily.bonus", c.num(d.Bonus))
		}
	}
	return v
}

// clocks returns the game clocks other than the weekly rollover.
func (c *pageCtx) clocks() []resetView {
	m := c.w.moment
	out := []resetView{}
	hunter := c.reset(c.t("calendar.hunter"), m.Hunter.Ends, "")
	hunter.Name = "#" + strconv.FormatInt(m.Hunter.Number, 10)
	out = append(out, hunter)
	colosseum := c.reset(c.t("calendar.colosseum"), m.Colosseum.Ends, "")
	colosseum.Name = m.Colosseum.Title
	out = append(out, colosseum)
	if m.Login != nil {
		out = append(out, c.reset(c.t("calendar.login"), m.Login.Ends, ""))
	}
	return out
}

func (c *pageCtx) week() built {
	m := c.w.moment
	v := weekView{Lang: c.lang, Lead: c.t("week.lead"), RouteEyebrow: c.t("week.eyebrow", c.weekRange(m.Starts, m.Ends)),
		Plate: c.countdown(m.Ends), DailyLeft: c.countdown(m.Vortex.Next),
		GatesEyebrow: c.t("week.gates.eyebrow", c.whenText(m.Ends)), Calendar: c.href("/calendar"),
		NextEyebrow: c.t("week.next.eyebrow", c.whenText(m.Ends))}
	// The route: the home's hero of the day stands on today's stop, as on the home page.
	var lead int32
	if ids := c.s.partyIDs(c.w); len(ids) > 0 {
		lead = ids[0]
	}
	v.Route = c.routeOf(lead, true)
	v.Always, v.AlwaysMore = c.alwaysDungeons()
	v.Anchors = []anchorView{
		{Href: "#gates", Icon: "sparkles", Label: c.t("week.nav.gates")},
		{Href: "#event", Icon: "party-popper", Label: c.t("week.nav.event")},
		{Href: "#vortex", Icon: "circle-dot", Label: c.t("week.nav.vortex")},
		{Href: "#daily", Icon: "list-ordered", Label: c.t("week.nav.daily")},
		{Href: "#resets", Icon: "clock", Label: c.t("week.nav.resets")},
		{Href: "#next", Icon: "calendar-days", Label: c.t("week.nav.next")},
		{Href: v.Calendar, Icon: "calendar-check", Label: c.t("nav.calendar")},
	}
	v.Gates = c.versusRows(c.featuredGates(), true)
	v.Event = c.eventOf(m.Event)
	v.Vortex = c.vortexOf(m.Vortex)
	v.Daily = c.dailyOf(c.w.daily)

	v.Resets = []resetView{
		c.reset(c.t("reset.weekly"), m.Ends, c.t("reset.weekly.what")),
		c.reset(c.t("reset.daily"), m.NextDaily, c.t("reset.daily.what")),
		c.reset(c.t("reset.vortex"), m.Vortex.Next, c.t("reset.vortex.what")),
		c.reset(c.t("reset.selector"), m.Selector.Next, c.t("reset.selector.what")),
	}
	v.Resets = append(v.Resets, c.clocks()...)
	for _, u := range m.Selector.Units {
		v.Selector = append(v.Selector, c.unitRow(u.ID, u.Name, u.Element, ""))
	}

	// Next week: its gates still sealed (the section itself is the link), then each of them.
	v.Sealed = c.sealed(false, false)
	from := &flagView{Icon: "calendar-days", Text: c.t("gate.from", c.shortDay(m.Ends)), Class: "gate-flag-next"}
	for _, ref := range m.Next {
		if g, ok := c.w.snap.Gate(ref.ID); ok {
			v.Next = append(v.Next, c.gateCard(g, false, from))
		}
	}
	if e := m.NextEvent; e != nil {
		v.NextLead = c.rich("week.next.event", e.Name, e.TokenName)
	}

	p := c.page("week", c.t("week.title"), c.t("week.lead"), nil)
	p.Data = v
	return built{name: "week", page: p, status: 200}
}
