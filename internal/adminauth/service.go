// Package adminauth holds the accounts of the web admin (Go extension, docs/web.md):
// accounts and roles, passwords (policy, PBKDF2 on a separate queue), cookie sessions (only
// the digest of the id is in the database), CSRF tokens, attempt limiting (per address in
// memory, per account in the database), initial admin account and emergency reset. Every
// write and every rejection goes through the audit log (internal/audit).
//
// "Only an admin creates an admin": no sign-up; CreateAccount requires the PermAccounts
// permission; EnsureDefaultAdmin only acts on an empty table; EmergencyReset creates no
// account.
package adminauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/server/account"
	"bfserver/internal/web"
)

// Durations and thresholds of sessions and attempts (plan § 3.4 and § 3.6).
const (
	IdleTimeout   = 30 * time.Minute // inactivity that closes a session
	SessionMaxAge = 12 * time.Hour   // maximum duration of a session
	ReauthWindow  = 10 * time.Minute // "sensitive" mode after entering the password
	TouchInterval = time.Minute      // last_seen_at written at most once per minute
	MaxFailures   = 10               // failures that lock an account
	LockDuration  = 15 * time.Minute // duration of an account lock
	DelayAfter    = 3                // failures before the growing delay
	MaxDelay      = 30 * time.Second // maximum growing delay
)

// DefaultIterations is the PBKDF2 iteration count with no setting
// (BF_TRANSFER_PBKDF2_ITERATIONS).
const DefaultIterations uint32 = 600000

// DefaultLogin is the login of the account created at first startup.
const DefaultLogin = "admin"

// Errors shown to the admin (in their language: Ctx.Localize).
var (
	// ErrBadCredentials is the same message for every login rejection (unknown login,
	// disabled or locked account, wrong password): no existence oracle.
	ErrBadCredentials = tr.Errorf("Wrong username or password.")
	ErrBusy           = tr.Errorf("The server is busy: try again in a moment.")
	ErrWrongPassword  = tr.Errorf("The current password is wrong.")
	ErrMismatch       = tr.Errorf("The two passwords do not match.")
	ErrSamePassword   = tr.Errorf("Choose a password different from the temporary password.")
	ErrSelfReset      = tr.Errorf("For your own account, use the \"Password\" page.")
)

// RateLimitError: too many failures from this address.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string { return e.Unwrap().Error() }

// Unwrap returns the message as an *i18n.Error, so that Ctx.Localize shows it in the reader's
// language.
func (e *RateLimitError) Unwrap() error {
	return tr.Errorf("Too many attempts from this address: try again in %d minute(s).",
		int((e.RetryAfter+time.Minute-time.Second)/time.Minute))
}

// Options is what the service reads from the server.
type Options struct {
	DB *db.DB
	// Iterations is the PBKDF2 iteration count of new digests
	// (BF_TRANSFER_PBKDF2_ITERATIONS); nil: DefaultIterations.
	Iterations func() uint32
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// Sleep waits for the growing delay (tests); nil: a real wait, interrupted by the
	// context.
	Sleep func(ctx context.Context, d time.Duration)
	Log   *slog.Logger
}

// Service holds the accounts and sessions of the admin.
type Service struct {
	db    *db.DB
	iter  func() uint32
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration)
	log   *slog.Logger
	kdf   *kdfQueue
	ips   *ipLimiter
	// tries: recent failures per login (growing delay, the same whether an account exists
	// or not); anon: anonymous rejections written to the log; tickets and pending:
	// two-factor authentication (totp.go).
	tries   *attempts
	anon    *auditThrottle
	tickets *ticketStore
	pending *pendingStore
	// locks: who recently failed on each account (lockedFor); auditSalt: the salt of the
	// digest of an unknown login in the audit log (unknownLogin).
	locks     *lockouts
	auditSalt [32]byte

	dummyOnce sync.Once
	dummyHash string
}

