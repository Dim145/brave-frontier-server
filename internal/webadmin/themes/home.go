package themes

// What the pages say first: what the game wears now and why, what comes next, the state of each
// theme (internal/diag/themes.go).

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	core "bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// homeWeeks is how far the timeline of the home page goes.
const homeWeeks = 5

type homeView struct {
	Now    nowView
	Coming web.Timeline
	Later  string // the next change beyond the timeline ("": none)
	Cards  []dressCard
	NoArt  bool // the game's files are missing: no preview
	Open   bool // a form of the page was refused: its fold is open
}

// nowView is what the game wears.
type nowView struct {
	Reason string // diag.Wear…
	Name   string
	ID     int64
	State  string // "live" or "ending"
	Why    string
	Next   string
	Home   string
	Title  string
	// StopUntil is the end given to "Stop it now" (datetime-local; "": no end).
	StopUntil string
	StopNote  string
}

func (m *module) homePage(r *http.Request, c *webadmin.Ctx, v *listView) *web.Page {
	p := m.page(r, c, c.T("Seasonal themes"))
	p.Lead = c.T("What the game wears, for a season or a day.")
	p.Data = v
	line, mood := c.T("Christmas, an anniversary, a surprise: choose a look, then its days."), web.MoodNeutral
	switch {
	case v.Problem != "":
		line, mood = c.T("The themes are off on this server. The reason is written on this page."), web.MoodWorried
	case v.fixes() > 0:
		line, mood = c.T("A theme lacks something. Its card says so."), web.MoodWorried
	case v.Now.Reason == diag.WearPlanned || v.Now.Reason == diag.WearForced:
		line, mood = c.T("The game is dressed. Tell your players if you have not yet."), web.MoodHappy
	}
	webadmin.Guide(p, line, mood)
	return p
}

func (v *listView) fixes() (n int) {
	for _, x := range v.Cards {
		if x.State == diag.ThemeFix {
			n++
		}
	}
	return n
}

func (m *module) homeView(ctx context.Context, s *core.Service, c *webadmin.Ctx, v *homeView) error {
	now := s.Now().In(s.Location())
	plan, err := m.diagnose().ThemesPlan(ctx, now, 53)
	if err != nil {
		return err
	}
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	cards := map[string]dressCard{}
	for _, t := range list {
		d, x := m.themeCard(c, s, t), planned(plan, t.ID)
		d.State, d.When, d.Missing = x.State, stateText(c, x), x.Missing
		v.Cards = append(v.Cards, d)
		cards[strconv.FormatInt(t.ID, 10)] = d
	}

	// Now: the first span, joined with those that only differ by what they hide.
	spans := plan.Spans
	end, i := joined(spans, 0)
	sp := spans[0]
	n := nowView{Reason: sp.Reason, Title: m.gameTitle(), State: diag.ThemeLive,
		Home: m.homeAddress(s, "/themes/game/preview", func(string) (core.File, bool) { return core.File{}, false })}
	v.NoArt = m.noPictures(s)
	last := i >= len(spans) // it goes on beyond the year
	if sp.Theme != nil {
		d := cards[sp.Theme.ID]
		n.Name, n.ID, n.Home, n.Title = d.Name, d.ID, d.Home, d.Title
		if !last && end.Time().Sub(now) <= 48*time.Hour {
			n.State = diag.ThemeEnding
		}
	}
	until := ""
	if !last {
		until = lastMinute(c, int64(end))
	}
	switch sp.Reason {
	case diag.WearForced:
		n.Why = c.T("Someone chose it by hand: it stays until someone stops it.")
		if until != "" {
			n.Why = c.T("Someone chose it by hand, until %s.", until)
		}
	case diag.WearStopped:
		n.Why = c.T("Someone chose it by hand: no theme shows until the calendar decides again.")
		if until != "" {
			n.Why = c.T("Someone chose it by hand, until %s. Then the calendar decides again.", until)
		}
	case diag.WearPlanned:
		n.Why = c.T("It is planned on these days, without an end.")
		n.StopNote = c.T("The game takes its own look back until you let the calendar decide again.")
		if until != "" {
			n.Why = c.T("It is planned on these days, until %s.", until)
			n.StopUntil = end.Time().In(s.Location()).Format(localLayout)
			n.StopNote = c.T("The game takes its own look back until %s. The other themes keep their dates.", until)
		}
	default:
		n.Why = c.T("No theme is planned today: players see the look of the game.")
	}
	if !last {
		if t := spans[i].Theme; t != nil {
			n.Next = c.T("Next: \"%s\", %s.", t.Name, moment(c, int64(spans[i].From)))
		} else {
			n.Next = c.T("Next: the look of the game comes back %s.", moment(c, int64(spans[i].From)))
		}
	}
	v.Now = n
	v.Coming, v.Later = m.coming(c, now, spans, cards)
	return nil
}

