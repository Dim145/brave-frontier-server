package mcpadmin

// The diagnostics of the events and of the coming weeks (internal/diag/events.go,
// docs/web/diagnostics.md): the same answers as the pages of the web admin.

import (
	"context"
	"errors"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
)

type eventFolderInput struct {
	Week string `json:"week,omitempty" jsonschema:"any day of the week to look at, YYYY-MM-DD (server time); default: this week"`
}

type weeksCheckInput struct {
	From  string `json:"from,omitempty" jsonschema:"any day of the first week, YYYY-MM-DD (server time); default: this week"`
	Weeks int    `json:"weeks,omitempty" jsonschema:"number of weeks, 1 to 26 (default 6)"`
}

type loginReviewInput struct {
	Days   []overlay.LoginDay `json:"days,omitempty" jsonschema:"a calendar to review before writing it, in the format of server/archive/login_campaign.json; default: the one in place"`
	Repeat string             `json:"repeat,omitempty" jsonschema:"with days: stop (default), loop, weekly or monthly"`
}

type eventSwapInput struct {
	WeekA        string `json:"week_a" jsonschema:"any day of the first week, YYYY-MM-DD (server time)"`
	WeekB        string `json:"week_b" jsonschema:"any day of the second week, YYYY-MM-DD (server time)"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"the token of the preview, to write"`
}

// weekDay reads a day; "" gives now.
func (h *Handler) weekDay(text string) (time.Time, error) {
	if text == "" {
		return h.now(), nil
	}
	t, err := time.ParseInLocation(time.DateOnly, text, gme.LocalZone())
	if err != nil {
		return t, refusal{"unreadable day: YYYY-MM-DD (server time)"}
	}
	return t, nil
}

func (h *Handler) diagEventTools() []tool {
	d := h.cfg.Diag
	if d == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "event_folder", Title: "Is the event of a week ready", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "Everything that makes the featured event of a week for the players, with a checklist: planned in the rotation, its missions really open that week and what " +
				"closes them, its token and the picture of the token, what the token buys at the Bazaar; and, optional, the gift campaigns and the announcements of that week. " +
				"summary says how many points pass (\"4 of 6\"), ready whether nothing needed is missing. Read as the next startup of the server will read it."},
			func(ctx context.Context, _ *call, in eventFolderInput) (any, error) {
				at, err := h.weekDay(in.Week)
				if err != nil {
					return nil, err
				}
				r, err := d.EventFolder(ctx, gme.GameWeekAt(at.Unix()), h.now())
				return r, diagErr(err)
			}),
		add(h, spec{Name: "weeks_check", Title: "The coming weeks, holes and overlaps", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The plan of the coming weeks as the players will see it: featured gates, event, windows of rules.json that open or close something, gift campaigns, seasonal " +
				"themes, scheduled changes. findings lists what is wrong: weeks without gate or event, a featured gate closed by a window, an event nobody can play, themes with " +
				"the same dates, several gifts on one day, each with the admin page that fixes it."},
			func(ctx context.Context, _ *call, in weeksCheckInput) (any, error) {
				from, err := h.weekDay(in.From)
				if err != nil {
					return nil, err
				}
				if in.Weeks == 0 {
					in.Weeks = 6
				}
				r, err := d.WeeksCheck(ctx, from, in.Weeks, h.now())
				return r, diagErr(err)
			}),
		add(h, spec{Name: "login_calendar_review", Title: "Review the login calendar", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "What a player who logs in every day receives over the whole login calendar, the days without reward, how many players are at each day, and how many are at the end " +
				"and receive nothing any more (stuck). With days, reviews a calendar before it is written."},
			func(ctx context.Context, _ *call, in loginReviewInput) (any, error) {
				r, err := d.LoginReview(ctx, in.Days, in.Repeat)
				return r, diagErr(err)
			}),
		add(h, spec{Name: "event_swap_weeks", Title: "Swap the events of two weeks", Scope: mcpkeys.ScopeOverlayWrite, Destructive: true,
			Desc: "Exchanges the events of two weeks of the rotation. The rotation turns: the exchange comes back at each turn, the preview lists every week that changes. " +
				"Two steps: without \"confirmation\", the preview and a token; with the token and the same arguments, the write (a new version of " + overlay.PathEventRotation +
				", audited, reversible by overlay_rollback). It takes effect after a restart of the server."},
			func(ctx context.Context, c *call, in eventSwapInput) (any, error) {
				s, err := h.overlay()
				if err != nil {
					return nil, err
				}
				var weeks [2]int64
				for i, text := range []string{in.WeekA, in.WeekB} {
					if text == "" {
						return nil, refusal{"week_a and week_b are needed"}
					}
					t, err := h.weekDay(text)
					if err != nil {
						return nil, err
					}
					weeks[i] = gme.GameWeekAt(t.Unix())
				}
				c.target = overlay.PathEventRotation
				p, err := d.EventSwap(weeks[0], weeks[1], h.now())
				if err != nil {
					return nil, diagErr(err)
				}
				base := p.SHA
				if in.Confirmation != "" {
					if base, err = c.confirm(in, in.Confirmation); err != nil {
						return nil, err
					}
				}
				ch, err := s.EventRotationChange(p.Rotation, base)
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
					return c.preview(in, "exchange of two weeks of the event rotation", map[string]any{"swap": p, "report": reportView(rep)}, base)
				}
				if _, _, err := s.Write(ctx, c.overlayActor(), overlay.OriginAdmin, "MCP tool event_swap_weeks: "+p.A.Before+" and "+p.B.Before, []overlay.Change{ch}); err != nil {
					var ce *overlay.ConflictError
					if errors.As(err, &ce) {
						return nil, refusal{ce.Error() + " (redo the preview)"}
					}
					return nil, err
				}
				return map[string]any{"status": "done", "swap": p, "effect": "after a restart of the server"}, nil
			}),
	}
}
