package webgame

// Frontier Hunter: the list of rewards (Reward List of the hall). The client adds frohunId
// (the event) and frohunInfo ("1" or "2" depending on the button): frohunInfo chooses the
// tab; any other value gives the first one. Texts, numbers and dates in the language of
// the page (i18n catalog, game.hunter.*).

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/web"
)

// Reward is a reward, named by the server.
type Reward struct {
	Type  int32  // the game's present_type: 3 zel, 4 and 5 item, 6 unit, 7 sphere, 8 gems, 10 Hunter Rank, 11 karma…
	Name  string // name of the unit or of the item; empty for currencies
	Count int64
	Stars int32 // rarity of a unit, 0 otherwise
}

// HunterRankRow is a row of challenge_rank_reward_mst.
type HunterRankRow struct {
	Board    int32 // rank_type: 1 the overall ranking, 101 to 199 MVP of a quest, 201 to 207 MVP of the week
	Min, Max int32 // places; Max 0: unbounded; Min 0: row without a reward (replica of the hall)
	Reward   Reward
	Note     string // comment of the row: the name of the MVP award
}

// HunterPointRow is a points reward of a quest (chlng_mission_reward_mst).
type HunterPointRow struct {
	Quest  int32
	Points int64
	Reward Reward
}

// HunterLadderRow is the reward of a Hunter Rank (challenge_hr_mst).
type HunterLadderRow struct {
	Rank   int32
	Reward Reward
}

// HunterQuest is a quest of the event.
type HunterQuest struct {
	ID   int32
	Name string
}

// HunterBoard is an MVP board (challenge_mvp_mst); Quest 0: a total of the week.
type HunterBoard struct {
	Board int32
	Quest int32
}

// Hunter is a Frontier Hunter event.
type Hunter struct {
	EventID int32
	// Running: the event is in progress; WeekStart, WeekEnd: its hunting week (from Monday at
	// midnight, server time zone, to the next Monday), in Unix seconds.
	Running            bool
	WeekStart, WeekEnd int64
	Quests             []HunterQuest
	Boards             []HunterBoard
	Rank               []HunterRankRow
	Points             []HunterPointRow
	Ladder             []HunterLadderRow
}

// HunterFunc returns the event eventID at the instant now (0 or unknown: the current one);
// false without an event.
type HunterFunc func(eventID int32, now time.Time) (Hunter, bool)

// rewardView is a reward ready to display.
type rewardView struct {
	Name  string
	Qty   string // "×40", empty for a single one
	Stars int
}

type hunterTab struct {
	Label, Href string
	Current     bool
}

type hunterLine struct {
	Label   string
	Rewards []rewardView
}

type hunterAward struct {
	Name, For, Place string
	Rewards          []rewardView
}

type hunterQuestView struct {
	Name string
	Rows []hunterLine
}

type hunterView struct {
	EventID int32
	Tab     string // rank, points, ladder
	Tabs    []hunterTab
	Running bool
	Week    string // « Nov 09 – Nov 15 »
	Claim   string // "Nov 16": the Monday when the week is claimed

	Places []hunterLine // overall ranking, by range of places
	Lucky  []hunterLine // single places that share a reward
	Awards []hunterAward
	Quests []hunterQuestView
	Ladder []hunterLine
}

// number returns an integer with its separators, in the language of the page.
func number(lang string, n int64) string { return web.Number(lang, n) }

// rewardOf returns the reward as text, in the language of the page (the names of units and
// items stay those of the game).
func rewardOf(lang string, r Reward) rewardView {
	n := max(r.Count, 1)
	qty := ""
	if n > 1 {
		qty = "×" + number(lang, n)
	}
	switch r.Type {
	case 10:
		return rewardView{Name: web.T(lang, "game.hunter.reward.rank", number(lang, n))}
	case 3:
		return rewardView{Name: web.T(lang, "game.hunter.reward.zel", number(lang, n))}
	case 8:
		if n == 1 {
			return rewardView{Name: web.T(lang, "game.hunter.reward.gem")}
		}
		return rewardView{Name: web.T(lang, "game.hunter.reward.gems", number(lang, n))}
	case 11:
		return rewardView{Name: web.T(lang, "game.hunter.reward.karma", number(lang, n))}
	}
	name := strings.TrimSpace(r.Name)
	if name == "" {
		name = web.T(lang, "game.hunter.reward.unnamed")
	}
	return rewardView{Name: name, Qty: qty, Stars: int(r.Stars)}
}

