package boot

// Port of gme/handlers/Transfer.cpp: the transfer codes of a save to another
// device.
//
//	TransferCodeIssue  LK9e0WyX  Options -> Transfer, old device
//	TransferCodeCheck  Fn1UzTo3  confirmation screen, new device
//	Transfer           I9DyF2aU  after Confirm OK, new device
//
// What the client imposes:
//   - Every rejection goes out as refuseToRetry (notice -4000, the screen returns to its
//     input): nothing escapes from here (guarded).
//   - Confirm OK puts the TARGET's id in the keychain BEFORE Transfer: Transfer forgives
//     what a recent Check (15 minutes) has already validated (lock set afterwards, expiry in
//     the meantime, request resent). Intended deviation (review 127, 2-02): the lock is no
//     longer forgiven if it comes from kMaxFailedPasswords failures counted since the Check.
//   - The account changes device by moving gumi_live_users.device_key to the target's gumi
//     user, never by changing user_info.gumi_user_id.
//   - Check and Transfer do not call getUserIdentity (h7eY3sAK is already the target).
//
// Go extension (player accounts, docs/accounts.md, internal/playeraccount):
//   - TransferCodeIssue with an empty password (impossible from the original screen) does
//     not issue a code: it opens the Account page (issueAccountPage);
//   - shop (batch B5): with the password "#shop", or "#boutique" of the clients built before
//     2026-12-06 (Gems button of the patched client --shop), when the shop page is served, it opens that page (issueShopPage);
//     otherwise, the original rejection (invalid password);
//   - TransferCodeCheck and Transfer accept a username in place of the Transfer ID
//     (verifyAccount). An all-digit Transfer ID follows the original path.
//   - Transfer without a session reserves the device through Ma5GnU0H as well as through the
//     advertising id (claimKeyOf): the patched client puts altvid there, which the next login
//     also sends (internal/server, applyTransferClaim).

import (
	"context"
	"errors"
	"runtime"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
	"bfserver/internal/push"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("TransferCodeIssue", TransferCodeIssue)
	handlers.Register("TransferCodeCheck", TransferCodeCheck)
	handlers.Register("Transfer", Transfer)
}

const (
	kBadCodeMessage     = "The Transfer ID or password is incorrect."
	kRateLimitedMessage = "Too many attempts. Please wait 15 minutes and try again."
	kLockedMessage      = "This Transfer ID is locked after too many failed attempts. Issue a new code on the original device."
	kOwnCodeMessage     = "This Transfer ID belongs to the account you are already using."
	kExpiredMessage     = "This Transfer ID has expired. Issue a new code on the original device."
	kNoSessionMessage   = "Please restart the game, tap the title screen once, then try again."
	kBadPasswordMessage = "Password must be 4-12 letters or numbers."
	kServerErrorMessage = "Server error, please try again."
	// Go extension (accounts): the lock of a username account, which issuing a code does not lift.
	kAccountLockedMessage = "This account is locked for 24 hours after too many failed attempts."
)

// kTransferSignalKey is the signal key sent back (no request key to copy).
const kTransferSignalKey = "5EdKHavF"

// Check/Transfer failures allowed per requester and per window; code issues.
const (
	kAttemptWindowSeconds    int64 = 900
	kMaxFailuresPerUser      int64 = 5
	kMaxFailuresAnonymous    int64 = 30
	kIssueWindowSeconds      int64 = 3600
	kMaxIssuesPerWindow      int64 = 5
	kAttemptRetentionSeconds int64 = 86400
	kMaxFailedPasswords      int64 = 10 // a code locks for a day after this number
	kLockSeconds             int64 = 86400
	kTransferGraceSeconds    int64 = 900 // Transfer honours a code after a successful Check
	kReplayWindowSeconds     int64 = 600 // a resent Transfer gets the response from the audit
	kIssueCodeTries                = 8
	kAnonymousRequester            = "anon"
)

func transferNow() int64 { return gme.UnixNow() }

// optionalText: optionalText(field), nullopt (nil) for NULL.
func optionalText(row db.Row, col string) *string {
	if row.IsNull(col) {
		return nil
	}
	s := row.String(col)
	return &s
}

// offLoop: offLoop<T>(work), runs work on the single thread where PBKDF2 runs (kdfLoop);
// false (nothing run) when account.MaxKdfJobs derivations are already queued or running. The
// queue (account.OffLoop) is shared with the username and password accounts (Go extension,
// internal/playeraccount).
func offLoop[T any](work func() T) (T, bool) {
	v, ok := account.OffLoop(work)
	if !ok {
		logWarn("Transfer: KDF queue full, request refused")
	}
	return v, ok
}

func kdfIterations() uint32 { return theCache().ServerConfig().TransferPbkdf2Iterations }

// dummyDerivation is a discarded derivation, so that an unknown code costs the same time as a
// wrong password. False when the KDF queue is full.
func dummyDerivation(password string) bool {
	iterations := kdfIterations()
	_, ran := offLoop(func() bool {
		account.HashTransferPassword(password, iterations)
		return true
	})
	return ran
}

