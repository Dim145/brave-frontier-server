// Package admincore holds the admin operations shared by the token JSON API
// (internal/admin, operations listener) and the web interface (internal/webadmin and its
// modules): reading and searching players, currencies, gifts, username accounts,
// activity. Go extension, batch W2 (docs/web/catalog.md).
//
// Each write is a short transaction (db.RunInTx) that first takes the game's write lock
// (gme.KTakeWriteLock), like a game request, and writes its audit row (internal/audit,
// table admin_audit_log) in the same transaction: the change and its trace succeed or
// fail together. A rejection (validation, unknown player…) is audited too, outside the
// transaction, with the result "refused". Slow computations (PBKDF2 derivation) happen
// before the transaction: there is a single SQLite connection.
//
// Rejections are *Error values, with a stable code (the JSON API's) and a message (an
// i18n.Msg, i18n.go); the API returns them as HTTP, the web as a message under the form, in
// the reader's language.
//
// Later batches add their files to this package (players_*.go, units.go,
// campaigns.go…) without modifying these.
package admincore

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// Options is what the service reads from the server.
type Options struct {
	DB *db.DB
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// PasswordIterations is the PBKDF2 iteration count for player account passwords; nil:
	// the cache's (transfer_pbkdf2_iterations), 600 000 without a cache.
	PasswordIterations func() uint32
	Log                *slog.Logger
}

// Service is the admin operations on a database.
type Service struct {
	db         *db.DB
	now        func() time.Time
	iterations func() uint32
	log        *slog.Logger
}

// New prepares the service.
func New(o Options) *Service {
	s := &Service{db: o.DB, now: o.Now, iterations: o.PasswordIterations, log: o.Log}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
}

// DB returns the service's database.
func (s *Service) DB() *db.DB { return s.db }

// Now returns the service's time.
func (s *Service) Now() time.Time { return s.now() }

// defaultPasswordIterations is the default transfer_pbkdf2_iterations, without a cache.
const defaultPasswordIterations uint32 = 600000

// passwordIterations returns the PBKDF2 iteration count for player account passwords
// (that of the transfer codes).
func (s *Service) passwordIterations() uint32 {
	if s.iterations != nil {
		return s.iterations()
	}
	if c := cache.Instance(); c != nil {
		return c.ServerConfig().TransferPbkdf2Iterations
	}
	return defaultPasswordIterations
}

// ---- Actor -----------------------------------------------------------------------------

// Actor is who acts, for the audit log.
type Actor struct {
	Kind string // audit.ActorAdmin, ActorToken, ActorCLI, ActorSystem
	ID   string // admin account id, token fingerprint…
	Name string // displayed id, X-Admin-Actor header…
	IP   string
}

// AdminActor is an account of the web interface.
func AdminActor(id int64, login, ip string) Actor {
	return Actor{Kind: audit.ActorAdmin, ID: strconv.FormatInt(id, 10), Name: login, IP: ip}
}

// TokenActor is the token JSON API (BF_ADMIN_TOKEN): the token fingerprint, the free-form
// name from the X-Admin-Actor header, the address.
func TokenActor(fingerprint, name, ip string) Actor {
	return Actor{Kind: audit.ActorToken, ID: fingerprint, Name: name, IP: ip}
}

// SystemActor is the server itself (scheduled campaigns, startup).
func SystemActor() Actor { return Actor{Kind: audit.ActorSystem, Name: "server"} }

// ---- Rejections ------------------------------------------------------------------------

// Status is the family of a rejection.
type Status int

const (
	StatusInvalid     Status = iota + 1 // invalid request (HTTP 400)
	StatusNotFound                      // unknown target (404)
	StatusConflict                      // incompatible state (409)
	StatusUnavailable                   // retry later (503)
)

// Error is an explained rejection.
type Error struct {
	Status Status
	Code   string   // stable: player_not_found, out_of_bounds… (the JSON API codes)
	Msg    i18n.Msg // displayable, in the reader's language (Localize)
}

// Error returns the English text (logs, MCP, JSON API).
func (e *Error) Error() string { return e.Msg.String() }

// In returns the text in lang.
func (e *Error) In(lang string) string { return e.Msg.In(lang) }

// Unwrap returns the text as an *i18n.Error: i18n.Localize (Ctx.Localize) and the template
// functions find it in the chain and show it in the reader's language.
func (e *Error) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

// Stored returns the text for a text column (the Error of an audit entry): language-neutral,
// shown with i18n.Decode.
func (e *Error) Stored() string { return encode(e.Msg) }

func invalid(code string, msg i18n.Msg) *Error { return &Error{StatusInvalid, code, msg} }

// Common rejections.
var (
	ErrNoPlayer = &Error{StatusNotFound, "player_not_found", tr.N("unknown player")}
	ErrKdfBusy  = &Error{StatusUnavailable, "kdf_busy", tr.N("PBKDF2 derivation queue full, try again")}
)

// AsError returns the rejection carried by err, nil for another error (database unavailable…).
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return nil
}

// ---- Writes ----------------------------------------------------------------------------

// change is an audited write.
type change struct {
	actor   Actor
	action  string // domain.verb: players.currencies.update…
	kind    string // target type: player…
	target  string
	summary i18n.Msg
	before  any
	after   any
}

// write runs fn in a short transaction, with the game's write lock taken first, and writes
// c's audit row in the same transaction (before and after as fn filled them in). A
// rejection is audited outside the transaction; so is a database error (result error),
// without the technical details.
func (s *Service) write(ctx context.Context, c *change, fn func(tx *db.Tx) error) error {
	err := s.inTx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, gme.KTakeWriteLock); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, c.entry(audit.ResultOK, ""))
		return err
	})
	if err != nil {
		s.refused(ctx, c, err)
	}
	return err
}

// inTx is db.RunInTx, with a panic from an internal/db getter turned into an error (the
// transaction is then rolled back).
func (s *Service) inTx(ctx context.Context, fn func(tx *db.Tx) error) (err error) {
	defer db.Recover(&err)
	return db.RunInTx(ctx, s.db, fn)
}

// errInternal is the audited reason of a database error: its details go to the server log.
var errInternal = tr.N("internal error (see the server log)")

// refused writes the audit row of a rejection or an error, outside the transaction.
func (s *Service) refused(ctx context.Context, c *change, err error) {
	result, why := audit.ResultError, encode(errInternal)
	if e := AsError(err); e != nil {
		result, why = audit.ResultRefused, encode(e.Msg)
	} else {
		s.log.Error("admincore: write failed", "action", c.action, "target", c.target, "error", err)
	}
	_, _ = audit.Write(context.WithoutCancel(ctx), s.db, c.entry(result, why))
}

func (c *change) entry(result, why string) audit.Entry {
	return audit.Entry{ActorKind: c.actor.Kind, ActorID: c.actor.ID, ActorName: c.actor.Name, IP: c.actor.IP,
		Action: c.action, TargetKind: c.kind, TargetID: c.target, Result: result, Summary: encode(c.summary),
		Before: c.before, After: c.after, Error: why}
}

// truncate returns the text cut to n characters.
func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ValidPlayerID reports whether a player id is plausible (queries are parameterized; this
// check saves a query and unreadable logs).
func ValidPlayerID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if c <= 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}