// New builds the service.
func New(o Options) *Service {
	s := &Service{db: o.DB, iter: o.Iterations, now: o.Now, sleep: o.Sleep, log: o.Log,
		kdf: newKdfQueue(), ips: newIPLimiter(), tries: newAttempts(), anon: newAuditThrottle(),
		tickets: newTicketStore(), pending: newPendingStore(), locks: newLockouts()}
	_, _ = rand.Read(s.auditSalt[:])
	if s.iter == nil {
		s.iter = func() uint32 { return DefaultIterations }
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.sleep == nil {
		s.sleep = func(ctx context.Context, d time.Duration) {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
			case <-ctx.Done():
			}
		}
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

// randomToken returns 32 random bytes in base64url.
func randomToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// tokenHash is the digest of a session id kept in the database.
func tokenHash(token string) string { return account.Sha256Hex("bfadmin:" + token) }

// Fresh reports whether the session entered the password less than ReauthWindow ago.
func (s *Session) Fresh(now time.Time) bool {
	return now.Unix()-s.ReauthAt < int64(ReauthWindow.Seconds())
}

// CheckCSRF reports whether the received token is the session's (constant-time comparison).
func (s *Session) CheckCSRF(token string) bool {
	return s != nil && token != "" && account.ConstantTimeEquals(s.CSRFToken, token)
}

// entry returns an audit entry in the name of an account.
func entry(acc *Account, ip string) audit.Entry {
	e := audit.Entry{ActorKind: audit.ActorAdmin, IP: ip}
	if acc != nil {
		e.ActorID = strconv.FormatInt(acc.ID, 10)
		e.ActorName = acc.Login
	}
	return e
}

// safeLogin returns the typed login, if it looks like a login (otherwise it could be a
// password typed in the wrong field: it does not go into the log).
func safeLogin(input string) string {
	if login, _, ok := NormalizeLogin(input); ok {
		return login
	}
	return "(invalid username)"
}

// unknownLogin is what the audit log keeps of a typed login that matches no account. Review
// 127 (2-07): never the typed text, which may be a password typed in the wrong field (most
// allowed passwords look like a login); only 8 characters of a salted digest (salt generated
// at startup), to group the attempts of the same text.
// auditLogin returns the typed login as the audit log keeps it: that of the account it
// matches, otherwise unknownLogin.
func (s *Service) auditLogin(ctx context.Context, input string) string {
	if _, key, ok := NormalizeLogin(input); ok {
		if acc, err := AccountByKey(ctx, s.db, key); err == nil && acc != nil {
			return acc.Login
		}
	}
	return s.unknownLogin(input)
}

func (s *Service) unknownLogin(input string) string {
	_, key, ok := NormalizeLogin(input)
	if !ok {
		key = input
	}
	mac := hmac.New(sha256.New, s.auditSalt[:])
	mac.Write([]byte(key))
	return "(unknown username " + hex.EncodeToString(mac.Sum(nil))[:8] + ")"
}

// The lock of an account (review 127, 2-03). It is set in the database at the MaxFailures-th
// failure, as before, and it also drives the growing delay; but it only rejects those who
// failed on this account less than LockDuration ago: their address, their session
// (re-authentication), or everyone after a failure of the two-factor code (its failures come
// from someone who knows the password). A stranger who knows the login therefore no longer
// locks out the owner, who logs in from their own address.
const lockCode = "code"

func lockIP(ip string) string            { return "ip:" + web.RateKey(ip) }
func lockSession(sessionID int64) string { return "session:" + strconv.FormatInt(sessionID, 10) }

// lockedFor reports whether the account lock rejects this address (and this session, if
// sessionID is not 0).
func (s *Service) lockedFor(acc *Account, ip string, sessionID int64, now time.Time) bool {
	if !acc.Locked(now.Unix()) {
		return false
	}
	return s.locks.recent(acc.ID, lockCode, now) || s.locks.recent(acc.ID, lockIP(ip), now) ||
		(sessionID != 0 && s.locks.recent(acc.ID, lockSession(sessionID), now))
}

// dummyVerify runs a dummy derivation, so that a rejection without an account costs as much
// as a wrong password. False if the queue is full.
func (s *Service) dummyVerify(password string) bool {
	s.dummyOnce.Do(func() {
		s.dummyHash = account.HashTransferPassword(randomToken(), s.iter())
	})
	_, ran := s.kdf.verify(password, s.dummyHash)
	return ran
}

// delay applies the growing delay of an account after DelayAfter failures (1, 2, 4… s,
// MaxDelay at most).
func (s *Service) delay(ctx context.Context, failures int64) {
	if failures < DelayAfter {
		return
	}
	d := MaxDelay
	if n := failures - DelayAfter; n < 5 {
		d = min(time.Duration(1<<n)*time.Second, MaxDelay)
	}
	s.sleep(ctx, d)
}

// LoginResult is an accepted login, or its first step. Two-factor account: Session is nil
// and Ticket carries the ticket to present to LoginCode with the code.
type LoginResult struct {
	Account *Account
	Session *Session
	Token   string // cookie value, never stored
	Ticket  string // two-factor: the password has passed, the code remains to be given
}

// Login validates a login and a password. Rejections: *RateLimitError (address blocked),
// ErrBusy (queue full), ErrBadCredentials (everything else, same message and same
// duration).
func (s *Service) Login(ctx context.Context, login, password, ip, userAgent string) (*LoginResult, error) {
	now := s.now()
	rk := web.RateKey(ip)
	if wait, blocked, first := s.ips.blocked(rk, now); blocked {
		// A single rejection written per block: a blocked address that keeps trying writes
		// nothing.
		if first {
			e := entry(nil, ip)
			e.ActorName, e.Action, e.Result, e.Error = s.auditLogin(ctx, login), "auth.login", audit.ResultRefused, encode(tr.N("address blocked"))
			_, _ = audit.Write(ctx, s.db, e)
		}
		return nil, &RateLimitError{RetryAfter: wait}
	}
	var acc *Account
	_, key, valid := NormalizeLogin(login)
	if valid {
		var err error
		if acc, err = AccountByKey(ctx, s.db, key); err != nil {
			return nil, err
		}
	}
	// The growing delay follows the failures of the typed login, whether an account exists
	// or not: the timing does not reveal whether the login is known.
	s.delay(ctx, s.tries.count(key, now))
	refuse := func(reason i18n.Msg) error {
		e := entry(acc, ip)
		if acc == nil {
			e.ActorName = s.unknownLogin(login)
		}
		e.Action, e.Result, e.Error = "auth.login", audit.ResultRefused, encode(reason)
		e.TargetKind = "account"
		if acc != nil {
			e.TargetID = strconv.FormatInt(acc.ID, 10)
		}
		_, _ = audit.Write(ctx, s.db, e)
		s.tries.fail(key, s.now())
		if s.ips.fail(rk, s.now()) {
			b := entry(nil, ip)
			b.Action, b.Result, b.Summary = "auth.login.block", audit.ResultRefused,
				encode(tr.M("address blocked for %d minutes after %d failures", int(ipBlock.Minutes()), ipMaxFailures))
			_, _ = audit.Write(ctx, s.db, b)
		}
		return ErrBadCredentials
	}

	unix := now.Unix()
	if acc == nil || acc.Disabled || s.lockedFor(acc, ip, 0, now) {
		if !s.dummyVerify(password) {
			return nil, ErrBusy
		}
		switch {
		case acc == nil:
			return nil, refuse(tr.N("unknown username"))
		case acc.Disabled:
			return nil, refuse(tr.N("account disabled"))
		default:
			return nil, refuse(tr.N("account locked"))
		}
	}
	ok, ran := s.kdf.verify(password, acc.PasswordHash)
	if !ran {
		s.log.Warn("admin web: derivation queue full, login rejected", "ip", ip)
		return nil, ErrBusy
	}
	if !ok {
		if err := recordFailure(ctx, s.db, acc.ID, unix); err != nil {
			return nil, err
		}
		s.locks.fail(acc.ID, lockIP(ip), s.now())
		if acc.FailedAttempts+1 >= MaxFailures {
			e := entry(acc, ip)
			e.Action, e.TargetKind, e.TargetID, e.Result = "accounts.lock", "account", strconv.FormatInt(acc.ID, 10), audit.ResultRefused
			e.Summary = encode(tr.M("account locked for %d minutes after %d failures", int(LockDuration.Minutes()), acc.FailedAttempts+1))
			_, _ = audit.Write(ctx, s.db, e)
		}
		return nil, refuse(tr.N("wrong password"))
	}
	if acc.HasTOTP() {
		// Two-factor: the password is not enough. Neither the account's failures nor the
		// address's are reset before the code (LoginCode).
		return &LoginResult{Account: acc, Ticket: s.tickets.put(acc.ID, acc.PasswordChangedAt, now)}, nil
	}
	return s.openSession(ctx, acc, ip, userAgent, tr.N("login succeeded"))
}

// openSession opens the session of an accepted login (password, and code if one is needed):
// failures reset, expired sessions purged, fresh id.
func (s *Service) openSession(ctx context.Context, acc *Account, ip, userAgent string, summary i18n.Msg) (*LoginResult, error) {
	unix := s.now().Unix()
	s.ips.succeed(web.RateKey(ip))
	s.tries.reset(acc.LoginKey)
	if err := purgeSessions(ctx, s.db, unix); err != nil {
		return nil, err
	}
	token := randomToken()
	sess := &Session{AccountID: acc.ID, CSRFToken: randomToken(), CreatedAt: unix, LastSeenAt: unix,
		ExpiresAt: unix + int64(SessionMaxAge.Seconds()), ReauthAt: unix, IP: ip, UserAgent: clipUA(userAgent),
		Login: acc.Login}
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		if err := loginSucceeded(ctx, tx, acc.ID, ip, unix); err != nil {
			return err
		}
		id, err := insertSession(ctx, tx, tokenHash(token), sess)
		if err != nil {
			return err
		}
		sess.ID = id
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID = "auth.login", "session", strconv.FormatInt(id, 10)
		e.Summary = encode(summary)
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return nil, err
	}
	acc.FailedAttempts, acc.LockedUntil, acc.LastLoginAt, acc.LastLoginIP = 0, 0, unix, ip
	return &LoginResult{Account: acc, Session: sess, Token: token}, nil
}

// clipUA returns the browser, 256 bytes at most.
func clipUA(ua string) string {
	if len(ua) > 256 {
		ua = ua[:256]
	}
	return ua
}

// Session returns the session of a cookie id and its account, or nil (unknown, expired,
// account disabled). The last activity time is written at most once per TouchInterval.
func (s *Service) Session(ctx context.Context, token string) (*Session, *Account, error) {
	if token == "" || len(token) > 128 {
		return nil, nil, nil
	}
	sess, err := sessionByHash(ctx, s.db, tokenHash(token))
	if err != nil || sess == nil {
		return nil, nil, err
	}
	now := s.now().Unix()
	if now >= sess.ExpiresAt || now-sess.LastSeenAt >= int64(IdleTimeout.Seconds()) {
		return nil, nil, deleteSession(ctx, s.db, sess.ID)
	}
	acc, err := AccountByID(ctx, s.db, sess.AccountID)
	if err != nil {
		return nil, nil, err
	}
	if acc == nil || acc.Disabled {
		_, err := deleteSessionsOf(ctx, s.db, sess.AccountID)
		return nil, nil, err
	}
	if now-sess.LastSeenAt >= int64(TouchInterval.Seconds()) {
		if err := touchSession(ctx, s.db, sess.ID, now); err != nil {
			return nil, nil, err
		}
		sess.LastSeenAt = now
	}
	return sess, acc, nil
}

// Logout closes the session.
func (s *Service) Logout(ctx context.Context, acc *Account, sess *Session, ip string) error {
	return inTx(ctx, s.db, func(tx *db.Tx) error {
		if err := deleteSession(ctx, tx, sess.ID); err != nil {
			return err
		}
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID, e.Summary = "auth.logout", "session", strconv.FormatInt(sess.ID, 10), encode(tr.N("sign-out"))
		_, err := audit.Write(ctx, tx, e)
		return err
	})
}

// checkCurrent validates the current password of a logged-in account (re-authentication,
// change), and its code if it has two-factor authentication. A failure counts as at login:
// account lock, growing delay, per-address limiting. A locked account is rejected
// (ErrLocked) at the address and the session that failed on it (lockedFor): a stolen session
// cannot try passwords endlessly, even by changing address.
func (s *Service) checkCurrent(ctx context.Context, acc *Account, sessionID int64, password, code, ip, action string) error {
	now := s.now()
	if wait, blocked, _ := s.ips.blocked(web.RateKey(ip), now); blocked {
		return &RateLimitError{RetryAfter: wait}
	}
	if s.lockedFor(acc, ip, sessionID, now) {
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = action, "account", strconv.FormatInt(acc.ID, 10),
			audit.ResultRefused, encode(tr.N("account locked"))
		_, _ = audit.Write(ctx, s.db, e)
		return ErrLocked
	}
	s.delay(ctx, s.tries.count(acc.LoginKey, now))
	ok, ran := s.kdf.verify(password, acc.PasswordHash)
	if !ran {
		return ErrBusy
	}
	if !ok {
		if err := s.noteFailure(ctx, acc, ip, action, tr.N("wrong current password"), lockIP(ip), lockSession(sessionID)); err != nil {
			return err
		}
		if acc.HasTOTP() {
			return ErrWrongPasswordOrCode
		}
		return ErrWrongPassword
	}
	if acc.HasTOTP() {
		if _, err := s.secondFactor(ctx, acc, code, ip, action); err != nil {
			if errors.Is(err, ErrBadCode) {
				return ErrWrongPasswordOrCode
			}
			return err
		}
	}
	return nil
}

// Reauthenticate: the re-entered password (and the code, for a two-factor account) opens
// sensitive mode (ReauthWindow). The session id is renewed: returns the new cookie value.
// Rejections: ErrWrongPassword, ErrWrongPasswordOrCode (two-factor: same message whether the
// password or the code is wrong), ErrLocked, ErrBusy, *RateLimitError.
func (s *Service) Reauthenticate(ctx context.Context, acc *Account, sess *Session, password, code, ip string) (string, error) {
	if err := s.checkCurrent(ctx, acc, sess.ID, password, code, ip, "auth.reauth"); err != nil {
		return "", err
	}
	s.tries.reset(acc.LoginKey)
	now := s.now().Unix()
	token := randomToken()
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE admin_accounts SET failed_attempts = 0 WHERE id = $1;", acc.ID); err != nil {
			return err
		}
		if err := rotateSession(ctx, tx, sess.ID, tokenHash(token), now); err != nil {
			return err
		}
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID, e.Summary = "auth.reauth", "session", strconv.FormatInt(sess.ID, 10),
			encode(tr.N("password re-entered (sensitive mode)"))
		_, err := audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return "", err
	}
	sess.ReauthAt, sess.LastSeenAt = now, now
	return token, nil
}

