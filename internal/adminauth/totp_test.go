package adminauth

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
)

// Test vectors of RFC 6238 (appendix B, SHA-1): the last six digits of the eight-digit codes
// of the table, for the secret "12345678901234567890".
func TestTOTPVectors(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471",
		1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := TOTPCode(secret, time.Unix(unix, 0)); got != want {
			t.Errorf("T=%d: %s, want %s", unix, got, want)
		}
	}
	now := time.Unix(1111111109, 0)
	// Tolerance of one step on each side, no more.
	for delta, ok := range map[time.Duration]bool{-60 * time.Second: false, -30 * time.Second: true, 0: true,
		30 * time.Second: true, 60 * time.Second: false} {
		code := TOTPCode(secret, now.Add(delta))
		if _, got := matchTOTP(secret, code, now, 0); got != ok {
			t.Errorf("skew %v: accepted %v, want %v", delta, got, ok)
		}
	}
	// A code only passes once: the step must exceed the last accepted one.
	step, _ := matchTOTP(secret, TOTPCode(secret, now), now, 0)
	if _, ok := matchTOTP(secret, TOTPCode(secret, now), now, step); ok {
		t.Error("replayed code accepted")
	}
	if _, ok := matchTOTP(secret, "12 34-56", now, 0); ok {
		t.Error("wrong code accepted")
	}
	if u := TOTPURI("Brave Frontier admin", "alice", secret); !strings.HasPrefix(u, "otpauth://totp/Brave%20Frontier%20admin:alice?") ||
		!strings.Contains(u, "secret="+secret) || !strings.Contains(u, "period=30") || !strings.Contains(u, "digits=6") {
		t.Errorf("otpauth address: %s", u)
	}
}

