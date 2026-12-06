package adminauth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() { audit.SetLogger(quiet) }

// testDB returns a fresh database, migrated (C++ then extensions).
func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	return d
}

// clock is an adjustable clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// newService returns a service on a fresh database, light PBKDF2, adjustable clock, delays
// recorded without waiting.
func newService(t *testing.T) (*Service, *clock, *[]time.Duration) {
	t.Helper()
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	var slept []time.Duration
	s := New(Options{DB: testDB(t), Iterations: func() uint32 { return 1000 }, Now: c.now, Log: quiet,
		Sleep: func(_ context.Context, d time.Duration) { slept = append(slept, d) }})
	return s, c, &slept
}

func mustExec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

// bootstrap creates the initial admin account, password chosen, changed (no forced change
// any more).
func bootstrap(t *testing.T, s *Service) (*Account, string) {
	t.Helper()
	const pw = "correct horse battery staple"
	created, gen, err := s.EnsureDefaultAdmin(ctx, pw)
	if err != nil || !created || gen != "" {
		t.Fatalf("EnsureDefaultAdmin: %v %v %q", created, err, gen)
	}
	acc, err := AccountByKey(ctx, s.DB(), "admin")
	if err != nil || acc == nil {
		t.Fatal(err)
	}
	return acc, pw
}

func TestRoles(t *testing.T) {
	for _, c := range []struct {
		r    Role
		p    Permission
		want bool
	}{
		{RoleOwner, PermAccounts, true}, {RoleEditor, PermAccounts, false}, {RoleViewer, PermAccounts, false},
		{RoleEditor, PermAudit, true}, {RoleViewer, PermAudit, false},
		{RoleEditor, PermPlayersDelete, false}, {RoleOwner, PermPlayersDelete, true},
		{RoleEditor, PermPlayersExport, true}, {RoleViewer, PermPlayersExport, false},
		{RoleViewer, PermView, true}, {RoleViewer, PermConfig, true},
		{RoleEditor, PermRestart, false}, {RoleOwner, PermRestart, true},
		{RoleEditor, PermContentWrite, true}, {RoleViewer, PermContentWrite, false},
		{Role("pirate"), PermView, false},
	} {
		if got := c.r.Can(c.p); got != c.want {
			t.Errorf("%s.Can(%s) = %v, want %v", c.r, c.p, got, c.want)
		}
	}
	disabled := &Account{Role: RoleOwner, Disabled: true}
	if disabled.Can(PermView) {
		t.Error("a disabled account has no rights")
	}
}

func TestPasswordPolicy(t *testing.T) {
	for _, c := range []struct {
		pw, login string
		want      error
	}{
		{"short", "x", ErrPasswordTooShort},
		{"elevenchars", "x", ErrPasswordTooShort},
		{"correct horse battery staple", "x", nil},
		{"Administrator", "x", ErrPasswordCommon},
		{"123456789012", "x", ErrPasswordCommon},
		{"QWERTY123456", "x", ErrPasswordCommon}, // case-insensitive
		{"my.login.name", "My.Login.Name", ErrPasswordIsLogin},
		{strings.Repeat("é", 12), "x", nil}, // 12 Unicode characters (24 bytes)
		{strings.Repeat("a", 129), "x", ErrPasswordTooLong},
		{"bad\x00password!!", "x", ErrPasswordInvalid},
		{string([]byte{0xff, 0xfe}) + "abcdefghijkl", "x", ErrPasswordInvalid},
	} {
		if err := CheckPassword(c.pw, c.login); !errors.Is(err, c.want) {
			t.Errorf("CheckPassword(%q) = %v, want %v", c.pw, err, c.want)
		}
	}
	// NFC: composed and decomposed "é" are the same password.
	composed, decomposed := "café-crème-du-matin", "café-crème-du-matin"
	if NormalizePassword(composed) != NormalizePassword(decomposed) {
		t.Fatal("normalisation NFC")
	}
	if len(NewTempPassword()) != TempPasswordLen || CheckPassword(NewTempPassword(), "admin") != nil {
		t.Error("generated password outside the policy")
	}
}

func TestLogins(t *testing.T) {
	for in, ok := range map[string]bool{"admin": true, "Sam.145": true, "a-b_c": true, "ab": false,
		strings.Repeat("a", 33): false, "é-moi": false, "x y z": false, "  padded  ": true} {
		if _, _, got := NormalizeLogin(in); got != ok {
			t.Errorf("NormalizeLogin(%q) = %v", in, got)
		}
	}
	if _, ok := NormalizeDisplayName("Jean\x07"); ok {
		t.Error("control character accepted")
	}
	if _, ok := NormalizeDisplayName(strings.Repeat("é", 65)); ok {
		t.Error("display name too long accepted")
	}
}

