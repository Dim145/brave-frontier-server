package webpublic

// Calendar, announcements, server status and free pages.

import (
	"context"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/web"
)

// Weeks shown by the calendar, around the current week.
const (
	weeksBefore = 4
	weeksAfter  = 12
)

type linkView struct {
	Title string
	Href  string
}

type calendarRow struct {
	Range   string
	ISO     string
	Current bool
	Past    bool
	Gates   []calendarGate
	Event   string
	Token   string
	Marked  bool // the chosen gate is featured this week (batch 132b)
}

// calendarGate is a featured gate of a week; Marked: the chosen gate.
type calendarGate struct {
	Title  string
	Href   string
	Marked bool
}

// calendarPick is the chosen gate (?gate=), its weeks in the calendar and the next one.
type calendarPick struct {
	Title string
	Href  string
	Weeks int
	Next  template.HTML
	Clear string
}

type calendarView struct {
	Lang     string
	Rows     []calendarRow
	Clocks   []resetView
	Week     string
	Action   string
	LangCode string
	Options  []optionView // the rotating gates of the calendar
	Pick     *calendarPick
}

// calendarGateParam returns the chosen gate of the calendar (batch 132b): a rotating gate the
// site shows; 0 otherwise.
func (c *pageCtx) calendarGateParam(v url.Values) int32 {
	id, ok := parseID(v.Get("gate"))
	if !ok {
		return 0
	}
	if st, ok := c.w.gateStates()[id]; ok && st.Visible() && st.Rotating {
		return id
	}
	return 0
}

func (c *pageCtx) calendar(gate int32) built {
	m := c.w.moment
	v := calendarView{Lang: c.lang, Week: c.href("/week"), Clocks: c.clocks(), Action: "/calendar"}
	if c.lang != c.s.cfg.Lang {
		v.LangCode = c.lang
	}
	titles := map[int32]string{}
	var next int64
	weeks := 0
	for _, w := range c.w.snap.Weeks(m.Number-weeksBefore, m.Number+weeksAfter) {
		row := calendarRow{Range: c.weekRangeShort(w.Starts, w.Ends), ISO: time.Unix(w.Starts, 0).UTC().Format(time.RFC3339),
			Current: w.Number == m.Number, Past: w.Number < m.Number}
		for _, g := range w.Featured {
			marked := gate != 0 && g.ID == gate
			row.Gates = append(row.Gates, calendarGate{Title: g.Title, Href: c.gateHref(g.ID), Marked: marked})
			if st, ok := c.w.gateStates()[g.ID]; ok && st.Visible() {
				titles[g.ID] = g.Title
			}
			if marked {
				row.Marked = true
				weeks++
				if next == 0 && w.Number > m.Number {
					next = w.Starts
				}
			}
		}
		if e := w.Event; e != nil {
			row.Event, row.Token = e.Name, e.TokenName
		}
		v.Rows = append(v.Rows, row)
	}
	// The gate choice: those that become featured in these weeks, by title.
	ids := slices.Collect(maps.Keys(titles))
	slices.SortFunc(ids, func(a, b int32) int { return strings.Compare(catalog.Fold(titles[a]), catalog.Fold(titles[b])) })
	v.Options = append(v.Options, optionView{Value: "", Label: c.t("calendar.gate.any"), Selected: gate == 0})
	for _, id := range ids {
		v.Options = append(v.Options, optionView{Value: itoa(int(id)), Label: titles[id], Selected: id == gate})
	}
	var q url.Values
	if gate != 0 {
		g, _ := c.w.snap.Gate(gate)
		pick := &calendarPick{Title: g.Title, Href: c.gateHref(gate), Weeks: weeks, Clear: c.href("/calendar")}
		if next > 0 {
			pick.Next = c.day(next)
		}
		v.Pick = pick
		q = url.Values{"gate": {itoa(int(gate))}}
	}
	p := c.page("calendar", c.t("calendar.title"), c.t("calendar.lead"), q)
	p.Data = v
	return built{name: "calendar", page: p, status: 200}
}

type postView struct {
	Anchor string
	Lang   string // the language of its text, when it is not the list's ("": the list's)
	Title  string
	ISO    string
	Day    string
	Month  string
	When   template.HTML
	Body   template.HTML
}

type newsView struct {
	Lang  string
	Posts []postView
	// The announcements by month (batch 132b): the month shown, the months that have some (the
	// most recent first, each with its count), the neighbouring more recent and older months.
	Month  string
	Months []monthLinkView
	Newer  string
	Older  string
}

type monthLinkView struct {
	Label   string
	Count   string
	Href    string
	Current bool
}

// postMonth returns the month of an announcement ("2026-11", server time zone); "" without a
// date.
func postMonth(p Post) string {
	if p.Start <= 0 {
		return ""
	}
	return web.InZone(p.Start).Format("2006-01")
}

// newsMonths returns the months of the dated announcements, most recent first, and their count.
func newsMonths(posts []Post) ([]string, map[string]int) {
	counts := map[string]int{}
	for _, p := range posts {
		if m := postMonth(p); m != "" {
			counts[m]++
		}
	}
	months := slices.Sorted(maps.Keys(counts))
	slices.Reverse(months)
	return months, counts
}

