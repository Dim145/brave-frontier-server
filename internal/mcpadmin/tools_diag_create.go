package mcpadmin

// The content workshop read by an attentive colleague (internal/diag/create.go,
// docs/web/diagnostics.md): what a draft lacks before it can be published, and where the figures
// of a new unit stand. The writes are those of tools_workshop.go.

import (
	"context"

	"bfserver/internal/mcpkeys"
)

type workshopCheckInput struct {
	Content int64 `json:"content,omitempty" jsonschema:"the number of a content (workshop_list); absent: every draft that is not published as it is"`
}

type unitStatsInput struct {
	Rarity int32 `json:"rarity" jsonschema:"the rarity, 1 to 8 (8: Omni)"`
}

func (h *Handler) workshopDiagTools() []tool {
	d := h.cfg.Diag
	if d == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "workshop_check", Title: "What a draft lacks", Scope: mcpkeys.ScopeWorkshopRead, Read: true, Idempotent: true,
			Desc: "The checklist of a workshop content before its publication, or of every pending draft: fields accepted, number free, everything it names exists, files present, " +
				"files that go together, battle of a mission, server that would start with it. Each point is ok, failed or unknown; summary is \"4 of 6\"; ready is true when " +
				"workshop_publish would take it. goes_with are the drafts published with it because it names them; notes are what would not show in the game; for one content, " +
				"owners is the number of players who hold it (absent: the server cannot tell) and gates the summon gates that list the unit. Nothing is written."},
			func(ctx context.Context, _ *call, in workshopCheckInput) (any, error) {
				if _, err := h.workshop(); err != nil {
					return nil, err
				}
				if in.Content == 0 {
					list, err := d.ContentChecks(ctx)
					if err != nil {
						return nil, workshopError(err)
					}
					return map[string]any{"drafts": list}, nil
				}
				c, err := d.ContentCheckByID(ctx, in.Content)
				if err != nil {
					return nil, diagErr(err)
				}
				if n, known := d.ContentOwners(ctx, c.Kind, c.Ident); known {
					c.Owners = &n
				}
				return c, nil
			}),
		add(h, spec{Name: "unit_stats_reference", Title: "Usual figures of a rarity", Scope: mcpkeys.ScopeWorkshopRead, Read: true, Idempotent: true,
			Desc: "HP, ATK, DEF and REC at the maximum level among the battle units of a rarity: one in ten is under low, half are under middle, one in ten is above high. " +
				"To judge the figures of a new unit before workshop_save."},
			func(_ context.Context, _ *call, in unitStatsInput) (any, error) {
				r, err := d.UnitStatsReference(in.Rarity)
				if err != nil {
					return nil, diagErr(err)
				}
				return r, nil
			}),
	}
}
