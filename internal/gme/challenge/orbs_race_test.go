package challenge

import (
	"testing"
	"time"
)

// Intended deviation (E16): two simultaneous SpendHunterOrb calls on a single orb: only one pays.
// The C++ read the balance then wrote the balance minus one: both starts went through
// for one orb.
func TestSpendHunterOrbRace(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	id := insertUser(t, d, "u1", 10)
	now := int64(1_800_000_000)
	freezeClock(t, now)

	for trial := 0; trial < 30; trial++ {
		// One orb, the recharge clock far ahead: no orb regained.
		exec(t, d, "UPDATE user_info SET hunter_orbs = 1, hunter_orb_rest_ts = $1 WHERE id = 'u1';", now+10000)
		hold, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		paid := make(chan bool, 2)
		for i := 0; i < 2; i++ {
			go func() {
				ok, err := SpendHunterOrb(ctx, d, id)
				paid <- ok && err == nil
			}()
		}
		time.Sleep(30 * time.Millisecond)
		_ = hold.Rollback()
		a, b := <-paid, <-paid
		if a == b {
			t.Fatalf("test %d: spent %v and %v (only one expected)", trial, a, b)
		}
		if orbs := queryInt(t, d, "SELECT hunter_orbs FROM user_info WHERE id = 'u1';"); orbs != 0 {
			t.Fatalf("trial %d: %d orb(s) left", trial, orbs)
		}
	}
}
