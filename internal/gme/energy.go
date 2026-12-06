package gme

// Port of gme/common/Energy.hpp and Energy.cpp: the player's energy and the recharge
// timer the client shows.

import (
	"context"
	"fmt"
	"math"

	"bfserver/internal/db"
)

// UserEnergy is the UserEnergy class (static methods).
var UserEnergy userEnergy

type userEnergy struct{}

// kRegenSeconds is the number of seconds in one recharge step.
const kRegenSeconds uint32 = 180

// regenAmount is the energy restored per step (2 from level 999).
func regenAmount(level uint32) uint32 {
	if level >= 999 {
		return 2
	}
	return 1
}

// Derive is UserEnergy::derive(level, energyFullTs, energy), the current energy (written
// to *energy) and the seconds until full (energy_full_seconds). An energy above the
// maximum is kept.
func (userEnergy) Derive(level uint32, energyFullTs uint64, energy *uint32) uint32 {
	mst, ok := GetLevelMst(level)
	if !ok {
		return 0
	}
	maxEnergy := uint32(mst.Energy)

	// Energy above the maximum allowed.
	if *energy >= maxEnergy {
		return 0
	}

	// Full should have been reached.
	now := GameClock.NowSeconds()
	if now >= energyFullTs {
		*energy = maxEnergy
		return 0
	}

	secondsUntilFull := uint32(min(energyFullTs-now, uint64(math.MaxInt32)))
	ticksUntilFull := (secondsUntilFull + kRegenSeconds - 1) / kRegenSeconds
	rate := regenAmount(level)
	// The instant of full is rounded up to the next step; the remainder of the stored
	// energy is kept (spending 3 at the cap leaves cap-3, not cap-4).
	padding := (rate - (maxEnergy-*energy)%rate) % rate
	missingEnergy := uint64(ticksUntilFull)*uint64(rate) - uint64(padding)
	if missingEnergy >= uint64(maxEnergy) {
		*energy = 0
	} else {
		*energy = maxEnergy - uint32(missingEnergy)
	}
	return secondsUntilFull
}

// Consume is UserEnergy::consume(database, identity, cost); it spends the energy and
// pushes energy_full_ts back by as many steps. Affected is 0 without spending
// (insufficient energy, unknown level).
func (userEnergy) Consume(ctx context.Context, database db.Database, identity UserIdentity, cost uint32) (db.InterfaceResult[struct{}], error) {
	none := db.InterfaceResult[struct{}]{}
	if nilDatabase(database) || identity.GumiUserID == "" || identity.UserID == "" {
		Logger().Error(fmt.Sprintf("Invalid UserEnergy::consume call: db=%d, gumi_user_id_empty=%d, user_id_empty=%d",
			b2i(!nilDatabase(database)), b2i(identity.GumiUserID == ""), b2i(identity.UserID == "")))
		return none, invalidArgument("Invalid UserEnergy::consume call")
	}

	// Intended deviation (E17): reading the energy and spending it form a transaction
	// (joined if database already is one). The C++ read the energy, judged it
	// sufficient, then wrote the balance as an absolute value: two simultaneous
	// MissionStart calls passed the check and paid only once.
	result := none
	err := withTransaction(ctx, database, func(tx *db.Tx) error {
		var err error
		result, err = UserEnergy.consume(ctx, tx, identity, cost)
		return err
	})
	if err != nil {
		return none, err
	}
	return result, nil
}