// enroll enables two-factor authentication for the account; returns the secret and the
// recovery codes.
func enroll(t *testing.T, s *Service, clk *clock, acc *Account) (string, []string) {
	t.Helper()
	secret, err := s.BeginTOTP(ctx, acc, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmTOTP(ctx, acc, "000000", "10.0.0.1"); !errors.Is(err, ErrBadCode) && TOTPCode(secret, clk.now()) != "000000" {
		t.Fatalf("wrong confirmation code: %v", err)
	}
	codes, err := s.ConfirmTOTP(ctx, acc, TOTPCode(secret, clk.now()), "10.0.0.1")
	if err != nil || len(codes) != RecoveryCodeCount || !acc.HasTOTP() {
		t.Fatalf("activation: %v (%d codes)", err, len(codes))
	}
	clk.add(31 * time.Second) // the step of the confirmation is consumed
	return secret, codes
}

func TestTwoFactorLogin(t *testing.T) {
	var logs bytes.Buffer
	audit.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	defer audit.SetLogger(quiet)
	s, clk, _ := newService(t)
	acc, pw := bootstrap(t, s)
	secret, codes := enroll(t, s, clk, acc)

	// First step: the password only gives a ticket, no session.
	res, err := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	if err != nil || res.Session != nil || res.Token != "" || res.Ticket == "" {
		t.Fatalf("first step: %v %+v", err, res)
	}
	if n := len(mustExec(t, s.DB(), "SELECT id FROM admin_sessions;").Rows()); n != 0 {
		t.Fatalf("%d session(s) before the code", n)
	}
	// Wrong password: same message as an account without two-factor authentication.
	if _, err := s.Login(ctx, "admin", "nope nope nope", "10.0.0.9", ""); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	// Second step: wrong code rejected and counted; unknown ticket rejected.
	if _, err := s.LoginCode(ctx, res.Ticket, "000000", "10.0.0.1", ""); !errors.Is(err, ErrBadCode) && TOTPCode(secret, clk.now()) != "000000" {
		t.Fatalf("wrong code: %v", err)
	}
	if got, _ := AccountByKey(ctx, s.DB(), "admin"); got.FailedAttempts != 2 {
		t.Fatalf("failures counted: %d, want 2 (password, code)", got.FailedAttempts)
	}
	if _, err := s.LoginCode(ctx, "unknown", TOTPCode(secret, clk.now()), "10.0.0.1", ""); !errors.Is(err, ErrTicket) {
		t.Fatalf("unknown ticket: %v", err)
	}
	code := TOTPCode(secret, clk.now())
	ok, err := s.LoginCode(ctx, res.Ticket, code, "10.0.0.1", "ua")
	if err != nil || ok.Session == nil || ok.Token == "" {
		t.Fatalf("second step: %v", err)
	}
	if sess, _, _ := s.Session(ctx, ok.Token); sess == nil || !sess.Fresh(clk.now()) {
		t.Fatal("session missing or without sensitive mode after the code")
	}
	if got, _ := AccountByKey(ctx, s.DB(), "admin"); got.FailedAttempts != 0 {
		t.Fatalf("failures not reset: %d", got.FailedAttempts)
	}
	// The ticket only works once, and so does the code (same step, fresh ticket).
	if _, err := s.LoginCode(ctx, res.Ticket, code, "10.0.0.1", ""); !errors.Is(err, ErrTicket) {
		t.Fatalf("replayed ticket: %v", err)
	}
	res2, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	if _, err := s.LoginCode(ctx, res2.Ticket, code, "10.0.0.1", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("replayed code: %v", err)
	}
	// The code of the next step passes.
	clk.add(30 * time.Second)
	if _, err := s.LoginCode(ctx, res2.Ticket, TOTPCode(secret, clk.now()), "10.0.0.1", ""); err != nil {
		t.Fatalf("next step: %v", err)
	}
	// Recovery code: once, then rejected.
	res3, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	if _, err := s.LoginCode(ctx, res3.Ticket, strings.ToUpper(codes[0]), "10.0.0.1", ""); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	res4, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	if _, err := s.LoginCode(ctx, res4.Ticket, codes[0], "10.0.0.1", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("replayed recovery code: %v", err)
	}
	if left, _ := RecoveryCodesLeft(ctx, s.DB(), acc.ID); left != RecoveryCodeCount-1 {
		t.Fatalf("codes left: %d", left)
	}
	// Audit of each step, without secret or code.
	for _, action := range []string{"auth.two_factor.setup", "auth.two_factor.enable", "auth.two_factor.recovery_code.use"} {
		if recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: action}); len(recs) == 0 {
			t.Errorf("%s not audited", action)
		}
	}
	all, _ := audit.List(ctx, s.DB(), audit.Filter{Limit: 500})
	dump := logs.String()
	for _, r := range all {
		dump += r.Summary + r.Error + r.BeforeJSON + r.AfterJSON + r.TargetID + "\n"
	}
	for _, secretText := range append([]string{secret, GroupSecret(secret), code}, codes...) {
		if strings.Contains(dump, secretText) {
			t.Errorf("secret in the audit log or the log: %q", secretText)
		}
	}
	// In the database: digests of the recovery codes only.
	for _, row := range mustExec(t, s.DB(), "SELECT code_hash FROM admin_totp_recovery;").Rows() {
		for _, c := range codes {
			if strings.Contains(row.String("code_hash"), cleanCode(c)) {
				t.Error("recovery code stored in clear in the database")
			}
		}
	}
}

