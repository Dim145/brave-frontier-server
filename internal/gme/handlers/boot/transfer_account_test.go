package boot

// Go extension (player accounts, docs/accounts.md): Account page opened by a
// TransferCodeIssue with an empty password, username in place of the Transfer ID in
// TransferCodeCheck and Transfer.

import (
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
	"bfserver/internal/server/account"
)

// callHost calls a handler like the dispatcher, with the Host header of the HTTP request.
func callHost(t *testing.T, fn handlers.Func, host, body string) (handlers.HandleResult, error) {
	t.Helper()
	var res handlers.HandleResult
	err := handlers.Catch(func() error {
		var err error
		res, err = fn(handlers.WithRequestHost(ctx, host), handlers.NewSession("test"), body)
		return err
	})
	return res, err
}

// transferBody returns the IKqx1Cn9 group of a transfer request of player p.
func transferBody(p player, extra string) string {
	return `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"` + extra + `}]}`
}

func expectRefusal(t *testing.T, res handlers.HandleResult, err error, msg string) {
	t.Helper()
	if err != nil || !res.Retry || res.ErrorMsg != msg {
		t.Fatalf("expected rejection %q: %+v %v", msg, res, err)
	}
}

var pageURLRe = regexp.MustCompile(`^(.*)/bf/web/account\?t=([0-9a-f]{64})$`)

func TestTransferCodeIssueAccountPage(t *testing.T) {
	c := useEmptyCache(t)
	c.ServerConfig().RequireSessionToken = true
	c.ServerConfig().TransferPbkdf2Iterations = 1000
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	t.Cleanup(func() { playeraccount.SetPageBase("", "") })
	playeraccount.SetPageBase("", "")
	old := insertPlayer(t, d, "uOld", "gOld")

	// Empty password: the page, no code, and the issue budget intact.
	res, err := callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":""`))
	if err != nil || res.IsError() {
		t.Fatalf("page: %+v %v", res, err)
	}
	m := regexp.MustCompile(`^\{"6FrKacq7":\[\{"Kn51uR4Y":"5EdKHavF"\}\],"IKqx1Cn9":\[\{"LZ2PfNm4":"","4WSu1irc":"",` +
		`"iyJH5k6p":"(http://10\.0\.2\.2:9960/bf/web/account\?t=[0-9a-f]{64})"\}\]\}$`).FindStringSubmatch(res.SuccessJSON)
	if m == nil {
		t.Fatalf("response: %s", res.SuccessJSON)
	}
	token := pageURLRe.FindStringSubmatch(m[1])[2]
	if user, err := playeraccount.PageUser(ctx, d, token, 1_800_000_000); user != "uOld" || err != nil {
		t.Fatalf("jeton: %q %v", user, err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfer_codes;"); n != 0 {
		t.Errorf("%d code(s) issued", n)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfer_attempts WHERE kind = 'issue';"); n != 0 {
		t.Errorf("%d issuance(s) counted", n)
	}

	// Opening the page repeatedly blocks neither the page nor the issue of a real code.
	for i := 0; i < 8; i++ {
		if res, err := callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":""`)); err != nil || res.IsError() {
			t.Fatalf("page %d: %+v %v", i, res, err)
		}
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_page_tokens WHERE user_id = 'uOld';"); n != playeraccount.MaxPageTokens {
		t.Errorf("%d live tokens", n)
	}
	issued := success(t, TransferCodeIssue, transferBody(old, `,"4WSu1irc":"pass1234"`))
	if code := first(t, issued, "IKqx1Cn9")["LZ2PfNm4"].(string); len(code) != 10 {
		t.Errorf("code: %q", code)
	}

	// Base of the address: BF_WEB_BASE_URL, otherwise http:// + BF_PUBLIC_HOST, otherwise the
	// requested host.
	playeraccount.SetPageBase("https://bf.example.com/jeu", "192.0.2.23:9960")
	res, _ = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":""`))
	if !strings.Contains(res.SuccessJSON, `"iyJH5k6p":"https://bf.example.com/jeu/bf/web/account?t=`) {
		t.Errorf("BF_WEB_BASE_URL: %s", res.SuccessJSON)
	}
	playeraccount.SetPageBase("", "192.0.2.23:9960")
	res, _ = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":""`))
	if !strings.Contains(res.SuccessJSON, `"iyJH5k6p":"http://192.0.2.23:9960/bf/web/account?t=`) {
		t.Errorf("BF_PUBLIC_HOST: %s", res.SuccessJSON)
	}
	playeraccount.SetPageBase("", "")
	res, err = callHost(t, TransferCodeIssue, "", transferBody(old, `,"4WSu1irc":""`))
	expectRefusal(t, res, err, kServerErrorMessage)
	res, err = callHost(t, TransferCodeIssue, "evil.com/x?", transferBody(old, `,"4WSu1irc":""`))
	expectRefusal(t, res, err, kServerErrorMessage)

	// Without a session, or password outside the rule: the original rejections.
	res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", `{"IKqx1Cn9":[{"iN7buP2h":"unknown","4WSu1irc":""}]}`)
	expectRefusal(t, res, err, kNoSessionMessage)
	res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":"ab"`))
	expectRefusal(t, res, err, kBadPasswordMessage)
	fresh := insertGumi(t, d, "gNoPlayer")
	res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(fresh, `,"4WSu1irc":""`))
	expectRefusal(t, res, err, kNoSessionMessage)
}

