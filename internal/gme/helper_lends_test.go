package gme

import (
	"testing"
)

func TestCreditHelperLender(t *testing.T) {
	d := newTestDB(t)
	SetDb(d)
	defer SetDb(nil)
	insertUser(t, d, "L", "GL", 1)
	insertUser(t, d, "B1", "G1", 1)
	exec(t, d, "UPDATE server_state SET value = 0;")
	if err := LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	freezeClock(t, utc(2026, 11, 7, 12, 0, 0))

	credit := func(borrower, lender string, friends bool) int32 {
		t.Helper()
		n, err := CreditHelperLender(ctx, borrower, lender, friends)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if credit("B1", "0", true) != 0 || credit("B1", "B1", true) != 0 || credit("B1", "npc", true) != 0 {
		t.Error("neither solo, nor oneself, nor NPC")
	}
	if credit("B1", "L", true) != KHonorPerFriendHelper || credit("B1", "L", true) != 0 {
		t.Error("once per borrower and per day")
	}
	// Cap of 300 per day: 50 already earned, then unknown borrowers at 10.
	exec(t, d, "UPDATE user_helper_lends SET honor = 295 WHERE user_id = 'L';")
	if credit("B2", "L", false) != 5 || credit("B3", "L", false) != 0 {
		t.Error("daily cap")
	}
	r := exec(t, d, "SELECT friend_points FROM user_info WHERE id = 'L';").At(0)
	if r.Int32("friend_points") != 55 {
		t.Errorf("lender's Honor = %d", r.Int32("friend_points"))
	}
	if n := exec(t, d, "SELECT friend_p_get FROM user_team_archive WHERE user_id = 'L';").At(0).Int32("friend_p_get"); n != 55 {
		t.Errorf("friend_p_get = %d", n)
	}
	// The next day: new counter; rows older than 7 days are purged.
	exec(t, d, "INSERT INTO user_helper_lends (user_id, borrower_id, day, honor) VALUES ('L', 'old', '2026-10-01', 1);")
	freezeClock(t, utc(2026, 11, 8, 12, 0, 0))
	if credit("B1", "L", false) != KHonorPerNormalHelper {
		t.Error("new day")
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_helper_lends WHERE borrower_id = 'old';").At(0).Int32("n"); n != 0 {
		t.Error("old row not purged")
	}
	if LendHonorRate(true) != 50 || LendHonorRate(false) != 10 {
		t.Error("LendHonorRate")
	}
}
