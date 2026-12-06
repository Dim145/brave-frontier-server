package mcpadmin

// Bounty tools, continued (batch 131b): write a bounty (creation, modification), move it,
// delete it (two steps), export the list, import it (two steps: dry-run check, then
// application). The functions of internal/bounty, those of the "Bounties" module; the
// site reloads the bounties on the next request.

import (
	"context"
	"encoding/json"
	"strconv"

	"bfserver/internal/bounty"
	"bfserver/internal/mcpkeys"
)

type noticeInput struct {
	ID       int64         `json:"id,omitempty" jsonschema:"bounty to modify; absent: a new bounty, at the end of the list"`
	Version  int64         `json:"version,omitempty" jsonschema:"UpdatedAt of the bounty as read (bounties_list), required for a modification"`
	Code     string        `json:"code" jsonschema:"public id, for example COMBAT-1"`
	Category string        `json:"category" jsonschema:"the section (category of the bf-bounties format)"`
	State    string        `json:"state" jsonschema:"wanted, partial or found"`
	Priority string        `json:"priority" jsonschema:"high, medium or low"`
	EN       *bounty.Text  `json:"en,omitempty" jsonschema:"English texts: title, what, where, look, accept, found"`
	FR       *bounty.Text  `json:"fr,omitempty" jsonschema:"French texts"`
	List     []string      `json:"list,omitempty" jsonschema:"the complete list, one entry per line"`
	Links    []bounty.Link `json:"links,omitempty" jsonschema:"\"where it was found\" links: label, url"`
}

type moveInput struct {
	ID int64 `json:"id" jsonschema:"id of the bounty"`
	Up bool  `json:"up" jsonschema:"true: move up one rank; false: move down"`
}

type noticeDeleteInput struct {
	ID           int64  `json:"id" jsonschema:"id of the bounty"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

type noticeImportInput struct {
	Document     string `json:"document" jsonschema:"the bf-bounties document (JSON), as bounties_export exports it"`
	Replace      bool   `json:"replace,omitempty" jsonschema:"true: the bounties absent from the document are deleted; false: kept"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: dry-run check only"`
}

// notice returns the entered bounty, read by the same parser as the import (bounty.Parse).
func notice(in noticeInput) (bounty.Notice, error) {
	doc := map[string]any{"format": bounty.Format, "version": bounty.Version, "bounties": []any{map[string]any{
		"code": in.Code, "category": in.Category, "state": in.State, "priority": in.Priority, "en": in.EN, "fr": in.FR,
		"list": in.List, "links": in.Links}}}
	raw, err := json.Marshal(doc)
	if err != nil {
		return bounty.Notice{}, err
	}
	list, err := bounty.Parse(raw)
	if err != nil {
		return bounty.Notice{}, err
	}
	if len(list) != 1 {
		return bounty.Notice{}, refusal{"one bounty expected"}
	}
	return list[0], nil
}

func (h *Handler) invalidateSite() {
	if h.cfg.Site != nil {
		if site := h.cfg.Site(); site != nil {
			site.Invalidate()
		}
	}
}

