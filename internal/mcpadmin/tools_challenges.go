package mcpadmin

// The tool challenges_state: the challenge modes at a glance; on request one raid room in full, the
// open rooms or the Brave Points prizes, a page at a time (as gates does).

import (
	"context"
	"slices"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
)

type challengesInput struct {
	Room   int64  `json:"room,omitempty" jsonschema:"id of one raid room, open or closed, for its detail: members, run, settings; absent: the glance or a list"`
	List   string `json:"list,omitempty" jsonschema:"without room, what to list instead of the glance: rooms (the open raid rooms) or prizes (the Brave Points prizes of the daily tasks)"`
	Query  string `json:"query,omitempty" jsonschema:"with list, keeps the names that hold these words, or this id: world, mission or master of a room; title of a prize"`
	Limit  int    `json:"limit,omitempty" jsonschema:"with list, number of lines at most (default 50, 200 at most)"`
	Offset int    `json:"offset,omitempty" jsonschema:"with list, number of lines to skip: the next_offset of the previous answer"`
}

// Values of challengesInput.List.
const (
	listRooms  = "rooms"
	listPrizes = "prizes"
)

// glanceRooms: open raid rooms in the glance, the most recent.
const glanceRooms = 5

// roomLine is an open raid room in a list.
type roomLine struct {
	Room     int64     `json:"room"`
	State    string    `json:"state"`
	Why      string    `json:"why,omitempty"` // what keeps it
	World    string    `json:"world"`
	Mission  string    `json:"mission,omitempty"`
	Master   diag.Ref  `json:"master"`
	Members  int       `json:"members"`
	Capacity int64     `json:"capacity"`
	Created  diag.Time `json:"created_at"`
	LastSeen diag.Time `json:"last_seen"`
}

type roomsPage struct {
	listPage
	// Truncated: there are more open rooms than the server reads.
	Truncated bool       `json:"truncated,omitempty"`
	Rooms     []roomLine `json:"rooms"`
}

type taskLine struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Desc   string `json:"description,omitempty"`
	Needed int64  `json:"needed"`
	Points int64  `json:"brave_points"`
}

type challengeLine struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Desc string `json:"description,omitempty"`
	// Target: 0, a condition this server cannot count: the challenge is not offered.
	Target int64 `json:"target"`
}

// dayGlance is the daily tasks and challenges, without the prizes.
type dayGlance struct {
	Day              string          `json:"day"`
	NextReset        diag.Time       `json:"next_reset"`
	Tasks            []taskLine      `json:"tasks"`
	Bonus            int64           `json:"bonus_brave_points"`
	TaskPlayers      int64           `json:"players_on_tasks"`
	OtherTasks       []taskLine      `json:"tasks_of_other_days"`
	Challenges       []challengeLine `json:"challenges"`
	ChallengesEnd    diag.Time       `json:"challenges_end"`
	ChallengePlayers int64           `json:"players_on_challenges"`
	Prizes           int             `json:"prizes"`
}

type prizeLine struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Count int64  `json:"count"`
	Cost  int64  `json:"brave_points"`
	// Milestone: given when the total of Brave Points reaches brave_points, which are not spent.
	Milestone   bool  `json:"milestone,omitempty"`
	MaxClaims   int64 `json:"max_claims,omitempty"` // absent: no limit
	PresentType int64 `json:"present_type"`
	Target      int64 `json:"target_id,omitempty"`
}

type prizesAnswer struct {
	listPage
	Prizes []prizeLine `json:"prizes"`
}

func orText(name, id string) string {
	if name != "" {
		return label(name)
	}
	return id
}

func roomOf(r admincore.RaidRoom) roomLine {
	return roomLine{Room: r.ID, State: r.State, Why: r.Why.String(), World: orText(r.WorldName, r.WorldID), Mission: orText(r.MissionName, r.MissionID),
		Master: diag.Ref{ID: r.MasterID, Name: label(r.MasterName)}, Members: r.Present(), Capacity: r.Capacity,
		Created: diag.Time(r.CreatedAt), LastSeen: diag.Time(r.LastSeen)}
}

func pageRooms(rooms []admincore.RaidRoom, truncated bool, q catalog.Query, offset, limit int) roomsPage {
	out := roomsPage{Truncated: truncated}
	var lines []roomLine
	for _, r := range rooms {
		if l := roomOf(r); matches(q, uint32(l.Room), l.World, l.Mission, l.Master.Name) {
			lines = append(lines, l)
		}
	}
	out.Rooms, out.listPage = paged(lines, offset, limit, "open rooms")
	return out
}

