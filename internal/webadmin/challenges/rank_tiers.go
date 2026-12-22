package challenges

// The rank rewards of the Frontier Hunter as a player lives them: by place, every line that
// holds the place added up (diag.HunterRewards), with the picture of each lot.

import (
	"net/http"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/webadmin"
)

// kindArt is the picture of a present type (relative to content/), and the icon without it.
var kindArt = map[int64]struct{ rel, icon string }{
	3: {"common/zell_thum.png", "crown"}, 4: {"common/material_thum.png", "layers"}, 5: {"common/material_thum.png", "layers"},
	6: {"common/unit_thum.png", "swords"}, 7: {"common/material_thum.png", "layers"}, 8: {"common/gem_thum.png", "gem"},
	9: {"", "key-round"}, admincore.HunterRewardRank: {"common/orb2_frohun.png", "crown"}, 11: {"common/karma_thum.png", "sparkles"},
	12: {"medal/bravemedal_thum.png", "badge-check"}, 17: {"common/summoner_sp_thum.png", "activity"}, 18: {"", "swords"},
	8000: {"shop_buy_coin/ticket_thum.png", "star"}, 8001: {"shop_buy_coin/ticket_thum.png", "star"}, 8002: {"", "flag"},
	8004: {"", "circle-dot"}, 8005: {"shop_buy_coin/ticket_thum.png", "star"},
}

// lotView is a lot with its picture.
type lotView struct {
	Src, Icon, Text string
	Unknown         bool
}

func (m *module) lotView(c *webadmin.Ctx, p diag.HunterPrize) lotView {
	art := kindArt[p.Type]
	v := lotView{Icon: art.icon, Unknown: p.Unknown}
	cat, id := m.catalog(), int32(p.ID)
	switch p.Type {
	case 4, 5, 7:
		if it, ok := cat.Item(id); ok {
			v.Src = m.picture(it.Thumb())
		}
	case 6:
		if u, ok := cat.Unit(id); ok {
			v.Src = m.picture(u.Thumb())
		}
	}
	if v.Src == "" {
		v.Src = m.picture(art.rel)
	}
	switch {
	case p.Type == admincore.HunterRewardRank:
		v.Text = tr.Plural(c.Lang, int(p.Count), "%d Hunter Rank", "%d Hunter Ranks", p.Count)
	case p.Name != "":
		v.Text = i18n.Num(p.Count).In(c.Lang) + " " + p.Name
	default:
		v.Text = m.rankPrize(c.Lang, p.Type, p.ID, p.Count)
	}
	return v
}

// tierView is what a range of places wins.
type tierView struct {
	Places string
	Lots   []lotView
}

func (m *module) tierViews(c *webadmin.Ctx, tiers []diag.HunterTier) (out []tierView) {
	for _, t := range tiers {
		v := tierView{Places: rankPlaces(c, t.From, t.To)}
		for _, p := range t.Prizes {
			v.Lots = append(v.Lots, m.lotView(c, p))
		}
		out = append(out, v)
	}
	return out
}

// extraPlaces names the lone places that win one more lot: "111, 222, 333…".
func extraPlaces(c *webadmin.Ctx, tiers []diag.HunterTier) string {
	var places []string
	for _, t := range tiers {
		places = append(places, i18n.Num(t.From).In(c.Lang))
	}
	return strings.Join(places, " · ")
}

func boardOf(t diag.HunterRewardTable, board int64) *diag.HunterBoard {
	for i := range t.Boards {
		if t.Boards[i].Board == board {
			return &t.Boards[i]
		}
	}
	return nil
}

// tiersView is the readable part of the rank rewards page.
type tiersView struct {
	Tiers  []tierView
	Extra  string
	Boards []tierView // the first place of the other rankings
	Notes  []planNote
	Place  string // the place asked for
	Asked  string // what it wins, in one sentence
	First  i18n.Msg
}

// tiersView reads what each place of the event wins; an unreadable table gives an empty view,
// the page says why next to its form.
func (m *module) tiersView(r *http.Request, c *webadmin.Ctx, ev admincore.HunterEvent) tiersView {
	var v tiersView
	t, err := m.diag.HunterRewards(int32(ev.ID))
	if err != nil {
		m.log.Warn("challenges: rank rewards not read", "error", err)
		return v
	}
	v.Notes = m.planNotes(c, t.Points)
	titles := map[int64]string{}
	for _, b := range ev.Boards {
		titles[b.RankType] = m.boardTitle(c, b.Title, b.RankType, b.MissionID)
	}
	wins := func(prizes []diag.HunterPrize) string {
		var lots []string
		for _, p := range prizes {
			lots = append(lots, m.lotView(c, p).Text)
		}
		return enumerate(c, lots)
	}
	for _, b := range t.Boards {
		if b.Board != admincore.HunterRankTotal {
			for _, x := range m.tierViews(c, b.Tiers) {
				title := titles[b.Board]
				if title == "" {
					title = c.T("Board %d", b.Board)
				}
				x.Places = title + ", " + x.Places
				v.Boards = append(v.Boards, x)
			}
			continue
		}
		v.Tiers, v.Extra = m.tierViews(c, b.Tiers), extraPlaces(c, b.Extra)
		if first := b.At(1); len(first) > 0 {
			v.First = tr.M("The first hunter of the week receives <strong>%s</strong>.", wins(first))
		}
		if n, ok := wholeNumber(r.URL.Query().Get("place")); ok && n > 0 {
			v.Place, v.Asked = itoa(n), c.T("Place %d wins nothing.", n)
			if prizes := b.At(n); len(prizes) > 0 {
				v.Asked = c.T("Place %d receives %s.", n, wins(prizes))
			}
		}
	}
	return v
}

// questIDs returns the quests of an event.
func questIDs(ev admincore.HunterEvent) (out []int32) {
	for _, q := range ev.Quests {
		out = append(out, int32(q.MissionID))
	}
	return out
}

// enumerate writes "a, b and c".
func enumerate(c *webadmin.Ctx, parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return c.T("%s and %s##list", strings.Join(parts[:len(parts)-1], ", "), parts[len(parts)-1])
}