// PasswordChange is the password change form.
type PasswordChange struct {
	Current string // ignored in sensitive mode (password entered less than 10 minutes ago)
	Code    string // two-factor: the code, asked along with the current password
	New     string
	Confirm string
}

// FieldError is a rejection attached to a form field.
type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string { return e.Err.Error() }
func (e *FieldError) Unwrap() error { return e.Err }

// ChangePassword changes the password of the logged-in account. The account's other
// sessions are closed and this one receives a new id: returns the new cookie value.
// Rejections: *FieldError (field "current", "new" or "confirm"), ErrBusy, *RateLimitError.
func (s *Service) ChangePassword(ctx context.Context, acc *Account, sess *Session, in PasswordChange, ip string) (string, error) {
	if !sess.Fresh(s.now()) {
		if err := s.checkCurrent(ctx, acc, sess.ID, in.Current, in.Code, ip, "auth.password.change"); err != nil {
			if errors.Is(err, ErrWrongPassword) || errors.Is(err, ErrWrongPasswordOrCode) || errors.Is(err, ErrLocked) {
				return "", &FieldError{Field: "current", Err: err}
			}
			return "", err
		}
	}
	if err := CheckPassword(in.New, acc.Login); err != nil {
		return "", &FieldError{Field: "new", Err: err}
	}
	if NormalizePassword(in.New) != NormalizePassword(in.Confirm) {
		return "", &FieldError{Field: "confirm", Err: ErrMismatch}
	}
	if acc.MustChange {
		same, ran := s.kdf.verify(in.New, acc.PasswordHash)
		if !ran {
			return "", ErrBusy
		}
		if same {
			return "", &FieldError{Field: "new", Err: ErrSamePassword}
		}
	}
	hash, ok := s.kdf.hash(in.New, s.iter())
	if !ok {
		return "", ErrBusy
	}
	now := s.now().Unix()
	token := randomToken()
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		if err := setPassword(ctx, tx, acc.ID, hash, false, now); err != nil {
			return err
		}
		closed, err := deleteOtherSessions(ctx, tx, acc.ID, sess.ID)
		if err != nil {
			return err
		}
		if err := rotateSession(ctx, tx, sess.ID, tokenHash(token), now); err != nil {
			return err
		}
		e := entry(acc, ip)
		s.tickets.dropAccount(acc.ID) // a ticket obtained with the old password is no longer valid
		e.Action, e.TargetKind, e.TargetID = "auth.password.change", "account", strconv.FormatInt(acc.ID, 10)
		e.Summary = encode(tr.M("password changed; %d other session(s) closed", closed))
		if acc.MustChange {
			e.Summary = encode(tr.M("forced change of the temporary password; %d other session(s) closed", closed))
		}
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return "", err
	}
	acc.MustChange, acc.PasswordHash, acc.PasswordChangedAt = false, hash, now
	sess.ReauthAt, sess.LastSeenAt = now, now
	return token, nil
}