// places returns "1st", "1 – 100", "20,001 and below" ("1er", "1 – 100" in French).
func places(lang string, lo, hi int32) string {
	switch {
	case hi == 0:
		return web.T(lang, "game.hunter.places.below", number(lang, int64(lo)))
	case lo == hi:
		return ordinal(lang, lo)
	}
	return number(lang, int64(lo)) + " – " + number(lang, int64(hi))
}

// ordinal returns "1st", "2nd", "3rd", "11th", "21st"; in French "1er", then "2e", "21e".
// The form of each language is in the catalog (game.hunter.ordinal.*), the choice of the
// form here.
func ordinal(lang string, n int32) string {
	form := "other"
	switch {
	case lang == "fr":
		if n == 1 {
			form = "one"
		}
	case n%100 < 11 || n%100 > 13:
		switch n % 10 {
		case 1:
			form = "one"
		case 2:
			form = "two"
		case 3:
			form = "few"
		}
	}
	return web.T(lang, "game.hunter.ordinal."+form, number(lang, int64(n)))
}

// monthsFR holds the abbreviated months, in French.
var monthsFR = [...]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}

// shortDay returns the day of a date in Unix seconds, in the server's time zone (the hunting
// weeks start on Monday at midnight in that time zone, intended deviation E44): "Jan 02",
// "02 janv." in French.
func shortDay(lang string, u int64) string {
	t := gme.GameTime(u)
	if lang == "fr" {
		return fmt.Sprintf("%02d %s", t.Day(), monthsFR[t.Month()-1])
	}
	return t.Format("Jan 02")
}

// boardFor returns what an MVP board ranks (rank_type); quest: the name of its quest.
func boardFor(lang string, board int32, quest string) string {
	switch {
	case board >= 101 && board <= 199:
		if quest != "" {
			return web.T(lang, "game.hunter.board.quest", quest)
		}
		return web.T(lang, "game.hunter.board.any_quest")
	case board >= 201 && board <= 207: // sparks, overkills, multi-kills, Brave Burst, one turn, games, assists
		return web.T(lang, "game.hunter.board."+strconv.Itoa(int(board)))
	}
	return web.T(lang, "game.hunter.board.week")
}

// hunterView returns the page for the request, in the language lang. Without a source or
// without an event: nil (the page says so).
func (p *Pages) hunterView(q url.Values, friend string, now time.Time, lang string) *hunterView {
	if p.cfg.Hunter == nil {
		return nil
	}
	var id int32
	if s := friendID(q.Get("frohunId")); s != "" && len(s) <= 9 {
		n, _ := strconv.Atoi(s)
		id = int32(n)
	}
	h, ok := p.cfg.Hunter(id, now)
	if !ok {
		return nil
	}
	v := &hunterView{EventID: h.EventID, Tab: "rank", Running: h.Running}
	switch q.Get("frohunInfo") {
	case "2":
		v.Tab = "points"
	case "3":
		v.Tab = "ladder"
	}
	event := strconv.Itoa(int(h.EventID))
	for _, t := range [][2]string{{"rank", "1"}, {"points", "2"}, {"ladder", "3"}} {
		v.Tabs = append(v.Tabs, hunterTab{Label: web.T(lang, "game.hunter.tab."+t[0]), Current: v.Tab == t[0],
			Href: self("frohunId", event, "frohunInfo", t[1], "friendId", friend)})
	}
	if h.Running && h.WeekEnd > h.WeekStart {
		v.Week = shortDay(lang, h.WeekStart) + " – " + shortDay(lang, h.WeekEnd-1)
		v.Claim = shortDay(lang, h.WeekEnd)
	}
	quests := map[int32]string{}
	for _, quest := range h.Quests {
		quests[quest.ID] = quest.Name
	}
	switch v.Tab {
	case "rank":
		v.Places, v.Lucky = rankLines(lang, h.Rank)
		boards := map[int32]int32{}
		for _, b := range h.Boards {
			boards[b.Board] = b.Quest
		}
		v.Awards = awards(lang, h.Rank, boards, quests)
	case "points":
		for i, quest := range h.Quests {
			qv := hunterQuestView{Name: quest.Name}
			if qv.Name == "" {
				qv.Name = web.T(lang, "game.hunter.quest", i+1)
			}
			var rows []HunterPointRow
			for _, r := range h.Points {
				if r.Quest == quest.ID {
					rows = append(rows, r)
				}
			}
			sort.SliceStable(rows, func(a, b int) bool { return rows[a].Points < rows[b].Points })
			for _, r := range rows {
				label := number(lang, r.Points)
				if n := len(qv.Rows); n > 0 && qv.Rows[n-1].Label == label {
					qv.Rows[n-1].Rewards = append(qv.Rows[n-1].Rewards, rewardOf(lang, r.Reward))
					continue
				}
				qv.Rows = append(qv.Rows, hunterLine{Label: label, Rewards: []rewardView{rewardOf(lang, r.Reward)}})
			}
			if len(qv.Rows) > 0 {
				v.Quests = append(v.Quests, qv)
			}
		}
	case "ladder":
		rows := append([]HunterLadderRow(nil), h.Ladder...)
		sort.SliceStable(rows, func(a, b int) bool { return rows[a].Rank < rows[b].Rank })
		for _, r := range rows {
			if r.Reward.Type == 10 || r.Rank <= 1 { // a rank is not paid in ranks
				continue
			}
			v.Ladder = append(v.Ladder, hunterLine{Label: strconv.Itoa(int(r.Rank)), Rewards: []rewardView{rewardOf(lang, r.Reward)}})
		}
	}
	return v
}

