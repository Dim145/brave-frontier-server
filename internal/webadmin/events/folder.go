package events

// The event of a week as one folder: what makes it for the players (dungeons, token, Bazaar,
// gift, announcement), with a checklist, and the exchange of two weeks of the rotation. The
// checks are those of internal/diag (EventFolder, EventSwap), which the MCP server answers too.
//
//	GET  /events?week=YYYY-MM-DD   the folder of the week of that day (rotation.go renders it)
//	GET  /events/swap?a=&b=        the exchange, read back before it is written
//	POST /events/swap              written; the same exchange again undoes it

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// folderWeeks is the number of weeks offered above the folder; swapWeeks, those one can
// exchange with.
const (
	folderWeeks = 6
	swapWeeks   = 16
)

// weekCard is a week of the strip.
type weekCard struct {
	Name, When, Href, Src string
	Current, Selected     bool
}

// folderLine is a thing of the event.
type folderLine struct {
	Name, Note, Href, Src, Icon, State string
}

type folderView struct {
	Weeks          []weekCard
	Earlier, Later string
	Name, Src      string // the event of the week, and the picture of its token
	Token          string
	When, State    string
	Edit           string // the page of the event
	Date           string // the week, for the forms
	Checks         []web.Check
	Passed, Total  int
	Ready          bool
	Dungeons       []folderLine
	Offers         []folderLine
	MoreOffers     int
	BazaarHref     string
	Extras         []folderLine // gifts and announcements
	// Swap: the weeks this one can be exchanged with; none when the event cannot move.
	Swap []option
	// Done: the exchange that has just been written, with the week SwappedWith.
	Done        *swapDone
	SwappedWith string
	// AnnounceHref: the announce journey (docs/web/news.md), filled in for this event.
	AnnounceHref string
}

func announceEvent(c *webadmin.Ctx, name string, start, end int64) string {
	q := url.Values{"model": {"event"}, "category": {"event"}, "title": {name}, "text": {c.T("%s: a week of quests, tokens and prizes.", name)}}
	q.Set("start", gme.GameTime(start).Format("2006-01-02T15:04"))
	q.Set("end", gme.GameTime(end).Format("2006-01-02T15:04"))
	return "/news/announce?" + q.Encode()
}

type option struct{ Value, Label string }

var shortDays = [7]i18n.Msg{tr.N("Sun##day"), tr.N("Mon##day"), tr.N("Tue##day"), tr.N("Wed##day"), tr.N("Thu##day"), tr.N("Fri##day"), tr.N("Sat##day")}

func dayText(lang string, unix int64) string {
	t := gme.GameTime(unix)
	return shortDays[t.Weekday()].In(lang) + " " + i18n.DayMonth(t).In(lang)
}

func dateOf(week int64) string { return gme.GameTime(gme.GameWeekStart(week)).Format(time.DateOnly) }

// weekOf reads the week of a day (YYYY-MM-DD, server time).
func weekOf(text string) (int64, bool) {
	t, err := time.ParseInLocation(time.DateOnly, text, gme.LocalZone())
	if err != nil {
		return 0, false
	}
	return gme.GameWeekAt(t.Unix()), true
}

func (m *module) contentURL(rels ...string) string {
	for _, rel := range rels {
		if t := m.thumb(rel); t != "" {
			return "/content/" + t
		}
	}
	return ""
}

func (m *module) tokenArt(token int32) string {
	return m.contentURL(diag.TokenPicture(strconv.Itoa(int(token))))
}

