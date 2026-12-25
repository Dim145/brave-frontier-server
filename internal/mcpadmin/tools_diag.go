package mcpadmin

// The diagnostics of the admin (internal/diag, docs/web/diagnostics.md): the same functions as
// the web pages. All of them only read.

import (
	"context"
	"errors"
	"slices"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
)

type playerDiagnoseInput struct {
	Player    string `json:"player" jsonschema:"player id, Friend ID, username or gumi id (not the name, which is not unique)"`
	Complaint string `json:"complaint,omitempty" jsonschema:"what the player says: missing_gift, lost_unit, stuck, cannot_login, or all (default)"`
	Unit      int32  `json:"unit,omitempty" jsonschema:"for lost_unit: id of the species the player says they lost"`
}

type openingInput struct {
	Kind     string       `json:"kind" jsonschema:"mission, dungeon, area (Vortex area) or gate"`
	ID       int32        `json:"id" jsonschema:"its id"`
	At       string       `json:"at,omitempty" jsonschema:"instant to look at, YYYY-MM-DD HH:MM in server time (default: now)"`
	Proposal *windowInput `json:"proposal,omitempty" jsonschema:"a window you intend to write in server/rules.json: the answer lists what it runs into"`
}

type windowInput struct {
	Open     string      `json:"open,omitempty" jsonschema:"start, YYYY-MM-DD HH:MM in server time"`
	Close    string      `json:"close,omitempty" jsonschema:"end, YYYY-MM-DD HH:MM in server time"`
	Weekly   []diag.Span `json:"weekly,omitempty" jsonschema:"weekly slots in UTC, for example from 'sat 08:00' to 'mon 08:00'"`
	Daily    []diag.Span `json:"daily,omitempty" jsonschema:"daily slots in server time, for example from '18:00' to '23:00'"`
	Replaces string      `json:"replaces,omitempty" jsonschema:"id of the window of rules.json being changed (absent: a new window)"`
}

type effectInput struct {
	Path   string `json:"path,omitempty" jsonschema:"an overlay file, for example server/rules.json"`
	Domain string `json:"domain,omitempty" jsonschema:"or an overlay domain (overlay_domains), for example gates"`
}

// diagErr turns the errors of internal/diag into refusals the client can read.
func diagErr(err error) error {
	if errors.Is(err, diag.ErrNotFound) || errors.Is(err, diag.ErrInput) {
		return refusal{err.Error()}
	}
	return err
}

