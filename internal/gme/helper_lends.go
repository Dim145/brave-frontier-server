package gme

// Port of gme/common/HelperLends.hpp: the Honor earned by LENDING a helper, when another
// player completes a quest with the unit. Limits chosen by the server: real accounts only,
// never oneself, once per borrower, lender and game day, at most KLendHonorDailyCap per day
// and per lender.

import (
	"context"
	"fmt"
)

// KLendHonorDailyCap is kLendHonorDailyCap, a lender's lending Honor per game day.
const KLendHonorDailyCap int32 = 300

// KMaxHonorPoints is kMaxHonorPoints, the Honor cap (DefineMst max_friend_point).
const KMaxHonorPoints int32 = 999999

// KLendHistoryDays is kLendHistoryDays, the age beyond which lending rows are deleted.
const KLendHistoryDays int32 = 7

// LendHonorRate is lendHonorRate(mutualFriends), what the lender earns: the rate promised by
// the borrower's card.
func LendHonorRate(mutualFriends bool) int32 {
	if mutualFriends {
		return KHonorPerFriendHelper
	}
	return KHonorPerNormalHelper
}

// CreditHelperLender, creditHelperLender(borrowerId, lenderId, mutualFriends), credits the
// owner of the borrowed helper for a completed quest, in ITS OWN transaction on TheDb(): to
// be called after MissionEnd's transaction is closed. Returns the credited Honor (0 if there
// is nothing to pay).
func CreditHelperLender(ctx context.Context, borrowerID, lenderID string, mutualFriends bool) (int32, error) {
	if !BorrowedHelper(lenderID) || lenderID == borrowerID || len(lenderID) > 32 {
		return 0, nil
	}
	if isReal, err := IsRealPlayer(ctx, TheDb(), lenderID); err != nil || !isReal {
		return 0, err
	}

	// A single clock read for the day key and the timestamp.
	now := UnixNow()
	day := DayKey(DayOf(DayClockGifts, now))

	transaction, err := NewTransaction(ctx, TheDb())
	if err != nil {
		return 0, err
	}
	defer transaction.Release()

	// Rows dated AFTER today count as today's (GameDay.hpp).
	used, err := transaction.Exec(ctx,
		"SELECT COALESCE(SUM(honor), 0) AS n FROM user_helper_lends WHERE user_id = $1 AND day >= $2;",
		lenderID, day)
	if err != nil {
		return 0, err
	}
	spent := int32(0)
	if !used.Empty() {
		spent = used.At(0).Int32("n")
	}
	amount := min(LendHonorRate(mutualFriends), KLendHonorDailyCap-spent)
	if amount <= 0 {
		return 0, nil
	}

	// The row FIRST: it is the once-per-day guard.
	row, err := transaction.Exec(ctx,
		"INSERT OR IGNORE INTO user_helper_lends (user_id, borrower_id, day, honor, created_at)"+
			" SELECT $1, $2, $3, $4, $5 WHERE NOT EXISTS (SELECT 1 FROM user_helper_lends"+
			" WHERE user_id = $1 AND borrower_id = $2 AND day > $3);",
		lenderID, borrowerID, day, amount, now)
	if err != nil {
		return 0, err
	}
	if row.AffectedRows() == 0 {
		return 0, nil
	}

	if _, err := transaction.Exec(ctx,
		"UPDATE user_info SET friend_points = MIN(friend_points + $1, $2) WHERE id = $3;",
		amount, KMaxHonorPoints, lenderID); err != nil {
		return 0, err
	}

	// TROPHY 100090 (Honor earned), as MissionEnd counts the borrower's.
	if _, err := transaction.Exec(ctx,
		"INSERT INTO user_team_archive (user_id, friend_p_get) VALUES ($1, $2)"+
			" ON CONFLICT(user_id) DO UPDATE SET friend_p_get = friend_p_get + excluded.friend_p_get;",
		lenderID, amount); err != nil {
		return 0, err
	}

	if _, err := transaction.Exec(ctx,
		"DELETE FROM user_helper_lends WHERE user_id = $1 AND day < date($2, $3);",
		lenderID, day, "-"+itoa(KLendHistoryDays)+" day"); err != nil {
		return 0, err
	}

	friends := " (not friends)"
	if mutualFriends {
		friends = " (friends)"
	}
	Logger().Info(fmt.Sprintf("creditHelperLender: %s earned %d Honor for lending to %s%s, %d/%d today",
		lenderID, amount, borrowerID, friends, spent+amount, KLendHonorDailyCap))
	return amount, nil
}