// accountView is what the audit keeps of an account (never the digest).
func accountView(a *Account) map[string]any {
	if a == nil {
		return nil
	}
	return map[string]any{"login": a.Login, "name": a.DisplayName, "role": string(a.Role),
		"disabled": a.Disabled, "must_change": a.MustChange, "two_factor": a.HasTOTP()}
}

// NewAccount is the account creation form.
type NewAccount struct {
	Login       string
	DisplayName string
	Role        Role
}

// CreateAccount creates an account by an owner, with a generated temporary password
// (returned only once, forced change at first login). Rejections: ErrForbidden, *FieldError
// ("login", "display_name", "role"), ErrBusy.
func (s *Service) CreateAccount(ctx context.Context, actor *Account, in NewAccount, ip string) (*Account, string, error) {
	refuse := func(field string, err error) (*Account, string, error) {
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.Result, e.Error = "accounts.create", "account", audit.ResultRefused, storedError(err)
		e.After = map[string]any{"login": safeLogin(in.Login), "role": string(in.Role)}
		_, _ = audit.Write(ctx, s.db, e)
		if field == "" {
			return nil, "", err
		}
		return nil, "", &FieldError{Field: field, Err: err}
	}
	if !actor.Can(PermAccounts) {
		return refuse("", ErrForbidden)
	}
	login, key, ok := NormalizeLogin(in.Login)
	if !ok {
		return refuse("login", ErrLoginInvalid)
	}
	display, ok := NormalizeDisplayName(in.DisplayName)
	if !ok {
		return refuse("display_name", ErrDisplayName)
	}
	if !in.Role.Valid() {
		return refuse("role", ErrRoleInvalid)
	}
	if existing, err := AccountByKey(ctx, s.db, key); err != nil {
		return nil, "", err
	} else if existing != nil {
		return refuse("login", ErrLoginTaken)
	}
	temp := NewTempPassword()
	hash, ok := s.kdf.hash(temp, s.iter())
	if !ok {
		return nil, "", ErrBusy
	}
	now := s.now().Unix()
	acc := &Account{Login: login, LoginKey: key, DisplayName: display, Role: in.Role, PasswordHash: hash,
		MustChange: true, CreatedAt: now, CreatedBy: actor.ID, UpdatedAt: now, PasswordChangedAt: now}
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		id, err := insertAccount(ctx, tx, acc, now)
		if err != nil {
			return err
		}
		acc.ID = id
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID = "accounts.create", "account", strconv.FormatInt(id, 10)
		e.Summary = encode(tr.M("account %s created (%s), temporary password to change", login, in.Role.Label()))
		e.After = accountView(acc)
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if errors.Is(err, ErrLoginTaken) {
		return refuse("login", ErrLoginTaken)
	}
	if err != nil {
		return nil, "", err
	}
	return acc, temp, nil
}