// Code failures count towards the account lock: ten wrong codes lock it, and the right code
// is then rejected with the same message.
func TestTwoFactorFailuresLock(t *testing.T) {
	s, clk, _ := newService(t)
	acc, pw := bootstrap(t, s)
	secret, _ := enroll(t, s, clk, acc)
	wrong := "000000"
	if TOTPCode(secret, clk.now()) == wrong {
		wrong = "111111"
	}
	var ticket string
	for i := 0; i < MaxFailures; i++ {
		ip := "10.0.3." + string(rune('a'+i))
		if i%ticketMaxFailures == 0 { // a ticket drops after five attempts
			res, err := s.Login(ctx, "admin", pw, ip, "")
			if err != nil || res.Ticket == "" {
				t.Fatalf("ticket %d: %v", i, err)
			}
			ticket = res.Ticket
		}
		if _, err := s.LoginCode(ctx, ticket, wrong, ip, ""); !errors.Is(err, ErrBadCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := s.LoginCode(ctx, ticket, wrong, "10.0.4.1", ""); !errors.Is(err, ErrTicket) {
		t.Fatalf("spent ticket: %v", err)
	}
	got, _ := AccountByKey(ctx, s.DB(), "admin")
	if !got.Locked(clk.now().Unix()) {
		t.Fatalf("account not locked after %d wrong codes", MaxFailures)
	}
	if _, err := s.Login(ctx, "admin", pw, "10.0.4.2", ""); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("locked account: %v", err)
	}
	if recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts.lock"}); len(recs) == 0 {
		t.Fatal("lock not audited")
	}
}

func TestReauthAndDisableTOTP(t *testing.T) {
	s, clk, _ := newService(t)
	acc, pw := bootstrap(t, s)
	secret, codes := enroll(t, s, clk, acc)
	res, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	ok, err := s.LoginCode(ctx, res.Ticket, TOTPCode(secret, clk.now()), "10.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	clk.add(15 * time.Minute)
	sess, acc, _ := s.Session(ctx, ok.Token)
	// Sensitive mode: the password alone is not enough; same message for a wrong password
	// and for a wrong code.
	if _, err := s.Reauthenticate(ctx, acc, sess, pw, "", "10.0.0.1"); !errors.Is(err, ErrWrongPasswordOrCode) {
		t.Fatalf("without code: %v", err)
	}
	if _, err := s.Reauthenticate(ctx, acc, sess, "wrong!", TOTPCode(secret, clk.now()), "10.0.0.1"); !errors.Is(err, ErrWrongPasswordOrCode) {
		t.Fatalf("wrong password: %v", err)
	}
	token, err := s.Reauthenticate(ctx, acc, sess, pw, TOTPCode(secret, clk.now()), "10.0.0.1")
	if err != nil {
		t.Fatalf("re-authentication: %v", err)
	}
	sess, _, _ = s.Session(ctx, token)
	if !sess.Fresh(clk.now()) {
		t.Fatal("no sensitive mode")
	}
	// A recovery code also opens sensitive mode.
	clk.add(15 * time.Minute)
	sess, acc, _ = s.Session(ctx, token)
	if _, err := s.Reauthenticate(ctx, acc, sess, pw, codes[1], "10.0.0.1"); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	// Regenerated codes: the old ones are no longer valid.
	fresh, err := s.RegenerateRecoveryCodes(ctx, acc, "10.0.0.1")
	if err != nil || len(fresh) != RecoveryCodeCount || fresh[0] == codes[2] {
		t.Fatalf("regeneration: %v", err)
	}
	if n := len(mustExec(t, s.DB(), "SELECT id FROM admin_totp_recovery WHERE account_id = $1;", acc.ID).Rows()); n != RecoveryCodeCount {
		t.Fatalf("%d codes en base", n)
	}
	// An editor does not remove another account's two-factor authentication; an owner does.
	editor, _, err := s.CreateAccount(ctx, acc, NewAccount{Login: "edith", Role: RoleEditor}, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTOTP(ctx, editor, acc.ID, "10.0.0.2"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor: %v", err)
	}
	if err := s.DisableTOTP(ctx, acc, editor.ID, "10.0.0.1"); !errors.Is(err, ErrNoTOTP) {
		t.Fatalf("account without two-factor authentication: %v", err)
	}
	enroll(t, s, clk, editor)
	if err := s.DisableTOTP(ctx, acc, editor.ID, "10.0.0.1"); err != nil {
		t.Fatalf("owner: %v", err)
	}
	if got, _ := AccountByID(ctx, s.DB(), editor.ID); got.HasTOTP() {
		t.Fatal("two-factor authentication still enabled")
	}
	// The holder removes their own: the login no longer asks for a code.
	if err := s.DisableTOTP(ctx, acc, acc.ID, "10.0.0.1"); err != nil || acc.HasTOTP() {
		t.Fatalf("holder: %v", err)
	}
	if res, err := s.Login(ctx, "admin", pw, "10.0.0.1", ""); err != nil || res.Session == nil {
		t.Fatalf("login without two-factor authentication: %v", err)
	}
	if n := len(mustExec(t, s.DB(), "SELECT id FROM admin_totp_recovery;").Rows()); n != 0 {
		t.Fatalf("%d recovery code(s) left", n)
	}
	if recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "auth.two_factor.disable"}); len(recs) < 3 {
		t.Fatalf("disablings audited: %d", len(recs))
	}
}

