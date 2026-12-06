package challenges

// Frontier Hunter: the current investigation week (or a past week), the event held open and
// its quests, the rankings (total and MVP, by pool), the claims, and a player's Frontier
// Hunter (hunter rank, lobby, rankings as they see them). Everything is read-only; the rank
// rewards and the choice of the event in service are written through the overlay
// (hunter_rewards.go, hunter_event.go).

import (
	"net/http"
	"net/url"
	"strconv"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// boardRow is a row of a ranking (template df-board).
type boardRow struct {
	Order  int64
	UserID string
	Name   string
	Level  int64
	Value  int64
	Runs   int64
	Self   bool   // the player of the profile
	Tab    string // the profile tab the link leads to
	Extra  string // one more column (arena rank, archived place…)
}

type boardView struct {
	Key     string // id in the page
	Title   string
	Value   string // title of the column
	Rows    []boardRow
	Ranked  int
	Counted bool
}

// boardValueLabel returns what a board ranks.
func boardValueLabel(rankType int64) i18n.Msg {
	switch {
	case rankType == admincore.HunterRankTotal:
		return same("Frontier Service")
	case rankType >= admincore.HunterRankQuestFirst && rankType <= admincore.HunterRankQuestLast:
		return tr.N("Best score")
	}
	switch rankType {
	case 201:
		return tr.N("Sparks")
	case 202:
		return same("Overkills")
	case 203:
		return same("Multi-kills")
	case 204:
		return tr.N("Enemies finished with a BB")
	case 205:
		return tr.N("One-turn wins")
	case 206:
		return tr.N("Participations")
	}
	return tr.N("Value")
}

// boardTitle returns the title of an MVP board, in the language of the request; that of a
// quest the table does not name takes the name of its mission.
func (m *module) boardTitle(c *webadmin.Ctx, title i18n.Msg, rankType int64, mission string) string {
	if title.IsZero() {
		return c.T("Board %d", rankType)
	}
	if title.ID != admincore.HunterQuestBoardTitle(mission).ID {
		return c.Text(title)
	}
	if id, err := strconv.ParseInt(mission, 10, 32); err == nil {
		if mi, ok := m.catalog().Mission(int32(id)); ok && mi.Name != "" {
			return c.T("MVP of quest %s", mi.Name)
		}
	}
	return c.Text(title)
}

func boardRows(entries []admincore.HunterEntry, self, tabKey string) []boardRow {
	rows := make([]boardRow, 0, len(entries))
	for _, e := range entries {
		order := e.Order
		if order >= 9999 { // the row of the player without a place (kUnplacedOrder)
			order = 0
		}
		rows = append(rows, boardRow{Order: order, UserID: e.UserID, Name: e.Name, Level: e.Level, Value: e.Value, Runs: e.Runs,
			Self: e.UserID == self, Tab: tabKey})
	}
	return rows
}

type questView struct {
	admincore.HunterQuest
	Name    string
	Percent string
}

type claimView struct {
	admincore.HunterClaim
	Week string // "week of 2 Nov 2026"
}

type hunterView struct {
	Tabs        []tab
	Features    admincore.ChallengeFeatures
	Event       admincore.HunterEvent
	Week        admincore.HunterWeek
	WeekLabel   string
	Quests      []questView
	Total       boardView
	MVP         []boardView
	Claims      []claimView
	Pending     int
	PrevHref    string
	NextHref    string
	NowHref     string
	PoolHref    string
	RankRewards int
	CanEdit     bool
	// ByFile: the current event was chosen at startup by server/frontier_hunter.json
	// (extension X7); otherwise it is the last row of challenge_mst.
	ByFile bool
}

// hunterWeekLabel returns "from Monday 2 Nov 2026 to Sunday 8 Nov 2026".
func hunterWeekLabel(c *webadmin.Ctx, starts, ends int64) string {
	return c.T("from Monday %s to Sunday %s", zoneDate(c.Lang, starts), zoneDate(c.Lang, ends-1))
}

func (m *module) hunterHref(cycle int64, sandbox bool, current int64) string {
	q := url.Values{}
	if cycle != current {
		q.Set("week", strconv.FormatInt(cycle, 10))
	}
	if sandbox {
		q.Set("pool", "sandbox")
	}
	if len(q) == 0 {
		return "/challenges/frontier-hunter"
	}
	return "/challenges/frontier-hunter?" + q.Encode()
}

func (m *module) hunter(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	current := admincore.HunterCycleNow()
	cycle := current
	if n, err := strconv.ParseInt(r.URL.Query().Get("week"), 10, 64); err == nil && n >= 0 && n <= current {
		cycle = n
	}
	sandbox := r.URL.Query().Get("pool") == "sandbox"
	week, err := m.core.HunterWeek(r.Context(), cycle, sandbox)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	claims, pending, err := m.core.HunterClaims(r.Context(), 20)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v := hunterView{Tabs: tabs(sectionChallenges, "/challenges/frontier-hunter"), Features: admincore.Features(), Event: admincore.HunterEventNow(),
		Week: week, WeekLabel: hunterWeekLabel(c, week.Starts, week.Ends), Pending: len(pending), RankRewards: len(admincore.HunterRankRewards()),
		CanEdit:  c.Account.Can(adminauth.PermContentWrite) && m.overlay() != nil,
		PoolHref: m.hunterHref(cycle, !sandbox, current)}
	if boot := forge.GetHunterEventStatus(); boot.Applied && int64(boot.Event) == v.Event.ID {
		v.ByFile = true
	}
	if cycle > 0 {
		v.PrevHref = m.hunterHref(cycle-1, sandbox, current)
	}
	if cycle < current {
		v.NextHref, v.NowHref = m.hunterHref(cycle+1, sandbox, current), m.hunterHref(current, sandbox, current)
	}
	cat := m.catalog()
	for _, q := range v.Event.Quests {
		v.Quests = append(v.Quests, questView{HunterQuest: q, Name: cat.MissionName(int32(q.MissionID)),
			Percent: web.Percent(c.Lang, q.ServicePercent)})
	}
	v.Total = boardView{Key: "total", Title: c.Text(week.Total.Title), Value: c.Text(boardValueLabel(admincore.HunterRankTotal)),
		Rows: boardRows(week.Total.Entries, "", "frontier-hunter"), Ranked: week.Total.Ranked, Counted: true}
	for i, b := range week.MVP {
		v.MVP = append(v.MVP, boardView{Key: "mvp-" + strconv.Itoa(i), Title: m.boardTitle(c, b.Title, b.RankType, b.MissionID), Value: c.Text(boardValueLabel(b.RankType)),
			Rows: boardRows(b.Entries, "", "frontier-hunter"), Ranked: b.Ranked, Counted: i < len(v.Event.Boards) && v.Event.Boards[i].Counted})
	}
	for _, cl := range claims {
		v.Claims = append(v.Claims, claimView{HunterClaim: cl, Week: hunterCycleLabel(c, cl.Cycle)})
	}
	p := m.page(r, c, sectionChallenges, "Frontier Hunter", web.Crumb{Label: "Frontier Hunter"})
	p.Data = v
	m.render(w, r, http.StatusOK, "frontier-hunter", p)
}

// ---- A player's Frontier Hunter tab -------------------------------------------------

type hunterQuestRow struct {
	admincore.PlayerHunterQuest
	Name string
}

type playerHunterView struct {
	admincore.PlayerHunter
	WeekLabel  string
	LobbyLabel string // the week the lobby is about
	Quests     []hunterQuestRow
	Boards     []boardView
	Claims     []claimView
	Pending    []string
}

// hunterCycleLabel returns "week of 2 Nov 2026".
func hunterCycleLabel(c *webadmin.Ctx, cycle int64) string {
	return c.T("week of %s", zoneDate(c.Lang, admincore.HunterCycleStart(cycle)))
}

func (m *module) loadPlayerHunter(r *http.Request, v *playerView) error {
	p, err := m.core.PlayerHunter(r.Context(), v.ID)
	if err != nil {
		return err
	}
	c := v.c
	hv := playerHunterView{PlayerHunter: p, WeekLabel: hunterCycleLabel(c, p.Cycle), LobbyLabel: hunterCycleLabel(c, p.Lobby.Cycle)}
	cat := m.catalog()
	for _, q := range p.Week {
		hv.Quests = append(hv.Quests, hunterQuestRow{PlayerHunterQuest: q, Name: cat.MissionName(int32(q.MissionID))})
	}
	titles := map[int64]string{}
	for _, def := range admincore.HunterEventNow().Boards {
		titles[def.RankType] = m.boardTitle(c, def.Title, def.RankType, def.MissionID)
	}
	for i, b := range p.Boards {
		bv := boardView{Key: "board-" + strconv.Itoa(i), Rows: boardRows(b.Entries, v.ID, "frontier-hunter"), Counted: true}
		switch b.Kind {
		case 0:
			bv.Title, bv.Value = c.T("Friends"), c.Text(boardValueLabel(admincore.HunterRankTotal))
		case 1:
			bv.Title, bv.Value = c.T("Ranking of the week"), c.Text(boardValueLabel(admincore.HunterRankTotal))
		default:
			bv.Title, bv.Value = titles[b.RankType], c.Text(boardValueLabel(b.RankType))
			if bv.Title == "" {
				bv.Title = m.boardTitle(c, i18n.Msg{}, b.RankType, "")
			}
		}
		hv.Boards = append(hv.Boards, bv)
	}
	for _, cl := range p.Claims {
		hv.Claims = append(hv.Claims, claimView{HunterClaim: cl, Week: hunterCycleLabel(c, cl.Cycle)})
	}
	for _, cycle := range p.Pending {
		hv.Pending = append(hv.Pending, hunterCycleLabel(c, cycle))
	}
	v.Hunter = hv
	return nil
}
