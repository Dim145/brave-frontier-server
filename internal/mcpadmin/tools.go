package mcpadmin

// Tool registration: one tool per operation, one scope per tool, accurate annotations, a
// strict input schema (derived from the types, unknown properties rejected), a structured
// output (JSON object). Each call is recorded in the log (mcp.tool.call).

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/bounty"
	"bfserver/internal/i18n"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
)

// tool is a tool ready to register.
type tool struct {
	name     string
	scope    string
	register func(s *mcp.Server)
}

// spec is the description of a tool.
type spec struct {
	Name  string
	Title string
	Desc  string
	Scope string
	// Read: read only; Destructive: can erase or overwrite; Idempotent: the same call twice
	// does nothing more.
	Read, Destructive, Idempotent bool
}

func ptr[T any](v T) *T { return &v }

// call is a tool call, with its key.
type call struct {
	h       *Handler
	tool    string
	key     mcpkeys.Key
	creator *adminauth.Account
	ip      string
	scopes  []string
	step    string // "preview", "application" (two steps); "": a single step
	target  string // the target, for the log (player, file…)
}

// has reports whether the key has this scope (intersected with its creator's rights).
func (c *call) has(scope string) bool {
	for _, s := range c.scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// coreActor is the actor of the internal/admincore and shop operations.
func (c *call) coreActor() admincore.Actor {
	return admincore.Actor{Kind: audit.ActorMCP, ID: strconv.FormatInt(c.key.ID, 10), Name: c.key.ActorName(), IP: c.ip}
}

// overlayActor is the actor of the overlay and texts (the versions keep the creator).
func (c *call) overlayActor() overlay.Actor {
	return overlay.Actor{ID: c.creator.ID, Login: c.key.ActorName(), IP: c.ip, MCPKey: c.key.ID}
}

// bountyActor is the actor of the bounties.
func (c *call) bountyActor() bounty.Actor {
	return bounty.Actor{ID: c.creator.ID, Login: c.key.ActorName(), IP: c.ip, MCPKey: c.key.ID}
}

// entry is an audit line in the key's name.
func (c *call) entry(e audit.Entry) audit.Entry {
	e.ActorKind, e.ActorID, e.ActorName, e.IP = audit.ActorMCP, strconv.FormatInt(c.key.ID, 10), c.key.ActorName(), c.ip
	return e
}

// refusal is a rejection explained to the client (scope, input, state), without internal
// details.
type refusal struct{ msg string }

func (e refusal) Error() string { return e.msg }

func refuse(format string, args ...any) error {
	if len(args) == 0 {
		return refusal{format}
	}
	parts := make([]any, len(args))
	copy(parts, args)
	return refusal{sprintf(format, parts...)}
}

// add registers the tool sp, called with an input of type In.
func add[In any](h *Handler, sp spec, fn func(ctx context.Context, c *call, in In) (any, error)) tool {
	ann := &mcp.ToolAnnotations{Title: sp.Title, ReadOnlyHint: sp.Read, IdempotentHint: sp.Idempotent,
		OpenWorldHint: ptr(false)}
	if !sp.Read {
		ann.DestructiveHint = ptr(sp.Destructive)
	}
	desc := sp.Desc + " Scope: " + sp.Scope + "."
	return tool{name: sp.Name, scope: sp.Scope, register: func(s *mcp.Server) {
		mcp.AddTool(s, &mcp.Tool{Name: sp.Name, Title: sp.Title, Description: desc, Annotations: ann},
			func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
				ki := infoOf(req.Extra.TokenInfo)
				if ki == nil {
					return nil, nil, refusal{"request without a key"}
				}
				c := &call{h: h, tool: sp.Name, key: ki.key, creator: ki.creator, ip: ki.ip, scopes: req.Extra.TokenInfo.Scopes}
				var out any
				var err error
				if !c.has(sp.Scope) {
					err = refuse("scope " + sp.Scope + " required (missing from the key, or withdrawn from its creator)")
				} else {
					out, err = fn(ctx, c, in)
				}
				h.auditCall(ctx, c, in, err)
				if err != nil {
					return nil, nil, h.publicError(c, err)
				}
				return nil, out, nil
			})
	}}
}

// auditCall writes the mcp.tool.call line of each tool call (arguments masked and bounded by
// internal/audit; the confirmation and long contents do not go there).
func (h *Handler) auditCall(ctx context.Context, c *call, in any, err error) {
	result, why := audit.ResultOK, ""
	if err != nil {
		result, why = audit.ResultError, "internal error (see the server log)"
		if isRefusal(err) {
			result, why = audit.ResultRefused, err.Error()
			// A refusal that carries a message is stored language-neutral, like the other
			// writers of the log: the journal shows it in the reader's language (i18n.Localize
			// shows the same *i18n.Error).
			var e *i18n.Error
			if errors.As(err, &e) && e != nil {
				why = i18n.Encode(e.Msg)
			}
		}
	}
	summary := "tool " + c.tool
	if c.step != "" {
		summary += " (" + c.step + ")"
	}
	_, _ = audit.Write(context.WithoutCancel(ctx), h.cfg.DB, c.entry(audit.Entry{Action: "mcp.tool.call", TargetKind: "tool",
		TargetID: c.tool, Result: result, Summary: summary, After: map[string]any{"arguments": auditArgs(in), "target": c.target}, Error: why}))
}

