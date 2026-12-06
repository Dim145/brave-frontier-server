package adminauth

// Reads and writes of the admin_accounts and admin_sessions tables. SQL in the SQLite
// dialect, fixed strings with $n parameters (translated for PostgreSQL).

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"

	"bfserver/internal/db"
)

// takeWriteLock is gme::kTakeWriteLock, the first query of a write transaction.
const takeWriteLock = "UPDATE migration_status SET hash = hash WHERE 0;"

// Account is a row of admin_accounts.
type Account struct {
	ID                int64
	Login             string // as typed
	LoginKey          string // in lower case, unique
	DisplayName       string
	Role              Role
	PasswordHash      string
	MustChange        bool
	Disabled          bool
	FailedAttempts    int64
	LockedUntil       int64
	CreatedAt         int64
	CreatedBy         int64
	UpdatedAt         int64
	PasswordChangedAt int64
	LastLoginAt       int64
	LastLoginIP       string

	// Two-factor authentication (totp.go). Private fields: the secret stays out of reach of
	// the templates, the JSON, the audit and the logs.
	totpSecret   string // Base32; "": no two-factor authentication
	totpLastStep int64  // last accepted step (a code only passes once)
}

// HasTOTP reports whether the account has active two-factor authentication.
func (a *Account) HasTOTP() bool { return a != nil && a.totpSecret != "" }

// Name returns the name to display (display name, otherwise the login).
func (a *Account) Name() string {
	if a.DisplayName != "" {
		return a.DisplayName
	}
	return a.Login
}

// Locked reports whether the account is locked at instant now.
func (a *Account) Locked(now int64) bool { return a.LockedUntil > now }

// Can reports whether the (active) account has this permission.
func (a *Account) Can(p Permission) bool { return a != nil && !a.Disabled && a.Role.Can(p) }

// Session is a row of admin_sessions.
type Session struct {
	ID         int64
	AccountID  int64
	CSRFToken  string
	CreatedAt  int64
	LastSeenAt int64
	ExpiresAt  int64
	ReauthAt   int64
	IP         string
	UserAgent  string
	Login      string // account of the session (lists)
}

// Rejections of the storage and of the account rules.
var (
	ErrLoginTaken   = tr.Errorf("This username is already taken.")
	ErrLoginInvalid = tr.Errorf("The username must be 3 to 32 characters long: letters, digits, dot, hyphen or underscore.")
	ErrDisplayName  = tr.Errorf("The display name must be at most 64 characters long, without control characters.")
	ErrRoleInvalid  = tr.Errorf("Unknown role.")
	ErrLastOwner    = tr.Errorf("This is the last active owner: it can be neither disabled nor demoted.")
	ErrSelf         = tr.Errorf("You cannot disable your own account.")
	ErrNoAccount    = tr.Errorf("Unknown account.")
	ErrNoSession    = tr.Errorf("Unknown session.")
	ErrForbidden    = tr.Errorf("Insufficient permission.")
)

var loginRe = regexp.MustCompile(`^[A-Za-z0-9._-]{3,32}$`)

// NormalizeLogin returns the typed login without surrounding whitespace, and its uniqueness
// key (in lower case); false if it does not follow the rule (3 to 32 characters
// [A-Za-z0-9._-]).
func NormalizeLogin(input string) (login, key string, ok bool) {
	login = strings.TrimSpace(input)
	if !loginRe.MatchString(login) {
		return "", "", false
	}
	return login, strings.ToLower(login), true
}

// NormalizeDisplayName returns the display name, 64 characters at most, no control character.
func NormalizeDisplayName(input string) (string, bool) {
	name := strings.TrimSpace(input)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 {
		return "", false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 {
			return "", false
		}
	}
	return name, true
}

const accountColumns = "id, login, login_key, display_name, role, password_hash, must_change_password, disabled," +
	" failed_attempts, locked_until, created_at, created_by, updated_at, password_changed_at, last_login_at, last_login_ip," +
	" totp_secret, totp_last_step"

