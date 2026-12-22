package events

// The login calendar as the players see it: a grid of days with the picture of each gift, the
// composer of the open day, what a player who logs in every day receives in total, and where the
// players are (internal/diag, LoginReview, which the MCP server answers too).

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type gridDay struct {
	Day       int32
	Name      string // the first gift, with its quantity
	Src, Icon string
	More      int // other gifts
	Players   int64
	Open, Bad bool
}

type prizeFamily struct{ Kind, Label, Src, Icon string }

type reviewView struct {
	Title     string
	Totals    []folderLine
	Players   string
	Stuck     bool
	StuckText string
}

// prizeArts are the pictures of the kinds without a target of their own, and their icons.
var prizeArts = map[string][2]string{
	"gem": {"common/gem_thum.png", "gem"}, "zel": {"common/zell_thum.png", "crown"}, "karma": {"common/karma_thum.png", "sparkles"},
	"honor": {"common/friendpoint_thum.png", "badge-check"}, "unit": {"common/unit_thum.png", "swords"}, "item": {"common/material_thum.png", "layers"},
	"ticket": {"shop_buy_coin/ticket_thum.png", "star"}, "selector": {"shop_buy_coin/ticket_thum.png", "star"}, "token": {"", "circle-dot"},
}

// prizeArt returns the picture of a prize ("" without one) and its icon.
func (m *module) prizeArt(p overlay.LoginPrize, t catalog.Target) (src, icon string) {
	a := prizeArts[p.Kind]
	if a[1] == "" {
		a[1] = "gift"
	}
	if p.Kind == "token" {
		return m.tokenArt(p.ID), a[1]
	}
	return m.contentURL(t.Thumb, a[0]), a[1]
}

// prizeName writes a prize: "5 Gems", "2 × Potion".
func (m *module) prizeName(c *webadmin.Ctx, kind string, id int32, n int64) string {
	name := c.Text(catalog.LoginKindLabel(kind))
	if t := m.catalog().LoginPrizeTarget(kind, id); !t.Name.IsZero() {
		name = c.Text(t.Name)
	}
	if n == 1 {
		return name
	}
	return web.Number(c.Lang, n) + " × " + name
}

// gridOf fills the grid, the composer and the review of the draft days.
func (m *module) gridOf(r *http.Request, c *webadmin.Ctx, v *calendarView, days []overlay.LoginDay) {
	v.CanExtend = len(days) > 0 && len(days)+min(len(days), weekDays) <= maxLoginDays
	v.RepeatLabel = overlay.RepeatLabel(v.Repeat)
	for _, k := range catalog.LoginKinds {
		f := prizeFamily{Kind: k.Kind, Label: c.Text(k.Label)}
		f.Src, f.Icon = m.prizeArt(overlay.LoginPrize{Kind: k.Kind}, catalog.Target{})
		v.Families = append(v.Families, f)
	}
	for _, t := range m.catalog().Tokens() {
		v.Tokens = append(v.Tokens, tokenOption{ID: t.ID, Name: t.Name})
	}
	slices.SortFunc(v.Tokens, func(a, b tokenOption) int { return int(a.ID) - int(b.ID) })
	// The first day to fix is the one open, unless the open one is to fix too.
	bad := func(d dayView) bool { return d.bad }
	if v.OpenDay < 1 || int(v.OpenDay) > len(v.Days) {
		v.OpenDay = 1
	}
	if i := slices.IndexFunc(v.Days, bad); i >= 0 && !v.Days[v.OpenDay-1].bad {
		v.OpenDay = v.Days[i].Day
	}
	players := map[int32]int64{}
	if m.cfg.Diag != nil {
		if rv, err := m.cfg.Diag.LoginReview(r.Context(), days, v.Repeat); err != nil {
			m.log.Warn("events: review of the login calendar", "error", err)
		} else {
			for _, d := range rv.ByDay {
				players[min(d.Day, max(rv.Last, 1))] += d.Players
			}
			v.Review = m.review(c, rv)
		}
	}
	if !v.Unfold { // the fields of a closed day are hidden: its errors lead to its cell
		for i, e := range v.Errors {
			if d := dayOfField(v.Days, e.Field); d != 0 && d != v.OpenDay {
				v.Errors[i].Field = "cell-" + strconv.Itoa(int(d))
			}
		}
	}
	for i, d := range v.Days {
		g := gridDay{Day: d.Day, Name: c.T("Nothing"), Icon: "minus", More: max(0, len(d.Prizes)-1), Players: players[d.Day], Open: d.Day == v.OpenDay, Bad: d.bad}
		if len(d.Prizes) > 0 {
			p := days[i].Rewards[0]
			g.Name, g.Src, g.Icon = m.prizeName(c, p.Kind, p.ID, int64(p.Count)), d.Prizes[0].Src, d.Prizes[0].Icon
		}
		v.Grid = append(v.Grid, g)
	}
}

// dayOfField returns the day a field of the form belongs to ("day-3", "pc-12"); 0: none.
func dayOfField(days []dayView, field string) int32 {
	kind, num, _ := strings.Cut(field, "-")
	n, err := strconv.Atoi(num)
	if err != nil {
		return 0
	}
	if kind == "day" {
		return int32(n)
	}
	for _, d := range days {
		for _, p := range d.Prizes {
			if p.Index == n && (kind == "pk" || kind == "pc" || kind == "pi") {
				return d.Day
			}
		}
	}
	return 0
}

func (m *module) review(c *webadmin.Ctx, rv diag.LoginReview) *reviewView {
	lang, last := c.Lang, int(rv.Last)
	out := &reviewView{Stuck: rv.Stuck, Title: tr.Plural(lang, last, "A player who logs in for %d day receives in total", "A player who logs in every day for %d days receives in total", last),
		StuckText: tr.Plural(lang, int(rv.Finished), "%d player has finished the calendar", "%d players have finished the calendar", rv.Finished)}
	for _, t := range rv.Totals {
		p := overlay.LoginPrize{Kind: t.Kind, ID: t.ID}
		target := m.catalog().LoginPrizeTarget(t.Kind, t.ID)
		line := folderLine{Name: web.Number(lang, t.Count), Note: c.Text(catalog.LoginKindLabel(t.Kind))}
		if !target.Name.IsZero() {
			line.Note = c.Text(target.Name)
		}
		line.Src, line.Icon = m.prizeArt(p, target)
		out.Totals = append(out.Totals, line)
	}
	inside := int64(0)
	for _, d := range rv.ByDay {
		if d.Day < rv.Last {
			inside += d.Players
		}
	}
	out.Players = c.T("Now: %s not started, %s on the way, %s at the last day.", strconv.FormatInt(rv.NotStarted, 10), strconv.FormatInt(inside, 10), strconv.FormatInt(rv.Finished, 10))
	return out
}

// guide is what Tilith says of the calendar.
func (v calendarView) guide(c *webadmin.Ctx) (line, mood string) {
	switch {
	case len(v.Errors) > 0:
		return c.T("A gift is not right yet: the day to fix is open."), web.MoodWorried
	case v.Dirty:
		return c.T("Your changes are still a draft. Read the total, then save."), web.MoodNeutral
	case v.Review != nil && v.Review.Stuck:
		return c.T("%s. Add a week for them!", v.Review.StuckText), web.MoodWorried
	}
	return c.T("Choose a day to change its gift."), web.MoodNeutral
}
