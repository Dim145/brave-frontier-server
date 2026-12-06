package challenge

import (
	"testing"
	"time"

	gmechallenge "bfserver/internal/gme/challenge"
)

// Intended deviation (E16): an orb catch-up (UserInfo, ArenaInfo…) simultaneous with a
// spending (ArenaBattleStart) no longer gives back the spent orb. The C++ reread fight_point
// then wrote it as an absolute value.
func TestArenaOrbSyncRace(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	now := int64(1_800_000_000)
	freezeClock(t, now)
	insertPlayer(t, d, "A", 30)

	for trial := 0; trial < 30; trial++ {
		// No orbs, one regained since an hour ago: caught up then spent, 0 remain.
		exec(t, d, "UPDATE user_info SET fight_point = 0, max_fight_point = 3 WHERE id = 'A';")
		if err := gmechallenge.Arena.EnsureStanding(ctx, d, "A"); err != nil {
			t.Fatal(err)
		}
		exec(t, d, "UPDATE user_arena SET orb_ts = $1 WHERE user_id = 'A';", now-int64(gmechallenge.Arena.OrbRecoverSeconds()))

		hold, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		spent := make(chan bool, 1)
		synced := make(chan error, 1)
		go func() {
			ok, err := spendOrb(ctx, d, "A")
			spent <- ok && err == nil
		}()
		go func() { synced <- gmechallenge.Arena.SyncOrbs(ctx, d, "A") }()
		time.Sleep(30 * time.Millisecond)
		_ = hold.Rollback()
		if !<-spent || <-synced != nil {
			t.Fatalf("trial %d: spending or catch-up failed", trial)
		}
		if fp := queryInt(t, d, "SELECT fight_point FROM user_info WHERE id = 'A';"); fp != 0 {
			t.Fatalf("trial %d: %d orb(s) after one regained and one spent (orb returned?)", trial, fp)
		}
	}
}
