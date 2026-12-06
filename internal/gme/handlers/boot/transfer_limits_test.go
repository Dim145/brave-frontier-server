package boot

// Regression tests of review 127 (2-01, 2-02, 2-04): per-client-address limits and bounded
// tolerance of Transfer after a Check.

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/gme/handlers"
	"bfserver/internal/playeraccount"
	"bfserver/internal/server/account"
)

// size returns the number of tracked addresses.
func (l *addrLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// reset empties the table.
func (l *addrLimiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = map[string]*addrEntry{}
}

// freshAddrs gives the test an empty address table, emptied again at the end.
func freshAddrs(t *testing.T) {
	t.Helper()
	transferAddrs.reset()
	t.Cleanup(transferAddrs.reset)
}

// callFrom is call, from address addr (rate-limiting key set by the server).
func callFrom(t *testing.T, fn handlers.Func, addr, body string) (handlers.HandleResult, error) {
	t.Helper()
	var res handlers.HandleResult
	err := handlers.Catch(func() error {
		var err error
		res, err = fn(account.WithClientAddr(ctx, addr), handlers.NewSession("test"), body)
		return err
	})
	return res, err
}

// noSessionTransfer returns a Transfer without a session (new install), username alice, with
// an advertising id (6K7LToCD) chosen by the client: it serves both as the rate-limiting
// bucket (requesterOf) and as the reservation key (claimIDOf).
func noSessionTransfer(adid, password string) string {
	return fmt.Sprintf(`{"IKqx1Cn9":[{"h7eY3sAK":"uOld","iN7buP2h":"","iN7buP1i":"","LZ2PfNm4":"alice",`+
		`"4WSu1irc":%q,"6K7LToCD":%q}]}`, password, adid)
}

// 2-02: after the holder's successful Check, Transfer no longer forgives the lock to a
// requester who has made kMaxFailedPasswords failures since then: an attacker without a
// session, who changes advertising id on every try, does not validate more than 10
// passwords, and the right password found afterwards is rejected. Without an address in the
// context: the bound holds without the per-address limits.
func TestTransferGraceBoundedUsername(t *testing.T) {
	_, fresh := accountFixture(t)
	d := handlers.TheDb()

	// The holder checks the username from the new phone.
	success(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`))

	judged := 0
	for i := 0; i < 40; i++ {
		res, err := call(t, Transfer, noSessionTransfer(fmt.Sprintf("attacker-adid-%08d", i), fmt.Sprintf("guess-%04d", i)))
		if err != nil || !res.IsError() {
			t.Fatalf("attempt %d: %+v %v", i, res, err)
		}
		switch res.ErrorMsg {
		case kBadCodeMessage:
			judged++
		case kAccountLockedMessage, kRateLimitedMessage:
		default:
			t.Fatalf("attempt %d: unexpected rejection %q", i, res.ErrorMsg)
		}
	}
	acc, _ := playeraccount.Get(ctx, d, "uOld")
	if judged > int(playeraccount.MaxFailedPasswords) {
		t.Errorf("%d passwords validated after the holder's Check (lock at %d); failed_attempts=%d locked_until=%d",
			judged, playeraccount.MaxFailedPasswords, acc.FailedAttempts, acc.LockedUntil)
	}
	const winner = "attacker-adid-99999999"
	res, err := call(t, Transfer, noSessionTransfer(winner, "password1"))
	if err == nil && !res.IsError() {
		claims := scalar(t, d, "SELECT COUNT(*) FROM transfer_device_claims WHERE vid_hash = $1 AND to_gumi_user_id = 'gOld';",
			account.Sha256Hex("vid:"+winner))
		t.Errorf("after %d failures, the attacker's correct password goes through: reservation of gOld for their device (%d)", judged, claims)
	}
	if res.ErrorMsg != kAccountLockedMessage {
		t.Errorf("correct password after the lock: %+v %v, want %q", res, err, kAccountLockedMessage)
	}
}

// 2-02, same bound for a Transfer ID: ten failures after the Check lock the code, for
// Transfer too. A Transfer with the right password, with no failure since the Check, stays
// forgiven for the expiry (normal play does not change).
func TestTransferGraceBoundedCode(t *testing.T) {
	old, fresh := accountFixture(t)
	issued := first(t, success(t, TransferCodeIssue, transferBody(old, `,"4WSu1irc":"pass1234"`)), "IKqx1Cn9")
	code, _ := issued["LZ2PfNm4"].(string)
	if len(code) != 10 {
		t.Fatalf("code issued: %v", issued)
	}
	success(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"`+code+`","4WSu1irc":"pass1234"`))

	body := func(adid, password string) string {
		return fmt.Sprintf(`{"IKqx1Cn9":[{"h7eY3sAK":"uOld","iN7buP2h":"","iN7buP1i":"","LZ2PfNm4":%q,`+
			`"4WSu1irc":%q,"6K7LToCD":%q}]}`, code, password, adid)
	}
	judged := 0
	for i := 0; i < 15; i++ {
		res, err := call(t, Transfer, body(fmt.Sprintf("attacker-adid-%08d", i), fmt.Sprintf("bad%d", i)))
		if err != nil || !res.IsError() {
			t.Fatalf("attempt %d: %+v %v", i, res, err)
		}
		if res.ErrorMsg == kBadCodeMessage {
			judged++
		}
	}
	if judged != int(kMaxFailedPasswords) {
		t.Errorf("%d passwords validated after the Check, want %d", judged, kMaxFailedPasswords)
	}
	if res, _ := call(t, Transfer, body("attacker-adid-99999999", "pass1234")); res.ErrorMsg != kLockedMessage {
		t.Errorf("correct password after the lock: %+v, want %q", res, kLockedMessage)
	}
}