// joined returns the end of the look of spans[i], and the index of the next look.
func joined(spans []diag.ThemeSpan, i int) (diag.Time, int) {
	j := i + 1
	for ; j < len(spans) && sameLook(spans[i], spans[j]); j++ {
	}
	return spans[j-1].Until, j
}

func sameLook(a, b diag.ThemeSpan) bool {
	return a.Reason == b.Reason && (a.Theme == nil) == (b.Theme == nil) && (a.Theme == nil || a.Theme.ID == b.Theme.ID)
}

// coming draws the coming weeks: what the game wears, and what is planned but hidden.
func (m *module) coming(c *webadmin.Ctx, now time.Time, spans []diag.ThemeSpan, cards map[string]dressCard) (web.Timeline, string) {
	monday := time.Date(now.Year(), now.Month(), now.Day()-(int(now.Weekday())+6)%7, 0, 0, 0, 0, now.Location())
	end := monday.AddDate(0, 0, 7*homeWeeks)
	t := web.Timeline{Caption: c.T("What the game wears over the coming weeks")}
	wears, hides := web.TimelineRow{Label: c.T("The game wears")}, web.TimelineRow{Label: c.T("Planned but hidden")}
	anyHidden := false
	item := func(ref *diag.Ref, from, until int64) web.TimelineItem {
		d := cards[ref.ID]
		x := web.TimelineItem{Text: ref.Name, Href: "/themes/" + ref.ID, Gap: d.State == diag.ThemeFix}
		if d.Home != "" {
			x.Src = d.Home + "?small=1"
		}
		a, b := gme.GameTime(from), gme.GameTime(until-60)
		x.Note = c.T("%s to %s##days", i18n.DayMonth(a).In(c.Lang), i18n.DayMonth(b).In(c.Lang))
		if from <= now.Unix() {
			x.Note = c.T("until %s##day", i18n.DayMonth(b).In(c.Lang))
		}
		if until >= spans[len(spans)-1].Until.Time().Unix() {
			x.Note = c.T("without an end")
		}
		return x
	}
	for w := range homeWeeks {
		a, b := monday.AddDate(0, 0, 7*w), monday.AddDate(0, 0, 7*(w+1))
		wk := web.TimelineWeek{Label: i18n.DayMonth(a).In(c.Lang), Now: w == 0}
		if w == 0 {
			wk.Note = c.T("this week")
		}
		t.Weeks = append(t.Weeks, wk)
		var in, out []web.TimelineItem
		seen := map[string]bool{}
		for i := 0; i < len(spans); {
			until, next := joined(spans, i)
			if sp := spans[i]; sp.Theme != nil && int64(sp.From) < b.Unix() && int64(until) > a.Unix() {
				in = append(in, item(sp.Theme, int64(sp.From), int64(until)))
			}
			i = next
		}
		for _, sp := range spans {
			if int64(sp.From) >= b.Unix() || int64(sp.Until) <= a.Unix() {
				continue
			}
			for _, h := range sp.Hidden {
				if !seen[h.ID] {
					seen[h.ID], anyHidden = true, true
					out = append(out, item(&h, int64(sp.From), int64(sp.Until)))
				}
			}
		}
		wears.Cells, hides.Cells = append(wears.Cells, in), append(hides.Cells, out)
	}
	t.Rows = append(t.Rows, wears)
	if anyHidden {
		t.Rows = append(t.Rows, hides)
	}
	for _, sp := range spans {
		if sp.Theme != nil && int64(sp.From) >= end.Unix() {
			return t, c.T("Later: \"%s\", from %s.", sp.Theme.Name, moment(c, int64(sp.From)))
		}
	}
	return t, ""
}

// reviewTheme fills what the page of a theme says first.
func (m *module) reviewTheme(ctx context.Context, s *core.Service, c *webadmin.Ctx, t *core.Theme, v *themeView) error {
	d := m.diagnose()
	rv, err := d.ThemeReview(ctx, t.ID, s.Now())
	if err != nil {
		return err
	}
	plan, err := d.ThemesPlan(ctx, s.Now(), 1)
	if err != nil {
		return err
	}
	v.Card = m.themeCard(c, s, t)
	for _, x := range plan.Themes {
		if x.ID == t.ID {
			v.Card.State, v.Card.When = x.State, stateText(c, x)
		}
	}
	v.Checks, v.Notes, v.Gone = checksOf(c, rv, "page"), findingNotes(c, rv, t.Name), map[string]bool{}
	for _, x := range rv.Slots {
		v.Gone[x.ID] = x.State == "missing"
	}
	for _, sl := range append([]slotView{v.Wallpaper}, v.Slots...) {
		if sl.Has {
			v.Own = append(v.Own, sl)
		} else {
			v.Others = append(v.Others, sl)
		}
	}
	return nil
}
