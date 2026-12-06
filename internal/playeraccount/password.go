package playeraccount

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/server/account"
)

// Attempts at an account password: those of the transfer codes (kMaxFailedPasswords
// and kLockSeconds of internal/gme/handlers/boot). Failures count for the account,
// wherever they come from: login on another phone (TransferCodeCheck, Transfer) or old
// password on the Account page.
const (
	MaxFailedPasswords int64 = 10    // the account locks at this number of failures
	LockSeconds        int64 = 86400 // lock duration
)

// HashPassword returns the PBKDF2-HMAC-SHA256 digest of a password, with a new 16-byte
// salt, in the form of the transfer codes (account.HashTransferPassword). The derivation
// goes through the KDF queue of the transfer codes; false (nothing computed) if it is
// full.
func HashPassword(password string, iterations uint32) (string, bool) {
	return account.OffLoop(func() string { return account.HashTransferPassword(password, iterations) })
}

// VerifyPassword reports whether the password gives back the stored digest (constant-time
// comparison, iterations of the digest). ran is false if the KDF queue is full.
func VerifyPassword(password, stored string) (ok, ran bool) {
	return account.OffLoop(func() bool { return account.VerifyTransferPassword(password, stored) })
}

// Verdict is the validation of an account password.
type Verdict int

const (
	Accepted      Verdict = iota // correct password
	WrongPassword                // wrong: counted, the account locks at the tenth
	Locked                       // account locked: rejected without derivation
	Busy                         // KDF queue full: nothing validated, nothing counted
)

// Verify validates the password of account acc. A locked account is rejected without
// derivation, unless forgiveLock (Transfer after a recent Check, like the codes). A
// wrong password is counted (RecordFailure). The counter is not reset here: that is
// up to the caller (CheckSucceeded, ResetFailures).
//
// Review 127 (2-02): the forgiveness only holds while the failures counted since the
// Check (CheckSucceeded resets them) stay below MaxFailedPasswords. A username is not a
// secret: without this bound, any requester could try passwords without a lock during
// the 15 minutes after the holder's Check.
func Verify(ctx context.Context, d db.Database, acc *Account, password string, now int64, forgiveLock bool) (Verdict, error) {
	forgive := forgiveLock && acc.FailedAttempts < MaxFailedPasswords
	if acc.LockedUntil > now && !forgive {
		return Locked, nil
	}
	ok, ran := VerifyPassword(password, acc.PasswordHash)
	if !ran {
		return Busy, nil
	}
	if !ok {
		return WrongPassword, RecordFailure(ctx, d, acc.UserID, now)
	}
	return Accepted, nil
}
