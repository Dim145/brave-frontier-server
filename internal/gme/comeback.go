package gme

// Extension X29 (docs/intended-deviations.md, docs/web/gifts.md): the comeback gift. At the
// first login of a day (TouchLoginStreak), a player whose last login day is at least
// absent_days back finds the gifts of server/comeback_gift.json in their Presents box. Without
// the file, or with "enabled": false, TouchLoginStreak runs its statement as the C++ does.

import (
	"context"
	"fmt"

	"bfserver/internal/db"
	"bfserver/internal/forge"
)

// kLoginDayUpsert is TouchLoginStreak's statement: today's login counted once per local day.
const kLoginDayUpsert = "INSERT INTO user_team_archive (user_id, login_cnt, serial_login_day, last_login_day)" +
	" VALUES ($1, 1, 1, $2)" +
	" ON CONFLICT(user_id) DO UPDATE SET" +
	"   login_cnt        = login_cnt + 1," +
	"   serial_login_day = CASE WHEN last_login_day = $2 - 1" +
	"                          THEN serial_login_day + 1 ELSE 1 END," +
	"   last_login_day   = $2" +
	" WHERE last_login_day <> $2;"

// touchLoginDay counts today's login (kLoginDayUpsert). With a comeback gift in force, the
// read of the last login day, the statement and the gifts go in one transaction under the
// game's write lock: two logins at the same moment give the gift once, and the day counted
// is the day of the gift.
func touchLoginDay(ctx context.Context, database db.Database, identity UserIdentity, today int64) error {
	gift, ok := forge.GetComebackGift()
	if !ok {
		_, err := database.Exec(ctx, kLoginDayUpsert, identity.UserID, today)
		return err
	}
	tx, err := NewTransaction(ctx, database)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed { // an error: rolled back (a joined transaction with it, as any error there)
			_ = tx.Rollback()
		}
	}()
	rows, err := tx.Exec(ctx, "SELECT last_login_day FROM user_team_archive WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return err
	}
	last := int64(0) // 0: never counted (a new player), no gift
	if !rows.Empty() {
		last = rows.At(0).Int64("last_login_day")
	}
	if _, err := tx.Exec(ctx, kLoginDayUpsert, identity.UserID, today); err != nil {
		return err
	}
	if last > 0 && today-last >= gift.AbsentDays {
		for _, g := range gift.Gifts {
			kind, _ := forge.FindComebackGiftKind(g.Type) // checked by ParseComebackGift
			if err := AddUserPresent(ctx, tx, identity, kind.Code, g.ID, int32(g.Count), 0, gift.Text, 0); err != nil {
				return err
			}
		}
		Logger().Info(fmt.Sprintf("Comeback gift for %s: %d day(s) since the last login, %d gift(s)",
			identity.UserID, today-last, len(gift.Gifts)))
	}
	if err := tx.Commit(); err != nil { // a joined transaction: committed by its owner
		return err
	}
	committed = true
	return nil
}