// folder returns the folder of week; nil without the diagnostics.
func (m *module) folder(r *http.Request, c *webadmin.Ctx, st overlay.EventRotationState, week int64) *folderView {
	if m.cfg.Diag == nil {
		return nil
	}
	now := m.now()
	f, err := m.cfg.Diag.EventFolder(r.Context(), week, now)
	if err != nil {
		m.log.Warn("events: folder", "week", week, "error", err)
		return nil
	}
	lang, present := c.Lang, gme.GameWeekAt(now.Unix())
	write := c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v := &folderView{Date: dateOf(week), Name: f.Name, Token: f.Token.Name, Passed: f.Passed, Total: f.Total, Ready: f.Ready,
		When: c.T("from %s to %s, at midnight", dayText(lang, int64(f.Start)), dayText(lang, int64(f.End)))}
	if f.Name != "" && int64(f.End) > now.Unix() {
		v.AnnounceHref = announceEvent(c, f.Name, int64(f.Start), int64(f.End))
	}
	switch {
	case week < present:
		v.State = web.StateEnded
	case !f.Ready:
		v.State = web.StateFix
	case week > present:
		v.State = web.StateScheduled
	case int64(f.End)-now.Unix() < 2*86400:
		v.State = web.StateEnding
	default:
		v.State = web.StateLive
	}

	// The strip: the weeks from this one, or from the chosen one when it is elsewhere.
	first := present
	if week < present || week >= present+folderWeeks {
		first = week
	}
	if first != present {
		v.Earlier = "/events?week=" + dateOf(max(first-folderWeeks+1, present))
		if first < present {
			v.Earlier = "/events?week=" + dateOf(first-1)
		}
	}
	v.Later = "/events?week=" + dateOf(first+folderWeeks)
	rows, _ := overlay.EventWeeks(st.Rotation, first, folderWeeks)
	for _, w := range rows {
		card := weekCard{Name: w.Name, When: dayText(lang, w.Start), Href: "/events?week=" + dateOf(w.Week), Src: m.tokenArt(w.Token),
			Current: w.Week == present, Selected: w.Week == week}
		if w.Token == 0 {
			card.Name, card.Src = c.T("No event"), ""
		}
		v.Weeks = append(v.Weeks, card)
	}

	i := slices.IndexFunc(st.Rotation.Pool, func(e overlay.RotationEvent) bool { return strconv.Itoa(int(e.Token)) == f.Token.ID })
	if i >= 0 {
		e := st.Rotation.Pool[i]
		v.Src, v.Edit = m.tokenArt(e.Token), "/events/event/"+strconv.Itoa(i)
		v.BazaarHref = "/events/bazaar?token=" + f.Token.ID
		m.folderOffers(c, v, e)
		if write && week >= present {
			next, _ := overlay.EventWeeks(st.Rotation, present, swapWeeks)
			for _, w := range next {
				if w.Week != week && w.Token != 0 && w.Token != e.Token {
					v.Swap = append(v.Swap, option{dateOf(w.Week), c.T("%s: %s##week, event", dayText(lang, w.Start), w.Name)})
				}
			}
		}
	}
	var banners map[int32]string
	if m.cfg.Banners != nil {
		banners = m.cfg.Banners()
	}
	for _, d := range f.Dungeons {
		line := folderLine{Name: d.Name, Icon: "map", Note: m.dungeonNote(c, d), State: v.State}
		if d.Name == "" {
			line.Name = c.T("Missions outside a dungeon")
		}
		if b := banners[d.ID]; b != "" {
			line.Src = m.contentURL("dungeon/"+b, "area/"+b)
		}
		if d.ID != 0 {
			line.Href = "/missions/open?what=dungeon-" + strconv.Itoa(int(d.ID))
			if !c.Opens(line.Href) {
				line.Href = "/missions?q=" + strconv.Itoa(int(d.ID))
			}
		}
		switch {
		case d.Open < d.Missions:
			line.State = web.StateFix
		case week > present:
			line.State = web.StateScheduled
		case week == present && v.State == web.StateFix:
			line.State = web.StateLive
		}
		v.Dungeons = append(v.Dungeons, line)
	}
	for _, g := range f.Gifts {
		v.Extras = append(v.Extras, folderLine{Name: g.Name, Note: c.T("Gift"), Href: "/gifts/campaigns/" + g.ID, Src: m.contentURL("common/gift_thum.png"), Icon: "gift"})
	}
	for _, n := range f.News {
		v.Extras = append(v.Extras, folderLine{Name: n.Name, Note: c.T("Announcement"), Href: "/news/" + n.ID, Icon: "megaphone"})
	}
	for _, p := range f.Points {
		v.Checks = append(v.Checks, m.check(c, p, v, write))
	}
	return v
}

