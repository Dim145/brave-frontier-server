package challenges

// Colosseum and Arena, read-only: the Colosseum season and its rankings by class, the Arena
// and its ranking, and a player's state in each.

import (
	"net/http"
	"net/url"

	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

func pvpRows(entries []admincore.PvpEntry, tabKey string, extra func(admincore.PvpEntry) string) []boardRow {
	rows := make([]boardRow, 0, len(entries))
	for _, e := range entries {
		row := boardRow{Order: e.Order, UserID: e.UserID, Name: e.Name, Level: e.Level, Value: e.Points, Runs: e.Battles, Tab: tabKey}
		if extra != nil {
			row.Extra = extra(e)
		}
		rows = append(rows, row)
	}
	return rows
}

type colosseumBoardView struct {
	boardView
	MaxCost int64
}

type colosseumView struct {
	Tabs                 []tab
	Season               admincore.ColosseumSeason
	Stats                admincore.ColosseumStats
	Boards               []colosseumBoardView
	Past                 []option // the past seasons (address, title)
	NowHref              string
	PoolHref             string
	Read                 i18n.Msg   // the season, in one sentence
	Prizes               []tierView // what it pays by place
	CanGift, CanAnnounce bool       // the account may open the page of the link
}

func colosseumHref(season string, sandbox bool, current string) string {
	q := url.Values{}
	if season != current {
		q.Set("season", season)
	}
	if sandbox {
		q.Set("pool", "sandbox")
	}
	if len(q) == 0 {
		return "/challenges/colosseum"
	}
	return "/challenges/colosseum?" + q.Encode()
}

func (m *module) colosseum(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	current := admincore.ColosseumSeasonNow()
	id := r.URL.Query().Get("season")
	if !admincore.ValidColosseumSeason(id) || id > current {
		id = current
	}
	sandbox := r.URL.Query().Get("pool") == "sandbox"
	season, err := m.core.ColosseumSeason(r.Context(), id, sandbox)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	st, err := m.core.ColosseumStats(r.Context())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v := colosseumView{CanGift: c.Opens("/gifts/new"), CanAnnounce: c.Opens("/news/announce"), Tabs: tabs(sectionChallenges, "/challenges/colosseum"), Season: season, Stats: st,
		PoolHref: colosseumHref(id, !sandbox, current)}
	if id != current {
		v.NowHref = colosseumHref(current, sandbox, current)
	}
	for _, b := range season.Boards {
		closed := func(e admincore.PvpEntry) string {
			if e.Closed {
				return c.T("archived place")
			}
			if !season.Current {
				return c.T("not back yet")
			}
			return ""
		}
		v.Boards = append(v.Boards, colosseumBoardView{MaxCost: b.Class.MaxCost, boardView: boardView{Key: "class-" + itoa(b.Class.ID),
			Title: c.Text(b.Class.Name), Value: c.T("Season CBP"), Rows: pvpRows(b.Entries, "colosseum", closed), Ranked: b.Ranked, Counted: true}})
	}
	for _, past := range season.Past {
		if past != id {
			v.Past = append(v.Past, option{Value: colosseumHref(past, sandbox, current), Label: admincore.ColosseumTitle(past)})
		}
	}
	v.Read = tr.M("The season of %s ended on <strong>%s</strong>. Its gems wait for each player's next visit to the Colosseum.", season.Title, c.Moment(season.Ends))
	if season.Current {
		v.Read = tr.M("The season of %s ends on <strong>%s</strong>. The next one starts right after it, by itself.", season.Title, c.Moment(season.Ends))
	}
	v.Prizes = m.tierViews(c, diag.ColosseumPrizes())
	p := m.page(r, c, sectionChallenges, c.T("Colosseum"), web.Crumb{Label: c.T("Colosseum")})
	p.Data = v
	m.render(w, r, http.StatusOK, "colosseum", p)
}

type arenaView struct {
	Tabs     []tab
	Board    admincore.ArenaBoard
	Rows     []boardRow
	Ranks    []admincore.ArenaRankInfo
	PoolHref string
	// Bots: the generated bots (extension X27, arena_bots.go).
	Bots arenaBotsView
}

func (m *module) arena(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.renderArena(w, r, c, http.StatusOK, nil, "")
}

// renderArena renders the Arena page; edit fills the bots panel of a form sent back (nil: the
// file as written), problem is said at the top.
func (m *module) renderArena(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, edit func(*arenaBotsView), problem string) {
	sandbox := r.URL.Query().Get("pool") == "sandbox"
	board, err := m.core.ArenaBoard(r.Context(), sandbox)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	bots, err := m.arenaBotsView(r, c)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if edit != nil {
		edit(&bots)
		bots.models(c, "")
	} else {
		bots.models(c, r.URL.Query().Get("bots"))
	}
	names := map[int64]string{}
	ranks := admincore.ArenaRanks()
	for _, rk := range ranks {
		names[rk.ID] = rk.Name
	}
	v := arenaView{Tabs: tabs(sectionChallenges, "/challenges/arena"), Board: board, Ranks: ranks, PoolHref: "/challenges/arena?pool=sandbox", Bots: bots}
	if sandbox {
		v.PoolHref = "/challenges/arena"
	}
	v.Rows = pvpRows(board.Entries, "arena", func(e admincore.PvpEntry) string {
		rank := names[e.Rank]
		if rank == "" {
			rank = c.T("rank %d", e.Rank)
		}
		return c.T("%s · %d win(s)", rank, e.Wins)
	})
	p := m.page(r, c, sectionChallenges, c.T("Arena"), web.Crumb{Label: c.T("Arena")})
	if problem != "" {
		p.Problem = problem
	} else if bots.Report != nil && bots.Report.Conflict {
		p.Problem = hunterEventConflict(c)
	}
	p.Data = v
	m.render(w, r, status, "arena", p)
}

// ---- A player's Colosseum and Arena tabs -----------------------------------------------

func (m *module) loadPlayerPvp(r *http.Request, v *playerView) error {
	colo, arena, err := m.core.PlayerPvp(r.Context(), v.ID)
	if err != nil {
		return err
	}
	v.Colosseum, v.Arena, v.SeasonTitle = colo, arena, admincore.ColosseumTitle(colo.Season)
	return nil
}
