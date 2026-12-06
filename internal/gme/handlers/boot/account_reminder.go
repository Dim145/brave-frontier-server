package boot

// Go extension (accounts, step 3, docs/accounts.md § 2.5): the signal for the "Secure your
// account?" reminder of the patched client, in the login block of the Initialize and
// UserInfo responses.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
)

// applyAccountReminder: iyJH5k6p (code_expire_date) is "1" instead of the "0" of the C++
// when the reminder is active (BF_ACCOUNT_REMINDER) and the player has no username. The
// original client stores this field without reading it; the patched client then opens the
// window on the home screen. Without the reminder, or for a player who has a username, the
// block stays that of the C++.
func applyAccountReminder(ctx context.Context, d db.Database, userID string, info *packets.LoginInfoResp) error {
	need, err := playeraccount.NeedsReminder(ctx, d, userID)
	if err != nil {
		return err
	}
	if need {
		info.CodeExpireDate = packets.I32Str(playeraccount.ReminderSignal)
	}
	return nil
}
