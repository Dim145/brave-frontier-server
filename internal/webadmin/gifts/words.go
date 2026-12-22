package gifts

// The words and the pictures of a gift campaign: what it gives, to whom, when. The sentence to
// read back is written here only: the pages show it, and the script asks the server for it.

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// kindArt is the picture of a gift kind (relative to content/), and the icon shown without it.
var kindArt = map[string]struct{ rel, icon string }{
	"gems": {"common/gem_thum.png", "gem"}, "zel": {"common/zell_thum.png", "crown"}, "karma": {"common/karma_thum.png", "sparkles"},
	"unit": {"common/unit_thum.png", "swords"}, "item": {"common/material_thum.png", "layers"},
	"material": {"common/material_thum.png", "layers"}, "sphere": {"common/material_thum.png", "layers"},
	"summon_ticket": {"shop_buy_coin/ticket_thum.png", "star"}, "summon_ticket_v2": {"shop_buy_coin/ticket_thum.png", "star"},
	"summoner_sp": {"common/summoner_sp_thum.png", "activity"}, "guild_tokens": {"", "flag"}, "dungeon_key": {"", "key-round"},
	"medal": {"medal/bravemedal_thum.png", "badge-check"}, "event_token": {"", "circle-dot"}, "selector_ticket": {"shop_buy_coin/ticket_thum.png", "star"},
	"summoner_arm": {"", "swords"},
}

// picture returns the address of a content file, "" when it is missing.
func (m *module) picture(rel string) string {
	if rel == "" || m.cfg.HasContent == nil || !m.cfg.HasContent(rel) {
		return ""
	}
	return "/content/" + rel
}

// rewardArt returns the picture of a gift and its icon.
func (m *module) rewardArt(kind, id string) (src, icon string) {
	n64, _ := strconv.ParseInt(id, 10, 32)
	n := int32(n64)
	cat := m.catalog()
	switch {
	case cat == nil || n == 0:
	case kind == "unit":
		if u, ok := cat.Unit(n); ok {
			src = m.picture(u.Thumb())
		}
	case kind == "item", kind == "material", kind == "sphere":
		if it, ok := cat.Item(n); ok {
			src = m.picture(it.Thumb())
		}
	case kind == "event_token":
		src = m.picture("mytown_top/event_token_" + strings.Repeat("0", max(0, 4-len(id))) + id + "_item_icon.png")
	}
	art := kindArt[kind]
	if src == "" {
		_, rel := admincore.GiftName(kind, id)
		src = m.picture(rel)
	}
	if src == "" {
		src = m.picture(art.rel)
	}
	return src, art.icon
}

// rewardName returns the name of what a gift with an id gives, "" if unknown.
func (m *module) rewardName(kind, id string) string {
	switch kind {
	case "unit":
		return m.nameOf("unit", id)
	case "item", "material", "sphere":
		return m.nameOf("item", id)
	case "event_token":
		if n, err := strconv.ParseInt(id, 10, 32); err == nil && m.catalog() != nil {
			return m.catalog().TokenName(int32(n))
		}
	}
	name, _ := admincore.GiftName(kind, id)
	return name
}

// rewardWords writes a gift: "5 gems", "1 Rainbow Goddess Tilith".
func (m *module) rewardWords(r admincore.CampaignReward) i18n.Msg {
	n := i18n.Num(r.Count)
	one := r.Count == 1
	switch r.Type {
	case "gems":
		if one {
			return tr.N("1 gem")
		}
		return tr.M("%s gems", n)
	case "zel":
		return tr.M("%s zel", n)
	case "karma":
		return tr.M("%s karma", n)
	case "summon_ticket":
		if one {
			return tr.N("1 summon ticket")
		}
		return tr.M("%s summon tickets", n)
	case "summoner_sp":
		return tr.M("%s Summoner SP", n)
	case "guild_tokens":
		if one {
			return tr.N("1 guild token")
		}
		return tr.M("%s guild tokens", n)
	}
	if name := m.rewardName(r.Type, r.ID); name != "" {
		return tr.M("%s %s##gift", n, name)
	}
	label := i18n.Msg{Domain: tr, ID: r.Type}
	if k, ok := admincore.FindGiftKind(r.Type); ok {
		label = k.Label
	}
	if r.ID == "" {
		return tr.M("%s %s (to choose)", n, label)
	}
	return tr.M("%s × %s no. %s", n, label, r.ID)
}