func readAccounts(res db.Result) (out []*Account, err error) {
	defer db.Recover(&err)
	for _, row := range res.Rows() {
		out = append(out, &Account{
			ID:                row.Int64("id"),
			Login:             row.String("login"),
			LoginKey:          row.String("login_key"),
			DisplayName:       row.String("display_name"),
			Role:              Role(row.String("role")),
			PasswordHash:      row.String("password_hash"),
			MustChange:        row.Int64("must_change_password") != 0,
			Disabled:          row.Int64("disabled") != 0,
			FailedAttempts:    row.Int64("failed_attempts"),
			LockedUntil:       row.Int64("locked_until"),
			CreatedAt:         row.Int64("created_at"),
			CreatedBy:         row.Int64("created_by"),
			UpdatedAt:         row.Int64("updated_at"),
			PasswordChangedAt: row.Int64("password_changed_at"),
			LastLoginAt:       row.Int64("last_login_at"),
			LastLoginIP:       row.String("last_login_ip"),
			totpSecret:        row.String("totp_secret"),
			totpLastStep:      row.Int64("totp_last_step"),
		})
	}
	return out, nil
}

func oneAccount(res db.Result, err error) (*Account, error) {
	if err != nil {
		return nil, err
	}
	accs, err := readAccounts(res)
	if err != nil || len(accs) == 0 {
		return nil, err
	}
	return accs[0], nil
}

// AccountByKey returns the account of a login key (lower case), nil if it does not exist.
func AccountByKey(ctx context.Context, d db.Database, key string) (*Account, error) {
	return oneAccount(d.Exec(ctx, "SELECT "+accountColumns+" FROM admin_accounts WHERE login_key = $1;", key))
}

// AccountByID returns the account of an id, nil if it does not exist.
func AccountByID(ctx context.Context, d db.Database, id int64) (*Account, error) {
	return oneAccount(d.Exec(ctx, "SELECT "+accountColumns+" FROM admin_accounts WHERE id = $1;", id))
}

// Accounts returns all accounts, by login.
func Accounts(ctx context.Context, d db.Database) ([]*Account, error) {
	res, err := d.Exec(ctx, "SELECT "+accountColumns+" FROM admin_accounts ORDER BY login_key;")
	if err != nil {
		return nil, err
	}
	return readAccounts(res)
}