func TestDefaultAdmin(t *testing.T) {
	s, _, _ := newService(t)
	created, gen, err := s.EnsureDefaultAdmin(ctx, "")
	if err != nil || !created || len(gen) != TempPasswordLen {
		t.Fatalf("first start: %v %v %q", created, err, gen)
	}
	acc, _ := AccountByKey(ctx, s.DB(), "admin")
	if acc == nil || acc.Role != RoleOwner || !acc.MustChange || acc.Disabled {
		t.Fatalf("initial account: %+v", acc)
	}
	// Variable ignored on a non-empty table: nothing changes.
	created2, gen2, err := s.EnsureDefaultAdmin(ctx, "another long password!")
	if err != nil || created2 || gen2 != "" {
		t.Fatalf("second start: %v %v %q", created2, err, gen2)
	}
	if n, _ := CountAccounts(ctx, s.DB()); n != 1 {
		t.Fatalf("%d accounts", n)
	}
	// The generated password opens a session, with a forced change.
	res, err := s.Login(ctx, "admin", gen, "10.0.0.1", "test")
	if err != nil || !res.Account.MustChange {
		t.Fatalf("login: %v", err)
	}
	// The audit keeps the creation, without the password.
	recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts"})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorSystem {
		t.Fatalf("audit: %+v", recs)
	}
	for _, r := range recs {
		if strings.Contains(r.AfterJSON+r.Summary, gen) {
			t.Fatal("password in the audit log")
		}
	}
}

func TestDefaultAdminPolicy(t *testing.T) {
	s, _, _ := newService(t)
	if _, _, err := s.EnsureDefaultAdmin(ctx, "password1234"); !errors.Is(err, ErrPasswordCommon) {
		t.Fatalf("common password accepted: %v", err)
	}
	if _, _, err := s.EnsureDefaultAdmin(ctx, "admin"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("short password accepted: %v", err)
	}
}

func TestLoginAndSession(t *testing.T) {
	s, clk, _ := newService(t)
	_, pw := bootstrap(t, s)
	if _, err := s.Login(ctx, "ADMIN", "wrong password!", "10.0.0.1", ""); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := s.Login(ctx, "unknown", pw, "10.0.0.1", ""); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("unknown login: %v", err)
	}
	res, err := s.Login(ctx, " Admin ", pw, "10.0.0.1", "Mozilla/5.0")
	if err != nil {
		t.Fatal(err)
	}
	// Only the digest of the session id is in the database.
	stored := mustExec(t, s.DB(), "SELECT token_hash FROM admin_sessions;").At(0).String("token_hash")
	if stored == res.Token || strings.Contains(stored, res.Token) {
		t.Fatal("session id stored in clear in the database")
	}
	sess, acc, err := s.Session(ctx, res.Token)
	if err != nil || sess == nil || acc.Login != "admin" || acc.FailedAttempts != 0 {
		t.Fatalf("session: %v %+v", err, acc)
	}
	if !sess.CheckCSRF(sess.CSRFToken) || sess.CheckCSRF("") || sess.CheckCSRF(sess.CSRFToken+"x") {
		t.Error("CSRF token")
	}
	if !sess.Fresh(clk.now()) {
		t.Error("a login opens sensitive mode")
	}
	// Inactivity: 30 minutes.
	clk.add(29 * time.Minute)
	if sess, _, _ := s.Session(ctx, res.Token); sess == nil {
		t.Fatal("session closed too early")
	}
	if sess.Fresh(clk.now()) {
		t.Error("sensitive mode beyond 10 minutes")
	}
	clk.add(29 * time.Minute) // last activity recorded at 29 min: still alive
	if sess, _, _ := s.Session(ctx, res.Token); sess == nil {
		t.Fatal("last activity not recorded")
	}
	clk.add(31 * time.Minute)
	if sess, _, _ := s.Session(ctx, res.Token); sess != nil {
		t.Fatal("session alive after 31 minutes of inactivity")
	}
	// Absolute limit: 12 hours, even when active.
	res, _ = s.Login(ctx, "admin", pw, "10.0.0.1", "")
	for i := 0; i < 25; i++ {
		clk.add(29 * time.Minute)
		if sess, _, _ := s.Session(ctx, res.Token); sess == nil {
			if i*29 < 11*60 {
				t.Fatalf("session closed at %d min", (i+1)*29)
			}
			return
		}
	}
	t.Fatal("session alive beyond 12 hours")
}