// auditArgs returns the arguments for the log: without the confirmation, long texts cut.
func auditArgs(in any) any {
	b, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	delete(m, "confirmation")
	for k, v := range m {
		if s, ok := v.(string); ok && len(s) > 512 {
			m[k] = "(" + strconv.Itoa(len(s)) + " bytes)"
		}
	}
	return m
}

// isRefusal reports whether the error is a showable rejection (and not a failure).
func isRefusal(err error) bool {
	var r refusal
	var ie *mcpkeys.InputError
	var ce *overlay.ConflictError
	var re *overlay.RefusedError
	var bi *bounty.Invalid
	var bp *bounty.ParseError
	var oi *overlay.ImportError
	return errors.As(err, &r) || admincore.AsError(err) != nil || errors.As(err, &ie) || errors.As(err, &ce) ||
		errors.As(err, &re) || errors.Is(err, overlay.ErrDisabled) || errors.Is(err, bounty.ErrNotFound) ||
		errors.As(err, &bi) || errors.As(err, &bp) || errors.As(err, &oi) || errors.Is(err, bounty.ErrConflict) ||
		errors.Is(err, bounty.ErrFull) || errors.Is(err, bounty.ErrChanged) || errors.Is(err, overlay.ErrRestartDisabled)
}

// publicError is the error returned to the client: the rejection as is; a failure, without
// details, with a reference to the server log.
func (h *Handler) publicError(c *call, err error) error {
	if e := admincore.AsError(err); e != nil {
		return refusal{e.Error() + " (" + e.Code + ")"}
	}
	var re *overlay.RefusedError
	if errors.As(err, &re) {
		return refusal{"the dry-run validation rejects this change: " + reportText(re.Report)}
	}
	if isRefusal(err) {
		return refusal{err.Error()}
	}
	ref := web.NewRequestID()
	h.log.Error("mcp: tool failed", "tool", c.tool, "key", c.key.ID, "ref", ref, "error", err)
	return refusal{"internal error (ref. " + ref + ", details in the server log)"}
}

// reportText returns the rejections of a validation report, on one line.
func reportText(r *overlay.Report) string {
	if r == nil {
		return "no report"
	}
	var parts []string
	for _, f := range r.Files {
		if f.After.Refused() {
			parts = append(parts, f.Spec.Path+": "+strings.TrimSpace(f.After.Error+" "+f.After.BootError))
		}
	}
	if r.Conflict {
		parts = append(parts, "conflict: a file changed since the preview")
	}
	if len(parts) == 0 {
		return "see the preview"
	}
	return strings.Join(parts, " ; ")
}

// tools returns all the tools, in the order of the documentation.
func (h *Handler) tools() []tool {
	var out []tool
	out = append(out, h.serverTools()...)
	out = append(out, h.playerTools()...)
	out = append(out, h.gameTools()...)
	out = append(out, h.siteTools()...)
	out = append(out, h.overlayTools()...)
	// Batch 131b.
	out = append(out, h.playerMoreTools()...)
	out = append(out, h.gameMoreTools()...)
	out = append(out, h.siteMoreTools()...)
	out = append(out, h.overlayMoreTools()...)
	// Batch AT4b.
	out = append(out, h.workshopTools()...)
	// Seasonal themes (X19).
	out = append(out, h.themesTools()...)
	// Guild raids (X18, batch R10).
	out = append(out, h.guildRaidTools()...)
	// Push notifications (docs/push-notifications.md).
	out = append(out, h.pushTools()...)
	// Vortex calendar (batch V5).
	out = append(out, h.vortexTools()...)
	// Diagnostics (docs/web/diagnostics.md).
	out = append(out, h.diagTools()...)
	// Announcements: drafts, publication, checks (docs/web/news.md).
	out = append(out, h.announceTools()...)
	out = append(out, h.goingLiveTools()...)
	out = append(out, h.helpTools()...)
	out = append(out, h.setupTools()...)
	out = append(out, h.shopDiagTools()...)
	out = append(out, h.diagEventTools()...)
	out = append(out, h.diagSummonTools()...)
	out = append(out, h.diagRulesTools()...)
	out = append(out, h.diagChallengeTools()...)
	out = append(out, h.diagThemesTools()...)
	out = append(out, h.workshopDiagTools()...)
	return out
}

// Names returns the names of the tools and their scope (documentation, tests).
func (h *Handler) Names() map[string]string {
	out := map[string]string{}
	for _, t := range h.tools() {
		out[t.name] = t.scope
	}
	return out
}
