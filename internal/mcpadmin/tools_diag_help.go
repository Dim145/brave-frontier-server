package mcpadmin

// What helps to find one's way (docs/web/help.md): the search by task of the box "What do you want
// to do?", with the tool that does the same.

import (
	"context"
	"strings"

	"bfserver/internal/mcpkeys"
)

type adminSearchInput struct {
	Query string `json:"query" jsonschema:"what one wants to do, in English or French: \"give gems\", \"ouvrir un donjon\", \"backups\""`
	Limit int    `json:"limit,omitempty" jsonschema:"most answers (10; 30 at most)"`
}

type adminSearchRow struct {
	Kind string `json:"kind"` // do, page, help
	Name string `json:"name"`
	What string `json:"what,omitempty"`
	Path string `json:"admin_path"`
	Tool string `json:"tool,omitempty"`
}

func (h *Handler) helpTools() []tool {
	if h.cfg.Find == nil {
		return nil
	}
	return []tool{add(h, spec{Name: "admin_search", Title: "Where to do something", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
		Desc: "Finds where something is done in the web admin, from a request in plain words, in English or French, typing errors tolerated. Best answers first: kind \"do\" is a " +
			"journey that does it, \"page\" a page of the menu, \"help\" an explanation or a word of the glossary. admin_path is the page to open or to give to someone (without the " +
			"prefix of the admin); tool, when present, is the tool of this server that does the same. It searches no player and no game record: players_search and the lists do."},
		func(_ context.Context, _ *call, in adminSearchInput) (any, error) {
			q := strings.TrimSpace(in.Query)
			if q == "" {
				return nil, refusal{"query is empty: say what you want to do"}
			}
			if len(q) > 200 {
				return nil, refusal{"query is too long (200 characters at most)"}
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 10
			}
			known := h.Names()
			rows := []adminSearchRow{}
			for _, f := range h.cfg.Find(q) {
				if len(rows) == min(limit, 30) {
					break
				}
				r := adminSearchRow{Kind: f.Kind, Name: f.Title.String(), What: f.Text.String(), Path: f.Path}
				if _, ok := known[f.Tool]; ok { // a tool this server does not have is not named
					r.Tool = f.Tool
				}
				rows = append(rows, r)
			}
			return map[string]any{"results": rows}, nil
		})}
}
