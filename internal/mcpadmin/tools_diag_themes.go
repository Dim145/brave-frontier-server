package mcpadmin

// The seasonal themes, for the diagnostics (internal/diag/themes.go, docs/web/diagnostics.md):
// the same functions as the pages of the themes.

import (
	"context"
	"strings"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/themes"
)

type themesPlanInput struct {
	Weeks int `json:"weeks,omitempty" jsonschema:"how many weeks ahead, 5 by default, 53 at most"`
}

type themeReviewInput struct {
	Theme    int64               `json:"theme,omitempty" jsonschema:"a saved theme (themes_list)"`
	Preset   string              `json:"preset,omitempty" jsonschema:"or an archive theme of the game that is not in the list yet (themes_reference: presets); needs a proposal"`
	Proposal *themeProposalInput `json:"proposal,omitempty" jsonschema:"when you intend to show it: it is reviewed without being written; absent: the theme on its own dates"`
}

type themeProposalInput struct {
	Rule     string `json:"rule" jsonschema:"window (full dates), yearly (month-day, every year) or now (shown by hand at once)"`
	Start    string `json:"start,omitempty" jsonschema:"window: 2026-12-24 00:00; yearly: 12-24 00:00 (server time)"`
	End      string `json:"end,omitempty" jsonschema:"last minute included: 2026-12-26 23:59 or 12-26 23:59; with now, the optional end (2026-12-26 23:59)"`
	Priority *int64 `json:"priority,omitempty" jsonschema:"the priority it would have; absent: its own"`
}

func (h *Handler) diagThemesTools() []tool {
	d := h.cfg.Diag
	if d == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "themes_plan", Title: "What the game wears", Scope: mcpkeys.ScopeThemesRead, Read: true, Idempotent: true,
			Desc: "What the game wears now and why (planned, forced, stopped, default), then over the coming weeks, without holes: spans, the first one is now, until is exclusive, " +
				"hidden the enabled themes that do not show. themes: the state of each (draft, scheduled, live, ending, ended, fix) and its current or next dates."},
			func(ctx context.Context, _ *call, in themesPlanInput) (any, error) {
				if in.Weeks == 0 {
					in.Weeks = 5
				}
				p, err := d.ThemesPlan(ctx, h.now(), in.Weeks)
				return p, diagErr(err)
			}),
		add(h, spec{Name: "theme_review", Title: "Review a theme before showing it", Scope: mcpkeys.ScopeThemesRead, Read: true, Idempotent: true,
			Desc: "The checklist of a seasonal theme (pictures, files on the server, sizes, dates, enabled, shown) and what its dates run into: another theme that hides it or that it hides, " +
				"a look chosen by hand, dates already over. Give proposal to ask before writing; then theme_preset, theme_save (rule, start, end, priority, enabled) or themes_force write it."},
			func(ctx context.Context, _ *call, in themeReviewInput) (any, error) {
				if (in.Theme != 0) == (in.Preset != "") {
					return nil, refusal{"give either theme or preset"}
				}
				if in.Proposal == nil {
					if in.Preset != "" {
						return nil, refusal{"a preset needs a proposal"}
					}
					r, err := d.ThemeReview(ctx, in.Theme, h.now())
					return r, diagErr(err)
				}
				q := in.Proposal
				p := diag.ThemeProposal{Theme: in.Theme, Preset: in.Preset, Rule: themes.CanonRule(q.Rule), Starts: strings.TrimSpace(q.Start),
					Ends: strings.TrimSpace(q.End), Priority: q.Priority}
				if q.Rule == "now" {
					svc, err := h.themesSvc()
					if err != nil {
						return nil, err
					}
					p = diag.ThemeProposal{Theme: in.Theme, Preset: in.Preset, Now: true}
					if q.End != "" {
						t, err := time.ParseInLocation(themeLayout, strings.TrimSpace(q.End), svc.Location())
						if err != nil {
							return nil, refusal{"end: a date in the format 2026-12-31 23:59"}
						}
						p.Until = t.Unix()
					}
				}
				r, err := d.ThemeProposalReview(ctx, p, h.now())
				return r, diagErr(err)
			}),
	}
}
