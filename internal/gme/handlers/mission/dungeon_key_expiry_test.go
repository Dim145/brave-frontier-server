package mission

import (
	"context"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// expiryInterleaver is the DungeonKeyState database outside a transaction (that of
// BadgeInfo, GetDistributeDungeonKeyInfo, UserInfo), which lets another request through
// just before the expiry write. It is an interleaving the single connection allows:
// outside a transaction, each SQL request takes and returns the connection.
type expiryInterleaver struct {
	*db.DB
	before func()
}

func (w *expiryInterleaver) Exec(ctx context.Context, query string, args ...any) (db.Result, error) {
	if w.before != nil && strings.HasPrefix(query, "UPDATE user_dungeon_keys SET active_type = 0, active_until = 0") {
		run := w.before
		w.before = nil
		run()
	}
	return w.DB.Exec(ctx, query, args...)
}

// Review 127, finding 3-6 (test ported from l127_b_keys_race_test.go): DungeonKeyState reads
// the active tier, judges it expired, then erased it unconditionally.
// A DungeonKeyUse landing between the read and the write saw its new parade
// erased: the key spent, the parade closed. Expected: 2 keys and the parade open.
func TestDungeonKeyExpiryKeepsNewParade(t *testing.T) {
	c := newCache(t)
	var init packets.InitializeResp
	three := packets.I32Str(3)
	init.DungeonKeys = []packets.DungeonKeyMst{
		{ID: 1, Name: "Metal Key", DungeonID: 100600, LimitSec: 1800, PossessionLimit: 5, DistributeFlag: 1,
			DistributeDays: packets.I32CommaList{1, 2, 3, 4, 5, 6, 7}, DistributeCount: &three,
			UsagePattern: "1:1:Metal Parade!:100600,100602:6/3:1:Super Metal Parade:100601:6"},
	}
	setCacheField(t, c, "initrsp", init)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	prevClock, prevZone := gme.SystemClock, gme.LocalZone
	now := time.Date(2026, 11, 8, 15, 0, 0, 0, time.UTC)
	gme.SystemClock = func() time.Time { return now }
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.SystemClock, gme.LocalZone = prevClock, prevZone })

	call(t, GetDistributeDungeonKeyInfo, "{"+login("alice")+"}") // the key's row
	// 3 keys; the previous parade ended 10 s ago.
	exec(t, d, "UPDATE user_dungeon_keys SET possession = 3, active_type = 1, active_tier = 1, active_until = $1"+
		" WHERE user_id = 'alice' AND dungeon_key_id = 1;", now.Unix()-10)

	identity := gme.UserIdentity{GumiUserID: "g-alice", UserID: "alice"}
	use := "{" + login("alice") + `,"xki65BPq":[{"phe9Ta54":"1","16KMNJLb":"1"}]}`
	w := &expiryInterleaver{DB: d, before: func() {
		// The player opens a new Metal Parade during the badge polling.
		if res := call(t, DungeonKeyUse, use); res.IsError() {
			t.Fatalf("DungeonKeyUse: %+v", res)
		}
		row := exec(t, d, "SELECT possession, active_tier FROM user_dungeon_keys WHERE user_id = 'alice';").At(0)
		t.Logf("after DungeonKeyUse: %d keys, tier %d (parade open)", row.Int32("possession"), row.Int32("active_tier"))
	}}
	if _, err := DungeonKeyState(ctx, w, identity); err != nil {
		t.Fatal(err)
	}
	row := exec(t, d, "SELECT possession, active_tier, active_until FROM user_dungeon_keys WHERE user_id = 'alice';").At(0)
	t.Logf("after the poll: %d keys, tier %d, active_until %d", row.Int32("possession"), row.Int32("active_tier"),
		row.Int64("active_until"))
	if row.Int32("possession") == 2 && row.Int32("active_tier") == 0 {
		t.Fatal("key spent (2 left) and parade erased by the expiry of the old one")
	}
	_ = handlers.Success
}