// transferSession is TransferSession, the requester's gumi session when it is
// valid.
type transferSession struct {
	gumiUserID string
	deviceKey  *string
	tokenHash  *string
	userID     string // linked user_info.id; "" before the tutorial has created it
}

// resolveSession: resolveSession(gumiUserId, token), validates the gumi pair like
// getUserIdentity, but returns nil instead of throwing. The client's h7eY3sAK is not
// compared (on Transfer, it is already the target).
func resolveSession(ctx context.Context, gumiUserID, token string) (*transferSession, error) {
	if gumiUserID == "" {
		return nil, nil
	}
	d := handlers.TheDb()
	rows, err := d.Exec(ctx, "SELECT device_key, token_hash FROM gumi_live_users WHERE id=$1;", gumiUserID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}

	tokenHash := optionalText(rows.At(0), "token_hash")
	if theCache().ServerConfig().RequireSessionToken &&
		(tokenHash == nil || token == "" || !account.ConstantTimeEquals(*tokenHash, account.Sha256Hex(token))) {
		return nil, nil
	}

	user, err := d.Exec(ctx, "SELECT id FROM user_info WHERE gumi_user_id=$1;", gumiUserID)
	if err != nil {
		return nil, err
	}
	s := &transferSession{
		gumiUserID: gumiUserID,
		deviceKey:  optionalText(rows.At(0), "device_key"),
		tokenHash:  tokenHash,
	}
	if !user.Empty() {
		s.userID = user.At(0).String("id")
	}
	return s, nil
}

// usableClientID reports whether a client id can serve as a bucket (same rule as a usable
// advertising id: at least 8 characters, not all zeros).
func usableClientID(value string) bool {
	if len(value) < 8 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] != '0' && value[i] != '-' {
			return true
		}
	}
	return false
}

// requesterOf: requesterOf(session, clientId), the rate-limiting bucket: its gumi user,
// otherwise its device id, otherwise "anon".
func requesterOf(session *transferSession, clientID string) string {
	if session != nil {
		return session.gumiUserID
	}
	if !usableClientID(clientID) {
		return kAnonymousRequester
	}
	return "anon:" + account.Sha256Hex("client:" + clientID)[:32]
}

// openAttempt opens an attempt, counted as a failure until settleAttempt, and deletes the
// rows older than a day. Opening it BEFORE the slow derivation holds the limits against a
// burst.
func openAttempt(ctx context.Context, requester, kind string) (int64, error) {
	d := handlers.TheDb()
	now := transferNow()
	inserted, err := d.Exec(ctx,
		"INSERT INTO account_transfer_attempts(requester, kind, ok, at) VALUES($1,$2,0,$3);",
		requester, kind, now)
	if err != nil {
		return 0, err
	}
	if _, err := d.Exec(ctx,
		"DELETE FROM account_transfer_attempts WHERE at<$1;", now-kAttemptRetentionSeconds); err != nil {
		return 0, err
	}
	return inserted.InsertID(), nil
}

// settleAttempt: the open attempt succeeds (it no longer counts as a failure).
func settleAttempt(ctx context.Context, attemptID int64) error {
	_, err := handlers.TheDb().Exec(ctx, "UPDATE account_transfer_attempts SET ok=1 WHERE id=$1;", attemptID)
	return err
}

// dropAttempt forgets an attempt rejected before any validation (limit, full queue).
func dropAttempt(ctx context.Context, attemptID int64) error {
	_, err := handlers.TheDb().Exec(ctx, "DELETE FROM account_transfer_attempts WHERE id=$1;", attemptID)
	return err
}

// failuresExhausted reports whether the requester has used up its failures, open attempt
// included.
func failuresExhausted(ctx context.Context, requester string) (bool, error) {
	rows, err := handlers.TheDb().Exec(ctx,
		"SELECT COUNT(*) AS n FROM account_transfer_attempts"+
			" WHERE requester=$1 AND kind IN ('check','transfer') AND ok=0 AND at>$2;",
		requester, transferNow()-kAttemptWindowSeconds)
	if err != nil {
		return false, err
	}
	limit := kMaxFailuresPerUser
	if requester == kAnonymousRequester {
		limit = kMaxFailuresAnonymous
	}
	return rows.At(0).Int64("n") > limit, nil
}

// issuesExhausted reports whether the requester has issued too many codes, open issue
// included.
func issuesExhausted(ctx context.Context, requester string) (bool, error) {
	rows, err := handlers.TheDb().Exec(ctx,
		"SELECT COUNT(*) AS n FROM account_transfer_attempts"+
			" WHERE requester=$1 AND kind='issue' AND at>$2;",
		requester, transferNow()-kIssueWindowSeconds)
	if err != nil {
		return false, err
	}
	return rows.At(0).Int64("n") > kMaxIssuesPerWindow, nil
}

