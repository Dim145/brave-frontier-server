package adminauth

// Optional two-factor authentication per account (batch W14, docs/web/security.md): TOTP
// from RFC 6238 (HMAC-SHA-1, 30-second step, 6 digits), with no dependency.
//
//   - The secret (20 random bytes, shown in Base32) is offered to the holder, kept in
//     memory for 15 minutes, and only enters the database (admin_accounts.totp_secret) once
//     confirmed by a code.
//   - A code is valid for its step, the one before and the one after (skewed clocks), and
//     is accepted only once: admin_accounts.totp_last_step keeps the last accepted step,
//     and only a strictly greater step passes.
//   - Ten single-use recovery codes (80 bits each), of which only the SHA-256 digest is in
//     the database (admin_totp_recovery).
//   - Login takes two steps: the password gives a ticket (in memory, 5 minutes, 5
//     attempts), the code opens the session.
//
// The secret never leaves the package other than through BeginTOTP and PendingTOTP
// (activation page): the field is private, hence out of reach of the templates, the JSON,
// the audit and the logs.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/server/account"
	"bfserver/internal/web"
)

// Two-factor settings.
const (
	totpPeriod        = 30               // seconds of a step
	totpDigits        = 6                // digits of a code
	RecoveryCodeCount = 10               // recovery codes given at activation
	ticketTTL         = 5 * time.Minute  // lifetime of the ticket between the password and the code
	ticketMaxFailures = 5                // code attempts per ticket
	pendingTTL        = 15 * time.Minute // lifetime of an offered secret, before confirmation
	maxTickets        = 1024             // tickets kept at most
)

// Two-factor rejections (shown to the admin in their language: Ctx.Localize).
var (
	// ErrBadCode is the same message for every code rejection (wrong, already used, unknown
	// recovery code, account locked in the meantime).
	ErrBadCode = tr.Errorf("Wrong or already used code.")
	// ErrTicket: the login ticket no longer exists (expired, too many attempts).
	ErrTicket = tr.Errorf("The sign-in has expired: enter your password again.")
	// ErrWrongPasswordOrCode: re-authentication of a two-factor account; the same message
	// whether the password or the code is wrong.
	ErrWrongPasswordOrCode = tr.Errorf("Wrong password or code.")
	ErrLocked              = tr.Errorf("Account locked after too many attempts: try again in a few minutes.")
	ErrNoTOTP              = tr.Errorf("Two-factor authentication is not enabled on this account.")
	ErrTOTPActive          = tr.Errorf("Two-factor authentication is already enabled on this account.")
	ErrNoPending           = tr.Errorf("The activation has expired: start again.")
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random secret (20 bytes, 160 bits), in Base32.
func NewTOTPSecret() string {
	var b [20]byte
	_, _ = rand.Read(b[:])
	return b32.EncodeToString(b[:])
}

// totpAt returns the code of the secret (Base32) at step step (RFC 4226, dynamic truncation).
func totpAt(secret string, step int64) (string, bool) {
	key, err := b32.DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
	if err != nil || len(key) == 0 || step < 0 {
		return "", false
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1000000), true
}

// TOTPCode returns the code of a secret at instant t (tests, acceptance test scripts).
func TOTPCode(secret string, t time.Time) string {
	c, _ := totpAt(secret, t.Unix()/totpPeriod)
	return c
}

// cleanCode returns the typed code, without whitespace or dashes, in lower case.
func cleanCode(code string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '\t' || r == ' ' {
			return -1
		}
		return r
	}, strings.TrimSpace(code)))
}