func taskLines(tasks []admincore.DailyTask) []taskLine {
	out := []taskLine{}
	for _, t := range tasks {
		out = append(out, taskLine{t.Key, t.Title, t.Desc, t.Needed, t.Points})
	}
	return out
}

func dayOf(o admincore.DailyOverview) dayGlance {
	out := dayGlance{Day: o.DayKey, NextReset: diag.Time(o.NextReset), Tasks: taskLines(o.Tasks), Bonus: o.Bonus, TaskPlayers: o.TaskPlayers,
		OtherTasks: taskLines(o.Others), Challenges: []challengeLine{}, ChallengesEnd: diag.Time(o.WindowEnds), ChallengePlayers: o.ChallengePlayers,
		Prizes: len(o.Prizes)}
	for _, c := range o.Challenges {
		out.Challenges = append(out.Challenges, challengeLine{c.ID, c.Name, c.Desc, c.Target})
	}
	return out
}

func pagePrizes(prizes []admincore.DailyPrize, q catalog.Query, in challengesInput) prizesAnswer {
	var out prizesAnswer
	var lines []prizeLine
	for _, p := range prizes {
		if !matches(q, uint32(p.ID), p.Title) {
			continue
		}
		l := prizeLine{ID: p.ID, Title: p.Title, Count: p.Count, Cost: p.Cost, Milestone: p.Milestone, MaxClaims: p.MaxClaims, PresentType: p.PresentType, Target: p.TargetID}
		if p.Unlimited() {
			l.MaxClaims = 0
		}
		lines = append(lines, l)
	}
	out.Prizes, out.listPage = paged(lines, in.Offset, clamp(in.Limit, linesDefault, linesMax), "prizes")
	return out
}

func (h *Handler) challengesTool(core *admincore.Service) tool {
	return add(h, spec{Name: "challenges_state", Title: "Challenges", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
		Desc: "The challenges at a glance: raids, the open rooms (the five most recent) and their number (total); frontier_gate and colosseum, the players and the open runs or battles; " +
			"day, the tasks and the challenges of the day, how many players are on them, and the number of prizes. " +
			"For more, call it again: room gives one raid room in full; list=rooms every open room; list=prizes the prizes that Brave Points buy, or give at a total (milestone). " +
			"challenges_check says how each challenge mode stands and what comes next." + untrusted},
		func(ctx context.Context, c *call, in challengesInput) (any, error) {
			switch {
			case in.Room < 0:
				return nil, refusal{"id of a raid room expected"}
			case in.Room > 0 && in.List != "":
				return nil, refusal{"give either room (one room) or list, not both"}
			case !slices.Contains([]string{"", listRooms, listPrizes}, in.List):
				return nil, refusal{"unknown list \"" + in.List + "\": rooms or prizes"}
			case in.List == "" && (in.Query != "" || in.Limit != 0 || in.Offset != 0):
				return nil, refusal{"query, limit and offset go with list: rooms or prizes"}
			}
			q := catalog.ParseQuery(in.Query)
			switch {
			case in.Room > 0:
				c.target = itoa(in.Room)
				room, err := core.RaidRoom(ctx, in.Room)
				if err != nil {
					return nil, err
				}
				return map[string]any{"room": room}, nil
			case in.List == listRooms:
				rooms, truncated, err := core.RaidRooms(ctx)
				if err != nil {
					return nil, err
				}
				return pageRooms(rooms, truncated, q, in.Offset, clamp(in.Limit, linesDefault, linesMax)), nil
			case in.List == listPrizes:
				day, err := core.DailyOverview(ctx)
				if err != nil {
					return nil, err
				}
				return pagePrizes(day.Prizes, q, in), nil
			}
			res := map[string]any{}
			rooms, truncated, err := core.RaidRooms(ctx)
			raids := pageRooms(rooms, truncated, q, 0, glanceRooms)
			if raids.NextOffset > 0 {
				raids.Note = sprintf("%d more open rooms: call again with list=rooms", raids.Total-raids.Shown)
				raids.NextOffset = 0
			}
			section(res, "raids", raids, err)
			gate, err := core.FrontierGateStats(ctx)
			section(res, "frontier_gate", map[string]int64{"players": gate.Players, "open_runs": gate.Runs}, err)
			colo, err := core.ColosseumStats(ctx)
			section(res, "colosseum", map[string]int64{"players": colo.Players, "open_battles": colo.OpenBattles}, err)
			daily, err := core.DailyOverview(ctx)
			section(res, "day", dayOf(daily), err)
			return res, nil
		})
}