// newsMonthParam returns the requested month (?month=) if it has announcements and is not the
// most recent (the default page); "" otherwise.
func (c *pageCtx) newsMonthParam(v url.Values) string {
	m := v.Get("month")
	months, counts := newsMonths(c.w.posts)
	if counts[m] == 0 || m == months[0] {
		return ""
	}
	return m
}

// newsHref returns the link to an announcement, in the page of its month.
func (c *pageCtx) newsHref(p Post) string {
	anchor := "#post-" + itoa(int(p.ID))
	m := postMonth(p)
	if months, _ := newsMonths(c.w.posts); m == "" || len(months) == 0 || m == months[0] {
		return c.href("/news" + anchor)
	}
	return c.hrefIn(c.lang, "/news", url.Values{"month": {m}}) + anchor
}

// monthLabel returns "November 2026", "novembre 2026".
func (c *pageCtx) monthLabel(m string) string {
	t, err := time.Parse("2006-01", m)
	if err != nil {
		return m
	}
	return c.monthLong(t.Month()) + " " + strconv.Itoa(t.Year())
}

// news returns the announcements of a month (by default the most recent, with the undated
// announcements).
func (c *pageCtx) news(month string) built {
	v := newsView{Lang: c.lang}
	months, counts := newsMonths(c.w.posts)
	show := month
	if show == "" && len(months) > 0 {
		show = months[0]
	}
	monthHref := func(m string) string {
		if m == months[0] {
			return c.href("/news")
		}
		return c.hrefIn(c.lang, "/news", url.Values{"month": {m}})
	}
	for i, m := range months {
		v.Months = append(v.Months, monthLinkView{Label: c.monthLabel(m), Count: c.num(counts[m]), Href: monthHref(m), Current: m == show})
		if m == show {
			v.Month = c.monthLabel(m)
			if i > 0 {
				v.Newer = monthHref(months[i-1])
			}
			if i+1 < len(months) {
				v.Older = monthHref(months[i+1])
			}
		}
	}
	for _, p := range c.w.posts {
		if pm := postMonth(p); pm != show && !(pm == "" && month == "") {
			continue
		}
		title, body, in := p.in(c.lang)
		post := postView{Anchor: "post-" + itoa(int(p.ID)), Title: c.frText(title), Body: body}
		if in != "en" {
			post.Lang = in
		}
		if p.Start > 0 {
			t := web.InZone(p.Start)
			post.ISO, post.Day, post.Month, post.When = t.Format("2006-01-02"), t.Format("02"), c.monthShort(t.Month()), c.when(p.Start)
		}
		v.Posts = append(v.Posts, post)
	}
	var q url.Values
	if month != "" {
		q = url.Values{"month": {month}}
	}
	p := c.page("news", c.t("news.title"), c.t("news.lead"), q)
	p.Data = v
	return built{name: "news", page: p, status: 200}
}

type statusView struct {
	Lang     string
	Players  string
	Active   string
	Sessions string
	Now      template.HTML
	Daily    resetView
	Weekly   resetView
	Started  template.HTML
	Catalog  string
}

func (c *pageCtx) statusPage(ctx context.Context) built {
	st := c.s.statusNow(ctx)
	m := c.w.moment
	v := statusView{Lang: c.lang, Players: "—", Active: "—", Sessions: c.num(st.Sessions), Now: c.when(c.now.Unix()),
		Daily: c.reset(c.t("status.daily"), m.NextDaily, ""), Weekly: c.reset(c.t("status.weekly"), m.Ends, ""), Started: c.when(st.StartedAt)}
	if st.Players >= 0 {
		v.Players = c.num(st.Players)
	}
	if st.Active24h >= 0 {
		v.Active = c.num(st.Active24h)
	}
	if n := c.w.snap.Counts(); n.Units > 0 || n.Gates > 0 {
		// The units a visitor can browse, the figure of the home page and of the list.
		v.Catalog = c.t("status.catalog.text", c.num(c.w.namedUnits()), c.num(n.Gates), c.num(n.Events))
	}
	p := c.page("status", c.t("status.title"), c.t("status.intro"), nil)
	p.Data = v
	return built{name: "status", page: p, status: 200, ttl: shortTTL}
}

type freeView struct {
	Lang     string
	Title    string
	Body     template.HTML
	TextLang string // the language of the text, when it is not the page's
}

// free returns a free page (/p/<slug>): the editable text page.<slug>, in restricted Markdown.
func (c *pageCtx) free(slug string) built {
	title, body, lang, ok := c.text("page." + slug)
	if !ok || strings.TrimSpace(body) == "" {
		return c.errorPage(http.StatusNotFound, "notfound")
	}
	if title == "" {
		title = slug
	}
	v := freeView{Lang: c.lang, Title: title, Body: c.markdown(body)}
	if lang != c.lang {
		v.TextLang = lang
	}
	p := c.page("", title, excerpt(plainText(v.Body), 160), nil)
	p.Data = v
	return built{name: "page", page: p, status: 200}
}
