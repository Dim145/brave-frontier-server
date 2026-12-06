package raid

// Port of gme/common/RaidCamp.hpp and RaidCamp.cpp: resting at a camp (round 2, band
// "camp_items").
//
// The camp scene (1256) polls RaidCampRestGet once per RaidWorldMst interval and only
// redraws the HP bars of wc2DiMY1; neither the client nor any table has a heal rate, the
// rule is a server design. Nothing runs: the healing is deduced from
// raid_mission_user.healed_until at each camp request.

import (
	"context"

	"bfserver/internal/db"
)

// KCampHealPercentPerTick is kCampHealPercentPerTick, percent of max HP restored per camp
// tick.
const KCampHealPercentPerTick int32 = 10

// KCampPointType is kCampPointType, the point_type (AZFM14In) of a camp.
const KCampPointType int32 = 1

// KCampTickFallbackSec is kCampTickFallbackSec, the RaidWorldMst interval (Rqc8pi0x) of the
// shipped data, when the table is empty.
const KCampTickFallbackSec int32 = 4

// IsCampPoint is isCampPoint(mapId, pointNum), true when RaidPointMst has pointNum on map
// mapId as a camp (point_type 1). Not always point 1: map 8706 has camps at 1, 10 and 12.
func IsCampPoint(mapID, pointNum int32) bool {
	for _, point := range theCache().RaidPointMst() {
		if int32(point.MapID) == mapID && int32(point.PointID) == pointNum && int32(point.PointType) == KCampPointType {
			return true
		}
	}
	return false
}

// CampTickSec is campTickSec(), the RaidWorldMst interval, the period at which
// connectCampGet polls.
func CampTickSec() int32 {
	for _, world := range theCache().RaidWorldMst() {
		if world.IntervalSec > 0 {
			return int32(world.IntervalSec)
		}
	}
	return KCampTickFallbackSec
}

// CampHeal is struct CampHeal, the units' HP after a lazy heal, in input order, and the new
// heal clock.
type CampHeal struct {
	NowHp       []int64 // nowHp
	HealedUntil int64   // healedUntil
}

// healUnit is healUnit(maxHp, nowHp, ticks), a unit after ticks camp ticks.
func healUnit(maxHp, nowHp, ticks int64) int64 {
	// Nothing to heal towards, or already full: the stored HP stay as they are (a value above
	// the max is the field's business, not the camp's).
	if maxHp <= 0 || nowHp >= maxHp {
		return nowHp
	}
	hp := max(nowHp, 0)
	perTick := (maxHp*int64(KCampHealPercentPerTick) + 99) / 100
	// Compare numbers of ticks rather than multiply: a long absence must not overflow
	// ticks * perTick.
	ticksToFull := (maxHp - hp + perTick - 1) / perTick
	if ticks >= ticksToFull {
		return maxHp
	}
	return hp + ticks*perTick
}

// GetCampHeal is campHeal(maxAndNowHp, healedUntil, now, tickSec) (renamed: the CampHeal
// type already has the name). ticks = floor((now - healedUntil) / tick); each unit gains
// ticks * ceil(max_hp * 10 %) up to max_hp (units at 0 HP too: resting revives); the clock
// advances only by whole ticks, a partial tick remains for the next poll. HP never go
// down. A clock never started (healedUntil <= 0) starts from now without healing.
// maxAndNowHp: one (max_hp, now_hp) pair per unit.
func GetCampHeal(maxAndNowHp [][2]int64, healedUntil, now int64, tickSec int32) CampHeal {
	out := CampHeal{HealedUntil: healedUntil}
	for _, unit := range maxAndNowHp {
		out.NowHp = append(out.NowHp, unit[1])
	}
	if healedUntil <= 0 {
		out.HealedUntil = now
		return out
	}
	// A clock in the future (host clock set back) or a broken tick heals nothing and leaves
	// the clock.
	if tickSec <= 0 || now <= healedUntil {
		return out
	}
	ticks := (now - healedUntil) / int64(tickSec)
	if ticks == 0 {
		return out
	}
	out.HealedUntil = healedUntil + ticks*int64(tickSec)
	for i := range maxAndNowHp {
		out.NowHp[i] = healUnit(maxAndNowHp[i][0], maxAndNowHp[i][1], ticks)
	}
	return out
}