func TestLockoutAndDelay(t *testing.T) {
	s, clk, slept := newService(t)
	_, pw := bootstrap(t, s)
	for i := 0; i < MaxFailures; i++ {
		ip := "10.0.1." + string(rune('a'+i)) // one address per attempt: only the account counts
		if _, err := s.Login(ctx, "admin", "nope nope nope", ip, ""); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Growing delay from the 4th attempt: 1, 2, 4, 8, 16, 30, 30 s.
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	if len(*slept) != len(want) {
		t.Fatalf("delays %v, want %v", *slept, want)
	}
	for i := range want {
		if (*slept)[i] != want[i] {
			t.Fatalf("delays %v, want %v", *slept, want)
		}
	}
	acc, _ := AccountByKey(ctx, s.DB(), "admin")
	if !acc.Locked(clk.now().Unix()) {
		t.Fatal("account not locked after 10 failures")
	}
	// Locked: even the right password is rejected, with the same message, from an address
	// that failed on the account (review 127, 2-03: another address gets through,
	// TestLockoutPerAddress).
	if _, err := s.Login(ctx, "admin", pw, "10.0.1.a", ""); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("locked account: %v", err)
	}
	if recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts.lock"}); len(recs) != 1 {
		t.Fatalf("lock not audited: %d", len(recs))
	}
	// Never permanent: 15 minutes.
	clk.add(LockDuration + time.Second)
	if _, err := s.Login(ctx, "admin", pw, "10.0.1.a", ""); err != nil {
		t.Fatalf("after the lock: %v", err)
	}
}