// 2-04: from a single address, a client that changes its device id on every request gets no
// more than kMaxFailuresPerAddress failures per window; another address is not affected, and
// a session (even a new one) does not get around the limit. Without an address in the
// context, nothing changes: the budget stays the requester's, like the C++.
func TestTransferBudgetPerAddress(t *testing.T) {
	_, fresh := accountFixture(t)
	spray := func(i int) string {
		return fmt.Sprintf(`{"IKqx1Cn9":[{"LZ2PfNm4":"spray%04d","4WSu1irc":"Summer2026!","Ma5GnU0H":"rotating-%08d"}]}`, i, i)
	}

	// Without an address: today's behaviour, no "Too many attempts" rejection.
	freshAddrs(t)
	for i := 0; i < 2*int(kMaxFailuresAnonymous); i++ {
		if res, err := call(t, TransferCodeCheck, spray(i)); err != nil || res.ErrorMsg != kBadCodeMessage {
			t.Fatalf("without address, attempt %d: %+v %v", i, res, err)
		}
	}
	if n := transferAddrs.size(); n != 0 {
		t.Fatalf("without address, %d address(es) tracked", n)
	}

	// From one address: the first 30 failures are validated, the rest rejected.
	const attacker, owner = "203.0.113.66", "198.51.100.7"
	limited := 0
	for i := 0; i < 2*int(kMaxFailuresPerAddress); i++ {
		res, err := callFrom(t, TransferCodeCheck, attacker, spray(1000+i))
		if err != nil || !res.IsError() {
			t.Fatalf("attempt %d: %+v %v", i, res, err)
		}
		switch res.ErrorMsg {
		case kRateLimitedMessage:
			if i < int(kMaxFailuresPerAddress) {
				t.Fatalf("attempt %d rejected before the limit", i)
			}
			limited++
		case kBadCodeMessage:
			if i >= int(kMaxFailuresPerAddress) {
				t.Fatalf("attempt %d validated beyond the address limit", i)
			}
		default:
			t.Fatalf("attempt %d: unexpected rejection %q", i, res.ErrorMsg)
		}
	}
	if limited != int(kMaxFailuresPerAddress) {
		t.Errorf("%d attempts limited, want %d", limited, kMaxFailuresPerAddress)
	}
	// A session does not get around the address limit.
	if res, _ := callFrom(t, TransferCodeCheck, attacker, transferBody(fresh, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`)); res.ErrorMsg != kRateLimitedMessage {
		t.Errorf("session from the exhausted address: %+v", res)
	}
	// The holder, from their address: validated, and accepted.
	if res, err := callFrom(t, TransferCodeCheck, owner, transferBody(fresh, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`)); err != nil || res.IsError() {
		t.Errorf("holder from their address: %+v %v", res, err)
	}
	// Once the window has passed, the address is validated again.
	freezeClock(t, 1_800_000_000+kAttemptWindowSeconds+1)
	if res, _ := callFrom(t, TransferCodeCheck, attacker, spray(9999)); res.ErrorMsg != kBadCodeMessage {
		t.Errorf("after the window: %+v", res)
	}
}