// codeVerdict is CodeVerdict, the account that a code and a password open (and the code row
// that proved it), or the rejection message.
type codeVerdict struct {
	userID   string
	codeHash string
	// accountHash: Go extension (accounts), the password digest of the accepted username
	// account; codeHash is then empty.
	accountHash string
	err         string // "": accepted
	busy        bool   // rejected because the KDF queue was full: nothing validated
}

func (v codeVerdict) ok() bool { return v.err == "" }

func busyVerdict() codeVerdict { return codeVerdict{err: kRateLimitedMessage, busy: true} }

func recordWrongPassword(ctx context.Context, codeHash string, now int64) error {
	// The SET expressions read the old values: failed_attempts+1 is the new count in
	// both places.
	_, err := handlers.TheDb().Exec(ctx,
		"UPDATE account_transfer_codes SET failed_attempts=failed_attempts+1,"+
			" locked_until=CASE WHEN failed_attempts+1>=$1 THEN $2 ELSE locked_until END"+
			" WHERE code_hash=$3;",
		kMaxFailedPasswords, now+kLockSeconds, codeHash)
	return err
}

// verifyCode: verifyCode(typedCode, password, forTransfer), validates a code and a password.
// Check applies the lock and the expiry; Transfer forgives what a recent Check has already
// validated, and only that. A malformed code is rejected without derivation; an unknown code
// costs a dummy derivation.
func verifyCode(ctx context.Context, typedCode, password string, forTransfer bool) (codeVerdict, error) {
	code, ok := account.NormalizeTransferCode(typedCode)
	if !ok {
		return codeVerdict{err: kBadCodeMessage}, nil
	}
	codeHash := account.TransferCodeHash(code)
	d := handlers.TheDb()
	rows, err := d.Exec(ctx,
		"SELECT user_id, password_hash, expires_at, locked_until, last_check_ok_at, failed_attempts"+
			" FROM account_transfer_codes WHERE code_hash=$1;", codeHash)
	if err != nil {
		return codeVerdict{}, err
	}
	if rows.Empty() {
		if !dummyDerivation(password) {
			return busyVerdict(), nil
		}
		return codeVerdict{err: kBadCodeMessage}, nil
	}

	row := rows.At(0)
	now := transferNow()
	expiresAt := row.Int64("expires_at")
	lastCheckOk := row.Int64("last_check_ok_at")
	checkedRecently := lastCheckOk != 0 && now-lastCheckOk <= kTransferGraceSeconds

	// Intended deviation (review 127, 2-02): the lock is forgiven only as long as the failures
	// counted since the Check (which resets them to zero) stay under kMaxFailedPasswords. The
	// C++ forgave it to any requester during the 15 minutes, whatever the number of tries.
	forgiveLock := forTransfer && checkedRecently && row.Int64("failed_attempts") < kMaxFailedPasswords
	if row.Int64("locked_until") > now && !forgiveLock {
		return codeVerdict{err: kLockedMessage}, nil
	}
	live := expiresAt == 0 || now <= expiresAt
	if forTransfer {
		live = expiresAt == 0 || now <= expiresAt+kTransferGraceSeconds || checkedRecently
	}
	if !live {
		return codeVerdict{err: kExpiredMessage}, nil
	}

	stored := row.String("password_hash")
	passwordOk, ran := offLoop(func() bool { return account.VerifyTransferPassword(password, stored) })
	if !ran {
		return busyVerdict(), nil
	}
	if !passwordOk {
		if err := recordWrongPassword(ctx, codeHash, transferNow()); err != nil {
			return codeVerdict{}, err
		}
		return codeVerdict{err: kBadCodeMessage}, nil
	}

	if !forTransfer {
		if _, err := d.Exec(ctx,
			"UPDATE account_transfer_codes SET failed_attempts=0, last_check_ok_at=$1 WHERE code_hash=$2;",
			transferNow(), codeHash); err != nil {
			return codeVerdict{}, err
		}
	}
	return codeVerdict{userID: row.String("user_id"), codeHash: codeHash}, nil
}

