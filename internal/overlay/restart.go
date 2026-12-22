package overlay

// The controlled restart (plan § 4.0.2, Q9; BF_WEB_RESTART): the server shuts down cleanly,
// as on SIGTERM, then exits with code 3, which the Docker policies unless-stopped, always and
// on-failure all restart. The pending files read at startup are then applied.

import (
	"context"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
)

// ErrRestartDisabled means BF_WEB_RESTART is not enabled.
var ErrRestartDisabled = localized(tr.N("restart disabled (BF_WEB_RESTART=false)"))

// Restart records the restart in the log, then requests it. pending: the pending files shown
// to the operator.
func (s *Service) Restart(ctx context.Context, actor Actor, pending []string) error {
	if !s.RestartEnabled() {
		return ErrRestartDisabled
	}
	sessions := s.GameSessions()
	summary := tr.M("restart requested: %d game session(s) open", sessions)
	if n := len(pending); n > 0 {
		summary = list(summary, pluralMsg(n, tr.M("%d pending file (%s)", n, strings.Join(pending, ", ")),
			tr.M("%d pending files (%s)", n, strings.Join(pending, ", "))))
	}
	if _, err := audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "server.restart", TargetKind: "server",
		Summary: i18n.Encode(summary), After: map[string]any{"game_sessions": sessions, "pending_files": pending}})); err != nil {
		return err
	}
	var err error
	s.restarting.Do(func() {
		s.restartDone(ctx, actor)
		s.log.Warn("restart requested from the admin", "account", actor.Login, "game_sessions", sessions)
		err = s.cfg.Restart()
	})
	return err
}