// folderOffers puts the first offers the token buys, those of the event and of the Bazaar.
func (m *module) folderOffers(c *webadmin.Ctx, v *folderView, e overlay.RotationEvent) {
	offers := slices.Clone(e.Offers)
	if bz, err := m.s.Bazaar(); err == nil {
		for _, o := range bz.Live() {
			if o.TokenID == e.Token {
				offers = append(offers, o)
			}
		}
	}
	const shown = 6
	for _, o := range offers[:min(shown, len(offers))] {
		t := m.catalog().OfferTarget(o.RewardType, o.TargetID)
		v.Offers = append(v.Offers, folderLine{Name: firstNonEmpty(o.Name, c.Text(t.Name)), Note: web.Number(c.Lang, o.Price), Src: m.contentURL(t.Thumb), Icon: "gem"})
	}
	v.MoreOffers = len(offers) - len(v.Offers)
}

// dungeonNote says whether the missions of a dungeon can be played, and what decides.
func (m *module) dungeonNote(c *webadmin.Ctx, d diag.EventDungeon) string {
	lang := c.Lang
	if d.Open < d.Missions {
		why := c.T("closed that week")
		switch d.Why.Code {
		case diag.LevelBattle:
			why = c.T("the server has no battle for it")
		case diag.LevelWindow, diag.LevelRotation:
			if len(d.Why.Rules) > 0 {
				why = c.T("closed by the window “%s”", d.Why.Rules[0])
			}
		case diag.LevelDay:
			why = c.T("the Vortex does not open it on those days")
		}
		if d.Open == 0 {
			return why
		}
		return c.T("%d of %d missions open; the others: %s", d.Open, d.Missions, why)
	}
	n := tr.Plural(lang, d.Missions, "%d mission", "%d missions", d.Missions)
	switch {
	case !d.Always && d.Why.Code == diag.LevelDay:
		return c.T("%s, on the days of the Vortex", n)
	case !d.Always:
		return c.T("%s, part of the week", n)
	case d.Why.Code == diag.LevelFeatured:
		return c.T("%s, opened by the event all week", n)
	}
	return c.T("%s, all week", n)
}

// check writes a point of the folder in the reader's language.
func (m *module) check(c *webadmin.Ctx, p diag.EventPoint, v *folderView, write bool) web.Check {
	x, n := p.Facts, int(p.Facts.Count)
	out := web.Check{OK: p.State == diag.CheckOK}
	switch p.Code {
	case diag.PointEvent:
		out.Label, out.Note = c.T("An event is planned"), v.Name
		if !out.OK {
			out.Note = c.T("The rotation has nothing for this week.")
		}
	case diag.PointBattles:
		out.Label = c.T("Its missions can be played")
		switch {
		case out.OK:
			out.Note = tr.Plural(c.Lang, n, "%d mission pays the token", "%d missions pay the token", n)
		case x.Reason == "no_mission":
			out.Note = c.T("No mission pays the token.")
		case x.Reason == "unknown":
			out.Note = c.T("Some of its missions do not exist in the game.")
		default:
			out.Note = c.T("%d of %d open that week", n, x.Total)
		}
	case diag.PointToken:
		out.Label, out.Note = c.T("The token has its picture"), x.Name
		switch {
		case x.Reason == "unknown":
			out.Note = c.T("The game does not know token %s.", x.ID)
		case x.Reason == "no_picture":
			out.Note = c.T("“%s” shows without a picture in the game.", x.Name)
		case p.State == diag.CheckUnknown:
			out.Note = c.T("The game files cannot be read here.")
		}
	case diag.PointBazaar:
		out.Label = c.T("The token buys something")
		out.Note = tr.Plural(c.Lang, n, "%d offer at the Bazaar", "%d offers at the Bazaar", n)
		if x.Reason == "none" {
			out.Note = c.T("The Bazaar has no offer for this token.")
		} else if x.Reason == "broken" {
			out.Note = tr.Plural(c.Lang, len(x.Items), "%d offer cannot be paid out", "%d offers cannot be paid out", len(x.Items))
		}
	case diag.PointGift:
		out.Label, out.Note = c.T("A gift goes with it"), tr.Plural(c.Lang, n, "%d gift that week", "%d gifts that week", n)
		if !out.OK {
			out.Note = c.T("Optional. None goes out that week.")
		}
	case diag.PointNews:
		out.Label, out.Note = c.T("It is announced"), tr.Plural(c.Lang, n, "%d announcement that week", "%d announcements that week", n)
		if p.State == diag.CheckUnknown {
			out.Note = c.T("The announcements cannot be read.")
		} else if !out.OK {
			out.Note = c.T("Optional. The news page says nothing that week.")
		}
	default:
		out.Label = p.Text
	}
	if !out.OK && p.Action != nil && write {
		out.Href = p.Action.Path
		if p.Code == diag.PointNews && v.AnnounceHref != "" {
			out.Href = v.AnnounceHref
		}
	}
	return out
}

