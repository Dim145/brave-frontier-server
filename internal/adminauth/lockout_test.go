package adminauth

// Regression tests of review 127 (2-03, 2-07).

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
)

// 2-03: an attacker who knows the login ("admin", the account created at first startup)
// locks the account from a single address: ten spaced failures (under the per-address
// limit), then a failure right after each lock ends. The lock only rejects its address: the
// owner, from their own and with the right password, logs in; their already open session
// enters sensitive mode.
func TestLockoutPerAddress(t *testing.T) {
	s, clk, _ := newService(t)
	_, pw := bootstrap(t, s)
	const attacker, owner = "203.0.113.7", "198.51.100.2"
	opened, err := s.Login(ctx, "admin", pw, owner, "browser")
	if err != nil {
		t.Fatal(err)
	}

	// Ten failures, one every 100 seconds: never ten within the 15-minute window of the
	// per-address limiting.
	for i := 0; i < MaxFailures; i++ {
		if _, err := s.Login(ctx, "admin", "not the right password", attacker, "bot"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("failure %d: %v", i, err)
		}
		clk.add(100 * time.Second)
	}
	if acc, _ := AccountByKey(ctx, s.DB(), "admin"); !acc.Locked(clk.now().Unix()) {
		t.Fatal("account not locked after 10 failures")
	}
	// The attacker's address is rejected, even with the right password.
	if _, err := s.Login(ctx, "admin", pw, attacker, "bot"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("attacker's address, account locked: %v", err)
	}
	// The owner's session enters sensitive mode: they can lift the lock.
	sess, acc, _ := s.Session(ctx, opened.Token)
	if sess == nil {
		t.Fatal("owner's session closed")
	}
	if _, err := s.Reauthenticate(ctx, acc, sess, pw, "", owner); err != nil {
		t.Fatalf("owner re-authentication, account locked by someone else: %v", err)
	}

	refused, attackerBlocked, requests := 0, 0, MaxFailures
	for elapsed := time.Duration(0); elapsed < 24*time.Hour; elapsed += LockDuration + time.Second {
		// The owner tries, with the right password, from their address.
		if _, err := s.Login(ctx, "admin", pw, owner, "browser"); err != nil {
			refused++
		}
		clk.add(LockDuration + time.Second)
		// The attacker: a single wrong password, right after the lock ends.
		_, err := s.Login(ctx, "admin", "not the right password", attacker, "bot")
		var rate *RateLimitError
		if errors.As(err, &rate) {
			attackerBlocked++
		}
		requests++
	}
	if refused > 0 {
		t.Errorf("owner refused %d times in 24 h (right password, own address); "+
			"the attacker sent %d requests from a single address, blocked %d times",
			refused, requests, attackerBlocked)
	}
}

// 2-03: the table of failures per account and per address is bounded, and a failure older
// than LockDuration no longer counts.
func TestLockoutsBounded(t *testing.T) {
	l := newLockouts()
	now := time.Unix(1_800_000_000, 0)
	l.fail(1, lockIP("192.0.2.1"), now)
	for i := 0; i < ipMaxEntries+100; i++ {
		l.fail(2, fmt.Sprintf("ip:x%d", i), now.Add(time.Second))
	}
	if n := l.size(); n > ipMaxEntries {
		t.Fatalf("%d entries tracked", n)
	}
	l.fail(3, lockCode, now)
	if !l.recent(3, lockCode, now.Add(LockDuration-time.Second)) || l.recent(3, lockCode, now.Add(LockDuration)) {
		t.Fatal("LockDuration window")
	}
}

// 2-07: a password typed by mistake in the login field does not go into the audit log (nor
// into the server log, which copies its line). An unknown login is replaced there by a short
// digest, the same for the same text; a login that matches an account stays written.
func TestUnknownLoginInAuditLog(t *testing.T) {
	s, _, _ := newService(t)
	bootstrap(t, s)
	const typed = "Correct-Horse-Battery-2026" // a valid admin password, typed in the wrong place
	if err := CheckPassword(typed, "alice"); err != nil {
		t.Fatalf("the sample password must be allowed: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Login(ctx, typed, "alice", "198.51.100.2", "browser"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("login: %v", err)
		}
	}
	if _, err := s.Login(ctx, "admin", "not the right password", "198.51.100.2", "browser"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("login: %v", err)
	}
	recs, err := audit.List(ctx, s.DB(), audit.Filter{Action: "auth.login", Result: audit.ResultRefused, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int{}
	for _, r := range recs {
		if strings.Contains(r.ActorName, typed) || strings.Contains(r.Summary, typed) || strings.Contains(r.Error, typed) ||
			strings.Contains(strings.ToLower(r.ActorName), strings.ToLower(typed)) {
			t.Errorf("the text of the login field is in the audit log: actor %q (entry %d)", r.ActorName, r.ID)
		}
		names[r.ActorName]++
	}
	if names["admin"] != 1 || len(names) != 2 {
		t.Fatalf("actors: %v", names)
	}
	for name, n := range names {
		if name != "admin" && (n != 2 || !strings.HasPrefix(name, "(unknown username ")) {
			t.Errorf("unknown login: %q × %d", name, n)
		}
	}
}
