package mcpadmin

// Overlay tools, continued (batch 131b): export of a batch (one file, one domain, or
// everything) and two-step import of a batch (dry-run check, then application), like the
// admin "Export" and "Import" pages (overlay.Service: Export, ParseImport, Changes,
// Validate, CheckRecords, ApplyImport).

import (
	"context"
	"errors"
	"slices"

	"bfserver/internal/adminauth"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
)

// maxExport: an export returned to the AI fits in one response; beyond that, choose less.
const maxExport = 2 << 20

type exportInput struct {
	Path   string `json:"path,omitempty" jsonschema:"a file of the overlay"`
	Domain string `json:"domain,omitempty" jsonschema:"an export domain (tool overlay_domains)"`
	All    bool   `json:"all,omitempty" jsonschema:"the whole overlay and the \"records\" sections (texts, bounties)"`
}

type importInput struct {
	Document     string `json:"document" jsonschema:"the export envelope (JSON), or a single file with path"`
	Path         string `json:"path,omitempty" jsonschema:"for a single file (not an envelope): its path in the overlay"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: dry-run check only"`
}

// pendingImport is what the preview of an import prepared, applied as is (like the admin
// preview).
type pendingImport struct {
	imp     *overlay.Import
	changes []overlay.Change
}

func (h *Handler) overlayMoreTools() []tool {
	if h.cfg.Overlay == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "overlay_domains", Title: "Export domains", Scope: mcpkeys.ScopeOverlayRead, Read: true, Idempotent: true,
			Desc: "The export domains of the overlay (balance, gates, events…), for overlay_export."},
			func(ctx context.Context, c *call, _ noInput) (any, error) {
				return map[string]any{"domains": overlay.Domains()}, nil
			}),
		add(h, spec{Name: "overlay_export", Title: "Export a bundle", Scope: mcpkeys.ScopeOverlayRead, Read: true, Idempotent: true,
			Desc: "The overlay's export envelope (one file, one domain, or everything), like the Export page; audited (overlay.export). 2 MiB at most in the response." + untrusted},
			func(ctx context.Context, c *call, in exportInput) (any, error) {
				s, err := h.overlay()
				if err != nil {
					return nil, err
				}
				n := 0
				for _, set := range []bool{in.Path != "", in.Domain != "", in.All} {
					if set {
						n++
					}
				}
				if n != 1 {
					return nil, refusal{"exactly one of \"path\", \"domain\" or \"all\""}
				}
				sel := overlay.Selection{Domain: in.Domain, All: in.All}
				if in.Path != "" {
					p, err := overlay.CleanPath(in.Path)
					if err != nil {
						return nil, refusal{"path rejected: " + err.Error()}
					}
					sel.Path = p
				}
				data, name, err := s.Export(ctx, c.overlayActor(), sel)
				if err != nil {
					return nil, err
				}
				if len(data) > maxExport {
					return nil, refusal{sprintf("the export is %d bytes: choose a domain or a file (2 MiB at most here; the Export page has no such bound)", len(data))}
				}
				return map[string]any{"name": name, "size": len(data), "document": string(data)}, nil
			}),
		add(h, spec{Name: "overlay_import", Title: "Import a bundle", Scope: mcpkeys.ScopeOverlayWrite, Destructive: true,
			Desc: "Imports a bundle into the overlay (export envelope, or a single file), like the Import page, which also requires the \"import\" right of the key's creator. " +
				"Two steps: without \"confirmation\", the dry-run check (changed files, verdicts, sections) and a token; with the token and the same arguments, " +
				"the application of what the preview checked. A file changed between the two steps is a conflict."},
			func(ctx context.Context, c *call, in importInput) (any, error) {
				if !c.creator.Can(adminauth.PermImport) {
					return nil, refusal{"the key's creator does not have the \"import\" right that importing a bundle requires"}
				}
				s, err := h.overlay()
				if err != nil {
					return nil, err
				}
				c.target = "overlay"
				if in.Confirmation == "" {
					imp, err := s.ParseImport([]byte(in.Document), in.Path)
					if err != nil {
						return nil, importRefusal(err)
					}
					if len(in.Document) > MaxBody && !slices.ContainsFunc(imp.Files, func(f overlay.ImportFile) bool { return largeFile(f.Path) }) {
						return nil, refusal{sprintf("the document exceeds %d MiB; only an import with client texts (%s, %s/) or quest dialogues (%s/) may be larger", MaxBody>>20,
							overlay.PathClientTexts, overlay.ClientTextsDir, overlay.ClientScriptsDir)}
					}
					changes, err := s.Changes(imp)
					if err != nil {
						return nil, err
					}
					rep, err := s.Validate(ctx, changes)
					if err != nil {
						return nil, err
					}
					sections, err := s.CheckRecords(ctx, imp)
					if err != nil {
						return nil, importRefusal(err)
					}
					if rep.Blocked {
						return nil, refusal{"the dry-run validation rejects this import: " + reportText(rep)}
					}
					return c.previewWith(in, sprintf("import of %d file(s) and %d section(s)", len(imp.Files), len(imp.Records)),
						map[string]any{"report": reportView(rep), "sections": sections, "exported_at": imp.ExportedAt}, "",
						&pendingImport{imp: imp, changes: changes})
				}
				_, payload, err := c.confirmWith(in, in.Confirmation)
				if err != nil {
					return nil, err
				}
				p, _ := payload.(*pendingImport)
				if p == nil {
					return nil, refusal{"preview not found: redo it"}
				}
				results, _, err := s.ApplyImport(ctx, c.overlayActor(), p.imp, p.changes)
				if err != nil {
					var ce *overlay.ConflictError
					if errors.As(err, &ce) {
						return nil, refusal{ce.Error() + " (redo the preview)"}
					}
					return nil, importRefusal(err)
				}
				return map[string]any{"status": "done", "written": writeResults(results)}, nil
			}),
	}
}

// importRefusal: an unreadable import is a showable rejection.
func importRefusal(err error) error {
	var ie *overlay.ImportError
	if errors.As(err, &ie) {
		return refusal{ie.Msg.String()}
	}
	return err
}