// accountFixture: uOld has the account "Alice" (password password1); uNew, on another
// device, wants to take it over.
func accountFixture(t *testing.T) (old, fresh player) {
	t.Helper()
	c := useEmptyCache(t)
	c.ServerConfig().RequireSessionToken = true
	c.ServerConfig().TransferPbkdf2Iterations = 1000
	c.ServerConfig().TransferClaimTtlSeconds = 86400
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	old = insertPlayer(t, d, "uOld", "gOld")
	fresh = insertPlayer(t, d, "uNew", "gNew")
	hash, ok := playeraccount.HashPassword("password1", 1000)
	if !ok {
		t.Fatal("KDF")
	}
	if err := playeraccount.Create(ctx, d, "uOld", "Alice", "alice", hash, 1_799_000_000); err != nil {
		t.Fatal(err)
	}
	return old, fresh
}

func TestTransferByUsername(t *testing.T) {
	old, fresh := accountFixture(t)
	d := handlers.TheDb()

	// Check: wrong password, unknown username (same response), malformed, its own account, then
	// the target (case-insensitive, surrounding whitespace removed).
	res, err := call(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"alice","4WSu1irc":"wrong-pass"`))
	expectRefusal(t, res, err, kBadCodeMessage)
	if n := scalar(t, d, "SELECT failed_attempts FROM player_accounts WHERE user_id = 'uOld';"); n != 1 {
		t.Errorf("failures: %d", n)
	}
	res, err = call(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"Nobody","4WSu1irc":"password1"`))
	expectRefusal(t, res, err, kBadCodeMessage)
	res, err = call(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"a b","4WSu1irc":"password1"`))
	expectRefusal(t, res, err, kBadCodeMessage)
	res, err = call(t, TransferCodeCheck, transferBody(old, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`))
	expectRefusal(t, res, err, kOwnCodeMessage)
	checked := success(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":" aLiCe ","4WSu1irc":"password1"`))
	if target := first(t, checked, "u3JU7LzQ"); target["h7eY3sAK"] != "uOld" || target["B5JQyV8j"] != "name-uOld" ||
		target["D9wXQI2V"] != "10" {
		t.Fatalf("target: %v", target)
	}
	acc, _ := playeraccount.Get(ctx, d, "uOld")
	if acc.FailedAttempts != 0 || acc.LastCheckOkAt != 1_800_000_000 {
		t.Errorf("after the Check: %+v", acc)
	}

	// A page token of uOld, revoked by the transfer.
	pageToken, err := playeraccount.NewPageToken(ctx, d, "uOld", 1_800_000_000)
	if err != nil {
		t.Fatal(err)
	}

	// Transfer (path A): the device key of uNew moves to gOld; the username stays.
	move := transferBody(player{userID: "uOld", gumiID: fresh.gumiID, token: fresh.token},
		`,"LZ2PfNm4":"ALICE","4WSu1irc":"password1"`)
	if res, err := call(t, Transfer, move); err != nil || res.SuccessJSON != `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}` {
		t.Fatalf("transfer: %+v %v", res, err)
	}
	if key := exec(t, d, "SELECT device_key FROM gumi_live_users WHERE id = 'gOld';").At(0).String("device_key"); key != "dev-gNew" {
		t.Fatalf("device key: %q", key)
	}
	if n := scalar(t, d, "SELECT model_change_count FROM user_info WHERE id = 'uOld';"); n != 1 {
		t.Errorf("model_change_count: %d", n)
	}
	if acc, _ := playeraccount.Get(ctx, d, "uOld"); acc == nil || acc.Username != "Alice" {
		t.Error("the username was consumed")
	}
	if user, _ := playeraccount.PageUser(ctx, d, pageToken, 1_800_000_000); user != "" {
		t.Error("page token still valid after the transfer")
	}
	if via := exec(t, d, "SELECT via FROM account_transfers WHERE to_user_id = 'uOld';").At(0).String("via"); via != "session" {
		t.Errorf("audit: %q", via)
	}
	// Resent: the response from the audit.
	if res, err := call(t, Transfer, move); err != nil || res.IsError() {
		t.Fatalf("replay: %+v %v", res, err)
	}

	// The username will serve again: a third device, without a player, takes it over.
	third := insertGumi(t, d, "gThird")
	success(t, TransferCodeCheck, transferBody(third, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`))
	again := transferBody(player{userID: "uOld", gumiID: third.gumiID, token: third.token}, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`)
	if res, err := call(t, Transfer, again); err != nil || res.IsError() {
		t.Fatalf("second transfer: %+v %v", res, err)
	}
	if key := exec(t, d, "SELECT device_key FROM gumi_live_users WHERE id = 'gOld';").At(0).String("device_key"); key != "dev-gThird" {
		t.Errorf("device key: %q", key)
	}
	if n := scalar(t, d, "SELECT model_change_count FROM user_info WHERE id = 'uOld';"); n != 2 {
		t.Errorf("model_change_count: %d", n)
	}
}

// Without a session (new install): the reservation through the advertising id, as for a
// code; a wrong password on Transfer is rejected.
func TestTransferByUsernameClaim(t *testing.T) {
	accountFixture(t)
	d := handlers.TheDb()
	noSession := `{"IKqx1Cn9":[{"h7eY3sAK":"uOld","iN7buP2h":"","iN7buP1i":"","LZ2PfNm4":"Alice",` +
		`"4WSu1irc":"%s","6K7LToCD":"claim-device-0001"}]}`
	res, err := call(t, Transfer, strings.Replace(noSession, "%s", "bad-password", 1))
	expectRefusal(t, res, err, kBadCodeMessage)
	if res, err := call(t, Transfer, strings.Replace(noSession, "%s", "password1", 1)); err != nil || res.IsError() {
		t.Fatalf("reservation: %+v %v", res, err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM transfer_device_claims WHERE to_gumi_user_id = 'gOld';"); n != 1 {
		t.Errorf("reservation: %d", n)
	}
}

// Go extension (accounts, X5): new install whose advertising id is zero (the phone of the
// report). The original client then sends nothing usable: rejection "restart the game", like
// the C++, without a reservation. The patched client --accounts puts altvid in Ma5GnU0H: the
// reservation is made through it, and the next login (guest or Facebook, internal/server)
// honours it through its altvid parameter.
func TestTransferByUsernameClaimAltvid(t *testing.T) {
	accountFixture(t)
	d := handlers.TheDb()
	const zero = "00000000-0000-0000-0000-000000000000"
	body := func(deviceID string) string {
		return `{"IKqx1Cn9":[{"h7eY3sAK":"uOld","iN7buP0j":"SM-F946B_android17","nrg19RGe":"0","LZ2PfNm4":"Alice",` +
			`"4WSu1irc":"password1","Ma5GnU0H":"` + deviceID + `","DFY3k6qp":"2","6K7LToCD":"` + zero + `"}],"u3JU7LzQ":[{}]}`
	}
	res, err := call(t, Transfer, body(zero))
	expectRefusal(t, res, err, kNoSessionMessage)
	if n := scalar(t, d, "SELECT COUNT(*) FROM transfer_device_claims;"); n != 0 {
		t.Fatalf("%d reservation(s) without id", n)
	}

	const altvid = "3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f"
	if res, err := call(t, Transfer, body(altvid)); err != nil || res.SuccessJSON != `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}` {
		t.Fatalf("reservation by altvid: %+v %v", res, err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM transfer_device_claims WHERE vid_hash = $1 AND to_gumi_user_id = 'gOld';",
		account.Sha256Hex("vid:"+altvid)); n != 1 {
		t.Errorf("reservation: %d", n)
	}
	if via := exec(t, d, "SELECT via FROM account_transfers WHERE to_user_id = 'uOld';").At(0).String("via"); via != "claim" {
		t.Errorf("audit: %q", via)
	}
	// Resent (lost response): the response from the audit, through the same altvid.
	if res, err := call(t, Transfer, body(altvid)); err != nil || res.IsError() {
		t.Fatalf("replay: %+v %v", res, err)
	}
	// A usable advertising id keeps priority, as in the C++.
	if got := claimIDOf(&packets.TransferLoginInfoReq{AdvertisingID: "9a8b7c6d-5e4f-4a3b-9c2d-1e0f9a8b7c6d", DeviceID: altvid}); got != "9a8b7c6d-5e4f-4a3b-9c2d-1e0f9a8b7c6d" {
		t.Errorf("priority: %q", got)
	}
}

// Fix (accounts, X5): the advertising id of a Transfer is not always the one of the login that
// follows. Without an answer from Google Play services the client sends its android_id in
// 6K7LToCD, and the next start of the game may read the real id. The reservation is therefore
// made on both ids of the request, so that altvid, which does not change, finds it.
func TestTransferClaimsBothIDs(t *testing.T) {
	accountFixture(t)
	d := handlers.TheDb()
	const androidID = "0123456789abcdef"
	const altvid = "3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f"
	body := func(adid, deviceID string) string {
		return `{"IKqx1Cn9":[{"h7eY3sAK":"uOld","iN7buP0j":"SM-F946B_android17","nrg19RGe":"0","LZ2PfNm4":"Alice",` +
			`"4WSu1irc":"password1","Ma5GnU0H":"` + deviceID + `","DFY3k6qp":"2","6K7LToCD":"` + adid + `"}],"u3JU7LzQ":[{}]}`
	}
	if res, err := call(t, Transfer, body(androidID, altvid)); err != nil || res.IsError() {
		t.Fatalf("transfer: %+v %v", res, err)
	}
	for _, id := range []string{androidID, altvid} {
		if n := scalar(t, d, "SELECT COUNT(*) FROM transfer_device_claims WHERE vid_hash = $1 AND to_gumi_user_id = 'gOld'"+
			" AND created_at = 1800000000;", account.Sha256Hex("vid:"+id)); n != 1 {
			t.Errorf("reservation on %s: %d", id, n)
		}
	}
	// The audit row keeps the first id, the C++ one: a resent request is recognised by it.
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfers WHERE claim_vid_hash = $1;",
		account.Sha256Hex("vid:"+androidID)); n != 1 {
		t.Errorf("audit: %d", n)
	}
	if res, err := call(t, Transfer, body(androidID, altvid)); err != nil || res.IsError() {
		t.Fatalf("replay: %+v %v", res, err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfers;"); n != 1 {
		t.Errorf("replay: %d audit rows", n)
	}
	// The original client sends the same id twice: one reservation, as before.
	exec(t, d, "DELETE FROM transfer_device_claims;")
	exec(t, d, "DELETE FROM account_transfers;")
	if res, err := call(t, Transfer, body(androidID, androidID)); err != nil || res.IsError() {
		t.Fatalf("original client: %+v %v", res, err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM transfer_device_claims;"); n != 1 {
		t.Errorf("original client: %d reservations", n)
	}
}

// Same rate limiting of tries as a code: per requester (5 failures), account lock at the
// tenth failure (own message), and Transfer forgives the lock after a recent Check, as long as
// the failures counted since then stay under the bound (review 127, 2-02).
func TestTransferByUsernameLimits(t *testing.T) {
	_, fresh := accountFixture(t)
	d := handlers.TheDb()

	// The legitimate requester checks first.
	success(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`))

	// Two attackers (five failures each: their budget) lock the account.
	for _, id := range []string{"gA", "gB"} {
		attacker := insertGumi(t, d, id)
		for i := 0; i < 5; i++ {
			res, err := call(t, TransferCodeCheck, transferBody(attacker, `,"LZ2PfNm4":"alice","4WSu1irc":"guess`+string(rune('0'+i))+`!"`))
			expectRefusal(t, res, err, kBadCodeMessage)
		}
		res, err := call(t, TransferCodeCheck, transferBody(attacker, `,"LZ2PfNm4":"alice","4WSu1irc":"password1"`))
		expectRefusal(t, res, err, kRateLimitedMessage)
	}
	acc, _ := playeraccount.Get(ctx, d, "uOld")
	if acc.FailedAttempts != playeraccount.MaxFailedPasswords || acc.LockedUntil != 1_800_000_000+playeraccount.LockSeconds {
		t.Fatalf("lock: %+v", acc)
	}

	// Locked: even the right password is rejected on Check…
	third := insertGumi(t, d, "gThird")
	res, err := call(t, TransferCodeCheck, transferBody(third, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`))
	expectRefusal(t, res, err, kAccountLockedMessage)
	// … and on a Transfer without a recent Check (the Check of "fresh" is over 15 minutes old).
	freezeClock(t, 1_800_000_000+kTransferGraceSeconds+1)
	move := transferBody(player{userID: "uOld", gumiID: fresh.gumiID, token: fresh.token}, `,"LZ2PfNm4":"Alice","4WSu1irc":"password1"`)
	res, err = call(t, Transfer, move)
	expectRefusal(t, res, err, kAccountLockedMessage)

	// Within 15 minutes of a successful Check, Transfer no longer forgives a lock set by
	// MaxFailedPasswords failures counted since that Check (review 127, 2-02: a username is not a
	// secret).
	freezeClock(t, 1_800_000_100)
	exec(t, d, "UPDATE player_accounts SET last_check_ok_at = 1800000050 WHERE user_id = 'uOld';")
	res, err = call(t, Transfer, move)
	expectRefusal(t, res, err, kAccountLockedMessage)
	// Under MaxFailedPasswords failures since the Check, it forgives the lock (not the
	// password).
	exec(t, d, "UPDATE player_accounts SET failed_attempts = 0 WHERE user_id = 'uOld';")
	wrong := transferBody(player{userID: "uOld", gumiID: fresh.gumiID, token: fresh.token}, `,"LZ2PfNm4":"Alice","4WSu1irc":"nope-nope"`)
	res, err = call(t, Transfer, wrong)
	expectRefusal(t, res, err, kBadCodeMessage)
	if res, err := call(t, Transfer, move); err != nil || res.IsError() {
		t.Fatalf("forgiven transfer: %+v %v", res, err)
	}
}

// An all-digit Transfer ID follows the original path: a username is never looked up, and a
// code stays single-use.
func TestTransferNumericPathUnchanged(t *testing.T) {
	old, fresh := accountFixture(t)
	d := handlers.TheDb()
	for _, typed := range []string{"1234567890", " 0000000001 ", "12", ""} {
		res, err := call(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"`+typed+`","4WSu1irc":"password1"`))
		expectRefusal(t, res, err, kBadCodeMessage)
	}
	if acc, _ := playeraccount.Get(ctx, d, "uOld"); acc.FailedAttempts != 0 || acc.LastCheckOkAt != 0 {
		t.Errorf("account touched by a code: %+v", acc)
	}
	issued := success(t, TransferCodeIssue, transferBody(old, `,"4WSu1irc":"pass1234"`))
	code := first(t, issued, "IKqx1Cn9")["LZ2PfNm4"].(string)
	success(t, TransferCodeCheck, transferBody(fresh, `,"LZ2PfNm4":"`+code+`","4WSu1irc":"pass1234"`))
	pageToken, _ := playeraccount.NewPageToken(ctx, d, "uOld", 1_800_000_000)
	move := transferBody(player{userID: "uOld", gumiID: fresh.gumiID, token: fresh.token}, `,"LZ2PfNm4":"`+code+`","4WSu1irc":"pass1234"`)
	if res, err := call(t, Transfer, move); err != nil || res.IsError() {
		t.Fatalf("transfer by code: %+v %v", res, err)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfer_codes;"); n != 0 {
		t.Errorf("code not consumed: %d", n)
	}
	if user, _ := playeraccount.PageUser(ctx, d, pageToken, 1_800_000_000); user != "" {
		t.Error("page token still valid after a transfer by code")
	}
}

// The account changes between the check and the write (password changed on the page):
// Transfer rejects, like a code consumed by a concurrent transfer.
func TestTransferByUsernameAccountChanged(t *testing.T) {
	_, fresh := accountFixture(t)
	d := handlers.TheDb()
	session, err := resolveSession(ctx, fresh.gumiID, fresh.token)
	if err != nil || session == nil {
		t.Fatal(err)
	}
	acc, _ := playeraccount.Get(ctx, d, "uOld")
	verdict := codeVerdict{userID: "uOld", accountHash: acc.PasswordHash}
	newHash, _ := playeraccount.HashPassword("password2", 1000)
	if err := playeraccount.SetPassword(ctx, d, "uOld", acc.PasswordHash, newHash, 1_800_000_000); err != nil {
		t.Fatal(err)
	}
	outcome, err := commitTransfer(ctx, session, claimKey{}, "gOld", "uOld", verdict)
	if err != nil || outcome != commitCodeGone {
		t.Fatalf("issue: %v %v", outcome, err)
	}
	if key := exec(t, d, "SELECT device_key FROM gumi_live_users WHERE id = 'gOld';").At(0).String("device_key"); key != "dev-gOld" {
		t.Errorf("key moved anyway: %q", key)
	}
}