// manage applies a change to an account by an owner, in a transaction; fn receives the
// target account and returns the summary, or an error (audited rejection).
func (s *Service) manage(ctx context.Context, actor *Account, targetID int64, ip, action string,
	fn func(tx *db.Tx, target *Account) (summary i18n.Msg, after map[string]any, err error)) error {
	var before map[string]any
	var summary i18n.Msg
	var after map[string]any
	err := func() error {
		if !actor.Can(PermAccounts) {
			return ErrForbidden
		}
		return inTx(ctx, s.db, func(tx *db.Tx) error {
			target, err := AccountByID(ctx, tx, targetID)
			if err != nil {
				return err
			}
			if target == nil {
				return ErrNoAccount
			}
			before = accountView(target)
			if summary, after, err = fn(tx, target); err != nil {
				return err
			}
			e := entry(actor, ip)
			e.Action, e.TargetKind, e.TargetID = action, "account", strconv.FormatInt(targetID, 10)
			e.Summary, e.Before, e.After = encode(summary), before, after
			_, err = audit.Write(ctx, tx, e)
			return err
		})
	}()
	if err != nil && isRefusal(err) {
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID = action, "account", strconv.FormatInt(targetID, 10)
		e.Result, e.Error, e.Before = audit.ResultRefused, storedError(err), before
		_, _ = audit.Write(ctx, s.db, e)
	}
	return err
}