// A ticket obtained with the old password is no longer valid after a reset.
func TestTicketDiesWithPassword(t *testing.T) {
	s, clk, _ := newService(t)
	owner, _ := bootstrap(t, s)
	editor, temp, err := s.CreateAccount(ctx, owner, NewAccount{Login: "edith", Role: RoleEditor}, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := enroll(t, s, clk, editor)
	res, err := s.Login(ctx, "edith", temp, "10.0.0.2", "")
	if err != nil || res.Ticket == "" {
		t.Fatalf("first step: %v", err)
	}
	clk.add(time.Second)
	if _, err := s.ResetPassword(ctx, owner, editor.ID, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoginCode(ctx, res.Ticket, TOTPCode(secret, clk.now()), "10.0.0.2", ""); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket from before the reset: %v", err)
	}
	// Even without this instance's memory (other instance, emergency command): the date of
	// the password is enough.
	fresh, _ := AccountByID(ctx, s.DB(), editor.ID)
	tok := s.tickets.put(editor.ID, fresh.PasswordChangedAt-1, clk.now())
	if _, err := s.LoginCode(ctx, tok, TOTPCode(secret, clk.now()), "10.0.0.2", ""); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket of an older password: %v", err)
	}
}

// The emergency command also removes two-factor authentication.
func TestEmergencyResetClearsTOTP(t *testing.T) {
	s, clk, _ := newService(t)
	acc, _ := bootstrap(t, s)
	enroll(t, s, clk, acc)
	temp, err := s.EmergencyReset(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Login(ctx, "admin", temp, "10.0.0.1", "")
	if err != nil || res.Session == nil || res.Ticket != "" {
		t.Fatalf("login after the emergency reset: %v", err)
	}
	if n := len(mustExec(t, s.DB(), "SELECT id FROM admin_totp_recovery;").Rows()); n != 0 {
		t.Fatalf("%d recovery code(s) left", n)
	}
	if recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "accounts.password.recover"}); len(recs) != 1 || !strings.Contains(i18n.Decode("en", recs[0].Summary), "two-factor authentication removed") {
		t.Fatal("two-factor removal missing from the emergency reset audit")
	}
}

// ---- Review findings (docs/web/security.md) -----------------------------------------------

