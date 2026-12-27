package mcpadmin

// The tool tickets_review: the totals first, then the tickets, a page at a time (as gates does).
// The figures are those of internal/diag (Tickets), as on the page of the tickets.

import (
	"context"
	"slices"
	"strconv"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
)

type ticketsInput struct {
	ID     *int64 `json:"id,omitempty" jsonschema:"id of one ticket, for its detail, its icon included; absent: a list"`
	List   string `json:"list,omitempty" jsonschema:"without id, what to list: all (default), held (the tickets that players hold, the most held first) or issues (those with something wrong)"`
	Query  string `json:"query,omitempty" jsonschema:"keeps the names that hold these words, or this id: names of tickets or of the gate they open"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of tickets at most (default 50, 200 at most)"`
	Offset int    `json:"offset,omitempty" jsonschema:"number of tickets to skip: the next_offset of the previous answer"`
}

// Values of ticketsInput.List.
const (
	listAll    = "all"
	listHeld   = "held"
	listIssues = "issues"
)

// ticketLine is a ticket in the list.
type ticketLine struct {
	ID   string    `json:"id"`
	Name string    `json:"name,omitempty"`
	Gate *diag.Ref `json:"gate,omitempty"`
	Any  bool      `json:"any_gate,omitempty"`
	// Each: tickets for one summon, when it takes more than one.
	Each   int64    `json:"per_pull,omitempty"`
	Held   int64    `json:"held"`
	Owned  int64    `json:"players"`
	OnRail bool     `json:"on_rail"`
	Issues []string `json:"issues,omitempty"`
}

type ticketsAnswer struct {
	// AllHeld: every ticket the players hold, the plain ones included.
	AllHeld          int64          `json:"all_held"`
	Universal        int64          `json:"universal_held"`
	UniversalPlayers int64          `json:"universal_players"`
	KindsHeld        int            `json:"kinds_held"`
	Issues           map[string]int `json:"issues"`
	listPage
	Tickets []ticketLine `json:"tickets"`
}

func ticketsShort(all diag.TicketsView, q catalog.Query, in ticketsInput) ticketsAnswer {
	out := ticketsAnswer{AllHeld: all.Universal, Universal: all.Universal, UniversalPlayers: all.UniversalPlayers, Issues: map[string]int{}}
	var lines []ticketLine
	for _, t := range all.Tickets {
		out.AllHeld += t.Held
		if t.Held > 0 {
			out.KindsHeld++
		}
		for _, code := range t.Issues {
			out.Issues[code]++
		}
		if in.List == listHeld && t.Held == 0 || in.List == listIssues && len(t.Issues) == 0 {
			continue
		}
		id, _ := strconv.ParseUint(t.ID, 10, 32)
		if !matches(q, uint32(id), t.Name, t.Gate.Name) {
			continue
		}
		l := ticketLine{ID: t.ID, Name: label(t.Name), Any: t.Any, Held: t.Held, Owned: t.Owned, OnRail: t.OnRail, Issues: t.Issues}
		if !t.Any {
			l.Gate = &diag.Ref{ID: t.Gate.ID, Name: label(t.Gate.Name)}
		}
		if t.Each > 1 {
			l.Each = t.Each
		}
		lines = append(lines, l)
	}
	if in.List == listHeld {
		slices.SortStableFunc(lines, func(a, b ticketLine) int { return int(min(max(b.Held-a.Held, -1), 1)) })
	}
	out.Tickets, out.listPage = paged(lines, in.Offset, clamp(in.Limit, linesDefault, linesMax), "tickets")
	return out
}

func (h *Handler) ticketsTool(d *diag.Service) tool {
	return add(h, spec{Name: "tickets_review", Title: "Summon tickets: what they open, who holds them", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
		Desc: "How many summon tickets the players hold, and what each opens. First the totals, over every ticket whatever the page: all_held (every ticket the players hold), " +
			"universal_held (the plain tickets among them, which open every gate and are not in the list), kinds_held (tickets of the list that someone holds), issues (how many tickets have each problem). " +
			"Then the tickets, a page at a time: the gate each opens (any_gate: all of them), the tickets needed for one summon when more than one, how many are held and by how many players, " +
			"and what is wrong: ticket.no_gate (opens a gate the game does not have), ticket.no_name, ticket.no_icon. list=held keeps those that players hold, id gives one in full. " +
			"A ticket sent and not collected yet is not counted."},
		func(ctx context.Context, c *call, in ticketsInput) (any, error) {
			switch {
			case in.ID != nil && in.List != "":
				return nil, refusal{"give either id (one ticket) or list, not both"}
			case !slices.Contains([]string{"", listAll, listHeld, listIssues}, in.List):
				return nil, refusal{"unknown list \"" + in.List + "\": all, held or issues"}
			}
			all, err := d.Tickets(ctx, h.now())
			if err != nil {
				return nil, diagErr(err)
			}
			if in.ID == nil {
				return ticketsShort(all, catalog.ParseQuery(in.Query), in), nil
			}
			c.target = itoa(*in.ID)
			i := slices.IndexFunc(all.Tickets, func(t diag.TicketView) bool { return t.ID == c.target })
			if i < 0 {
				return nil, refusal{"no ticket " + c.target + ": call tickets_review without id for the list, or with query to search a name"}
			}
			return all.Tickets[i], nil
		})
}