// verifyAccount: Go extension (accounts, docs/accounts.md), verifyCode for a username typed in
// place of the Transfer ID. Same validation as for a code:
//   - a malformed username is rejected without derivation (its rule is public);
//   - an unknown username costs a dummy derivation and gets the rejection of a wrong
//     password: no existence oracle;
//   - the account locks after MaxFailedPasswords failures (kAccountLockedMessage);
//     Transfer forgives the lock after a recent Check, and only that.
//
// A username does not expire and is not consumed: it will serve again on the next phone.
func verifyAccount(ctx context.Context, typed, password string, forTransfer bool) (codeVerdict, error) {
	_, key, ok := playeraccount.NormalizeUsername(typed)
	if !ok {
		return codeVerdict{err: kBadCodeMessage}, nil
	}
	d := handlers.TheDb()
	acc, err := playeraccount.FindByUsername(ctx, d, key)
	if err != nil {
		return codeVerdict{}, err
	}
	if acc == nil {
		if !dummyDerivation(password) {
			return busyVerdict(), nil
		}
		return codeVerdict{err: kBadCodeMessage}, nil
	}

	now := transferNow()
	checkedRecently := acc.LastCheckOkAt != 0 && now-acc.LastCheckOkAt <= kTransferGraceSeconds
	verdict, err := playeraccount.Verify(ctx, d, acc, password, now, forTransfer && checkedRecently)
	if err != nil {
		return codeVerdict{}, err
	}
	switch verdict {
	case playeraccount.Locked:
		return codeVerdict{err: kAccountLockedMessage}, nil
	case playeraccount.Busy:
		logWarn("Transfer: KDF queue full, request refused")
		return busyVerdict(), nil
	case playeraccount.WrongPassword:
		return codeVerdict{err: kBadCodeMessage}, nil
	}
	if !forTransfer {
		if err := playeraccount.CheckSucceeded(ctx, d, acc.UserID, transferNow()); err != nil {
			return codeVerdict{}, err
		}
	}
	return codeVerdict{userID: acc.UserID, accountHash: acc.PasswordHash}, nil
}

// judgeAttempt validates a Check or a Transfer under the limits of the client address
// (transfer_limits.go, Go extension of review 127), then under the requester's failure budget
// (judgeRequester). Without an address in the context, only the requester's budget counts,
// like the C++.
func judgeAttempt(ctx context.Context, requester, kind string, li *packets.TransferLoginInfoReq, forTransfer bool) (codeVerdict, error) {
	addr := account.ClientAddr(ctx)
	if addr == "" {
		return judgeRequester(ctx, requester, kind, li, forTransfer)
	}
	switch transferAddrs.begin(addr, transferNow()) {
	case addrExhausted:
		logWarn("Transfer: too many failures from this address, request refused")
		return codeVerdict{err: kRateLimitedMessage}, nil
	case addrBusy:
		logWarn("Transfer: an attempt from this address is already being judged, request refused")
		return busyVerdict(), nil
	}
	// A panic (database error, caught by guarded) counts as a failure and frees the
	// address's place.
	failed := true
	defer func() { transferAddrs.end(addr, failed, transferNow()) }()
	verdict, err := judgeRequester(ctx, requester, kind, li, forTransfer)
	failed = err != nil || !verdict.ok()
	return verdict, err
}

// judgeRequester validates a Check or a Transfer under the requester's failure budget: the
// attempt is opened (as a failure) before the budget and before the derivation, then settled
// by the verdict.
func judgeRequester(ctx context.Context, requester, kind string, li *packets.TransferLoginInfoReq, forTransfer bool) (codeVerdict, error) {
	attemptID, err := openAttempt(ctx, requester, kind)
	if err != nil {
		return codeVerdict{}, err
	}
	exhausted, err := failuresExhausted(ctx, requester)
	if err != nil {
		return codeVerdict{}, err
	}
	if exhausted {
		if err := dropAttempt(ctx, attemptID); err != nil {
			return codeVerdict{}, err
		}
		return codeVerdict{err: kRateLimitedMessage}, nil
	}
	verify := verifyCode
	if !playeraccount.IsTransferCodeInput(li.TransferCode) {
		// Go extension (accounts): a username, under the same failure budget.
		verify = verifyAccount
	}
	verdict, err := verify(ctx, li.TransferCode, li.Password, forTransfer)
	if err != nil {
		return codeVerdict{}, err
	}
	if verdict.busy {
		err = dropAttempt(ctx, attemptID)
	} else if verdict.ok() {
		err = settleAttempt(ctx, attemptID)
	}
	return verdict, err
}

// ---------------------------------------------------------------- Issue