// rankLines returns the overall ranking by range of places (every row whose range contains
// the place is paid: they add up), and the single places that share the same reward (the
// "lucky" places), grouped. A duplicate row in the table (events 48, 83, 91) counts only
// once, as when claiming.
func rankLines(lang string, rows []HunterRankRow) (ranges, lucky []hunterLine) {
	type span struct{ lo, hi int32 }
	seen := map[HunterRankRow]bool{}
	bySpan := map[span][]rewardView{}
	var spans []span
	for _, r := range rows {
		if r.Board != 1 || r.Min <= 0 {
			continue
		}
		key := HunterRankRow{Board: r.Board, Min: r.Min, Max: r.Max, Reward: Reward{Type: r.Reward.Type, Name: r.Reward.Name, Count: r.Reward.Count}}
		if seen[key] {
			continue
		}
		seen[key] = true
		s := span{r.Min, r.Max}
		if _, ok := bySpan[s]; !ok {
			spans = append(spans, s)
		}
		bySpan[s] = append(bySpan[s], rewardOf(lang, r.Reward))
	}
	sort.Slice(spans, func(a, b int) bool {
		if spans[a].lo != spans[b].lo {
			return spans[a].lo < spans[b].lo
		}
		ha, hb := spans[a].hi, spans[b].hi
		return hb == 0 || (ha != 0 && ha < hb)
	})
	// Single places: grouped by reward when at least three share it.
	sig := func(rs []rewardView) string {
		var b strings.Builder
		for _, r := range rs {
			b.WriteString(r.Name + "|" + r.Qty + ";")
		}
		return b.String()
	}
	singles := map[string][]int32{}
	for _, s := range spans {
		if s.lo == s.hi {
			k := sig(bySpan[s])
			singles[k] = append(singles[k], s.lo)
		}
	}
	done := map[string]bool{}
	for _, s := range spans {
		rewards := bySpan[s]
		if k := sig(rewards); s.lo == s.hi && len(singles[k]) >= 3 {
			if !done[k] {
				done[k] = true
				labels := make([]string, 0, len(singles[k]))
				for _, n := range singles[k] {
					labels = append(labels, number(lang, int64(n)))
				}
				lucky = append(lucky, hunterLine{Label: strings.Join(labels, ", "), Rewards: rewards})
			}
			continue
		}
		ranges = append(ranges, hunterLine{Label: places(lang, s.lo, s.hi), Rewards: rewards})
	}
	return ranges, lucky
}

// awards returns the MVP awards (one board per quest, and the totals of the week). An award
// without a name in the table is called "MVP", in every language.
func awards(lang string, rows []HunterRankRow, boards map[int32]int32, quests map[int32]string) []hunterAward {
	var out []hunterAward
	index := map[[3]int32]int{}
	for _, r := range rows {
		if r.Board == 1 || r.Min <= 0 {
			continue
		}
		key := [3]int32{r.Board, r.Min, r.Max}
		i, ok := index[key]
		if !ok {
			name := clean(r.Note, 60)
			if name == "" {
				name = "MVP"
			}
			i = len(out)
			index[key] = i
			out = append(out, hunterAward{Name: name, For: boardFor(lang, r.Board, quests[boards[r.Board]]), Place: places(lang, r.Min, r.Max)})
		}
		out[i].Rewards = append(out[i].Rewards, rewardOf(lang, r.Reward))
	}
	return out
}