// S1: re-authentication respects the account lock (a stolen session does not try passwords
// endlessly).
func TestReauthRespectsLock(t *testing.T) {
	s, clk, _ := newService(t)
	_, pw := bootstrap(t, s)
	res, _ := s.Login(ctx, "admin", pw, "10.0.0.1", "")
	clk.add(15 * time.Minute)
	for i := 0; i < MaxFailures; i++ {
		sess, acc, _ := s.Session(ctx, res.Token)
		if _, err := s.Reauthenticate(ctx, acc, sess, "wrong!", "", "10.0.5."+string(rune('a'+i))); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	sess, acc, _ := s.Session(ctx, res.Token)
	if !acc.Locked(clk.now().Unix()) {
		t.Fatal("account not locked after 10 re-authentication failures")
	}
	if _, err := s.Reauthenticate(ctx, acc, sess, pw, "", "10.0.6.1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked account, right password: %v", err)
	}
	if _, err := s.ChangePassword(ctx, acc, sess, PasswordChange{Current: pw, New: "another long passphrase", Confirm: "another long passphrase"}, "10.0.6.1"); err == nil {
		t.Fatal("password change allowed on a locked account")
	}
	clk.add(LockDuration + time.Second)
	sess, acc, _ = s.Session(ctx, res.Token)
	if sess == nil {
		t.Skip("session expired by inactivity") // 30 minutes: the rest only holds if it is alive
	}
	if _, err := s.Reauthenticate(ctx, acc, sess, pw, "", "10.0.6.1"); err != nil {
		t.Fatalf("after the lock: %v", err)
	}
}

// S2: the growing delay does not reveal whether the login exists.
func TestNoExistenceOracleByDelay(t *testing.T) {
	delays := func(login string) []time.Duration {
		s, _, slept := newService(t)
		bootstrap(t, s)
		for i := 0; i < 6; i++ {
			if _, err := s.Login(ctx, login, "nope nope nope", "10.0.7."+string(rune('a'+i)), ""); !errors.Is(err, ErrBadCredentials) {
				t.Fatalf("%s, attempt %d: %v", login, i, err)
			}
		}
		return *slept
	}
	known, unknown := delays("admin"), delays("fantome")
	if len(known) != 3 || len(unknown) != len(known) {
		t.Fatalf("delays: known %v, unknown %v", known, unknown)
	}
	for i := range known {
		if known[i] != unknown[i] {
			t.Fatalf("delays: known %v, unknown %v", known, unknown)
		}
	}
}

// S3: in IPv6, limiting counts per /64 network, not per address.
func TestIPRateLimitIPv6Prefix(t *testing.T) {
	s, _, _ := newService(t)
	_, pw := bootstrap(t, s)
	for i := 0; i < ipMaxFailures; i++ {
		ip := "2001:db8:1:2::" + string(rune('1'+i%9)) + string(rune('a'+i%6))
		if _, err := s.Login(ctx, "unknown", "whatever whatever", ip, ""); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	var rate *RateLimitError
	if _, err := s.Login(ctx, "admin", pw, "2001:db8:1:2:ffff::1", ""); !errors.As(err, &rate) {
		t.Fatalf("other address of the same /64 not blocked: %v", err)
	}
	if _, err := s.Login(ctx, "admin", pw, "2001:db8:1:3::1", ""); err != nil {
		t.Fatalf("other /64: %v", err)
	}
}

// S4: a blocked address that keeps trying writes only one audit line.
func TestBlockedAddressAuditedOnce(t *testing.T) {
	s, _, _ := newService(t)
	bootstrap(t, s)
	for i := 0; i < ipMaxFailures; i++ {
		_, _ = s.Login(ctx, "unknown", "whatever whatever", "192.0.2.9", "")
	}
	for i := 0; i < 50; i++ {
		var rate *RateLimitError
		if _, err := s.Login(ctx, "admin", "whatever whatever", "192.0.2.9", ""); !errors.As(err, &rate) {
			t.Fatalf("attempt %d not blocked: %v", i, err)
		}
	}
	n := 0
	recs, _ := audit.List(ctx, s.DB(), audit.Filter{Action: "auth.login", Limit: 500})
	for _, r := range recs {
		if i18n.Decode("en", r.Error) == "address blocked" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d \"address blocked\" rows for 50 attempts, want 1", n)
	}
	for i := 0; i < 50; i++ {
		s.AllowAnonymousAudit("192.0.2.10")
	}
	if s.AllowAnonymousAudit("192.0.2.10") {
		t.Fatal("anonymous refusals recorded without bound")
	}
}
