package mcpadmin

// "Going live" and the backups (internal/diag/golive.go, backups.go; docs/web/diagnostics.md):
// what waits for a restart, the restart requests, whether the backups are good. The restart
// itself is server_restart.

import (
	"context"
	"errors"

	"bfserver/internal/i18n"
	"bfserver/internal/mcpkeys"
)

type restartAskInput struct {
	Note string `json:"note,omitempty" jsonschema:"why the changes should go live, read by the owner (300 characters at most)"`
}

type restartDeclineInput struct {
	ID     int64  `json:"id" jsonschema:"id of the request (going_live)"`
	Reason string `json:"reason,omitempty" jsonschema:"why, told to the author of the request (300 characters at most)"`
}

// requestErr turns the refusals of the restart requests into refusals the client can read.
func requestErr(err error) error {
	var known *i18n.Error
	if errors.As(err, &known) {
		return refusal{known.Error()}
	}
	return err
}

func (h *Handler) goingLiveTools() []tool {
	var out []tool
	if d := h.cfg.Diag; d != nil {
		out = append(out,
			add(h, spec{Name: "going_live", Title: "What a restart would put live", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
				Desc: "The overlay changes that wait for a restart of the server, in words: for each file who changed it, when and why, the records added, changed or removed " +
					"with their values before and after, and when the players will see it. Also the players in the game now, what the restart does to them, whether the admin " +
					"may restart this server, the files that would be rejected or would stop the startup, and the restart requests that wait for an owner (id, author, note). " +
					"Who changed a file, why, and its records are given to a key that also has overlay.read; another key gets the counts. Call it before server_restart."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					out, err := d.GoingLive(ctx, h.now())
					if err != nil || c.has(mcpkeys.ScopeOverlayRead) {
						return out, err
					}
					// What a file holds, who wrote it and why belong to the overlay (overlay_read,
					// overlay_history): this scope gets what a restart would do, in numbers.
					for i := range out.Changes {
						out.Changes[i].By, out.Changes[i].Why, out.Changes[i].Records = "", "", nil
					}
					return out, nil
				}),
			add(h, spec{Name: "backups_check", Title: "Are the backups good", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
				Desc: "The verdict on the backups in one sentence: the last good backup and what it contains, the next one, the last restore test, and what is wrong " +
					"(no destination, switched off, failed, late, agent silent). healthy is true when there is nothing to do. The destination and the error text of a failed run " +
					"are not given: the \"Backups\" page of the admin has them."},
				func(context.Context, *call, noInput) (any, error) { return d.BackupState(h.now()), nil }))
	}
	return append(out,
		add(h, spec{Name: "restart_request", Title: "Ask an owner for a restart", Scope: mcpkeys.ScopeOverlayWrite,
			Desc: "Asks an owner to restart the server so that the waiting changes go live, for a key that may not restart it. The request shows in the \"To do\" list and on the " +
				"\"Going live\" page of the admin, with its note. One request at a time, and only while a change waits. Nothing is restarted."},
			func(ctx context.Context, c *call, in restartAskInput) (any, error) {
				s, err := h.overlay()
				if err != nil {
					return nil, err
				}
				c.target = "server"
				id, err := s.RequestRestart(ctx, c.overlayActor(), in.Note)
				if err != nil {
					return nil, requestErr(err)
				}
				return map[string]any{"status": "done", "id": id, "result": "request recorded: an owner answers it in the admin"}, nil
			}),
		add(h, spec{Name: "restart_request_decline", Title: "Decline a restart request", Scope: mcpkeys.ScopeRestart,
			Desc: "Answers a restart request (going_live) without restarting. Its author reads the reason on the \"Going live\" page. To accept a request, restart with server_restart: " +
				"every waiting request is then closed."},
			func(ctx context.Context, c *call, in restartDeclineInput) (any, error) {
				s, err := h.overlay()
				if err != nil {
					return nil, err
				}
				c.target = "server"
				if err := s.DeclineRestart(ctx, c.overlayActor(), in.ID, in.Reason); err != nil {
					return nil, requestErr(err)
				}
				return map[string]any{"status": "done", "id": in.ID, "result": "request declined"}, nil
			}))
}
