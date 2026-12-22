package mcpadmin

// The summon screen (internal/diag/summon.go, docs/web/diagnostics.md): the board of the weeks, a
// change of the rotation in two steps, the tickets. The same functions as the pages of the gates.

import (
	"context"
	"errors"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
)

type railBoardInput struct {
	Weeks int `json:"weeks,omitempty" jsonschema:"number of weeks, 1 to 52 (default 8)"`
}

type rotationChangeInput struct {
	Change       string `json:"change" jsonschema:"swap_gates (gate and with trade their places), swap_weeks (week and to_week trade all their gates), replace (with takes the place of gate) or image (another tile image for gate)"`
	Gate         uint32 `json:"gate,omitempty" jsonschema:"id of the gate, for every change but swap_weeks"`
	With         uint32 `json:"with,omitempty" jsonschema:"id of the other gate, for swap_gates and replace"`
	Week         string `json:"week,omitempty" jsonschema:"swap_weeks: any day of the first week, YYYY-MM-DD (server time)"`
	ToWeek       string `json:"to_week,omitempty" jsonschema:"swap_weeks: any day of the second week"`
	Image        string `json:"image,omitempty" jsonschema:"image and replace: file name in content/gacha/; empty: the default image of the rotation"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"the token of the preview, to write"`
}

func (h *Handler) diagSummonTools() []tool {
	d := h.cfg.Diag
	if d == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "rail_board", Title: "Featured gates of the coming weeks", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The featured summon tiles of the coming weeks, in the order players see them, with the picture of each and what is wrong: a gate the game does not have, " +
				"a tile without image, an empty pool, a gate featured two weeks in a row. every_weeks is the number of weeks after which the rotation starts again. " +
				"Read as the next startup of the server will read it."},
			func(ctx context.Context, _ *call, in railBoardInput) (any, error) {
				if in.Weeks == 0 {
					in.Weeks = 8
				}
				r, err := d.RailBoard(ctx, h.now(), in.Weeks)
				return r, diagErr(err)
			}),
		add(h, spec{Name: "tickets_review", Title: "Summon tickets: what they open, who holds them", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "Every summon ticket with the gate it opens (any_gate: all of them), the tickets needed for one summon, how many tickets the players hold and how many players hold some, " +
				"and what is wrong: ticket.no_gate (opens a gate the game does not have), ticket.no_name, ticket.no_icon. universal_held counts the plain tickets, which open every gate."},
			func(ctx context.Context, _ *call, _ struct{}) (any, error) {
				r, err := d.Tickets(ctx, h.now())
				return r, diagErr(err)
			}),
		add(h, spec{Name: "rotation_change", Title: "Change the weekly rotation of the gates", Scope: mcpkeys.ScopeOverlayWrite, Destructive: true,
			Desc: "Swaps two featured gates, swaps two weeks, replaces a gate by another one, or changes the image of a featured tile. The rotation turns: a change comes back at each turn, " +
				"the preview lists every week that changes in the coming year. Two steps: without \"confirmation\", the preview and a token; with the token and the same arguments, the write " +
				"(a new version of " + overlay.PathRotation + ", audited, reversible by overlay_rollback). It takes effect after a restart of the server."},
			func(ctx context.Context, c *call, in rotationChangeInput) (any, error) {
				s, err := h.overlay()
				if err != nil {
					return nil, err
				}
				ask := diag.RotationAsk{Change: in.Change, Gate: in.Gate, With: in.With, Image: in.Image}
				if in.Change == diag.RotationSwapWeeks {
					for _, w := range []struct {
						text string
						week *int64
					}{{in.Week, &ask.Week}, {in.ToWeek, &ask.To}} {
						if w.text == "" {
							return nil, refusal{"week and to_week are needed"}
						}
						t, err := h.weekDay(w.text)
						if err != nil {
							return nil, err
						}
						*w.week = gme.GameWeekAt(t.Unix())
					}
				}
				c.target = overlay.PathRotation
				p, err := d.RotationPlan(ctx, ask, h.now())
				if err != nil {
					return nil, diagErr(err)
				}
				if in.Image != "" && !d.HasGateImage(in.Image) {
					return nil, refusal{"no image content/gacha/" + in.Image}
				}
				base := p.SHA
				if in.Confirmation != "" {
					if base, err = c.confirm(in, in.Confirmation); err != nil {
						return nil, err
					}
				}
				ch, err := s.RotationChange(p.Rotation, base)
				if err != nil {
					return nil, err
				}
				if in.Confirmation == "" {
					rep, err := s.Validate(ctx, []overlay.Change{ch})
					if err != nil {
						return nil, err
					}
					if rep.Blocked {
						return nil, refusal{"the dry-run validation rejects this change: " + reportText(rep)}
					}
					return c.preview(in, "change of the weekly rotation of the gates", map[string]any{"plan": p, "report": reportView(rep)}, base)
				}
				if _, _, err := s.Write(ctx, c.overlayActor(), overlay.OriginAdmin, "MCP tool rotation_change: "+in.Change, []overlay.Change{ch}); err != nil {
					var ce *overlay.ConflictError
					if errors.As(err, &ce) {
						return nil, refusal{ce.Error() + " (redo the preview)"}
					}
					return nil, err
				}
				return map[string]any{"status": "done", "plan": p, "effect": "after a restart of the server"}, nil
			}),
	}
}