// CountAccounts returns the number of accounts, disabled ones included.
func CountAccounts(ctx context.Context, d db.Database) (n int64, err error) {
	defer db.Recover(&err)
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_accounts;")
	if err != nil || res.Empty() {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

// countActiveOwners returns the active owners.
func countActiveOwners(ctx context.Context, d db.Database) (n int64, err error) {
	defer db.Recover(&err)
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_accounts WHERE role = $1 AND disabled = 0;", string(RoleOwner))
	if err != nil || res.Empty() {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

// inTx runs a write transaction (write lock taken first); a panic from a getter of
// internal/db becomes the returned error.
func inTx(ctx context.Context, d db.Database, fn func(tx *db.Tx) error) (err error) {
	defer db.Recover(&err)
	return db.RunInTx(ctx, d, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, takeWriteLock); err != nil {
			return err
		}
		return fn(tx)
	})
}

// insertAccount adds an account (password already hashed) in the transaction;
// ErrLoginTaken if the key exists. Returns the id.
func insertAccount(ctx context.Context, tx *db.Tx, a *Account, now int64) (int64, error) {
	taken, err := tx.Exec(ctx, "SELECT id FROM admin_accounts WHERE login_key = $1;", a.LoginKey)
	if err != nil {
		return 0, err
	}
	if !taken.Empty() {
		return 0, ErrLoginTaken
	}
	must := int64(0)
	if a.MustChange {
		must = 1
	}
	res, err := tx.Exec(ctx,
		"INSERT INTO admin_accounts(login, login_key, display_name, role, password_hash, must_change_password,"+
			" disabled, failed_attempts, locked_until, totp_secret, created_at, created_by, updated_at,"+
			" password_changed_at, last_login_at, last_login_ip)"+
			" VALUES($1,$2,$3,$4,$5,$6,0,0,0,'',$7,$8,$7,$7,0,'');",
		a.Login, a.LoginKey, a.DisplayName, string(a.Role), a.PasswordHash, must, now, a.CreatedBy)
	if err != nil {
		return 0, err
	}
	return res.InsertID(), nil
}

// setPassword replaces the digest; mustChange forces the change at the next login. Lifts
// the lock.
func setPassword(ctx context.Context, d db.Database, id int64, hash string, mustChange bool, now int64) error {
	must := int64(0)
	if mustChange {
		must = 1
	}
	_, err := d.Exec(ctx,
		"UPDATE admin_accounts SET password_hash = $1, must_change_password = $2, failed_attempts = 0,"+
			" locked_until = 0, password_changed_at = $3, updated_at = $3 WHERE id = $4;",
		hash, must, now, id)
	return err
}

// recordFailure records one more wrong password; the account locks for lockSeconds at the
// maxFailures-th (then at each following failure). The SET expressions read the old
// values.
func recordFailure(ctx context.Context, d db.Database, id int64, now int64) error {
	_, err := d.Exec(ctx,
		"UPDATE admin_accounts SET failed_attempts = failed_attempts + 1,"+
			" locked_until = CASE WHEN failed_attempts + 1 >= $1 THEN $2 ELSE locked_until END WHERE id = $3;",
		int64(MaxFailures), now+int64(LockDuration.Seconds()), id)
	return err
}

// loginSucceeded resets the failures and records the last login.
func loginSucceeded(ctx context.Context, d db.Database, id int64, ip string, now int64) error {
	_, err := d.Exec(ctx,
		"UPDATE admin_accounts SET failed_attempts = 0, locked_until = 0, last_login_at = $1, last_login_ip = $2"+
			" WHERE id = $3;", now, ip, id)
	return err
}

// --- sessions -------------------------------------------------------------

const sessionColumns = "s.id, s.account_id, s.csrf_token, s.created_at, s.last_seen_at, s.expires_at, s.reauth_at," +
	" s.ip, s.user_agent, a.login"

func readSessions(res db.Result) (out []*Session, err error) {
	defer db.Recover(&err)
	for _, row := range res.Rows() {
		out = append(out, &Session{
			ID:         row.Int64("id"),
			AccountID:  row.Int64("account_id"),
			CSRFToken:  row.String("csrf_token"),
			CreatedAt:  row.Int64("created_at"),
			LastSeenAt: row.Int64("last_seen_at"),
			ExpiresAt:  row.Int64("expires_at"),
			ReauthAt:   row.Int64("reauth_at"),
			IP:         row.String("ip"),
			UserAgent:  row.String("user_agent"),
			Login:      row.String("login"),
		})
	}
	return out, nil
}

// sessionByHash returns the session of an id digest, nil otherwise.
func sessionByHash(ctx context.Context, d db.Database, hash string) (*Session, error) {
	res, err := d.Exec(ctx, "SELECT "+sessionColumns+" FROM admin_sessions s JOIN admin_accounts a ON a.id = s.account_id"+
		" WHERE s.token_hash = $1;", hash)
	if err != nil {
		return nil, err
	}
	ss, err := readSessions(res)
	if err != nil || len(ss) == 0 {
		return nil, err
	}
	return ss[0], nil
}

// SessionByID returns a session, nil if it does not exist.
func SessionByID(ctx context.Context, d db.Database, id int64) (*Session, error) {
	res, err := d.Exec(ctx, "SELECT "+sessionColumns+" FROM admin_sessions s JOIN admin_accounts a ON a.id = s.account_id"+
		" WHERE s.id = $1;", id)
	if err != nil {
		return nil, err
	}
	ss, err := readSessions(res)
	if err != nil || len(ss) == 0 {
		return nil, err
	}
	return ss[0], nil
}

// SessionsOf returns the sessions of an account, most recent first.
func SessionsOf(ctx context.Context, d db.Database, accountID int64) ([]*Session, error) {
	res, err := d.Exec(ctx, "SELECT "+sessionColumns+" FROM admin_sessions s JOIN admin_accounts a ON a.id = s.account_id"+
		" WHERE s.account_id = $1 ORDER BY s.last_seen_at DESC, s.id DESC;", accountID)
	if err != nil {
		return nil, err
	}
	return readSessions(res)
}

// AllSessions returns all sessions, most recent first.
func AllSessions(ctx context.Context, d db.Database) ([]*Session, error) {
	res, err := d.Exec(ctx, "SELECT "+sessionColumns+" FROM admin_sessions s JOIN admin_accounts a ON a.id = s.account_id"+
		" ORDER BY s.last_seen_at DESC, s.id DESC;")
	if err != nil {
		return nil, err
	}
	return readSessions(res)
}

// CountLiveSessions returns the sessions still valid at now.
func CountLiveSessions(ctx context.Context, d db.Database, now int64) (n int64, err error) {
	defer db.Recover(&err)
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_sessions WHERE expires_at > $1 AND last_seen_at > $2;",
		now, now-int64(IdleTimeout.Seconds()))
	if err != nil || res.Empty() {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

func insertSession(ctx context.Context, d db.Database, hash string, s *Session) (int64, error) {
	res, err := d.Exec(ctx,
		"INSERT INTO admin_sessions(token_hash, account_id, csrf_token, created_at, last_seen_at, expires_at,"+
			" reauth_at, ip, user_agent) VALUES($1,$2,$3,$4,$4,$5,$6,$7,$8);",
		hash, s.AccountID, s.CSRFToken, s.CreatedAt, s.ExpiresAt, s.ReauthAt, s.IP, s.UserAgent)
	if err != nil {
		return 0, err
	}
	return res.InsertID(), nil
}

func touchSession(ctx context.Context, d db.Database, id, now int64) error {
	_, err := d.Exec(ctx, "UPDATE admin_sessions SET last_seen_at = $1 WHERE id = $2;", now, id)
	return err
}

// rotateSession gives the session a new id, re-authentication recorded.
func rotateSession(ctx context.Context, d db.Database, id int64, hash string, now int64) error {
	_, err := d.Exec(ctx, "UPDATE admin_sessions SET token_hash = $1, reauth_at = $2, last_seen_at = $2 WHERE id = $3;",
		hash, now, id)
	return err
}

func deleteSession(ctx context.Context, d db.Database, id int64) error {
	_, err := d.Exec(ctx, "DELETE FROM admin_sessions WHERE id = $1;", id)
	return err
}

func deleteSessionsOf(ctx context.Context, d db.Database, accountID int64) (int64, error) {
	res, err := d.Exec(ctx, "DELETE FROM admin_sessions WHERE account_id = $1;", accountID)
	if err != nil {
		return 0, err
	}
	return res.AffectedRows(), nil
}

func deleteOtherSessions(ctx context.Context, d db.Database, accountID, keep int64) (int64, error) {
	res, err := d.Exec(ctx, "DELETE FROM admin_sessions WHERE account_id = $1 AND id != $2;", accountID, keep)
	if err != nil {
		return 0, err
	}
	return res.AffectedRows(), nil
}

// purgeSessions deletes expired sessions (absolute limit or inactivity).
func purgeSessions(ctx context.Context, d db.Database, now int64) error {
	_, err := d.Exec(ctx, "DELETE FROM admin_sessions WHERE expires_at <= $1 OR last_seen_at <= $2;",
		now, now-int64(IdleTimeout.Seconds()))
	return err
}