// guide is what Tilith says of the folder.
func (v *folderView) guide(c *webadmin.Ctx) (line, mood string) {
	switch {
	case v.State == web.StateEnded:
		return c.T("This week is over. Choose another one above."), web.MoodNeutral
	case !v.Ready:
		for _, k := range v.Checks {
			if !k.OK {
				return c.T("One thing first: %s", k.Note), web.MoodWorried
			}
		}
	case v.Passed < v.Total:
		return c.T("The event is ready. A gift or an announcement would make it known."), web.MoodNeutral
	}
	return c.T("Everything is ready for this event. The players will love it!"), web.MoodHappy
}

// ---- Exchange of two weeks --------------------------------------------------------------

type swapDone struct {
	A, B, EventA, EventB string // days and events, after the exchange
	Base                 string // digest of the rotation they are read from
}

type swapWeek struct{ Day, Before, After string }

type swapView struct {
	Tabs       []tab
	A, B, Base string
	EventA     string
	EventB     string
	WeekA      string
	WeekB      string
	SrcA, SrcB string
	ThisWeek   bool
	Every      int
	Weeks      []swapWeek
	Report     *overlay.Report
	CanWrite   bool
	Pending    bool
}

// prepareSwap reads the two weeks and prepares their exchange; problem: why it cannot be done.
func (m *module) prepareSwap(c *webadmin.Ctx, a, b string) (p diag.EventSwap, problem string, err error) {
	wa, okA := weekOf(a)
	wb, okB := weekOf(b)
	if !okA || !okB || m.cfg.Diag == nil {
		return p, c.T("Choose the two weeks to exchange."), nil
	}
	p, err = m.cfg.Diag.EventSwap(wa, wb, m.now())
	if errors.Is(err, diag.ErrInput) {
		return p, c.T("These two weeks cannot be exchanged: choose two weeks to come that have different events."), nil
	}
	return p, "", err
}

func (m *module) swapPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, p diag.EventSwap, rep *overlay.Report, problem string) {
	v := swapView{Tabs: tabs(sectionEvents, ""), A: dateOf(p.A.Week), B: dateOf(p.B.Week), Base: p.SHA, EventA: p.A.Before, EventB: p.B.Before,
		WeekA: dayText(c.Lang, int64(p.A.Start)), WeekB: dayText(c.Lang, int64(p.B.Start)), ThisWeek: p.ThisWeek, Every: p.Every, Report: rep,
		CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()}
	for _, x := range p.Weeks[:min(6, len(p.Weeks))] {
		v.Weeks = append(v.Weeks, swapWeek{dayText(c.Lang, int64(x.Start)), x.Before, x.After})
	}
	for _, e := range p.Rotation.Pool {
		switch e.Name {
		case p.A.Before:
			v.SrcA = m.tokenArt(e.Token)
		case p.B.Before:
			v.SrcB = m.tokenArt(e.Token)
		}
	}
	page := m.page(r, c, sectionEvents, c.T("Swap two weeks"), web.Crumb{Label: c.T("Swap two weeks")})
	page.Lead = c.T("The two events trade their places. Nothing is written before you confirm.")
	page.Problem = problem
	webadmin.Guide(page, c.T("Read the sentence, then confirm. You can undo it right after."), web.MoodNeutral)
	page.Data = v
	m.render(w, r, status, "swap", page)
}

