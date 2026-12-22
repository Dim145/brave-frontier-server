package mcpadmin

// The first steps of a new install and the health of the server (internal/diag/setup.go, health.go;
// docs/web/diagnostics.md).

import (
	"context"

	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
)

func (h *Handler) setupTools() []tool {
	d := h.cfg.Diag
	if d == nil {
		return nil
	}
	return []tool{add(h, spec{Name: "setup_check", Title: "Is a new install complete", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
		Desc: "The first steps of an install, each done or not, with what was found, why it matters and the admin path where it is done: the tables and the files of the game, the " +
			"backups, the address given to the phones, the notifications when they are switched on. The steps about the administrator accounts (first password, personal account, " +
			"second step at sign-in) are listed in unchecked: only the admin shows them."},
		func(ctx context.Context, _ *call, _ noInput) (any, error) {
			return d.Setup(ctx, h.now(), diag.SetupOptions{WithoutAccounts: true}), nil
		}),
		add(h, spec{Name: "server_health", Title: "Is the server well", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
			Desc: "The state of the server in one sentence, its problems with what to do about each (the most pressing first), then the figures since the last start, each with its " +
				"unit, the most that is normal and its state: ok, watch, broken (players feel it), few (too few requests to judge), plain (nothing to judge). healthy is true when " +
				"nothing needs an action."},
			func(ctx context.Context, _ *call, _ noInput) (any, error) { return d.Health(ctx, h.now()), nil })}
}
