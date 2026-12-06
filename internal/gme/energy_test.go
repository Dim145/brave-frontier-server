package gme

import (
	"testing"
	"time"
)

func TestGetLevelMst(t *testing.T) {
	useOracle(t)
	progression := theCache().InitializeResp().Progression
	if _, ok := GetLevelMst(0); ok {
		t.Error("level 0")
	}
	if _, ok := GetLevelMst(uint32(len(progression)) + 1); ok {
		t.Error("beyond the table")
	}
	mst, ok := GetLevelMst(9)
	if !ok || mst.Level != 9 || mst.Energy != 18 {
		t.Errorf("level 9 = %+v (the oracle's response gives 18 energy)", mst)
	}
}

func TestEnergyDerive(t *testing.T) {
	useOracle(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	for _, c := range []struct {
		energy     uint32
		fullTs     uint64
		wantEnergy uint32
		wantSecs   uint32
	}{
		{22, now + 500, 22, 0},      // above the maximum (18): kept
		{10, now - 1, 18, 0},        // full is past
		{10, now + 8*180, 10, 1440}, // 8 steps missing
		{10, now + 1000, 12, 1000},  // 6 steps (rounded up to the next step)
		{0, now + 100*180, 0, 18000},
	} {
		energy := c.energy
		secs := UserEnergy.Derive(9, c.fullTs, &energy)
		if energy != c.wantEnergy || secs != c.wantSecs {
			t.Errorf("Derive(9, %d, %d) = %d s, %d energy; expected %d s, %d", c.fullTs, c.energy, secs, energy, c.wantSecs, c.wantEnergy)
		}
	}
	// Level 999: one step restores 2, the remainder of the stored energy is kept (cap-3).
	if mst, ok := GetLevelMst(999); ok {
		max := uint32(mst.Energy)
		energy := max - 3
		UserEnergy.Derive(999, now+2*180, &energy)
		if energy != max-3 {
			t.Errorf("level 999: %d, expected %d", energy, max-3)
		}
	}
	energy := uint32(5)
	if UserEnergy.Derive(0, now+100, &energy) != 0 || energy != 5 {
		t.Error("unknown level: nothing changes")
	}
}

func TestEnergyConsumeRefresh(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 9)
	exec(t, d, "UPDATE user_info SET energy = 18 WHERE id = 'U1';")
	const now = 1_800_000_000
	freezeClock(t, now)
	state := func() (uint32, uint64) {
		r := exec(t, d, "SELECT energy, energy_full_ts FROM user_info WHERE id = 'U1';").At(0)
		return r.Uint32("energy"), r.Uint64("energy_full_ts")
	}

	// Full, then 5 spent: the timer starts from now for 5 steps.
	if res, err := UserEnergy.Consume(ctx, d, id, 5); err != nil || res.Affected != 1 {
		t.Fatalf("Consume = %+v, %v", res, err)
	}
	if e, ts := state(); e != 13 || ts != now+900 {
		t.Errorf("after 5: %d, %d", e, ts)
	}
	// Already recharging: the phase is kept, 3 more steps.
	if _, err := UserEnergy.Consume(ctx, d, id, 3); err != nil {
		t.Fatal(err)
	}
	if e, ts := state(); e != 10 || ts != now+1440 {
		t.Errorf("after 3: %d, %d", e, ts)
	}
	// Too expensive: nothing changes, Affected 0.
	logs := captureLogs(t)
	if res, err := UserEnergy.Consume(ctx, d, id, 20); err != nil || res.Affected != 0 {
		t.Errorf("Consume(20) = %+v, %v", res, err)
	}
	if msgs := logs.Messages(); len(msgs) != 1 || msgs[0] != "Unable to spend 20 energy for user U1, current energy is 10" {
		t.Errorf("log = %q", msgs)
	}
	// Recharge beyond full: the current energy (10) + 18.
	if _, err := UserEnergy.Refresh(ctx, d, id, 9, true); err != nil {
		t.Fatal(err)
	}
	if e, ts := state(); e != 28 || ts != 0 {
		t.Errorf("Refresh(overcap): %d, %d", e, ts)
	}
	if _, err := UserEnergy.Refresh(ctx, d, id, 9, false); err != nil {
		t.Fatal(err)
	}
	if e, _ := state(); e != 18 {
		t.Errorf("Refresh: %d", e)
	}
	if _, err := UserEnergy.Consume(ctx, d, UserIdentity{UserID: "U1"}, 1); err == nil {
		t.Error("incomplete identity: std::invalid_argument expected")
	}
}

// Intended deviation (E17): two simultaneous spends of 5 out of 7 energy: only one goes
// through. The C++ read the energy outside a transaction and wrote the balance as an
// absolute value: both went through for a single spend.
func TestEnergyConsumeRace(t *testing.T) {
	useOracle(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	d := newTestDB(t)
	id := insertUser(t, d, "u1", "g1", 9) // 18 energy when full

	for trial := 0; trial < 30; trial++ {
		// 7 energy, recharge far ahead (11 steps of 180 s missing).
		exec(t, d, "UPDATE user_info SET energy = 7, energy_full_ts = $1 WHERE id = 'u1';", int64(now+11*180))
		hold, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		paid := make(chan bool, 2)
		for i := 0; i < 2; i++ {
			go func() {
				res, err := UserEnergy.Consume(ctx, d, id, 5)
				paid <- err == nil && res.Affected > 0
			}()
		}
		time.Sleep(30 * time.Millisecond)
		_ = hold.Rollback()
		a, b := <-paid, <-paid
		if a == b {
			t.Fatalf("test %d: spent %v and %v (only one expected)", trial, a, b)
		}
		if energy := exec(t, d, "SELECT energy FROM user_info WHERE id = 'u1';").At(0).Int64("energy"); energy != 2 {
			t.Fatalf("test %d: energy %d, 2 expected", trial, energy)
		}
	}
}
