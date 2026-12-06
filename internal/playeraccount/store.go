package playeraccount

import (
	"context"
	"errors"

	"bfserver/internal/db"
)

// takeWriteLock is gme::kTakeWriteLock, the first query of a write transaction (like
// gme.NewTransaction; the package does not import internal/gme).
const takeWriteLock = "UPDATE migration_status SET hash = hash WHERE 0;"

// Storage rejections (the caller translates them for the player or the admin).
var (
	ErrNoPlayer      = errors.New("playeraccount: unknown player")
	ErrHasAccount    = errors.New("playeraccount: this player already has an account")
	ErrNoAccount     = errors.New("playeraccount: this player has no account")
	ErrUsernameTaken = errors.New("playeraccount: username already taken")
	ErrChanged       = errors.New("playeraccount: account changed in the meantime")
)

// Account is a row of player_accounts.
type Account struct {
	UserID         string // user_info.id, one account per player
	Username       string // the username as typed
	UsernameKey    string // the username in lowercase, unique
	PasswordHash   string // pbkdf2-sha256$<iterations>$<salt>$<key>
	CreatedAt      int64
	UpdatedAt      int64
	FailedAttempts int64 // wrong passwords since the last correct one
	LockedUntil    int64 // lock (Unix seconds), 0: none
	LastCheckOkAt  int64 // last successful TransferCodeCheck (Transfer forgives the lock afterwards)
}

func readAccount(res db.Result) (acc *Account, err error) {
	defer db.Recover(&err)
	if res.Empty() {
		return nil, nil
	}
	row := res.At(0)
	return &Account{
		UserID:         row.String("user_id"),
		Username:       row.String("username"),
		UsernameKey:    row.String("username_key"),
		PasswordHash:   row.String("password_hash"),
		CreatedAt:      row.Int64("created_at"),
		UpdatedAt:      row.Int64("updated_at"),
		FailedAttempts: row.Int64("failed_attempts"),
		LockedUntil:    row.Int64("locked_until"),
		LastCheckOkAt:  row.Int64("last_check_ok_at"),
	}, nil
}

// Get returns the account of player userID, nil if they have none.
func Get(ctx context.Context, d db.Database, userID string) (*Account, error) {
	res, err := d.Exec(ctx,
		"SELECT user_id, username, username_key, password_hash, created_at, updated_at,"+
			" failed_attempts, locked_until, last_check_ok_at FROM player_accounts WHERE user_id=$1;", userID)
	if err != nil {
		return nil, err
	}
	return readAccount(res)
}

// FindByUsername returns the account whose username key (NormalizeUsername) is key, nil
// otherwise.
func FindByUsername(ctx context.Context, d db.Database, key string) (*Account, error) {
	res, err := d.Exec(ctx,
		"SELECT user_id, username, username_key, password_hash, created_at, updated_at,"+
			" failed_attempts, locked_until, last_check_ok_at FROM player_accounts WHERE username_key=$1;", key)
	if err != nil {
		return nil, err
	}
	return readAccount(res)
}

// inTx runs a write transaction (write lock taken first); a panic from an internal/db
// getter becomes the returned error.
func inTx(ctx context.Context, d db.Database, fn func(tx *db.Tx) error) (err error) {
	defer db.Recover(&err)
	return db.RunInTx(ctx, d, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, takeWriteLock); err != nil {
			return err
		}
		return fn(tx)
	})
}

// Create creates the account of player userID (displayed username username, key key,
// password already hashed). Rejections: ErrNoPlayer, ErrHasAccount (one account per
// player), ErrUsernameTaken. Everything is checked in the transaction: two simultaneous
// creations make only one.
func Create(ctx context.Context, d db.Database, userID, username, key, passwordHash string, now int64) error {
	return inTx(ctx, d, func(tx *db.Tx) error {
		player, err := tx.Exec(ctx, "SELECT 1 FROM user_info WHERE id=$1;", userID)
		if err != nil {
			return err
		}
		if player.Empty() {
			return ErrNoPlayer
		}
		mine, err := tx.Exec(ctx, "SELECT 1 FROM player_accounts WHERE user_id=$1;", userID)
		if err != nil {
			return err
		}
		if !mine.Empty() {
			return ErrHasAccount
		}
		taken, err := tx.Exec(ctx, "SELECT 1 FROM player_accounts WHERE username_key=$1;", key)
		if err != nil {
			return err
		}
		if !taken.Empty() {
			return ErrUsernameTaken
		}
		_, err = tx.Exec(ctx,
			"INSERT INTO player_accounts(user_id, username, username_key, password_hash, created_at, updated_at,"+
				" failed_attempts, locked_until, last_check_ok_at) VALUES($1,$2,$3,$4,$5,$5,0,0,0);",
			userID, username, key, passwordHash, now)
		return err
	})
}