func isTOTPShape(code string) bool {
	if len(code) != totpDigits {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// matchTOTP returns the step whose code is the typed one, among the current step, the
// previous and the next, and strictly after last (a code only passes once). The three steps
// are always compared, in constant time.
func matchTOTP(secret, code string, now time.Time, last int64) (int64, bool) {
	code = cleanCode(code)
	if !isTOTPShape(code) {
		return 0, false
	}
	cur := now.Unix() / totpPeriod
	var found int64
	for _, step := range []int64{cur - 1, cur, cur + 1} {
		want, ok := totpAt(secret, step)
		if ok && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && step > last && found == 0 {
			found = step
		}
	}
	return found, found != 0
}

// TOTPURI returns the otpauth:// address that authenticator apps read.
func TOTPURI(issuer, login, secret string) string {
	label := url.PathEscape(issuer + ":" + login)
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {strconv.Itoa(totpDigits)},
		"period": {strconv.Itoa(totpPeriod)}}
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// GroupSecret returns the secret in groups of four characters, for manual entry.
func GroupSecret(secret string) string {
	var parts []string
	for len(secret) > 4 {
		parts = append(parts, secret[:4])
		secret = secret[4:]
	}
	return strings.Join(append(parts, secret), " ")
}

// newRecoveryCodes returns ten random recovery codes (10 bytes each, 16 characters in four
// groups).
func newRecoveryCodes() []string {
	out := make([]string, 0, RecoveryCodeCount)
	for i := 0; i < RecoveryCodeCount; i++ {
		var b [10]byte
		_, _ = rand.Read(b[:])
		c := strings.ToLower(b32.EncodeToString(b[:]))
		out = append(out, c[0:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:16])
	}
	return out
}

// recoveryHash is the digest of a recovery code kept in the database (tied to the account).
func recoveryHash(accountID int64, code string) string {
	return account.Sha256Hex("bfadmin:secours:" + strconv.FormatInt(accountID, 10) + ":" + cleanCode(code))
}

// ---- Login tickets and offered secrets (in memory) --------------------------------------

type ticket struct {
	account  int64
	pwAt     int64 // password_changed_at of the account at issue: a password changed since cancels the ticket
	expires  time.Time
	failures int
}

// ticketStore holds the logins whose password has passed and that wait for the code.
// In memory: a restart between the two steps asks for the password again.
type ticketStore struct {
	mu sync.Mutex
	m  map[string]*ticket
}

func newTicketStore() *ticketStore { return &ticketStore{m: map[string]*ticket{}} }

func (t *ticketStore) put(accountID, pwAt int64, now time.Time) string {
	token := randomToken()
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, e := range t.m {
		if !now.Before(e.expires) {
			delete(t.m, k)
		}
	}
	if len(t.m) >= maxTickets {
		var oldest string
		var at time.Time
		for k, e := range t.m {
			if oldest == "" || e.expires.Before(at) {
				oldest, at = k, e.expires
			}
		}
		delete(t.m, oldest)
	}
	t.m[tokenHash(token)] = &ticket{account: accountID, pwAt: pwAt, expires: now.Add(ticketTTL)}
	return token
}

// get returns the ticket's account and the date of its password at issue; 0 if it no longer
// exists.
func (t *ticketStore) get(token string, now time.Time) (accountID, pwAt int64) {
	if token == "" || len(token) > 128 {
		return 0, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.m[tokenHash(token)]
	if e == nil || !now.Before(e.expires) {
		delete(t.m, tokenHash(token))
		return 0, 0
	}
	return e.account, e.pwAt
}

// fail records a rejected code; the ticket drops at the ticketMaxFailures-th.
func (t *ticketStore) fail(token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.m[tokenHash(token)]; e != nil {
		if e.failures++; e.failures >= ticketMaxFailures {
			delete(t.m, tokenHash(token))
		}
	}
}

func (t *ticketStore) drop(token string) {
	t.mu.Lock()
	delete(t.m, tokenHash(token))
	t.mu.Unlock()
}

func (t *ticketStore) dropAccount(accountID int64) {
	t.mu.Lock()
	for k, e := range t.m {
		if e.account == accountID {
			delete(t.m, k)
		}
	}
	t.mu.Unlock()
}

type pendingSecret struct {
	secret  string
	expires time.Time
}

// pendingStore holds the secret offered to each account, before its confirmation.
type pendingStore struct {
	mu sync.Mutex
	m  map[int64]pendingSecret
}

func newPendingStore() *pendingStore { return &pendingStore{m: map[int64]pendingSecret{}} }

func (p *pendingStore) put(accountID int64, secret string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, e := range p.m {
		if !now.Before(e.expires) {
			delete(p.m, k)
		}
	}
	p.m[accountID] = pendingSecret{secret: secret, expires: now.Add(pendingTTL)}
}

func (p *pendingStore) get(accountID int64, now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[accountID]
	if !ok || !now.Before(e.expires) {
		delete(p.m, accountID)
		return ""
	}
	return e.secret
}

func (p *pendingStore) drop(accountID int64) {
	p.mu.Lock()
	delete(p.m, accountID)
	p.mu.Unlock()
}

// ---- Storage ------------------------------------------------------------------------------

// RecoveryCodesLeft returns the recovery codes of an account that can still be used.
func RecoveryCodesLeft(ctx context.Context, d db.Database, accountID int64) (n int64, err error) {
	defer db.Recover(&err)
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_totp_recovery WHERE account_id = $1 AND used_at = 0;", accountID)
	if err != nil || res.Empty() {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

// replaceRecovery replaces the recovery codes of an account (digests only).
func replaceRecovery(ctx context.Context, d db.Database, accountID int64, codes []string, now int64) error {
	if _, err := d.Exec(ctx, "DELETE FROM admin_totp_recovery WHERE account_id = $1;", accountID); err != nil {
		return err
	}
	for _, c := range codes {
		if _, err := d.Exec(ctx, "INSERT INTO admin_totp_recovery(account_id, code_hash, created_at, used_at) VALUES($1,$2,$3,0);",
			accountID, recoveryHash(accountID, c), now); err != nil {
			return err
		}
	}
	return nil
}

// clearTOTP removes two-factor authentication from an account: secret, last step, recovery
// codes.
func clearTOTP(ctx context.Context, d db.Database, accountID int64, now int64) error {
	if _, err := d.Exec(ctx, "UPDATE admin_accounts SET totp_secret = '', totp_last_step = 0, updated_at = $1 WHERE id = $2;",
		now, accountID); err != nil {
		return err
	}
	_, err := d.Exec(ctx, "DELETE FROM admin_totp_recovery WHERE account_id = $1;", accountID)
	return err
}

// ---- Service ------------------------------------------------------------------------------

// noteFailure records a failure of a known account outside the password login (two-factor
// code, re-authentication): it counts towards the account lock (in the database), the
// growing delay and the per-address limiting, like a wrong password. who: those the lock
// will reject (lockedFor: address, session, or lockCode for everyone).
func (s *Service) noteFailure(ctx context.Context, acc *Account, ip, action string, reason i18n.Msg, who ...string) error {
	now := s.now()
	if err := recordFailure(ctx, s.db, acc.ID, now.Unix()); err != nil {
		return err
	}
	for _, w := range who {
		s.locks.fail(acc.ID, w, now)
	}
	s.tries.fail(acc.LoginKey, now)
	id := strconv.FormatInt(acc.ID, 10)
	if acc.FailedAttempts+1 >= MaxFailures {
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result = "accounts.lock", "account", id, audit.ResultRefused
		e.Summary = encode(tr.M("account locked for %d minutes after %d failures", int(LockDuration.Minutes()), acc.FailedAttempts+1))
		_, _ = audit.Write(ctx, s.db, e)
	}
	e := entry(acc, ip)
	e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = action, "account", id, audit.ResultRefused, encode(reason)
	_, _ = audit.Write(ctx, s.db, e)
	if s.ips.fail(web.RateKey(ip), now) {
		b := entry(nil, ip)
		b.Action, b.Result, b.Summary = "auth.login.block", audit.ResultRefused,
			encode(tr.M("address blocked for %d minutes after %d failures", int(ipBlock.Minutes()), ipMaxFailures))
		_, _ = audit.Write(ctx, s.db, b)
	}
	return nil
}

// secondFactor validates the code of a two-factor account: a TOTP code (never the same step
// twice) or a recovery code (only once). Returns what was used (a two-factor code, a recovery
// code). Rejection: ErrBadCode, always the same, and the failure counts (noteFailure).
func (s *Service) secondFactor(ctx context.Context, acc *Account, code, ip, action string) (i18n.Msg, error) {
	now := s.now()
	id := strconv.FormatInt(acc.ID, 10)
	if s.lockedFor(acc, ip, 0, now) {
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = action, "account", id, audit.ResultRefused, encode(tr.N("account locked"))
		_, _ = audit.Write(ctx, s.db, e)
		return i18n.Msg{}, ErrBadCode
	}
	refuse := func(reason i18n.Msg) (i18n.Msg, error) {
		// A failure of the code comes from someone who knows the password: the lock it
		// sets applies to all addresses (lockCode).
		if err := s.noteFailure(ctx, acc, ip, action, reason, lockCode, lockIP(ip)); err != nil {
			return i18n.Msg{}, err
		}
		return i18n.Msg{}, ErrBadCode
	}
	code = cleanCode(code)
	if isTOTPShape(code) {
		step, ok := matchTOTP(acc.totpSecret, code, now, acc.totpLastStep)
		if !ok {
			return refuse(tr.N("wrong or already used two-factor code"))
		}
		// The step only advances if it is still greater: two requests with the same code
		// let only one through.
		res, err := s.db.Exec(ctx, "UPDATE admin_accounts SET totp_last_step = $1 WHERE id = $2 AND totp_last_step < $1;", step, acc.ID)
		if err != nil {
			return i18n.Msg{}, err
		}
		if res.AffectedRows() != 1 {
			return refuse(tr.N("two-factor code already used"))
		}
		acc.totpLastStep = step
		return tr.N("two-factor authentication"), nil
	}
	if code == "" {
		return refuse(tr.N("two-factor code missing"))
	}
	res, err := s.db.Exec(ctx, "UPDATE admin_totp_recovery SET used_at = $1 WHERE account_id = $2 AND code_hash = $3 AND used_at = 0;",
		now.Unix(), acc.ID, recoveryHash(acc.ID, code))
	if err != nil {
		return i18n.Msg{}, err
	}
	if res.AffectedRows() != 1 {
		return refuse(tr.N("unknown or already used recovery code"))
	}
	left, _ := RecoveryCodesLeft(ctx, s.db, acc.ID)
	e := entry(acc, ip)
	e.Action, e.TargetKind, e.TargetID = "auth.two_factor.recovery_code.use", "account", id
	e.Summary = encode(tr.M("recovery code used (%s); %d left", action, left))
	_, _ = audit.Write(ctx, s.db, e)
	return tr.N("recovery code"), nil
}

// LoginCode is the second step of the login of a two-factor account. ticket comes from Login
// (LoginResult.Ticket). Rejections: ErrTicket (ticket expired or used up: back to the
// password), ErrBadCode (code rejected, same message in every case), *RateLimitError.
func (s *Service) LoginCode(ctx context.Context, ticketToken, code, ip, userAgent string) (*LoginResult, error) {
	now := s.now()
	if wait, blocked, _ := s.ips.blocked(web.RateKey(ip), now); blocked {
		return nil, &RateLimitError{RetryAfter: wait}
	}
	accountID, pwAt := s.tickets.get(ticketToken, now)
	if accountID == 0 {
		return nil, ErrTicket
	}
	acc, err := AccountByID(ctx, s.db, accountID)
	if err != nil {
		return nil, err
	}
	// A password changed or reset since the first step (by an owner, by the emergency
	// command, on another instance) cancels the ticket.
	if acc == nil || acc.Disabled || !acc.HasTOTP() || acc.PasswordChangedAt != pwAt {
		s.tickets.drop(ticketToken)
		return nil, ErrTicket
	}
	s.delay(ctx, s.tries.count(acc.LoginKey, now))
	how, err := s.secondFactor(ctx, acc, code, ip, "auth.login")
	if err != nil {
		if errors.Is(err, ErrBadCode) {
			s.tickets.fail(ticketToken)
		}
		return nil, err
	}
	s.tickets.drop(ticketToken)
	return s.openSession(ctx, acc, ip, userAgent, tr.M("login succeeded (%s)", how))
}

// BeginTOTP offers a fresh secret to the holder (activation page). Nothing is written to the
// database before the confirmation by a code.
func (s *Service) BeginTOTP(ctx context.Context, acc *Account, ip string) (string, error) {
	if acc.HasTOTP() {
		return "", ErrTOTPActive
	}
	secret := NewTOTPSecret()
	s.pending.put(acc.ID, secret, s.now())
	e := entry(acc, ip)
	e.Action, e.TargetKind, e.TargetID = "auth.two_factor.setup", "account", strconv.FormatInt(acc.ID, 10)
	e.Summary = encode(tr.N("two-factor activation started (secret offered, to be confirmed by a code)"))
	_, _ = audit.Write(ctx, s.db, e)
	return secret, nil
}

// PendingTOTP returns the secret offered to the account and not yet confirmed, "" if none.
func (s *Service) PendingTOTP(acc *Account) string { return s.pending.get(acc.ID, s.now()) }

// ConfirmTOTP enables two-factor authentication: the code proves that the holder's app has
// the offered secret. Returns the ten recovery codes, shown only once. Rejections:
// ErrNoPending, ErrTOTPActive, ErrBadCode.
func (s *Service) ConfirmTOTP(ctx context.Context, acc *Account, code, ip string) ([]string, error) {
	now := s.now()
	id := strconv.FormatInt(acc.ID, 10)
	if acc.HasTOTP() {
		return nil, ErrTOTPActive
	}
	secret := s.pending.get(acc.ID, now)
	if secret == "" {
		return nil, ErrNoPending
	}
	step, ok := matchTOTP(secret, code, now, 0)
	if !ok {
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = "auth.two_factor.enable", "account", id, audit.ResultRefused,
			encode(tr.N("wrong confirmation code"))
		_, _ = audit.Write(ctx, s.db, e)
		return nil, ErrBadCode
	}
	codes := newRecoveryCodes()
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "UPDATE admin_accounts SET totp_secret = $1, totp_last_step = $2, updated_at = $3"+
			" WHERE id = $4 AND totp_secret = '';", secret, step, now.Unix(), acc.ID)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return ErrTOTPActive
		}
		if err := replaceRecovery(ctx, tx, acc.ID, codes, now.Unix()); err != nil {
			return err
		}
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID = "auth.two_factor.enable", "account", id
		e.Summary = encode(tr.M("two-factor authentication enabled for %s; %d recovery codes given", acc.Login, len(codes)))
		e.Before, e.After = map[string]any{"two_factor": false}, map[string]any{"two_factor": true}
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.pending.drop(acc.ID)
	acc.totpSecret, acc.totpLastStep = secret, step
	return codes, nil
}

// RegenerateRecoveryCodes replaces the holder's recovery codes: the old ones are no longer
// valid. Returns the ten new ones, shown only once.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, acc *Account, ip string) ([]string, error) {
	if !acc.HasTOTP() {
		return nil, ErrNoTOTP
	}
	codes := newRecoveryCodes()
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		if err := replaceRecovery(ctx, tx, acc.ID, codes, s.now().Unix()); err != nil {
			return err
		}
		e := entry(acc, ip)
		e.Action, e.TargetKind, e.TargetID = "auth.two_factor.recovery_codes.regenerate", "account", strconv.FormatInt(acc.ID, 10)
		e.Summary = encode(tr.M("recovery codes regenerated for %s (%d codes; the old ones are no longer valid)", acc.Login, len(codes)))
		_, err := audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// DisableTOTP removes two-factor authentication: one's own, or another account's for an
// owner (lost device). Rejections: ErrForbidden, ErrNoAccount, ErrNoTOTP.
func (s *Service) DisableTOTP(ctx context.Context, actor *Account, targetID int64, ip string) error {
	id := strconv.FormatInt(targetID, 10)
	refuse := func(err error) error {
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID, e.Result, e.Error = "auth.two_factor.disable", "account", id,
			audit.ResultRefused, storedError(err)
		_, _ = audit.Write(ctx, s.db, e)
		return err
	}
	if targetID != actor.ID && !actor.Can(PermAccounts) {
		return refuse(ErrForbidden)
	}
	err := inTx(ctx, s.db, func(tx *db.Tx) error {
		target, err := AccountByID(ctx, tx, targetID)
		if err != nil {
			return err
		}
		if target == nil {
			return ErrNoAccount
		}
		if !target.HasTOTP() {
			return ErrNoTOTP
		}
		if err := clearTOTP(ctx, tx, targetID, s.now().Unix()); err != nil {
			return err
		}
		e := entry(actor, ip)
		e.Action, e.TargetKind, e.TargetID = "auth.two_factor.disable", "account", id
		if targetID == actor.ID {
			e.Summary = encode(tr.M("two-factor authentication removed for %s by its holder", target.Login))
		} else {
			e.Summary = encode(tr.M("two-factor authentication removed for %s by an owner", target.Login))
		}
		e.Before, e.After = map[string]any{"two_factor": true}, map[string]any{"two_factor": false}
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if errors.Is(err, ErrNoAccount) || errors.Is(err, ErrNoTOTP) {
		return refuse(err)
	}
	if err != nil {
		return err
	}
	s.pending.drop(targetID)
	s.tickets.dropAccount(targetID)
	if targetID == actor.ID {
		actor.totpSecret, actor.totpLastStep = "", 0
	}
	return nil
}

// AllowAnonymousAudit reports whether a rejection without an account (origin rejected on
// the login page) can still be written to the log for this address. Without this bound, a
// loop of anonymous requests would write one audit line per request.
func (s *Service) AllowAnonymousAudit(ip string) bool {
	return s.anon.allow(web.RateKey(ip), s.now())
}