// ADMAUTH-2: the growing delay decays. A few wrong passwords from a stranger must not
// keep every later sign-in of the account at MaxDelay forever.
func TestDelayDecays(t *testing.T) {
	s, clk, slept := newService(t)
	_, pw := bootstrap(t, s)
	for i := 0; i < MaxFailures-2; i++ {
		if _, err := s.Login(ctx, "admin", "nope nope nope", "10.0.2.9", ""); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	clk.add(LockDuration)
	*slept = nil
	if _, err := s.Login(ctx, "admin", pw, "10.0.3.1", ""); err != nil {
		t.Fatalf("login after the decay: %v", err)
	}
	if len(*slept) != 0 {
		t.Fatalf("delay still applied after LockDuration: %v", *slept)
	}
	// A failure after the decay starts the count again from one.
	a := newAttempts()
	t0 := clk.now()
	for i := 0; i < 5; i++ {
		a.fail("k", t0)
	}
	a.fail("k", t0.Add(LockDuration))
	if n := a.count("k", t0.Add(LockDuration)); n != 1 {
		t.Fatalf("count after decay = %d, want 1", n)
	}
}

func TestIPRateLimit(t *testing.T) {
	s, clk, _ := newService(t)
	_, pw := bootstrap(t, s)
	for i := 0; i < 10; i++ {
		if _, err := s.Login(ctx, "unknown"+string(rune('a'+i)), "whatever whatever", "192.0.2.7", ""); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	var rate *RateLimitError
	if _, err := s.Login(ctx, "admin", pw, "192.0.2.7", ""); !errors.As(err, &rate) || rate.RetryAfter <= 0 {
		t.Fatalf("address not blocked: %v", err)
	}
	// Another address gets through.
	if _, err := s.Login(ctx, "admin", pw, "192.0.2.8", ""); err != nil {
		t.Fatalf("other address: %v", err)
	}
	clk.add(16 * time.Minute)
	if _, err := s.Login(ctx, "admin", pw, "192.0.2.7", ""); err != nil {
		t.Fatalf("after the block: %v", err)
	}
	// Bounded table.
	l := newIPLimiter()
	now := time.Now()
	for i := 0; i < ipMaxEntries+100; i++ {
		l.fail("ip"+string(rune(i)), now)
	}
	if l.size() > ipMaxEntries {
		t.Fatalf("%d addresses tracked", l.size())
	}
}

func TestChangePassword(t *testing.T) {
	s, clk, _ := newService(t)
	created, gen, _ := s.EnsureDefaultAdmin(ctx, "")
	if !created {
		t.Fatal("no initial account")
	}
	res, err := s.Login(ctx, "admin", gen, "10.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := s.Login(ctx, "admin", gen, "10.0.0.2", "")
	// Forced change: same password rejected, policy applied.
	_, err = s.ChangePassword(ctx, res.Account, res.Session, PasswordChange{New: gen, Confirm: gen}, "10.0.0.1")
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Field != "new" || !errors.Is(err, ErrSamePassword) {
		t.Fatalf("same password: %v", err)
	}
	_, err = s.ChangePassword(ctx, res.Account, res.Session, PasswordChange{New: "short", Confirm: "short"}, "10.0.0.1")
	if !errors.As(err, &fe) || !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("too short: %v", err)
	}
	_, err = s.ChangePassword(ctx, res.Account, res.Session, PasswordChange{New: "a brand new passphrase", Confirm: "a brand new passphrase!"}, "10.0.0.1")
	if !errors.As(err, &fe) || fe.Field != "confirm" {
		t.Fatalf("confirmation: %v", err)
	}
	token, err := s.ChangePassword(ctx, res.Account, res.Session, PasswordChange{New: "a brand new passphrase", Confirm: "a brand new passphrase"}, "10.0.0.1")
	if err != nil || token == "" || token == res.Token {
		t.Fatalf("change: %v", err)
	}
	// The session id is renewed; the other session is closed.
	if sess, _, _ := s.Session(ctx, res.Token); sess != nil {
		t.Error("old session id still valid")
	}
	if sess, acc, _ := s.Session(ctx, token); sess == nil || acc.MustChange {
		t.Fatal("nouvelle session")
	}
	if sess, _, _ := s.Session(ctx, other.Token); sess != nil {
		t.Error("other session still open")
	}
	// Outside sensitive mode, the current one is asked again.
	clk.add(11 * time.Minute)
	sess, acc, _ := s.Session(ctx, token)
	_, err = s.ChangePassword(ctx, acc, sess, PasswordChange{Current: "wrong wrong wrong", New: "yet another passphrase", Confirm: "yet another passphrase"}, "10.0.0.1")
	if !errors.As(err, &fe) || fe.Field != "current" {
		t.Fatalf("wrong current password: %v", err)
	}
	if _, err := s.ChangePassword(ctx, acc, sess, PasswordChange{Current: "a brand new passphrase", New: "yet another passphrase", Confirm: "yet another passphrase"}, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
}

func TestReauthenticate(t *testing.T) {
	s, clk, _ := newService(t)
	_, pw := bootstrap(t, s)
	res, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	clk.add(15 * time.Minute)
	sess, acc, _ := s.Session(ctx, res.Token)
	if sess.Fresh(clk.now()) {
		t.Fatal("sensitive mode without re-entry")
	}
	if _, err := s.Reauthenticate(ctx, acc, sess, "wrong!", "", "10.0.0.1"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	token, err := s.Reauthenticate(ctx, acc, sess, pw, "", "10.0.0.1")
	if err != nil || token == res.Token {
		t.Fatalf("re-authentication: %v", err)
	}
	if s2, _, _ := s.Session(ctx, token); s2 == nil || !s2.Fresh(clk.now()) {
		t.Fatal("no sensitive mode after re-authentication")
	}
	if s2, _, _ := s.Session(ctx, res.Token); s2 != nil {
		t.Fatal("session id not renewed")
	}
}

func TestOnlyOwnerCreatesAccounts(t *testing.T) {
	s, _, _ := newService(t)
	owner, _ := bootstrap(t, s)
	editor, temp, err := s.CreateAccount(ctx, owner, NewAccount{Login: "Gestion", DisplayName: "Manager", Role: RoleEditor}, "10.0.0.1")
	if err != nil || len(temp) != TempPasswordLen || !editor.MustChange || editor.LoginKey != "gestion" {
		t.Fatalf("creation: %v %+v", err, editor)
	}
	// The editor does not create accounts.
	if _, _, err := s.CreateAccount(ctx, editor, NewAccount{Login: "intrus", Role: RoleOwner}, "10.0.0.2"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("creation by an editor: %v", err)
	}
	// Login taken (case-insensitive), invalid login, unknown role.
	var fe *FieldError
	if _, _, err := s.CreateAccount(ctx, owner, NewAccount{Login: "GESTION", Role: RoleViewer}, ""); !errors.As(err, &fe) || !errors.Is(err, ErrLoginTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, _, err := s.CreateAccount(ctx, owner, NewAccount{Login: "a b", Role: RoleViewer}, ""); !errors.Is(err, ErrLoginInvalid) {
		t.Fatalf("invalid login: %v", err)
	}
	if _, _, err := s.CreateAccount(ctx, owner, NewAccount{Login: "ok.login", Role: "god"}, ""); !errors.Is(err, ErrRoleInvalid) {
		t.Fatalf("unknown role: %v", err)
	}
	// Rejections are audited, without a password.
	recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts.create", Result: audit.ResultRefused})
	if len(recs) != 4 {
		t.Fatalf("%d refusals audited", len(recs))
	}
	all, _ := audit.List(ctx, s.DB(), audit.Filter{Limit: 1000})
	for _, r := range all {
		if strings.Contains(r.BeforeJSON+r.AfterJSON+r.Summary+r.Error, temp) {
			t.Fatal("temporary password in the audit log")
		}
	}
	// The new account logs in with its temporary password.
	if res, err := s.Login(ctx, "gestion", temp, "10.0.0.3", ""); err != nil || !res.Account.MustChange {
		t.Fatalf("login of the new account: %v", err)
	}
}

func TestLastOwnerProtected(t *testing.T) {
	s, _, _ := newService(t)
	owner, _ := bootstrap(t, s)
	if err := s.SetRole(ctx, owner, owner.ID, RoleEditor, ""); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("demotion of the last owner: %v", err)
	}
	if err := s.SetDisabled(ctx, owner, owner.ID, true, ""); !errors.Is(err, ErrSelf) {
		t.Fatalf("disabling oneself: %v", err)
	}
	second, _, err := s.CreateAccount(ctx, owner, NewAccount{Login: "second", Role: RoleOwner}, "")
	if err != nil {
		t.Fatal(err)
	}
	// Two owners: one can disable the other…
	if err := s.SetDisabled(ctx, owner, second.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	// … who is then no longer counted: the first becomes the last again.
	if err := s.SetRole(ctx, owner, owner.ID, RoleViewer, ""); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last active owner: %v", err)
	}
	if err := s.SetDisabled(ctx, owner, second.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRole(ctx, owner, owner.ID, RoleViewer, ""); err != nil {
		t.Fatalf("demotion with another active owner: %v", err)
	}
	if recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts.role.update"}); len(recs) < 3 {
		t.Fatalf("roles audited: %d", len(recs))
	}
}

func TestDisableClosesSessions(t *testing.T) {
	s, _, _ := newService(t)
	owner, _ := bootstrap(t, s)
	viewer, temp, _ := s.CreateAccount(ctx, owner, NewAccount{Login: "reader", Role: RoleViewer}, "")
	res, err := s.Login(ctx, "reader", temp, "10.0.0.9", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDisabled(ctx, owner, viewer.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if sess, _, _ := s.Session(ctx, res.Token); sess != nil {
		t.Fatal("session of a disabled account")
	}
	if _, err := s.Login(ctx, "reader", temp, "10.0.0.9", ""); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("login of a disabled account: %v", err)
	}
	// Reset by an owner: new temporary password, sessions closed.
	if _, err := s.ResetPassword(ctx, owner, owner.ID, ""); !errors.Is(err, ErrSelfReset) {
		t.Fatalf("resetting oneself: %v", err)
	}
	_ = s.SetDisabled(ctx, owner, viewer.ID, false, "")
	temp2, err := s.ResetPassword(ctx, owner, viewer.ID, "")
	if err != nil || temp2 == temp {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, "reader", temp, "10.0.0.9", ""); err == nil {
		t.Fatal("old password accepted")
	}
	if res, err := s.Login(ctx, "reader", temp2, "10.0.0.9", ""); err != nil || !res.Account.MustChange {
		t.Fatalf("new password: %v", err)
	}
}

func TestRevokeSessions(t *testing.T) {
	s, _, _ := newService(t)
	owner, pw := bootstrap(t, s)
	viewer, temp, _ := s.CreateAccount(ctx, owner, NewAccount{Login: "reader", Role: RoleViewer}, "")
	vres, _ := s.Login(ctx, "reader", temp, "10.0.0.9", "")
	ores, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	// A viewer does not close another account's session.
	if err := s.RevokeSession(ctx, viewer, ores.Session.ID, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("closing by a viewer: %v", err)
	}
	if _, err := s.RevokeAllSessions(ctx, viewer, owner.ID, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("closing all of someone else's sessions: %v", err)
	}
	// An owner does.
	if err := s.RevokeSession(ctx, owner, vres.Session.ID, ""); err != nil {
		t.Fatal(err)
	}
	if sess, _, _ := s.Session(ctx, vres.Token); sess != nil {
		t.Fatal("session not closed")
	}
	if n, err := s.RevokeAllSessions(ctx, owner, owner.ID, ""); err != nil || n != 1 {
		t.Fatalf("log out everywhere: %d %v", n, err)
	}
}

func TestEmergencyReset(t *testing.T) {
	s, clk, _ := newService(t)
	owner, pw := bootstrap(t, s)
	second, _, _ := s.CreateAccount(ctx, owner, NewAccount{Login: "second", Role: RoleOwner}, "")
	_ = s.SetDisabled(ctx, owner, second.ID, true, "")
	// Locked, disabled: the command lifts everything.
	for i := 0; i < MaxFailures; i++ {
		_, _ = s.Login(ctx, "admin", "wrong wrong wrong", "10.9.9."+string(rune('a'+i)), "")
	}
	// The lock rejects the addresses that failed on the account (review 127, 2-03).
	res, _ := s.Login(ctx, "admin", pw, "10.9.9.a", "")
	if res != nil {
		t.Fatal("account not locked")
	}
	if _, err := s.EmergencyReset(ctx, "nobody"); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("unknown account: %v", err)
	}
	n, _ := CountAccounts(ctx, s.DB())
	temp, err := s.EmergencyReset(ctx, "ADMIN")
	if err != nil || len(temp) != TempPasswordLen {
		t.Fatal(err)
	}
	if n2, _ := CountAccounts(ctx, s.DB()); n2 != n {
		t.Fatal("the command created an account")
	}
	clk.add(time.Second)
	res, err = s.Login(ctx, "admin", temp, "10.0.0.1", "")
	if err != nil || !res.Account.MustChange {
		t.Fatalf("after the emergency reset: %v", err)
	}
	recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts.password.recover"})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorCLI || strings.Contains(recs[0].Summary+recs[0].AfterJSON, temp) {
		t.Fatalf("audit of the emergency reset: %+v", recs)
	}
	// A disabled account is enabled again.
	if _, err := s.EmergencyReset(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if acc, _ := AccountByKey(ctx, s.DB(), "second"); acc.Disabled || !acc.MustChange {
		t.Fatalf("second: %+v", acc)
	}
}

// No secret in the logs: no password, no session id, no digest.
func TestNoSecretsInLogs(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	audit.SetLogger(l)
	defer audit.SetLogger(quiet)
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	s := New(Options{DB: testDB(t), Iterations: func() uint32 { return 1000 }, Now: c.now, Log: l,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, _ := s.EnsureDefaultAdmin(ctx, "")
	res, err := s.Login(ctx, "admin", gen, "10.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.Login(ctx, "admin", "typo in the password", "10.0.0.1", "")
	token, err := s.ChangePassword(ctx, res.Account, res.Session, PasswordChange{New: "the final passphrase", Confirm: "the final passphrase"}, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	acc, _ := AccountByKey(ctx, s.DB(), "admin")
	out := buf.String()
	for _, secret := range []string{gen, "typo in the password", "the final passphrase", res.Token, token,
		res.Session.CSRFToken, acc.PasswordHash, tokenHash(token)} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q in the log:\n%s", secret, out)
		}
	}
	all, _ := audit.List(ctx, s.DB(), audit.Filter{Limit: 1000})
	for _, r := range all {
		row := r.ActorName + r.Summary + r.BeforeJSON + r.AfterJSON + r.Error + r.TargetID
		for _, secret := range []string{gen, "typo in the password", "the final passphrase", res.Token, token, acc.PasswordHash} {
			if strings.Contains(row, secret) {
				t.Fatalf("secret in the audit log: %+v", r)
			}
		}
	}
}

func TestKdfQueueBounded(t *testing.T) {
	q := newKdfQueue()
	release := make(chan struct{})
	started := make(chan struct{})
	var wg sync.WaitGroup
	// One computation running and four waiting fill the queue.
	wg.Add(1)
	go func() {
		defer wg.Done()
		q.run(func() { close(started); <-release })
	}()
	<-started
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); q.run(func() {}) }()
	}
	deadline := time.Now().Add(2 * time.Second)
	for q.pending.Load() < 5 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if q.run(func() {}) {
		t.Fatal("sixth derivation accepted")
	}
	close(release)
	wg.Wait()
	if !q.run(func() {}) {
		t.Fatal("queue drained but still refused")
	}
}