func isRefusal(err error) bool {
	for _, r := range []error{ErrForbidden, ErrNoAccount, ErrLastOwner, ErrSelf, ErrSelfReset, ErrRoleInvalid} {
		if errors.Is(err, r) {
			return true
		}
	}
	return false
}

// SetRole changes the role of an account. The last active owner cannot be demoted.
func (s *Service) SetRole(ctx context.Context, actor *Account, targetID int64, role Role, ip string) error {
	if !role.Valid() {
		return ErrRoleInvalid
	}
	return s.manage(ctx, actor, targetID, ip, "accounts.role.update", func(tx *db.Tx, t *Account) (i18n.Msg, map[string]any, error) {
		if t.Role == role {
			return tr.N("role unchanged"), accountView(t), nil
		}
		if t.Role == RoleOwner && !t.Disabled {
			n, err := countActiveOwners(ctx, tx)
			if err != nil {
				return i18n.Msg{}, nil, err
			}
			if n <= 1 {
				return i18n.Msg{}, nil, ErrLastOwner
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_accounts SET role = $1, updated_at = $2 WHERE id = $3;",
			string(role), s.now().Unix(), t.ID); err != nil {
			return i18n.Msg{}, nil, err
		}
		old := t.Role
		t.Role = role
		return tr.M("role of %s: %s → %s", t.Login, old.Label(), role.Label()), accountView(t), nil
	})
}

// SetDisabled disables or enables an account. Disabling closes its sessions; the last
// active owner and one's own account cannot be disabled.
func (s *Service) SetDisabled(ctx context.Context, actor *Account, targetID int64, disabled bool, ip string) error {
	action := "accounts.enable"
	if disabled {
		action = "accounts.disable"
	}
	return s.manage(ctx, actor, targetID, ip, action, func(tx *db.Tx, t *Account) (i18n.Msg, map[string]any, error) {
		if t.Disabled == disabled {
			return tr.N("state unchanged"), accountView(t), nil
		}
		if disabled {
			if t.ID == actor.ID {
				return i18n.Msg{}, nil, ErrSelf
			}
			if t.Role == RoleOwner {
				n, err := countActiveOwners(ctx, tx)
				if err != nil {
					return i18n.Msg{}, nil, err
				}
				if n <= 1 {
					return i18n.Msg{}, nil, ErrLastOwner
				}
			}
		}
		flag := int64(0)
		if disabled {
			flag = 1
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_accounts SET disabled = $1, updated_at = $2 WHERE id = $3;",
			flag, s.now().Unix(), t.ID); err != nil {
			return i18n.Msg{}, nil, err
		}
		t.Disabled = disabled
		if !disabled {
			return tr.M("account %s enabled again", t.Login), accountView(t), nil
		}
		closed, err := deleteSessionsOf(ctx, tx, t.ID)
		if err != nil {
			return i18n.Msg{}, nil, err
		}
		s.tickets.dropAccount(t.ID)
		return tr.M("account %s disabled; %d session(s) closed", t.Login, closed), accountView(t), nil
	})
}

// ResetPassword gives a temporary password to another account (returned only once, forced
// change), lifts its lock and closes its sessions.
func (s *Service) ResetPassword(ctx context.Context, actor *Account, targetID int64, ip string) (string, error) {
	if actor != nil && actor.ID == targetID {
		return "", ErrSelfReset
	}
	temp := NewTempPassword()
	hash, ok := s.kdf.hash(temp, s.iter())
	if !ok {
		return "", ErrBusy
	}
	err := s.manage(ctx, actor, targetID, ip, "accounts.password.reset", func(tx *db.Tx, t *Account) (i18n.Msg, map[string]any, error) {
		if err := setPassword(ctx, tx, t.ID, hash, true, s.now().Unix()); err != nil {
			return i18n.Msg{}, nil, err
		}
		closed, err := deleteSessionsOf(ctx, tx, t.ID)
		if err != nil {
			return i18n.Msg{}, nil, err
		}
		t.MustChange = true
		s.tickets.dropAccount(t.ID)
		return tr.M("temporary password given to %s; %d session(s) closed", t.Login, closed), accountView(t), nil
	})
	if err != nil {
		return "", err
	}
	return temp, nil
}

// Unlock lifts the lock of an account and resets its failures.
func (s *Service) Unlock(ctx context.Context, actor *Account, targetID int64, ip string) error {
	return s.manage(ctx, actor, targetID, ip, "accounts.unlock", func(tx *db.Tx, t *Account) (i18n.Msg, map[string]any, error) {
		if _, err := tx.Exec(ctx, "UPDATE admin_accounts SET failed_attempts = 0, locked_until = 0, updated_at = $1 WHERE id = $2;",
			s.now().Unix(), t.ID); err != nil {
			return i18n.Msg{}, nil, err
		}
		return tr.M("lock lifted for %s", t.Login), accountView(t), nil
	})
}

// RevokeSession closes a session: one's own, or another account's for an owner.
func (s *Service) RevokeSession(ctx context.Context, actor *Account, sessionID int64, ip string) error {
	target, err := SessionByID(ctx, s.db, sessionID)
	if err != nil {
		return err
	}
	refuse := func(err error) error {
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = "auth.session.close", "session",
			strconv.FormatInt(sessionID, 10), audit.ResultRefused, storedError(err)
		_, _ = audit.Write(ctx, s.db, e)
		return err
	}
	if target == nil {
		return refuse(ErrNoSession)
	}
	if target.AccountID != actor.ID && !actor.Can(PermAccounts) {
		return refuse(ErrForbidden)
	}
	return inTx(ctx, s.db, func(tx *db.Tx) error {
		if err := deleteSession(ctx, tx, sessionID); err != nil {
			return err
		}
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID = "auth.session.close", "session", strconv.FormatInt(sessionID, 10)
		e.Summary = encode(tr.M("session of %s closed", target.Login))
		_, err := audit.Write(ctx, tx, e)
		return err
	})
}

// RevokeAllSessions closes all sessions of an account ("sign out everywhere"): one's own,
// or another account's for an owner. Returns the number of sessions closed.
func (s *Service) RevokeAllSessions(ctx context.Context, actor *Account, accountID int64, ip string) (int64, error) {
	if accountID != actor.ID && !actor.Can(PermAccounts) {
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = "auth.session.close_all", "account",
			strconv.FormatInt(accountID, 10), audit.ResultRefused, storedError(ErrForbidden)
		_, _ = audit.Write(ctx, s.db, e)
		return 0, ErrForbidden
	}
	var closed int64
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		var err error
		if closed, err = deleteSessionsOf(ctx, tx, accountID); err != nil {
			return err
		}
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID = "auth.session.close_all", "account", strconv.FormatInt(accountID, 10)
		e.Summary = encode(tr.M("%d session(s) closed", closed))
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	return closed, err
}

// EnsureDefaultAdmin creates the "admin" account (owner, forced change) when no account
// exists: with password if given (policy checked: a rejected value prevents startup),
// otherwise with a generated password, returned in generated to be logged only once by the
// caller. Does nothing if an account exists.
func (s *Service) EnsureDefaultAdmin(ctx context.Context, password string) (created bool, generated string, err error) {
	n, err := CountAccounts(ctx, s.db)
	if err != nil || n > 0 {
		return false, "", err
	}
	if password == "" {
		generated = NewTempPassword()
		password = generated
	} else if err := CheckPassword(password, DefaultLogin); err != nil {
		return false, "", fmt.Errorf("BF_WEB_ADMIN_PASSWORD: %w", err)
	}
	hash := account.HashTransferPassword(NormalizePassword(password), s.iter())
	now := s.now().Unix()
	acc := &Account{Login: DefaultLogin, LoginKey: DefaultLogin, Role: RoleOwner, PasswordHash: hash,
		MustChange: true, CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	err = inTx(ctx, s.db, func(tx *db.Tx) error {
		// Checked again inside the transaction: two instances starting together create
		// only one.
		res, err := tx.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_accounts;")
		if err != nil {
			return err
		}
		if res.At(0).Int64("n") > 0 {
			return errAlreadyThere
		}
		id, err := insertAccount(ctx, tx, acc, now)
		if err != nil {
			return err
		}
		e := audit.Entry{ActorKind: audit.ActorSystem, ActorName: "startup", Action: "accounts.create",
			TargetKind: "account", TargetID: strconv.FormatInt(id, 10), After: accountView(acc)}
		if generated != "" {
			e.Summary = encode(tr.N("initial admin account created (owner, forced password change); password drawn and logged once"))
		} else {
			e.Summary = encode(tr.N("initial admin account created (owner, forced password change); password from BF_WEB_ADMIN_PASSWORD"))
		}
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if errors.Is(err, errAlreadyThere) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, generated, nil
}

var errAlreadyThere = errors.New("adminauth: an account already exists")

// EmergencyReset is the emergency command (bfserver admin-reset-password <login>). A fresh
// temporary password (returned to be displayed), forced change, lock lifted, account
// enabled again, sessions closed, audit entry in the name of the command. Creates no
// account: ErrNoAccount for an unknown login.
func (s *Service) EmergencyReset(ctx context.Context, login string) (string, error) {
	_, key, ok := NormalizeLogin(login)
	if !ok {
		return "", ErrNoAccount
	}
	acc, err := AccountByKey(ctx, s.db, key)
	if err != nil {
		return "", err
	}
	if acc == nil {
		return "", ErrNoAccount
	}
	temp := NewTempPassword()
	hash := account.HashTransferPassword(NormalizePassword(temp), s.iter())
	now := s.now().Unix()
	err = inTx(ctx, s.db, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx,
			"UPDATE admin_accounts SET password_hash = $1, must_change_password = 1, failed_attempts = 0,"+
				" locked_until = 0, disabled = 0, password_changed_at = $2, updated_at = $2 WHERE id = $3;",
			hash, now, acc.ID); err != nil {
			return err
		}
		closed, err := deleteSessionsOf(ctx, tx, acc.ID)
		if err != nil {
			return err
		}
		before := accountView(acc)
		hadTOTP := acc.HasTOTP()
		// The rescue of an owner who lost their device: two-factor authentication goes
		// with the password (secret and recovery codes).
		if err := clearTOTP(ctx, tx, acc.ID, now); err != nil {
			return err
		}
		acc.totpSecret, acc.totpLastStep = "", 0
		acc.MustChange, acc.Disabled = true, false
		e := audit.Entry{ActorKind: audit.ActorCLI, ActorName: "admin-reset-password", Action: "accounts.password.recover",
			TargetKind: "account", TargetID: strconv.FormatInt(acc.ID, 10), Before: before, After: accountView(acc)}
		e.Summary = encode(tr.M("password of %s reset by the emergency command; account enabled again, lock lifted, %d session(s) closed",
			acc.Login, closed))
		if hadTOTP {
			e.Summary = encode(tr.M("password of %s reset by the emergency command; account enabled again, lock lifted, %d session(s) closed; two-factor authentication removed",
				acc.Login, closed))
		}
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return "", err
	}
	s.tickets.dropAccount(acc.ID)
	return temp, nil
}

// WriteAudit writes an audit entry in the name of an account (permission or CSRF rejection,
// exports…) outside a transaction.
func (s *Service) WriteAudit(ctx context.Context, actor *Account, ip string, e audit.Entry) {
	base := entry(actor, ip)
	if e.ActorKind == "" {
		e.ActorKind = base.ActorKind
	}
	if e.ActorID == "" {
		e.ActorID = base.ActorID
	}
	if e.ActorName == "" {
		e.ActorName = base.ActorName
	}
	if e.IP == "" {
		e.IP = ip
	}
	_, _ = audit.Write(ctx, s.db, e)
}