// enumerate writes "a, b and c".
func enumerate(c *webadmin.Ctx, parts []string) string {
	if n := len(parts); n > 1 {
		return c.T("%s and %s##list", strings.Join(parts[:n-1], ", "), parts[n-1])
	}
	return strings.Join(parts, "")
}

// giftsWords writes all the gifts of a campaign, "" without any.
func (m *module) giftsWords(c *webadmin.Ctx, rewards []admincore.CampaignReward) string {
	parts := make([]string, 0, len(rewards))
	for _, r := range rewards {
		parts = append(parts, c.Text(m.rewardWords(r)))
	}
	return enumerate(c, parts)
}

// audience is the players a target reaches now.
type audience struct {
	Known   bool // false: not chosen yet
	N       int
	Name    string // the player's, when there is one and the target names them
	Unknown []string
}

func (m *module) audience(r *http.Request, t admincore.CampaignTarget) (audience, error) {
	if t.Undecided {
		return audience{}, nil
	}
	p, err := m.core.PreviewCampaign(r.Context(), t, 1)
	if err != nil {
		return audience{}, err
	}
	a := audience{Known: true, N: p.Total, Unknown: p.Unknown}
	if p.Total == 1 && len(t.IDs) == 1 {
		if a.Name = p.Sample[0].Username; a.Name == "" {
			a.Name = p.Sample[0].ID
		}
	}
	return a, nil
}

// words writes "340 players", or the name of the only player named.
func (a audience) words(c *webadmin.Ctx) string {
	switch {
	case a.Name != "":
		return a.Name
	case a.N == 1:
		return c.T("1 player")
	}
	return c.T("%s players", i18n.Num(a.N))
}

var weekdayNames = [7]i18n.Msg{tr.N("Sunday"), tr.N("Monday"), tr.N("Tuesday"), tr.N("Wednesday"), tr.N("Thursday"), tr.N("Friday"), tr.N("Saturday")}

var monthNames = [12]i18n.Msg{tr.N("January"), tr.N("February"), tr.N("March"), tr.N("April"), tr.N("May##month"), tr.N("June"), tr.N("July"),
	tr.N("August"), tr.N("September"), tr.N("October"), tr.N("November"), tr.N("December")}

// longDate writes "Thursday 24 December at 18:00", with the year when it is not this one.
func (m *module) longDate(c *webadmin.Ctx, unix int64) string {
	t := gme.GameTime(unix)
	day := c.Text(weekdayNames[t.Weekday()]) + " " + strconv.Itoa(t.Day()) + " " + c.Text(monthNames[t.Month()-1])
	if t.Year() != gme.GameTime(m.now().Unix()).Year() {
		day += " " + strconv.Itoa(t.Year())
	}
	return c.T("%s at %s##instant", day, t.Format("15:04"))
}

// shortDate writes "24 Dec at 18:00" ("24/12 à 18:00").
func shortDate(c *webadmin.Ctx, unix int64) string {
	t := gme.GameTime(unix)
	return c.T("%s at %s##instant", i18n.DayMonth(t).In(c.Lang), t.Format("15:04"))
}

// series is the coming dates of a campaign that repeats.
type series struct {
	Every string // admincore.CampaignDaily…
	Dates []int64
	Total int   // 0: no end
	Last  int64 // 0: no end
}

// seriesMax bounds the sendings of a series with an end, in the form; seriesCount, those counted
// to read a series back: another tool (the MCP server) may have written a longer one.
const (
	seriesMax   = 400
	seriesCount = 20000
)

