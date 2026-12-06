package challenges

// Overview of the challenges: one card per section, with the figure that matters, and the
// player search.

import (
	"net/http"

	"bfserver/internal/admincore"
	"bfserver/internal/webadmin"
)

// overviewCard is a section as one card.
type overviewCard struct {
	Href, Icon, Title string
	Value             string
	Hint              string
	Lines             []string
	// Warn: the card signals something to do.
	Warn bool
}

// overviewParts lists what each section puts in the overview, in order.
var overviewParts = []func(m *module, r *http.Request, c *webadmin.Ctx) (overviewCard, error){
	(*module).raidCard,
	(*module).gateCard,
	(*module).hunterCard,
	(*module).colosseumCard,
	(*module).arenaCard,
	(*module).dailyCard,
}

type overviewView struct {
	Tabs  []tab
	Cards []overviewCard
}

func (m *module) overview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v := overviewView{Tabs: tabs(sectionChallenges, sectionChallenges)}
	for _, part := range overviewParts {
		card, err := part(m, r, c)
		if err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Cards = append(v.Cards, card)
	}
	p := m.page(r, c, sectionChallenges, c.T("Challenges"))
	p.Data = v
	m.render(w, r, http.StatusOK, "preview", p)
}

// plural picks the singular one or the plural many (both already in the language lang) for
// n: French takes the singular for 0 and 1, English for 1 only.
func plural(lang string, n int, one, many string) string {
	if n == 1 || (n == 0 && lang == "fr") {
		return one
	}
	return many
}

func (m *module) raidCard(r *http.Request, c *webadmin.Ctx) (overviewCard, error) {
	rooms, _, err := m.core.RaidRooms(r.Context())
	if err != nil {
		return overviewCard{}, err
	}
	running, abandoned := 0, 0
	for _, room := range rooms {
		switch room.State {
		case admincore.RaidRoomRunning:
			running++
		case admincore.RaidRoomAbandoned:
			abandoned++
		}
	}
	card := overviewCard{Href: "/challenges/raids", Icon: "swords", Title: "Raids", Value: itoa(int64(len(rooms))),
		Hint: c.T("room(s) open in the database"), Lines: []string{plural(c.Lang, running, c.T("%d open run", running), c.T("%d open runs", running))}}
	if abandoned > 0 {
		card.Warn = true
		card.Lines = append(card.Lines, plural(c.Lang, abandoned, c.T("%d abandoned room to close", abandoned),
			c.T("%d abandoned rooms to close", abandoned)))
	}
	if f := admincore.Features(); f.Known && !f.Raid {
		card.Lines = append(card.Lines, c.T("raids disabled by BF_FEATURES"))
	}
	return card, nil
}

func (m *module) gateCard(r *http.Request, c *webadmin.Ctx) (overviewCard, error) {
	st, err := m.core.FrontierGateStats(r.Context())
	if err != nil {
		return overviewCard{}, err
	}
	gates := admincore.FrontierGates()
	offered := 0
	for _, g := range gates {
		if g.Offered {
			offered++
		}
	}
	players := int(st.Players)
	return overviewCard{Href: "/challenges/frontier-gate", Icon: "flag", Title: "Frontier Gate", Value: itoa(st.Runs),
		Hint: c.T("open run(s)"), Lines: []string{plural(c.Lang, players, c.T("%d player with progress", players), c.T("%d players with progress", players)),
			plural(c.Lang, offered, c.T("%d gate offered out of %d", offered, len(gates)), c.T("%d gates offered out of %d", offered, len(gates)))}}, nil
}

func (m *module) hunterCard(r *http.Request, c *webadmin.Ctx) (overviewCard, error) {
	week, err := m.core.HunterWeek(r.Context(), admincore.HunterCycleNow(), false)
	if err != nil {
		return overviewCard{}, err
	}
	ev := admincore.HunterEventNow()
	card := overviewCard{Href: "/challenges/frontier-hunter", Icon: "crown", Title: "Frontier Hunter", Value: itoa(int64(week.Players)),
		Hint: c.T("hunter(s) ranked this week"), Lines: []string{c.T("investigation week until %s (server time)", zoneDate(c.Lang, week.Ends-1))}}
	if n := len(ev.Quests); ev.ID != 0 {
		card.Lines = append(card.Lines, plural(c.Lang, n, c.T("event %d, %d quest", ev.ID, n), c.T("event %d, %d quests", ev.ID, n)))
	} else {
		card.Lines = append(card.Lines, c.T("no event: challenge_mst is empty"))
	}
	return card, nil
}

func (m *module) colosseumCard(r *http.Request, c *webadmin.Ctx) (overviewCard, error) {
	season, err := m.core.ColosseumSeason(r.Context(), admincore.ColosseumSeasonNow(), false)
	if err != nil {
		return overviewCard{}, err
	}
	return overviewCard{Href: "/challenges/colosseum", Icon: "shield-check", Title: c.T("Colosseum"), Value: itoa(int64(season.Players)),
		Hint: c.T("player(s) ranked this season"), Lines: []string{c.T("season %s, until %s", season.Title, zoneDate(c.Lang, season.Ends-1))}}, nil
}

func (m *module) arenaCard(r *http.Request, c *webadmin.Ctx) (overviewCard, error) {
	board, err := m.core.ArenaBoard(r.Context(), false)
	if err != nil {
		return overviewCard{}, err
	}
	battles := int(board.OpenBattles)
	return overviewCard{Href: "/challenges/arena", Icon: "star", Title: c.T("Arena"), Value: itoa(int64(board.Ranked)),
		Hint: c.T("player(s) in the Arena"), Lines: []string{plural(c.Lang, battles, c.T("%d open battle", battles), c.T("%d open battles", battles))}}, nil
}

func (m *module) dailyCard(r *http.Request, c *webadmin.Ctx) (overviewCard, error) {
	day, err := m.core.DailyOverview(r.Context())
	if err != nil {
		return overviewCard{}, err
	}
	tasks, challenges, players := len(day.Tasks), len(day.Challenges), int(day.ChallengePlayers)
	return overviewCard{Href: "/challenges/tasks", Icon: "list-ordered", Title: c.T("Daily tasks"), Value: itoa(day.TaskPlayers),
		Hint: c.T("player(s) advanced a task today"), Lines: []string{
			plural(c.Lang, tasks, c.T("%d task offered", tasks), c.T("%d tasks offered", tasks)) + ", " +
				plural(c.Lang, challenges, c.T("%d challenge", challenges), c.T("%d challenges", challenges)),
			plural(c.Lang, players, c.T("%d player on a challenge", players), c.T("%d players on a challenge", players))}}, nil
}