func (h *Handler) diagTools() []tool {
	out := []tool{
		add(h, spec{Name: "change_effect", Title: "When players see a change", Scope: mcpkeys.ScopeOverlayRead, Read: true, Idempotent: true,
			Desc: "When players will see a change to an overlay file, or to a whole overlay domain (the latest of its files): at_once, next_login, next_launch, " +
				"after_restart, never (a file the server does not read) or unknown. Derived from how the server loads each file. Give path or domain."},
			func(_ context.Context, _ *call, in effectInput) (any, error) {
				switch {
				case (in.Path == "") == (in.Domain == ""):
					return nil, refusal{"give either path or domain"}
				case in.Path != "":
					e, err := diag.EffectOf(in.Path)
					return e, diagErr(err)
				}
				e, err := diag.EffectOfDomain(in.Domain)
				return e, diagErr(err)
			}),
	}
	d := h.cfg.Diag
	if d == nil {
		return out
	}
	return append(out,
		add(h, spec{Name: "todo", Title: "What needs an action now", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
			Desc: "The queue of what needs an administrator now, the most pressing first (urgent, soon, info): files waiting for a restart or rejected, scheduled changes " +
				"and gift campaigns that failed, stopped or were never scheduled, featured gates of this week and next without image or units, weeks without event, " +
				"finished login calendar, late backups, missing game files, unreachable notification relay. Each item has a stable code, its facts and the admin page " +
				"that fixes it. unchecked lists the checks that could not run. Start here to know how the server is doing. The sentence, the names and the message of an " +
				"item come only with the scope that reads its content (game.read; overlay.read for the overlay and the restart requests; workshop.read; themes.read): " +
				"without it, the item keeps its code, severity, module, counts, dates and page."},
			func(ctx context.Context, c *call, _ struct{}) (any, error) {
				// The administrator accounts stay out of reach of the MCP keys.
				return todoFor(c, d.Todo(ctx, h.now(), diag.TodoOptions{WithoutAccounts: true})), nil
			}),
		add(h, spec{Name: "player_diagnose", Title: "Diagnose a player's complaint", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "What the server knows about a player's complaint: gifts of the last campaigns and what happened to each, Presents box, battle and session in progress, " +
				"account lock and wrong passwords, device changes, units deleted by an administrator or paid to the shop. Each finding proposes the repair. " +
				"It says so when the server keeps no trace (units sold, fused or evolved)."},
			func(ctx context.Context, c *call, in playerDiagnoseInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				r, err := d.PlayerDiagnose(ctx, diag.PlayerQuery{Player: hit.ID, Complaint: diag.Complaint(in.Complaint), Unit: in.Unit}, h.now())
				return r, diagErr(err)
			}),
		add(h, spec{Name: "opening_explain", Title: "Why is it open or closed", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "Whether a mission, a dungeon, a Vortex area or a summon gate is open at an instant, which window, rotation, Vortex day or default decides, " +
				"and when that changes next. With proposal, what a window you intend to write runs into: another window or rotation, a day when the dungeon is closed anyway, " +
				"a start in the past, players holding a dungeon key or a summon ticket it would make unusable."},
			func(ctx context.Context, _ *call, in openingInput) (any, error) {
				at := h.now()
				if in.At != "" {
					t, err := time.ParseInLocation(vortexTimeLayout, in.At, gme.LocalZone())
					if err != nil {
						return nil, refusal{"unreadable instant: YYYY-MM-DD HH:MM (server time)"}
					}
					at = t
				}
				var p *diag.Proposal
				if w := in.Proposal; w != nil {
					parsed, err := diag.ParseProposal(w.Open, w.Close, w.Weekly, w.Daily)
					if err != nil {
						return nil, diagErr(err)
					}
					parsed.Replaces = w.Replaces
					p = &parsed
				}
				r, err := d.OpeningExplain(ctx, diag.Subject{Kind: in.Kind, ID: in.ID}, at, p)
				return r, diagErr(err)
			}),
		add(h, spec{Name: "gate_check", Title: "Is a gate ready", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The publication checklist of a summon gate, six points: name and price, tile image, units in the pool, rates text up to date, units known to the game, " +
				"place on the rail this week or next. summary says how many pass (\"5 of 6\"). The gate is read as the next startup of the server will read it."},
			func(ctx context.Context, _ *call, in idInput) (any, error) {
				if in.ID < 1 || in.ID > 1<<31-1 {
					return nil, refusal{"id of a gate expected"}
				}
				r, err := d.GateCheck(ctx, int32(in.ID), h.now())
				return r, diagErr(err)
			}),
		add(h, spec{Name: "campaign_review", Title: "Review a gift campaign", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "What a gift campaign or draft will do: the players it targets now, the total given of each currency, unit and item, compared with the campaigns already sent " +
				"(factor), whether it is really scheduled, the next dates of a series, what is wrong with it, and the players who will read the English although their game is in French. Call it before campaign_schedule or campaign_launch."},
			func(ctx context.Context, _ *call, in idInput) (any, error) {
				r, err := d.CampaignReview(ctx, in.ID, h.now())
				return r, diagErr(err)
			}),
	)
}

// todoScope is the scope that reads what the findings of a module name: the title of a gift
// campaign or of an offer, a file of the overlay, the note of a restart request. The modules
// about the server itself need nothing more than the scope of the tool.
func todoScope(module string) string {
	switch module {
	case "", "accounts", "backups", "notifications", "operations", "system":
		return mcpkeys.ScopeServerRead
	case "overlay":
		return mcpkeys.ScopeOverlayRead
	case "workshop":
		return mcpkeys.ScopeWorkshopRead
	case "themes":
		return mcpkeys.ScopeThemesRead
	}
	return mcpkeys.ScopeGameRead // gifts, shop, gates, events, calendars: content of the game
}

// todoFor gives a key the queue it may read: an item whose content belongs to a scope the key
// lacks keeps its code, severity, module, counts, dates and page, and loses its sentence, its
// names and its message.
func todoFor(c *call, q diag.Todo) diag.Todo {
	q.Items = slices.Clone(q.Items)
	for i := range q.Items {
		it := &q.Items[i]
		scope := todoScope(it.Module)
		if c.has(scope) {
			continue
		}
		f := it.Facts
		it.Text = "Detail for a key with the scope " + scope + "."
		it.Facts = diag.Facts{Reason: f.Reason, Count: f.Count, Total: f.Total, Since: f.Since, At: f.At, Until: f.Until}
	}
	return q
}