// 2-01: an address has only one validation in flight; a "queue full" or "in progress"
// rejection counts in its budget. The address table is bounded.
func TestTransferAddrLimiter(t *testing.T) {
	l := &addrLimiter{entries: map[string]*addrEntry{}}
	const now = 1_800_000_000
	if l.begin("a", now) != addrOK {
		t.Fatal("first validation rejected")
	}
	if l.begin("a", now) != addrBusy {
		t.Fatal("second parallel validation accepted")
	}
	if l.begin("b", now) != addrOK {
		t.Fatal("other address rejected")
	}
	l.end("a", false, now)
	l.end("b", false, now)
	// The "in progress" rejection counted: 29 more failures exhaust the address.
	for i := int64(1); i < kMaxFailuresPerAddress; i++ {
		if l.begin("a", now) != addrOK {
			t.Fatalf("failure %d: rejected too early", i)
		}
		l.end("a", true, now)
	}
	if l.begin("a", now) != addrExhausted {
		t.Fatal("address not exhausted after 30 failures")
	}
	if l.begin("a", now+kAttemptWindowSeconds) != addrOK {
		t.Fatal("address still exhausted after the window")
	}
	l.end("a", false, now+kAttemptWindowSeconds)

	// Bounded table; an address being validated is never forgotten.
	l.begin("en-vol", now)
	for i := 0; i < kMaxTrackedAddresses+100; i++ {
		addr := fmt.Sprintf("x%d", i)
		if l.begin(addr, now) == addrOK {
			l.end(addr, true, now)
		}
	}
	if n := l.size(); n > kMaxTrackedAddresses {
		t.Fatalf("%d addresses tracked", n)
	}
	if l.begin("en-vol", now) != addrBusy {
		t.Fatal("the address being validated was forgotten")
	}
}

// 2-01: the PBKDF2 queue is global (account.OffLoop, one computation at a time, 8 queued). A
// client without an account that continuously sends, over 16 connections, TransferCodeCheck
// requests (unknown username: dummy derivation) while changing its id no longer keeps it
// full: its address has only one derivation in flight, and its rejections count in its
// budget. The holder, with their session, from their address, passes their checks during
// the attack.
func TestTransferFileKDFPerAddress(t *testing.T) {
	if testing.Short() {
		t.Skip("load test (a few seconds, real PBKDF2)")
	}
	_, fresh := accountFixture(t)
	freshAddrs(t)
	theCache().ServerConfig().TransferPbkdf2Iterations = 600000 // the production default
	const attacker, owner = "203.0.113.66", "198.51.100.7"

	var stop atomic.Bool
	var sent, refused atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; !stop.Load(); i++ {
				body := fmt.Sprintf(`{"IKqx1Cn9":[{"LZ2PfNm4":"nobody%d","4WSu1irc":"x","Ma5GnU0H":"bot-%02d-%08d"}]}`, g, g, i)
				res, _ := callFrom(t, TransferCodeCheck, attacker, body)
				sent.Add(1)
				if res.ErrorMsg == kRateLimitedMessage {
					refused.Add(1)
				}
			}
		}(g)
	}
	time.Sleep(200 * time.Millisecond)
	ok, busy := 0, 0
	for i := 0; i < 10; i++ {
		res, err := callFrom(t, TransferCodeCheck, owner, transferBody(fresh, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`))
		switch {
		case err == nil && !res.IsError():
			ok++
		case res.ErrorMsg == kRateLimitedMessage:
			busy++
		default:
			t.Fatalf("holder: %+v %v", res, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	stop.Store(true)
	wg.Wait()
	t.Logf("attacker: %d requests, %d of them rejected; holder: %d succeeded, %d rejected",
		sent.Load(), refused.Load(), ok, busy)
	if ok < 9 {
		t.Errorf("holder (with session, correct password): %d checks out of 10 succeeded during the attack", ok)
	}
}

// 2-04: the list of common passwords only checks new passwords: an account whose current
// password is in it (set before the list) still verifies.
func TestTransferCurrentPasswordStillValid(t *testing.T) {
	_, fresh := accountFixture(t)
	const common = "password1234"
	if err := playeraccount.CheckNewPassword(common); !errors.Is(err, playeraccount.ErrPasswordCommon) {
		t.Fatalf("%s is not in the common passwords list: %v", common, err)
	}
	hash, ok := playeraccount.HashPassword(common, 1000)
	if !ok {
		t.Fatal("KDF")
	}
	if err := playeraccount.SetPassword(ctx, handlers.TheDb(), "uOld", "", hash, 1_799_000_000); err != nil {
		t.Fatal(err)
	}
	success(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"Alice","4WSu1irc":"`+common+`"`))
}