// storeNewCode stores a new code for userId (replaces the previous one and its lock) and
// returns the plain text. A collision is looked for rather than caught: drogon rolls back
// the whole transaction on a failed query.
func storeNewCode(ctx context.Context, tx *db.Tx, userID, passwordHash string, now, expiresAt int64) (string, error) {
	for attempt := 0; attempt < kIssueCodeTries; attempt++ {
		code := account.NewTransferCode()
		codeHash := account.TransferCodeHash(code)
		taken, err := tx.Exec(ctx,
			"SELECT 1 FROM account_transfer_codes WHERE code_hash=$1 AND user_id<>$2;", codeHash, userID)
		if err != nil {
			return "", err
		}
		if !taken.Empty() {
			continue
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO account_transfer_codes(user_id, code_hash, password_hash, issued_at, expires_at,"+
				" failed_attempts, locked_until, last_check_ok_at) VALUES($1,$2,$3,$4,$5,0,0,0)"+
				" ON CONFLICT(user_id) DO UPDATE SET code_hash=excluded.code_hash,"+
				" password_hash=excluded.password_hash, issued_at=excluded.issued_at,"+
				" expires_at=excluded.expires_at, failed_attempts=0, locked_until=0, last_check_ok_at=0;",
			userID, codeHash, passwordHash, now, expiresAt); err != nil {
			return "", err
		}
		return code, nil
	}
	return "", runtimeError("no free transfer code after several tries")
}

func issueCode(ctx context.Context, json string) (handlers.HandleResult, error) {
	var req packets.TransferCodeIssueReq
	if handlers.ReadRequest("TransferCodeIssue", json, &req) != nil {
		return handlers.RefuseToRetry(kServerErrorMessage, "unreadable request"), nil
	}
	li := &req.LoginInfo

	session, err := resolveSession(ctx, li.GumiLiveUserid, li.GumiLiveToken)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if session == nil || session.userID == "" {
		return handlers.RefuseToRetry(kNoSessionMessage, "no session or no account"), nil
	}
	if playeraccount.IsShopPassword(li.Password) && playeraccount.ShopPageEnabled() {
		// Go extension (shop, batch B5): the Gems button of the patched client --shop. Page
		// disabled (BF_SHOP=false): the rest rejects it (ValidTransferPassword), like the C++.
		return issueShopPage(ctx, session)
	}
	if li.Password == "" {
		// Go extension (accounts): this is how the patched client opens the Account page; the
		// original screen requires 4 to 12 characters and never sends an empty password.
		return issueAccountPage(ctx, session)
	}
	if !account.ValidTransferPassword(li.Password) {
		return handlers.RefuseToRetry(kBadPasswordMessage), nil
	}
	attemptID, err := openAttempt(ctx, session.gumiUserID, "issue")
	if err != nil {
		return handlers.HandleResult{}, err
	}
	exhausted, err := issuesExhausted(ctx, session.gumiUserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if exhausted {
		if err := dropAttempt(ctx, attemptID); err != nil {
			return handlers.HandleResult{}, err
		}
		return handlers.RefuseToRetry(kRateLimitedMessage), nil
	}

	iterations := kdfIterations()
	password := li.Password
	passwordHash, ran := offLoop(func() string { return account.HashTransferPassword(password, iterations) })
	if !ran {
		if err := dropAttempt(ctx, attemptID); err != nil {
			return handlers.HandleResult{}, err
		}
		return handlers.RefuseToRetry(kRateLimitedMessage, "KDF queue full"), nil
	}

	now := transferNow()
	ttlDays := int64(theCache().ServerConfig().TransferCodeTtlDays)
	expiresAt := int64(0)
	if ttlDays != 0 {
		expiresAt = now + ttlDays*86400
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var code string
	if err := catchRollback(tx, func() error {
		var err error
		code, err = storeNewCode(ctx, tx, session.userID, passwordHash, now, expiresAt)
		return err
	}); err != nil {
		tx.Release()
		return handlers.HandleResult{}, err
	}
	if !gme.CommitTransaction(tx) {
		return handlers.RefuseToRetry(kServerErrorMessage, "issue commit failed"), nil
	}
	if err := settleAttempt(ctx, attemptID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("TransferCodeIssue: new code for user " + session.userID)

	var resp packets.TransferCodeIssueResp
	resp.SignalKey.Key = kTransferSignalKey
	resp.Issued.TransferCode = code
	resp.Issued.Password = li.Password
	resp.Issued.CodeExpireDate = packets.I64Str(expiresAt)
	return handlers.SuccessPacket(&resp), nil
}

// issueAccountPage: Go extension (accounts, docs/accounts.md). A new token for the Account
// page, bound to the session's player and valid for 15 minutes, and the response of a
// successful issue whose expiry date field (iyJH5k6p) carries the absolute address of the
// page, <base>/bf/web/account?t=<token>. No code is issued: Transfer ID and password are
// empty, and the issue budget is not touched (the token table keeps five live tokens per
// player).
func issueAccountPage(ctx context.Context, session *transferSession) (handlers.HandleResult, error) {
	base, err := playeraccount.PageBase(handlers.RequestHost(ctx))
	if err != nil {
		return handlers.RefuseToRetry(kServerErrorMessage, err.Error()), nil
	}
	token, err := playeraccount.NewPageToken(ctx, handlers.TheDb(), session.userID, transferNow())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("TransferCodeIssue: account page for user " + session.userID)

	var resp packets.TransferAccountPageResp
	resp.SignalKey.Key = kTransferSignalKey
	resp.Page.URL = playeraccount.PageURL(base, token)
	return handlers.SuccessPacket(&resp), nil
}

// issueShopPage: Go extension (shop, batch B5, docs/web/shop.md § 9). The Gems button of
// the patched client --shop: like issueAccountPage (new Account page token, 15 minutes, no
// code issued, issue budget intact), but the address of the shop page,
// <base>/bf/web/shop?t=<token>. The password of the response stays empty: the client stores it
// in UserInfo, from which "#shop" (or "#boutique") disappears (the patch empties it too).
func issueShopPage(ctx context.Context, session *transferSession) (handlers.HandleResult, error) {
	base, err := playeraccount.PageBase(handlers.RequestHost(ctx))
	if err != nil {
		return handlers.RefuseToRetry(kServerErrorMessage, err.Error()), nil
	}
	token, err := playeraccount.NewPageToken(ctx, handlers.TheDb(), session.userID, transferNow())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("TransferCodeIssue: shop page for user " + session.userID)

	var resp packets.TransferAccountPageResp
	resp.SignalKey.Key = kTransferSignalKey
	resp.Page.URL = playeraccount.ShopPageURL(base, token)
	return handlers.SuccessPacket(&resp), nil
}

// ---------------------------------------------------------------- Check

func checkCode(ctx context.Context, json string) (handlers.HandleResult, error) {
	var req packets.TransferCodeCheckReq
	if handlers.ReadRequest("TransferCodeCheck", json, &req) != nil {
		return handlers.RefuseToRetry(kServerErrorMessage, "unreadable request"), nil
	}
	li := &req.LoginInfo

	session, err := resolveSession(ctx, li.GumiLiveUserid, li.GumiLiveToken)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	requester := requesterOf(session, li.DeviceID)
	verdict, err := judgeAttempt(ctx, requester, "check", li, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !verdict.ok() {
		return handlers.RefuseToRetry(verdict.err, "requester "+requester), nil
	}
	if session != nil && verdict.userID == session.userID {
		return handlers.RefuseToRetry(kOwnCodeMessage), nil
	}

	target, err := handlers.TheDb().Exec(ctx,
		"SELECT id, username, level, model_change_count FROM user_info WHERE id=$1;", verdict.userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if target.Empty() {
		return handlers.RefuseToRetry(kServerErrorMessage, "code for a missing user "+verdict.userID), nil
	}

	var resp packets.TransferCodeCheckResp
	resp.SignalKey.Key = kTransferSignalKey
	row := target.At(0)
	resp.Target.UserID = row.String("id")
	resp.Target.HandleName = row.String("username")
	resp.Target.Level = packets.I32Str(row.Int32("level"))
	resp.Target.ModelChangeCount = packets.I32Str(row.Int32("model_change_count"))
	resp.Target.ContactID = ""
	return handlers.SuccessPacket(&resp), nil
}

// ---------------------------------------------------------------- Transfer

// claimKey is ClaimKey, the digest of the advertising id of a Transfer when it identifies a
// device (neither empty, nor the all-zero id). altHash (Go extension, accounts) is the digest
// of the other id of the request, when it is usable and different; empty otherwise.
type claimKey struct{ vidHash, altHash string }

func (c claimKey) usable() bool { return c.vidHash != "" }

// claimIDOf returns the advertising id (6K7LToCD), otherwise Ma5GnU0H. In the original
// client, Ma5GnU0H is the same advertising id (getDeviceID). Go extension (accounts,
// docs/accounts.md § 2.6): the patched client --accounts puts altvid there, the install id that
// the next login also sends; it serves when the advertising id is not usable (deleted,
// limited tracking: only zeros), the only case where the choice differs from the C++.
func claimIDOf(li *packets.TransferLoginInfoReq) string {
	switch {
	case usableClientID(li.AdvertisingID):
		return li.AdvertisingID
	case usableClientID(li.DeviceID):
		return li.DeviceID
	case li.AdvertisingID != "":
		return li.AdvertisingID
	}
	return li.DeviceID
}

// claimKeyOf returns the digests a sessionless Transfer reserves the device by. Two, with the
// patched client: the advertising id alone is not enough, since the next login may bring
// another one (without an answer from Google Play services, the client sends android_id in
// its place, docs/accounts.md § 2.6). altvid does not change until the data is cleared.
func claimKeyOf(li *packets.TransferLoginInfoReq) claimKey {
	id := claimIDOf(li)
	if !usableClientID(id) {
		return claimKey{}
	}
	claim := claimKey{vidHash: account.Sha256Hex("vid:" + id)}
	if li.DeviceID != id && usableClientID(li.DeviceID) {
		claim.altHash = account.Sha256Hex("vid:" + li.DeviceID)
	}
	return claim
}

// alreadyTransferred reports whether this exact Transfer has already succeeded (the client
// resends after a lost response, and the code has then disappeared). Through the session
// (path A) or through the claimed advertising id (path B).
func alreadyTransferred(ctx context.Context, li *packets.TransferLoginInfoReq, claim claimKey) (bool, error) {
	tokenHash := ""
	if li.GumiLiveToken != "" {
		tokenHash = account.Sha256Hex(li.GumiLiveToken)
	}
	rows, err := handlers.TheDb().Exec(ctx,
		"SELECT 1 FROM account_transfers WHERE created_at>$1 AND to_user_id=$2"+
			" AND ((from_gumi_user_id=$3 AND from_token_hash=$4) OR claim_vid_hash=$5) LIMIT 1;",
		transferNow()-kReplayWindowSeconds, li.UserID,
		li.GumiLiveUserid, tokenHash, claim.vidHash)
	if err != nil {
		return false, err
	}
	// '' matches no stored id, token digest or identifier digest.
	return !rows.Empty(), nil
}

// moveDeviceKey: path A, the requester has a session linked to a device: its device key
// moves to the target's gumi user (order imposed by the unique index).
func moveDeviceKey(ctx context.Context, tx *db.Tx, session *transferSession, targetGumiID, targetUserID string, now int64) error {
	if _, err := tx.Exec(ctx,
		"UPDATE gumi_live_users SET device_key=NULL, token_hash=NULL, unbound_at=$1 WHERE id=$2;",
		now, session.gumiUserID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		"UPDATE gumi_live_users SET device_key=$1, token_hash=NULL, unbound_at=0, last_login_at=$2 WHERE id=$3;",
		session.deviceKey, now, targetGumiID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx,
		"INSERT INTO account_transfers(from_gumi_user_id, from_user_id, from_token_hash, claim_vid_hash,"+
			" to_gumi_user_id, to_user_id, via, created_at) VALUES($1,$2,$3,NULL,$4,$5,'session',$6);",
		session.gumiUserID, session.userID, session.tokenHash, targetGumiID, targetUserID, now)
	return err
}

// leaveDeviceClaim: path B, no linked session (new install): a reservation that the device's
// next login honours through one of its ids, and the target's current session ends. The rows
// of one transfer share their target and their date: the login deletes them together.
func leaveDeviceClaim(ctx context.Context, tx *db.Tx, session *transferSession, claim claimKey,
	targetGumiID, targetUserID string, now int64) error {
	ttl := int64(theCache().ServerConfig().TransferClaimTtlSeconds)
	for _, hash := range [...]string{claim.vidHash, claim.altHash} {
		if hash == "" {
			continue
		}
		if _, err := tx.Exec(ctx,
			"INSERT OR REPLACE INTO transfer_device_claims(vid_hash, to_gumi_user_id, created_at, expires_at)"+
				" VALUES($1,$2,$3,$4);", hash, targetGumiID, now, now+ttl); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE gumi_live_users SET token_hash=NULL WHERE id=$1;", targetGumiID); err != nil {
		return err
	}

	// NULL, not '', without a session: the audit row says so.
	var fromGumiID *string
	fromUserID := ""
	var fromTokenHash *string
	if session != nil {
		fromGumiID = &session.gumiUserID
		fromUserID = session.userID
		fromTokenHash = session.tokenHash
	}
	_, err := tx.Exec(ctx,
		"INSERT INTO account_transfers(from_gumi_user_id, from_user_id, from_token_hash, claim_vid_hash,"+
			" to_gumi_user_id, to_user_id, via, created_at) VALUES($1,$2,$3,$4,$5,$6,'claim',$7);",
		fromGumiID, fromUserID, fromTokenHash, claim.vidHash, targetGumiID, targetUserID, now)
	return err
}

type commitOutcome int

const (
	commitDone     commitOutcome = iota
	commitCodeGone               // the code was consumed (or replaced) after verifyCode
	commitFailed
)

// commitTransfer moves the account in one transaction. The code is consumed FIRST, by the
// exact digest that verifyCode accepted. Go extension (accounts): for a username, nothing is
// consumed, but the account must still have the password that verifyAccount accepted
// (neither deleted nor changed in the meantime); and the Account page tokens of the moved
// account no longer work, whatever the path.
func commitTransfer(ctx context.Context, session *transferSession, claim claimKey,
	targetGumiID, targetUserID string, verdict codeVerdict) (commitOutcome, error) {
	now := transferNow()
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return commitFailed, err
	}
	gone := false
	if err := catchRollback(tx, func() error {
		if verdict.codeHash != "" {
			consumed, err := tx.Exec(ctx,
				"DELETE FROM account_transfer_codes WHERE user_id=$1 AND code_hash=$2;", targetUserID, verdict.codeHash)
			if err != nil {
				return err
			}
			if consumed.AffectedRows() != 1 {
				_ = tx.Rollback()
				gone = true
				return nil
			}
		} else {
			held, err := tx.Exec(ctx,
				"SELECT 1 FROM player_accounts WHERE user_id=$1 AND password_hash=$2;", targetUserID, verdict.accountHash)
			if err != nil {
				return err
			}
			if held.Empty() {
				_ = tx.Rollback()
				gone = true
				return nil
			}
		}
		if session != nil && session.deviceKey != nil {
			if err := moveDeviceKey(ctx, tx, session, targetGumiID, targetUserID, now); err != nil {
				return err
			}
		} else if err := leaveDeviceClaim(ctx, tx, session, claim, targetGumiID, targetUserID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET model_change_count=model_change_count+1 WHERE id=$1;", targetUserID); err != nil {
			return err
		}
		return playeraccount.RevokePageTokens(ctx, tx, targetUserID)
	}); err != nil {
		tx.Release()
		return commitFailed, err
	}
	if gone {
		tx.Release()
		return commitCodeGone, nil
	}
	if gme.CommitTransaction(tx) {
		return commitDone, nil
	}
	return commitFailed, nil
}

func transferAccount(ctx context.Context, json string) (handlers.HandleResult, error) {
	var req packets.TransferReq
	if handlers.ReadRequest("Transfer", json, &req) != nil {
		return handlers.RefuseToRetry(kServerErrorMessage, "unreadable request"), nil
	}
	li := &req.LoginInfo
	claim := claimKeyOf(li)

	var resp packets.TransferResp
	resp.SignalKey.Key = kTransferSignalKey
	replayed, err := alreadyTransferred(ctx, li, claim)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if replayed {
		logInfo("Transfer: repeated request for user " + li.UserID + " answered from the audit trail")
		return handlers.SuccessPacket(&resp), nil
	}

	session, err := resolveSession(ctx, li.GumiLiveUserid, li.GumiLiveToken)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	requester := requesterOf(session, claimIDOf(li))
	verdict, err := judgeAttempt(ctx, requester, "transfer", li, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !verdict.ok() {
		return handlers.RefuseToRetry(verdict.err, "requester "+requester), nil
	}
	if li.UserID != verdict.userID {
		logWarn("Transfer: client named user " + li.UserID + " but the code belongs to " +
			verdict.userID + "; the code wins")
	}
	if session != nil && verdict.userID == session.userID {
		return handlers.RefuseToRetry(kOwnCodeMessage), nil
	}

	target, err := handlers.TheDb().Exec(ctx,
		"SELECT gumi_user_id FROM user_info WHERE id=$1;", verdict.userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	targetGumiID := ""
	if !target.Empty() {
		targetGumiID = target.At(0).String("gumi_user_id")
	}
	if targetGumiID == "" || (session != nil && targetGumiID == session.gumiUserID) {
		return handlers.RefuseToRetry(kServerErrorMessage, "no gumi user for "+verdict.userID), nil
	}
	if (session == nil || session.deviceKey == nil) && !claim.usable() {
		return handlers.RefuseToRetry(kNoSessionMessage, "no session and no usable advertising id"), nil
	}

	if session != nil && session.deviceKey != nil && session.userID != "" {
		logWarn("Transfer: gumi user " + session.gumiUserID + " leaves its account " +
			session.userID + " unbound; only an admin can restore it")
	}
	outcome, err := commitTransfer(ctx, session, claim, targetGumiID, verdict.userID, verdict)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	switch outcome {
	case commitCodeGone:
		// A simultaneous duplicate of this same request committed: replay response. Any
		// other lost the race for the code (or, for a username, the password changed).
		replayed, err := alreadyTransferred(ctx, li, claim)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if replayed {
			return handlers.SuccessPacket(&resp), nil
		}
		why := "code consumed by a concurrent transfer"
		if verdict.codeHash == "" {
			why = "account changed by a concurrent request"
		}
		return handlers.RefuseToRetry(kBadCodeMessage, why), nil
	case commitFailed:
		return handlers.RefuseToRetry(kServerErrorMessage, "transfer commit failed"), nil
	}
	where := "to a device claim"
	if session != nil && session.deviceKey != nil {
		where = "to the requesting device"
	}
	if verdict.codeHash == "" {
		where += " (username)"
	}
	logInfo("Transfer: user " + verdict.userID + " moved " + where)
	// Go extension (push notifications): the old device no longer receives anything; the new
	// one registers at its Initialize.
	push.ForgetUser(ctx, handlers.TheDb(), verdict.userID)
	return handlers.SuccessPacket(&resp), nil
}

// guarded runs a transfer handler, every failure turned into a retry rejection (nothing must
// escape: see the file header).
func guarded(ctx context.Context, name string, body func(context.Context, string) (handlers.HandleResult, error), json string) (result handlers.HandleResult, err error) {
	refuse := func(what string, isDb bool) {
		if isDb {
			logError(name + ": database error: " + what)
		} else {
			logError(name + ": " + what)
		}
		result, err = handlers.RefuseToRetry(kServerErrorMessage, what), nil
	}
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case runtime.Error:
				panic(r) // undefined behaviour in C++, not an exception
			case *db.Error:
				refuse(e.Msg, true)
			case *util.Exception:
				refuse(e.What, false)
			case error:
				refuse(e.Error(), false)
			default:
				panic(r)
			}
		}
	}()
	result, err = body(ctx, json)
	if err != nil {
		var dbErr *db.Error
		if errors.As(err, &dbErr) {
			refuse(dbErr.Msg, true)
		} else {
			refuse(err.Error(), false)
		}
	}
	return result, err
}

// TransferCodeIssue is HANDLEF(TransferCodeIssue).
func TransferCodeIssue(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	return guarded(ctx, "TransferCodeIssue", issueCode, json)
}

// TransferCodeCheck is HANDLEF(TransferCodeCheck).
func TransferCodeCheck(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	return guarded(ctx, "TransferCodeCheck", checkCode, json)
}

// Transfer is HANDLEF(Transfer).
func Transfer(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	return guarded(ctx, "Transfer", transferAccount, json)
}