func (h *Handler) siteMoreTools() []tool {
	st := h.cfg.Bounties
	if st == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "bounty_write", Title: "Write a bounty", Scope: mcpkeys.ScopeSiteWrite,
			Desc: "Creates a bounty (at the end of the list) or modifies one, checked as in the admin (Check); a modification requires the version read."},
			func(ctx context.Context, c *call, in noticeInput) (any, error) {
				n, err := notice(in)
				if err != nil {
					return nil, err
				}
				c.target = "bounty " + n.Code
				if in.ID == 0 {
					id, err := st.Create(ctx, c.bountyActor(), n)
					if err != nil {
						return nil, err
					}
					h.invalidateSite()
					return map[string]any{"status": "done", "id": id}, nil
				}
				if in.Version == 0 {
					return nil, refusal{"\"version\" required to modify a bounty (UpdatedAt returned by bounties_list)"}
				}
				cur, found, err := st.Get(ctx, in.ID)
				if err != nil {
					return nil, err
				}
				if !found {
					return nil, bounty.ErrNotFound
				}
				n.ID, n.Order, n.CreatedAt, n.UpdatedAt = in.ID, cur.Order, cur.CreatedAt, cur.UpdatedAt
				if err := st.Update(ctx, c.bountyActor(), n, in.Version); err != nil {
					return nil, err
				}
				h.invalidateSite()
				return map[string]any{"status": "done", "id": in.ID}, nil
			}),
		add(h, spec{Name: "bounty_move", Title: "Move a bounty", Scope: mcpkeys.ScopeSiteWrite,
			Desc: "Moves a bounty up or down one rank in its section, like the admin."},
			func(ctx context.Context, c *call, in moveInput) (any, error) {
				c.target = "bounty " + strconv.FormatInt(in.ID, 10)
				moved, err := st.Move(ctx, c.bountyActor(), in.ID, in.Up)
				if err != nil {
					return nil, err
				}
				h.invalidateSite()
				return map[string]any{"status": "done", "moved": moved}, nil
			}),
		add(h, spec{Name: "bounty_delete", Title: "Delete a bounty", Scope: mcpkeys.ScopeSiteWrite, Destructive: true,
			Desc: "Deletes a bounty, like the admin. Two steps: without \"confirmation\", the bounty and a token; with the token, the deletion."},
			func(ctx context.Context, c *call, in noticeDeleteInput) (any, error) {
				c.target = "bounty " + strconv.FormatInt(in.ID, 10)
				if in.Confirmation == "" {
					n, found, err := st.Get(ctx, in.ID)
					if err != nil {
						return nil, err
					}
					if !found {
						return nil, bounty.ErrNotFound
					}
					return c.preview(in, "deletion of bounty "+n.Code, map[string]any{"bounties": n}, "")
				}
				if _, err := c.confirm(in, in.Confirmation); err != nil {
					return nil, err
				}
				n, err := st.Delete(ctx, c.bountyActor(), in.ID)
				if err != nil {
					return nil, err
				}
				h.invalidateSite()
				return map[string]any{"status": "done", "code": n.Code}, nil
			}),
		add(h, spec{Name: "bounties_export", Title: "Export bounties", Scope: mcpkeys.ScopeSiteRead, Read: true, Idempotent: true,
			Desc: "The bf-bounties document of all bounties, like the admin export." + untrusted},
			func(ctx context.Context, c *call, _ noInput) (any, error) {
				list, err := st.List(ctx)
				if err != nil {
					return nil, err
				}
				data, err := bounty.Export(list)
				if err != nil {
					return nil, err
				}
				return map[string]any{"document": string(data), "bounties": len(list)}, nil
			}),
		add(h, spec{Name: "bounties_import", Title: "Import bounties", Scope: mcpkeys.ScopeSiteWrite, Destructive: true,
			Desc: "Imports a bf-bounties document, like the admin. Two steps: without \"confirmation\", the dry-run check (bounties created, replaced, identical, deleted) and a token; " +
				"with the token and the same arguments, the application. A list changed between the two steps is rejected."},
			func(ctx context.Context, c *call, in noticeImportInput) (any, error) {
				c.target = "bounty"
				notices, err := bounty.Parse([]byte(in.Document))
				if err != nil {
					return nil, err
				}
				if in.Confirmation == "" {
					plan, err := st.Plan(ctx, notices, in.Replace)
					if err != nil {
						return nil, err
					}
					return c.preview(in, "import of "+strconv.Itoa(len(notices))+" bounties", map[string]any{"plan": plan}, plan.State)
				}
				state, err := c.confirm(in, in.Confirmation)
				if err != nil {
					return nil, err
				}
				plan, err := st.Import(ctx, c.bountyActor(), notices, in.Replace, state)
				if err != nil {
					return nil, err
				}
				h.invalidateSite()
				return map[string]any{"status": "done", "plan": plan}, nil
			}),
	}
}