// currentHash returns the stored digest of userID's account, within the transaction;
// ErrNoAccount without an account, ErrChanged if oldHash is given and no longer matches.
func currentHash(ctx context.Context, tx *db.Tx, userID, oldHash string) error {
	cur, err := tx.Exec(ctx, "SELECT password_hash FROM player_accounts WHERE user_id=$1;", userID)
	if err != nil {
		return err
	}
	if cur.Empty() {
		return ErrNoAccount
	}
	if oldHash != "" && cur.At(0).String("password_hash") != oldHash {
		return ErrChanged
	}
	return nil
}

// SetPassword replaces the password of userID's account (newHash, already hashed) and
// lifts the lock. With oldHash, only if the stored digest is still the one the caller
// verified outside the transaction (derivation is slow): otherwise ErrChanged.
// Without oldHash (admin), whatever it is.
func SetPassword(ctx context.Context, d db.Database, userID, oldHash, newHash string, now int64) error {
	return inTx(ctx, d, func(tx *db.Tx) error {
		if err := currentHash(ctx, tx, userID, oldHash); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			"UPDATE player_accounts SET password_hash=$1, updated_at=$2, failed_attempts=0, locked_until=0"+
				" WHERE user_id=$3;", newHash, now, userID)
		return err
	})
}

// Rename sets a new username for userID's account (unique case-insensitively; the same
// username with different capitalisation is allowed). With oldHash, only if the verified
// password has not changed in the meantime (ErrChanged). Rejections: ErrNoAccount,
// ErrUsernameTaken.
func Rename(ctx context.Context, d db.Database, userID, username, key, oldHash string, now int64) error {
	return inTx(ctx, d, func(tx *db.Tx) error {
		if err := currentHash(ctx, tx, userID, oldHash); err != nil {
			return err
		}
		taken, err := tx.Exec(ctx, "SELECT user_id FROM player_accounts WHERE username_key=$1;", key)
		if err != nil {
			return err
		}
		if !taken.Empty() && taken.At(0).String("user_id") != userID {
			return ErrUsernameTaken
		}
		_, err = tx.Exec(ctx,
			"UPDATE player_accounts SET username=$1, username_key=$2, updated_at=$3 WHERE user_id=$4;",
			username, key, now, userID)
		return err
	})
}

// Delete removes userID's account; the player keeps their game. False if they had none.
func Delete(ctx context.Context, d db.Database, userID string) (bool, error) {
	deleted := false
	err := inTx(ctx, d, func(tx *db.Tx) error {
		cur, err := tx.Exec(ctx, "SELECT 1 FROM player_accounts WHERE user_id=$1;", userID)
		if err != nil || cur.Empty() {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM player_accounts WHERE user_id=$1;", userID); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	return deleted, err
}

// RecordFailure counts one more wrong password for userID's account; it locks for
// LockSeconds at the MaxFailedPasswords-th. The SET expressions read the old values:
// failed_attempts+1 is the new count in both places (same query as for a transfer
// code).
func RecordFailure(ctx context.Context, d db.Database, userID string, now int64) error {
	_, err := d.Exec(ctx,
		"UPDATE player_accounts SET failed_attempts=failed_attempts+1,"+
			" locked_until=CASE WHEN failed_attempts+1>=$1 THEN $2 ELSE locked_until END"+
			" WHERE user_id=$3;",
		MaxFailedPasswords, now+LockSeconds, userID)
	return err
}

// CheckSucceeded records that a TransferCodeCheck accepted the username and its
// password: failures reset, time noted (Transfer forgives the lock for the 15 minutes
// that follow, as for a code).
func CheckSucceeded(ctx context.Context, d db.Database, userID string, now int64) error {
	_, err := d.Exec(ctx,
		"UPDATE player_accounts SET failed_attempts=0, last_check_ok_at=$1 WHERE user_id=$2;", now, userID)
	return err
}

// ResetFailures records that the correct password was given (Account page): failures
// reset.
func ResetFailures(ctx context.Context, d db.Database, userID string) error {
	_, err := d.Exec(ctx, "UPDATE player_accounts SET failed_attempts=0 WHERE user_id=$1;", userID)
	return err
}