// campRow is struct CampRow.
type campRow struct {
	camping     bool
	healedUntil int64
}

// loadCampRow is loadCampRow(database, runId, userId), nil without a row.
func loadCampRow(ctx context.Context, database db.Database, runID int64, userID string) (*campRow, error) {
	rows, err := database.Exec(ctx,
		"SELECT camp_flg, healed_until FROM raid_mission_user WHERE room_mission_id = $1 AND user_id = $2;",
		runID, userID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	return &campRow{rows.At(0).Int32("camp_flg") == 1, rows.At(0).Int64("healed_until")}, nil
}

// StartCamp is startCamp(database, runId, userId, now): it puts a run member at camp:
// camp_flg 1, camp_since = healed_until = now. Already at camp, they keep both clocks. The
// checks (camp point, live run, no battle) are the caller's. True only when this call
// started the rest.
func StartCamp(ctx context.Context, database db.Database, runID int64, userID string, now int64) (bool, error) {
	// Conditional on camp_flg 0: a resent Rest does not restart the heal clock and does not
	// announce a second start.
	started, err := database.Exec(ctx,
		"UPDATE raid_mission_user SET camp_flg = 1, camp_since = $1, healed_until = $2"+
			" WHERE room_mission_id = $3 AND user_id = $4 AND camp_flg = 0;",
		now, now, runID, userID)
	if err != nil {
		return false, err
	}
	if started.AffectedRows() == 0 {
		return false, nil
	}
	logInfo("Raid camp: " + userID + " rests in run " + itoa(runID))
	return true, nil
}

// RestAtCamp is restAtCamp(database, runId, userId, now): it applies the lazy heal to the
// member's raid_mission_party rows; nothing when they are not at camp.
func RestAtCamp(ctx context.Context, database db.Database, runID int64, userID string, now int64) error {
	row, err := loadCampRow(ctx, database, runID, userID)
	if err != nil {
		return err
	}
	if row == nil || !row.camping {
		return nil
	}

	// Every unit of the caller heals, the helper included: the camp scene draws its six
	// wc2DiMY1 rows.
	party, err := database.Exec(ctx,
		"SELECT disp_order, max_hp, now_hp FROM raid_mission_party WHERE room_mission_id = $1 AND user_id = $2"+
			" ORDER BY disp_order;",
		runID, userID)
	if err != nil {
		return err
	}
	var units [][2]int64
	for _, unit := range party.Rows() {
		units = append(units, [2]int64{unit.Int64("max_hp"), unit.Int64("now_hp")})
	}
	heal := GetCampHeal(units, row.healedUntil, now, CampTickSec())

	if heal.HealedUntil == row.healedUntil {
		return nil
	}
	// Take the ticks first: of two polls that read the same clock, only one heals. No
	// healing during an open battle: the battle holds the HP.
	claimed, err := database.Exec(ctx,
		"UPDATE raid_mission_user SET healed_until = $1 WHERE room_mission_id = $2 AND user_id = $3"+
			" AND camp_flg = 1 AND healed_until = $4 AND battle_serial = 0;",
		heal.HealedUntil, runID, userID, row.healedUntil)
	if err != nil {
		return err
	}
	if claimed.AffectedRows() == 0 {
		return nil
	}
	for i := range units {
		if heal.NowHp[i] == units[i][1] {
			continue
		}
		if _, err := database.Exec(ctx,
			"UPDATE raid_mission_party SET now_hp = $1 WHERE room_mission_id = $2 AND user_id = $3 AND disp_order = $4;",
			heal.NowHp[i], runID, userID, party.At(i).Int32("disp_order")); err != nil {
			return err
		}
	}
	return nil
}

// EndCamp is endCamp(database, runId, userId, now): the last heal, then camp_flg 0. Not at
// camp: nothing changes.
func EndCamp(ctx context.Context, database db.Database, runID int64, userID string, now int64) error {
	if err := RestAtCamp(ctx, database, runID, userID, now); err != nil {
		return err
	}
	left, err := database.Exec(ctx,
		"UPDATE raid_mission_user SET camp_flg = 0 WHERE room_mission_id = $1 AND user_id = $2 AND camp_flg = 1;",
		runID, userID)
	if err != nil {
		return err
	}
	if left.AffectedRows() > 0 {
		logInfo("Raid camp: " + userID + " left the camp in run " + itoa(runID))
	}
	return nil
}
