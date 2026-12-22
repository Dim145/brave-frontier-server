package overlay

// Restart requests (docs/web/overlay.md § "Going live"). An account that may write the overlay but
// not restart the server asks an owner to put the changes live. The request is kept with its
// author, its date and an optional note; an owner restarts (Restart closes every request) or
// declines with a reason, and its author reads the outcome on the same page. Nothing here
// restarts the server.

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

const (
	// The states of a restart request.
	RequestPending   = "pending"
	RequestDone      = "done"
	RequestDeclined  = "declined"
	RequestWithdrawn = "withdrawn"

	// RequestNoteMax is the length of a note or of a reason, in characters.
	RequestNoteMax = 300
	// requestShown: an answered request stays on the page of its author this long.
	requestShown = 7 * 24 * time.Hour
)

var (
	// ErrRequestOpen: this account already has a request waiting.
	ErrRequestOpen = localized(tr.N("You already asked for a restart: an owner sees your request. Withdraw it to write another one."))
	// ErrRequestState: the request is no longer waiting.
	ErrRequestState = localized(tr.N("This request is no longer waiting: it was answered or withdrawn."))
	// ErrRequestEmpty: no change waits for a restart.
	ErrRequestEmpty = localized(tr.N("Nothing waits for a restart: there is nothing to ask for."))
)

// RestartRequest is a row of admin_restart_requests.
type RestartRequest struct {
	ID        int64
	CreatedAt int64
	CreatedBy int64
	By        string // login of its author
	Note      string
	State     string
	DecidedAt int64
	DecidedBy string // login of the owner who answered, "" for a request withdrawn
	Reason    string // why it was declined
}

const requestColumns = "id, created_at, created_by, created_login, note, state, decided_at, decided_login, reason"

func (s *Service) requests(ctx context.Context, tail string, args ...any) ([]RestartRequest, error) {
	if s == nil || s.cfg.DB == nil {
		return nil, nil
	}
	res, err := s.cfg.DB.Exec(ctx, "SELECT "+requestColumns+" FROM admin_restart_requests "+tail, args...)
	if err != nil {
		return nil, err
	}
	var out []RestartRequest
	for _, r := range res.Rows() {
		out = append(out, RestartRequest{ID: r.Int64("id"), CreatedAt: r.Int64("created_at"), CreatedBy: r.Int64("created_by"),
			By: r.String("created_login"), Note: r.String("note"), State: r.String("state"), DecidedAt: r.Int64("decided_at"),
			DecidedBy: r.String("decided_login"), Reason: r.String("reason")})
	}
	return out, nil
}

// RestartRequests returns the requests that wait for an owner, the oldest first.
func (s *Service) RestartRequests(ctx context.Context) ([]RestartRequest, error) {
	return s.requests(ctx, "WHERE state = 'pending' ORDER BY created_at, id;")
}

// AnsweredRequest returns the last request of an account answered in the last seven days, nil
// without one.
func (s *Service) AnsweredRequest(ctx context.Context, account int64) (*RestartRequest, error) {
	list, err := s.requests(ctx, "WHERE created_by = $1 AND state IN ('done', 'declined') AND decided_at >= $2 ORDER BY decided_at DESC, id DESC LIMIT 1;",
		account, s.now().Add(-requestShown).Unix())
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// clipNote checks a note or a reason.
func clipNote(text string) (string, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if utf8.RuneCountInString(text) > RequestNoteMax {
		return "", localized(tr.M("Keep the message under %d characters.", RequestNoteMax))
	}
	return text, nil
}

// RequestRestart records that actor asks an owner to restart the server. One request at a time
// per account, and only while a change waits for a restart.
func (s *Service) RequestRestart(ctx context.Context, actor Actor, note string) (int64, error) {
	if !s.Enabled() || s.cfg.DB == nil {
		return 0, ErrDisabled
	}
	note, err := clipNote(note)
	if err != nil {
		return 0, err
	}
	sum, err := s.Summary(ctx)
	if err != nil {
		return 0, err
	}
	if len(sum.Pending) == 0 {
		return 0, ErrRequestEmpty
	}
	var id int64
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		// The write lock first: two clicks at the same moment make one request.
		if _, err := tx.Exec(ctx, gme.KTakeWriteLock); err != nil {
			return err
		}
		open, err := tx.Exec(ctx, "SELECT id FROM admin_restart_requests WHERE created_by = $1 AND state = 'pending' LIMIT 1;", actor.ID)
		if err != nil {
			return err
		}
		if !open.Empty() {
			return ErrRequestOpen
		}
		res, err := tx.Exec(ctx, "INSERT INTO admin_restart_requests (created_at, created_by, created_login, note) VALUES ($1, $2, $3, $4);",
			s.now().Unix(), actor.ID, actor.Login, note)
		if err != nil {
			return err
		}
		id = res.InsertID()
		return nil
	})
	if err != nil {
		return 0, err
	}
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "server.restart.request", TargetKind: "restart_request", TargetID: itoa64(id),
		Summary: i18n.Encode(tr.M("asked an owner to restart the server (%d pending file(s))", len(sum.Pending))),
		After:   map[string]any{"note": note, "pending_files": sum.Pending}}))
	return id, nil
}

// DeclineRestart answers a request without restarting; reason: told to its author ("" allowed).
func (s *Service) DeclineRestart(ctx context.Context, actor Actor, id int64, reason string) error {
	reason, err := clipNote(reason)
	if err != nil {
		return err
	}
	return s.closeRequest(ctx, actor, "server.restart.decline", i18n.Encode(tr.M("restart request #%d declined", id)), RequestDeclined, reason,
		"id = $5", id)
}

// WithdrawRestart takes back a request of actor.
func (s *Service) WithdrawRestart(ctx context.Context, actor Actor, id int64) error {
	return s.closeRequest(ctx, actor, "server.restart.withdraw", i18n.Encode(tr.M("restart request #%d withdrawn", id)), RequestWithdrawn, "",
		"id = $5 AND created_by = $6", id, actor.ID)
}

func (s *Service) closeRequest(ctx context.Context, actor Actor, action, summary, state, reason, where string, args ...any) error {
	if s.cfg.DB == nil {
		return ErrDisabled
	}
	res, err := s.cfg.DB.Exec(ctx, "UPDATE admin_restart_requests SET state = $1, decided_at = $2, decided_login = $3, reason = $4 WHERE state = 'pending' AND "+where+";",
		append([]any{state, s.now().Unix(), actor.Login, reason}, args...)...)
	if err != nil {
		return err
	}
	if res.AffectedRows() == 0 {
		return ErrRequestState
	}
	var after any
	if reason != "" {
		after = map[string]any{"reason": reason}
	}
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: action, TargetKind: "restart_request", TargetID: itoa64(args[0].(int64)),
		Summary: summary, After: after}))
	return nil
}

// restartDone closes the requests that wait: the server restarts.
func (s *Service) restartDone(ctx context.Context, actor Actor) {
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_restart_requests SET state = 'done', decided_at = $1, decided_login = $2 WHERE state = 'pending';",
		s.now().Unix(), actor.Login); err != nil {
		s.log.Warn("overlay: restart requests not closed", "error", err)
	}
}