func seriesOf(at int64, repeat string) series {
	every, end, _ := admincore.SplitCampaignRepeat(repeat)
	s := series{Every: every}
	if at == 0 || every == admincore.CampaignOnce {
		return s
	}
	most := 4
	if end > 0 {
		most = seriesCount
	}
	for t := at; t != 0 && s.Total < most; t = admincore.NextOccurrence(t, repeat, t) {
		if s.Total++; len(s.Dates) < 4 {
			s.Dates = append(s.Dates, t)
		}
		s.Last = t
	}
	if end == 0 {
		s.Total, s.Last = 0, 0
	}
	return s
}

// lastOf returns the date of the n-th sending of a series.
func lastOf(at int64, every string, n int) int64 {
	for ; n > 1; n-- {
		at = admincore.NextOccurrence(at, every, at)
	}
	return at
}

// readback is the sentence to read before confirming; its values are escaped by the template.
func (m *module) readback(c *webadmin.Ctx, in admincore.CampaignInput, a audience) i18n.Msg {
	what := m.giftsWords(c, in.Rewards)
	if what == "" {
		return tr.N("Nothing yet: add a gift.")
	}
	if !a.Known {
		return tr.M("<strong>Each player</strong> will receive <strong>%s</strong>. You choose who and when next.", what)
	}
	who, one := a.words(c), a.N == 1
	pick := func(single, many i18n.Msg, args ...any) i18n.Msg {
		if one {
			many = single
		}
		many.Args = args
		return many
	}
	if in.ScheduledAt == 0 {
		return pick(tr.N("As soon as you confirm, <strong>%s</strong> will receive <strong>%s</strong>, once.##one player"),
			tr.N("As soon as you confirm, <strong>%s</strong> will receive <strong>%s</strong>, once."), who, what)
	}
	when := upperFirst(m.longDate(c, in.ScheduledAt))
	s := seriesOf(in.ScheduledAt, in.Repeat)
	switch {
	case s.Every == admincore.CampaignOnce || s.Total == 1:
		return pick(tr.N("%s, <strong>%s</strong> will receive <strong>%s</strong>, once.##one player"),
			tr.N("%s, <strong>%s</strong> will receive <strong>%s</strong>, once."), when, who, what)
	case s.Total == 0:
		return pick(tr.N("%s, then <strong>%s</strong>, <strong>%s</strong> will receive <strong>%s</strong>, until you stop the series.##one player"),
			tr.N("%s, then <strong>%s</strong>, <strong>%s</strong> will receive <strong>%s</strong>, until you stop the series."),
			when, admincore.CampaignRepeatLabel(s.Every), who, what)
	}
	return pick(tr.N("%s, then <strong>%s</strong>, <strong>%s</strong> will receive <strong>%s</strong>: %d times in all, the last one %s.##one player"),
		tr.N("%s, then <strong>%s</strong>, <strong>%s</strong> will receive <strong>%s</strong>: %d times in all, the last one %s."),
		when, admincore.CampaignRepeatLabel(s.Every), who, what, s.Total, m.longDate(c, s.Last))
}

// audienceName names a target in a few words, for the steps and the list.
func audienceName(c *webadmin.Ctx, t admincore.CampaignTarget) string {
	switch choiceOf(t) {
	case "":
		return c.T("Not chosen yet")
	case "all":
		return c.T("All players")
	case "active":
		return c.T("Active this week")
	case "new":
		return c.T("New players")
	case "away":
		return c.T("Away for 30 days")
	case "one":
		return c.T("One player")
	case "list":
		return c.T("A list of %d players", len(t.IDs))
	}
	return c.T("Players chosen by criteria")
}

// localParts splits an instant into the values of a date field and a time field.
func localParts(unix int64) (day, clock string) {
	if unix == 0 {
		return "", ""
	}
	t := web.InZone(unix)
	return t.Format(time.DateOnly), t.Format("15:04")
}
