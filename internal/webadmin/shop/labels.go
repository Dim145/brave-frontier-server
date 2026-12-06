package shop

// Labels of an offer's lines (content and cost), of the states and of the periods.

import (
	"strconv"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
)

// rewardLabel returns the name of a content type, in the language lang.
func rewardLabel(lang, t string) string {
	switch t {
	case shopsvc.ExpandUnitBox:
		return tr.T(lang, "unit slots (Unit+)")
	case shopsvc.ExpandItemBox:
		return tr.T(lang, "item slots (Item+)")
	case shopsvc.ExpandFriends:
		return tr.T(lang, "friend slots (Friend+)")
	}
	if k, ok := admincore.FindGiftKind(t); ok {
		return k.Label.In(lang)
	}
	return t
}

// costLabel returns the name of a cost type, in the language lang.
func costLabel(lang, t string) string {
	if k, ok := shopsvc.FindCostKind(t); ok {
		return k.Label.In(lang)
	}
	return t
}

// entityName returns the name of a unit or an item of the catalog ("": unknown).
func (m *module) entityName(t, id string) string {
	cat := m.catalog()
	n, err := strconv.ParseInt(id, 10, 32)
	if err != nil || cat == nil {
		return ""
	}
	switch t {
	case "unit":
		if u, ok := cat.Unit(int32(n)); ok {
			return u.Name
		}
	case "item", "material", "sphere":
		if it, ok := cat.Item(int32(n)); ok {
			return it.Name
		}
	}
	return ""
}

// lineText returns "50 gems", "item Cure (20000) ×3", "unit Vargas (10011) ×1, skill 5", in the
// language lang.
func (m *module) lineText(lang string, l shopsvc.Line, cost bool) string {
	label := rewardLabel(lang, l.Type)
	if cost {
		label = costLabel(lang, l.Type)
	}
	if l.ID == "" {
		return web.Number(lang, l.Count) + " " + label
	}
	name := m.entityName(l.Type, l.ID)
	if name != "" {
		name += " "
	}
	out := label + " " + name + "(" + l.ID + ") ×" + web.Number(lang, l.Count)
	if l.Param != 0 {
		out += ", " + tr.T(lang, "skill %d", int(l.Param))
	}
	return out
}

func (m *module) linesText(lang string, lines []shopsvc.Line, cost bool) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, m.lineText(lang, l, cost))
	}
	return out
}

// costSummary returns the cost in one sentence, "free" without any line.
func (m *module) costSummary(lang string, lines []shopsvc.Line) string {
	if len(lines) == 0 {
		return tr.T(lang, "free")
	}
	return strings.Join(m.linesText(lang, lines, true), ", ")
}

// gemsOf returns the gems of a list of lines.
func gemsOf(lines []shopsvc.Line) int64 {
	var n int64
	for _, l := range lines {
		if l.Type == shopsvc.CostGems {
			n += l.Count
		}
	}
	return n
}

// channelLabel returns the channels, in the language lang.
func channelLabel(lang, ch string) string {
	switch ch {
	case shopsvc.ChannelPage:
		return tr.T(lang, "player's page")
	case shopsvc.ChannelNative:
		return tr.T(lang, "native bundles")
	case shopsvc.ChannelBoth:
		return tr.T(lang, "page and native bundles")
	}
	return ch
}

// resetLabel returns the renewal of the per-player limit.
func resetLabel(lang, r string) string {
	switch r {
	case shopsvc.ResetNever:
		return tr.T(lang, "never")
	case shopsvc.ResetPeriod:
		return tr.T(lang, "every period")
	case shopsvc.ResetDaily:
		return tr.T(lang, "every day at midnight (server time)")
	case shopsvc.ResetWeekly:
		return tr.T(lang, "every Monday at midnight (server time)")
	}
	return r
}

var resets = []option{{shopsvc.ResetPeriod, tr.N("every period (default)")}, {shopsvc.ResetNever, tr.N("never")},
	{shopsvc.ResetDaily, tr.N("every day at midnight (server time)")}, {shopsvc.ResetWeekly, tr.N("every Monday at midnight (server time)")}}

type option struct {
	Value string
	Label i18n.Msg
}

// offerStatus returns an offer's state as the list filters it: key, label (in the language
// lang), pill.
func offerStatus(lang string, o *shopsvc.Offer, now int64) (key, label, pill string) {
	switch o.State {
	case shopsvc.StateDraft:
		return "draft", tr.T(lang, "draft"), "draft"
	case shopsvc.StateArchived:
		return "archive", tr.T(lang, "archived"), "off"
	case shopsvc.StatePaused:
		return "suspended", tr.T(lang, "paused"), "warn"
	}
	if _, open := o.OpenPeriod(now); open || o.Always {
		return "on-sale", tr.T(lang, "on sale"), "ok"
	}
	if _, next := o.NextPeriod(now); next {
		return "upcoming", tr.T(lang, "upcoming"), "scheduled"
	}
	return "ended", tr.T(lang, "ended"), "off"
}

// periodText returns the current or next period, in one sentence.
func periodText(lang string, o *shopsvc.Offer, now int64) string {
	if o.Always {
		return tr.T(lang, "always")
	}
	if p, ok := o.OpenPeriod(now); ok {
		return tr.T(lang, "until %s", zoneText(lang, p.End))
	}
	if p, ok := o.NextPeriod(now); ok {
		return tr.T(lang, "from %s", zoneText(lang, p.Start))
	}
	var last int64
	for _, p := range o.Periods {
		last = max(last, p.End)
	}
	if last > 0 {
		return tr.T(lang, "ended on %s", zoneText(lang, last))
	}
	return tr.T(lang, "no period")
}

// stockText returns "12 / 100", "12 / ∞" (sold / stock).
func stockText(lang string, sold, stock int64) string {
	if stock > 0 {
		return web.Number(lang, sold) + " / " + web.Number(lang, stock)
	}
	return web.Number(lang, sold) + " / ∞"
}