type swapChoiceView struct {
	Tabs []tab
	A, B []choiceOption
}

type choiceOption struct {
	Value, Label string
	Selected     bool
}

// swapChoice asks for the two weeks (a and b: those already chosen).
func (m *module) swapChoice(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, a, b, problem string) {
	st, err := m.s.EventRotation()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	v := swapChoiceView{Tabs: tabs(sectionEvents, "")}
	rows, _ := overlay.EventWeeks(st.Rotation, gme.GameWeekAt(m.now().Unix()), swapWeeks)
	for _, x := range rows {
		if x.Token == 0 {
			continue
		}
		i := len(v.A)
		o := choiceOption{Value: dateOf(x.Week), Label: c.T("%s: %s##week, event", dayText(c.Lang, x.Start), x.Name)}
		o.Selected = o.Value == a || a == "" && i == 0
		v.A = append(v.A, o)
		o.Selected = o.Value == b || b == "" && i == 1
		v.B = append(v.B, o)
	}
	page := m.page(r, c, sectionEvents, c.T("Swap two weeks"), web.Crumb{Label: c.T("Swap two weeks")})
	page.Lead = c.T("Choose two weeks: their events trade their places.")
	page.Problem = problem
	webadmin.Guide(page, c.T("I read you the exchange back before anything is written."), web.MoodNeutral)
	page.Data = v
	m.render(w, r, status, "swap-choice", page)
}

func (m *module) swap(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionEvents) {
		return
	}
	q := r.URL.Query()
	if !q.Has("a") || !q.Has("b") {
		m.swapChoice(w, r, c, http.StatusOK, q.Get("a"), q.Get("b"), "")
		return
	}
	p, problem, err := m.prepareSwap(c, q.Get("a"), q.Get("b"))
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if problem != "" {
		m.swapChoice(w, r, c, http.StatusUnprocessableEntity, r.FormValue("a"), r.FormValue("b"), problem)
		return
	}
	m.swapPage(w, r, c, http.StatusOK, p, nil, "")
}

func (m *module) saveSwap(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionEvents) {
		return
	}
	p, problem, err := m.prepareSwap(c, r.PostFormValue("a"), r.PostFormValue("b"))
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if problem != "" {
		m.swapChoice(w, r, c, http.StatusUnprocessableEntity, r.FormValue("a"), r.FormValue("b"), problem)
		return
	}
	if r.PostFormValue("base") != p.SHA {
		m.swapPage(w, r, c, http.StatusConflict, p, nil, c.T("The rotation changed since this page was opened: read the sentence again, it is up to date."))
		return
	}
	change, err := m.s.EventRotationChange(p.Rotation, p.SHA)
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	rep, problem, code, err := m.commit(r, c, true, tr.M("event rotation: \"%s\" and \"%s\" trade their weeks", p.A.Before, p.B.Before), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if code == "" {
		m.swapPage(w, r, c, http.StatusConflict, p, rep, problem)
		return
	}
	http.Redirect(w, r, "/events?week="+dateOf(p.A.Week)+"&swapped="+dateOf(p.B.Week), http.StatusSeeOther)
}

// swapReceipt tells the exchange just written, from the address: the two weeks as they are now.
func (m *module) swapReceipt(c *webadmin.Ctx, st overlay.EventRotationState, a int64, text string) *swapDone {
	b, ok := weekOf(text)
	if !ok || a == b || !c.Account.Can(adminauth.PermContentWrite) {
		return nil
	}
	x, okA := overlay.EventWeeks(st.Rotation, a, 1)
	y, okB := overlay.EventWeeks(st.Rotation, b, 1)
	if !okA || !okB || len(x) == 0 || len(y) == 0 || x[0].Token == 0 || y[0].Token == 0 || x[0].Token == y[0].Token {
		return nil
	}
	return &swapDone{A: dayText(c.Lang, x[0].Start), B: dayText(c.Lang, y[0].Start), EventA: x[0].Name, EventB: y[0].Name, Base: st.SHA}
}
