package playeraccount

import (
	"context"
	"sync/atomic"

	"bfserver/internal/db"
)

// "Secure your account?" reminder (step 3, docs/accounts.md § 2.5): the patched client
// (--accounts) opens a Yes/No window on the home screen, once per session, when the field
// iyJH5k6p (code_expire_date) of the login block is "1". The server puts it there in the
// Initialize and UserInfo responses of a player who has no username yet. The original
// client stores this field (UserInfo::setCodeExpireDate) without ever reading it.
//
// BF_ACCOUNT_REMINDER disables it: the responses become those of the C++ again ("0"),
// which a bfdiff comparison against the oracle requires.

// ReminderSignal is the value of iyJH5k6p that requests the window.
const ReminderSignal = 1

// reminderOff: the reminder is enabled by default (BF_ACCOUNT_REMINDER not set).
var reminderOff atomic.Bool

// SetReminder sets BF_ACCOUNT_REMINDER.
func SetReminder(on bool) { reminderOff.Store(!on) }

// ReminderEnabled reports whether the reminder is enabled.
func ReminderEnabled() bool { return !reminderOff.Load() }

// NeedsReminder reports whether the reminder is enabled and player userID has no account
// (no username).
func NeedsReminder(ctx context.Context, d db.Database, userID string) (bool, error) {
	if !ReminderEnabled() || userID == "" {
		return false, nil
	}
	acc, err := Get(ctx, d, userID)
	if err != nil {
		return false, err
	}
	return acc == nil, nil
}