// consume is the body of Consume, inside its transaction.
func (userEnergy) consume(ctx context.Context, database db.Database, identity UserIdentity, cost uint32) (db.InterfaceResult[struct{}], error) {
	none := db.InterfaceResult[struct{}]{}
	user, err := db.DatabaseInterface.Read(ctx, database, "user_info",
		db.Data("level"),
		db.Data("energy"),
		db.Data("energy_full_ts"),
		db.Lookup("gumi_user_id", identity.GumiUserID),
		db.Lookup("id", identity.UserID))
	if err != nil {
		return none, err
	}
	level, err := db.Front[uint32](user, "level")
	if err != nil {
		return none, err
	}
	energy, err := db.Front[uint32](user, "energy")
	if err != nil {
		return none, err
	}
	energyFullTs, err := db.Front[uint64](user, "energy_full_ts")
	if err != nil {
		return none, err
	}

	// First the current energy.
	UserEnergy.Derive(level, energyFullTs, &energy)
	if cost > energy {
		Logger().Error(fmt.Sprintf("Unable to spend %d energy for user %s, current energy is %d",
			cost, identity.UserID, energy))
		return none, nil
	}

	mst, ok := GetLevelMst(level)
	if !ok {
		return none, nil
	}
	maxEnergy := uint32(mst.Energy)

	now := GameClock.NowSeconds()

	// The spending, then the instant of full from the resulting state.
	newEnergy := energy - cost
	switch {
	case newEnergy >= maxEnergy:
		// Still full (or above): no timer.
		energyFullTs = 0
	case energy >= maxEnergy:
		// Full before, not any more: timer from now for the shortfall.
		missing := maxEnergy - newEnergy
		ticks := (missing + regenAmount(level) - 1) / regenAmount(level)
		energyFullTs = now + uint64(ticks*kRegenSeconds)
	default:
		// Already recharging: the timer phase is kept; we compare the shortfall before
		// and after (at level 999, one step restores 2).
		before := maxEnergy - energy
		after := maxEnergy - newEnergy
		ticks := (after+regenAmount(level)-1)/regenAmount(level) -
			(before+regenAmount(level)-1)/regenAmount(level)
		energyFullTs += uint64(ticks * kRegenSeconds)
	}

	return db.DatabaseInterface.Update(ctx, database, "user_info",
		db.Data("energy", newEnergy),
		db.Data("energy_full_ts", energyFullTs),
		db.Lookup("gumi_user_id", identity.GumiUserID),
		db.Lookup("id", identity.UserID))
}

// Refresh is UserEnergy::refresh(database, identity, level, overcap = false); it resets
// the energy to full (or adds the full amount to the current energy if overcap) and
// clears the timer.
func (userEnergy) Refresh(ctx context.Context, database db.Database, identity UserIdentity, level uint32, overcap bool) (db.InterfaceResult[struct{}], error) {
	none := db.InterfaceResult[struct{}]{}
	if nilDatabase(database) || identity.GumiUserID == "" || identity.UserID == "" {
		Logger().Error(fmt.Sprintf("Invalid UserEnergy::refresh call: db=%d, gumi_user_id_empty=%d, user_id_empty=%d",
			b2i(!nilDatabase(database)), b2i(identity.GumiUserID == ""), b2i(identity.UserID == "")))
		return none, invalidArgument("Invalid UserEnergy::refresh call")
	}

	mst, ok := GetLevelMst(level)
	if !ok {
		return none, nil
	}
	energy := uint32(mst.Energy)

	// With overcap, the full amount is added to the current energy.
	if overcap {
		user, err := db.DatabaseInterface.Read(ctx, database, "user_info",
			db.Data("energy"),
			db.Data("energy_full_ts"),
			db.Lookup("gumi_user_id", identity.GumiUserID),
			db.Lookup("id", identity.UserID))
		if err != nil {
			return none, err
		}
		if energy, err = db.Front[uint32](user, "energy"); err != nil {
			return none, err
		}
		energyFullTs, err := db.Front[uint64](user, "energy_full_ts")
		if err != nil {
			return none, err
		}
		UserEnergy.Derive(level, energyFullTs, &energy)
		energy = energy + uint32(mst.Energy)
	}

	return db.DatabaseInterface.Update(ctx, database, "user_info",
		db.Data("energy", energy),
		db.Data("energy_full_ts", uint64(0)),
		db.Lookup("gumi_user_id", identity.GumiUserID),
		db.Lookup("id", identity.UserID))
}
