package challenge

// Port of gme/common/HunterOrbs.hpp (namespace gme): the hunter orbs, the entry currency shared
// by Frontier Gate and Frontier Hunter.
//
// These are NOT team_info.fight_point (the ARENA orbs). The hunter orbs are "Aube" for the
// client and live in the ChallengeHeaderInfo singleton, whose only writer is the kN2i7qds
// response (ChallengeUserTeam).
//
// THE CLIENT RUNS THE CLOCK: it counts the timer down second by second and adds an orb at each
// recover_time_frohun, up to max_frohun_p. The server only gives an honest starting state: the
// orbs held and the seconds left on the one recharging.
//
// THE SPEND IS ON THE SERVER. The client only debits the FRONTIER GATE; a FRONTIER HUNTER quest
// (dungeon of type 1) is an ordinary MissionStart: its orb is paid here, at MissionStart
// (ChargeHunterOrbForStart). The Frontier Gate pays at FrontierGateStart / FrontierGateRetry
// (SpendHunterOrb).

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// HunterOrbCap is hunterOrbCap(), the orb cap (DefineMst max_frohun_p, 3 here; 3 if none).
func HunterOrbCap() int32 {
	if c := int32(theCache().InitializeResp().Defines.MaxFrohunP); c > 0 {
		return c
	}
	return 3
}

// HunterOrbRegenSeconds is hunterOrbRegenSeconds(), the seconds to regain one orb (DefineMst
// recover_time_frohun, 10800 if none).
func HunterOrbRegenSeconds() int32 {
	if secs := int32(theCache().InitializeResp().Defines.RecoverTimeFrohun); secs > 0 {
		return secs
	}
	return 10800
}

// IsFrontierHunterMission is isFrontierHunterMission(missionId), reporting whether the mission
// is a FRONTIER HUNTER quest: its dungeon has dungeon_type 1 (the client's test). The MST
// decides, not the request.
func IsFrontierHunterMission(missionID int32) bool {
	c := theCache()
	for dungeonID, missions := range c.MissionsByDungeon().All() {
		if !slices.Contains(missions, missionID) {
			continue
		}
		for _, dungeon := range c.DungeonMst() {
			if int32(dungeon.DungeonID) == dungeonID {
				return int32(dungeon.DungeonType) == 1
			}
		}
		return false
	}
	return false
}

// KHunterOrbResendWindowSec is kHunterOrbResendWindowSec, how long a paid Frontier Hunter start
// is recognized when the SAME request comes back.
const KHunterOrbResendWindowSec int64 = 30 * 60

// DeriveHunterOrbs is deriveHunterOrbs(orbs, restTs), the orb state as the client must see it
// now. orbs (stored count) becomes the current count; restTs (Unix instant of the next orb, 0
// if none) becomes the deadline still due (0 at the cap). Returns the seconds left on the orb
// recharging (0 at the cap).
func DeriveHunterOrbs(orbs *int32, restTs *int64) int32 {
	limit := HunterOrbCap()
	regen := HunterOrbRegenSeconds()

	if *orbs >= limit || *restTs <= 0 {
		// At the cap, or nothing ever spent: no clock. Bounded rather than trusting a
		// column beyond the cap (the client bounds it too).
		*orbs = min(*orbs, limit)
		*restTs = 0
		return 0
	}

	now := gme.UnixNow()
	if now < *restTs {
		return int32(*restTs - now)
	}

	// The expected orb has arrived, and maybe others behind it.
	elapsed := now - *restTs
	extra := elapsed / int64(regen)
	*orbs = int32(min(int64(*orbs)+1+extra, int64(limit)))
	if *orbs >= limit {
		*restTs = 0
		return 0
	}

	*restTs = *restTs + (extra+1)*int64(regen)
	return int32(*restTs - now)
}

// LoadHunterOrbRefresh is loadHunterOrbRefresh(database, identity), a read-only partial refresh
// (polls, purchases): the client does not reset its singleton, the omitted HR and score fields
// keep their value.
func LoadHunterOrbRefresh(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.HunterOrbRefresh, error) {
	var result packets.HunterOrbRefresh
	rows, err := database.Exec(ctx,
		"SELECT hunter_orbs, hunter_orb_rest_ts FROM user_info WHERE id = $1;", identity.UserID)
	if err != nil {
		return result, err
	}
	if rows.Empty() {
		return result, runtimeError("Missing Hunter Orb account")
	}
	orbs := rows.At(0).Int32("hunter_orbs")
	deadline := rows.At(0).Int64("hunter_orb_rest_ts")
	result.AubeRestTimer = packets.I32Str(DeriveHunterOrbs(&orbs, &deadline))
	result.Aube = packets.I32Str(orbs)
	return result, nil
}

// LoadChallengeHeader is loadChallengeHeader(database, identity, hrId, frogateScore), a
// player's kN2i7qds header block: the stored orb state, caught up and rewritten so that the
// next read starts from it. A database failure is logged: a header must never make the screen
// it decorates fail.
func LoadChallengeHeader(ctx context.Context, database db.Database, identity gme.UserIdentity, hrID, frogateScore int32) (packets.ChallengeUserTeam, error) {
	team := packets.ChallengeUserTeam{
		HrID:          packets.I32Str(hrID),
		FrogateScore:  packets.I32Str(frogateScore),
		Aube:          packets.I32Str(HunterOrbCap()),
		AubeTimer:     0,
		AubeRestTimer: 0,
	}

	caught, err := tryDb(func() error {
		// Intended deviation (E16): catch-up reread and rewritten in a transaction (a
		// concurrent spend is no longer erased by the rewrite).
		tx, err := gme.NewTransaction(ctx, database)
		if err != nil {
			return err
		}
		defer tx.Release()
		rows, err := tx.Exec(ctx,
			"SELECT hunter_orbs, hunter_orb_rest_ts FROM user_info WHERE id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return nil
		}

		orbs := rows.At(0).Int32("hunter_orbs")
		restTs := rows.At(0).Int64("hunter_orb_rest_ts")
		storedOrbs, storedTs := orbs, restTs

		team.AubeRestTimer = packets.I32Str(DeriveHunterOrbs(&orbs, &restTs))
		team.Aube = packets.I32Str(orbs)
		// aube_timer is write-only in this client: it stays 0.

		if orbs != storedOrbs || restTs != storedTs {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET hunter_orbs = $1, hunter_orb_rest_ts = $2 WHERE id = $3;",
				orbs, restTs, identity.UserID); err != nil {
				return err
			}
		}
		return nil
	})
	if caught != nil {
		logWarn("loadChallengeHeader: " + caught.Msg)
	}
	return team, err
}

// SpendHunterOrb is spendHunterOrb(database, identity); it spends an orb and starts the recharge
// clock if it was not running (the Frontier Gate: FrontierGateStart, FrontierGateRetry). False
// when the player has none; a database failure is logged and counts as false.
func SpendHunterOrb(ctx context.Context, database db.Database, identity gme.UserIdentity) (bool, error) {
	spent := false
	caught, err := tryDb(func() error {
		// Intended deviation (E16): reading the balance and the spend form a transaction.
		// The C++ server read hunter_orbs then wrote the balance minus one: two concurrent
		// starts (FrontierGateStart, FrontierGateRetry) paid only one orb.
		tx, err := gme.NewTransaction(ctx, database)
		if err != nil {
			return err
		}
		defer tx.Release()
		rows, err := tx.Exec(ctx,
			"SELECT hunter_orbs, hunter_orb_rest_ts FROM user_info WHERE id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return nil
		}

		orbs := rows.At(0).Int32("hunter_orbs")
		restTs := rows.At(0).Int64("hunter_orb_rest_ts")
		DeriveHunterOrbs(&orbs, &restTs)

		if orbs <= 0 {
			return nil
		}

		wasFull := orbs >= HunterOrbCap()
		orbs--
		if wasFull || restTs <= 0 {
			// The clock only starts when dropping BELOW the cap; spending during the
			// recharge does not push back the expected orb.
			restTs = gme.UnixNow() + int64(HunterOrbRegenSeconds())
		}

		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET hunter_orbs = $1, hunter_orb_rest_ts = $2 WHERE id = $3;",
			orbs, restTs, identity.UserID); err != nil {
			return err
		}
		spent = true
		return nil
	})
	if caught != nil {
		logWarn("spendHunterOrb: " + caught.Msg)
		return false, nil
	}
	return spent, err
}

// HunterOrbPaidRun is HunterOrbPaidRun, the paid battle a resent start takes over: its number
// and the instant of payment.
type HunterOrbPaidRun struct {
	Serial int64
	PaidAt int64
}

// FindHunterOrbResend is findHunterOrbResend(database, identity, missionId, requestTag), the
// paid battle of which this Frontier Hunter start is a RESEND: same request (client_id of the
// header, requestTag) for the same mission while the paid battle is still OPEN
// (user_info.open_mission_serial), within the window. An empty tag never matches. nil if none.
func FindHunterOrbResend(ctx context.Context, database db.Database, identity gme.UserIdentity, missionID int32, requestTag string) (*HunterOrbPaidRun, error) {
	if requestTag == "" {
		return nil, nil
	}
	now := gme.UnixNow()
	rows, err := database.Exec(ctx,
		"SELECT r.serial, r.hunter_orb_paid_at FROM user_mission_runs r"+
			" JOIN user_info u ON u.id = r.user_id AND u.open_mission_serial = r.serial"+
			" WHERE r.user_id = $1 AND r.mission_id = $2 AND r.hunter_orb_tag = $3"+
			" AND r.hunter_orb_paid_at >= $4 LIMIT 1;",
		identity.UserID, int64(missionID), requestTag,
		now-KHunterOrbResendWindowSec)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	return &HunterOrbPaidRun{Serial: rows.At(0).Int64("serial"), PaidAt: rows.At(0).Int64("hunter_orb_paid_at")}, nil
}

// IsHunterOrbResend is isHunterOrbResend(database, identity, missionId, requestTag), reporting
// whether this start is the resend of an already paid start.
func IsHunterOrbResend(ctx context.Context, database db.Database, identity gme.UserIdentity, missionID int32, requestTag string) (bool, error) {
	run, err := FindHunterOrbResend(ctx, database, identity, missionID, requestTag)
	return run != nil, err
}

// ChargeHunterOrbForStart is chargeHunterOrbForStart(identity, missionId, runSerial,
// requestTag); it charges the orb of a Frontier Hunter MissionStart, in one transaction (check,
// spend, mark on the paid battle, battle OPEN). A resend does not pay twice: its new number
// takes over the mark (with the instant of the first payment). Returns the orb state to send
// back, nil when the player has none.
func ChargeHunterOrbForStart(ctx context.Context, identity gme.UserIdentity, missionID int32, runSerial uint32, requestTag string) (*packets.HunterOrbRefresh, error) {
	transaction, err := gme.NewTransaction(ctx, gme.TheDb())
	if err != nil {
		return nil, err
	}
	defer transaction.Release()

	rows, err := transaction.Exec(ctx,
		"SELECT hunter_orbs, hunter_orb_rest_ts FROM user_info WHERE id = $1;", identity.UserID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	orbs := rows.At(0).Int32("hunter_orbs")
	restTs := rows.At(0).Int64("hunter_orb_rest_ts")
	restTimer := DeriveHunterOrbs(&orbs, &restTs)

	now := gme.UnixNow()
	serial := int64(runSerial)
	paidAt := now

	resent, err := FindHunterOrbResend(ctx, transaction, identity, missionID, requestTag)
	if err != nil {
		return nil, err
	}
	if resent != nil {
		paidAt = resent.PaidAt
		if resent.Serial != serial {
			if _, err := transaction.Exec(ctx,
				"UPDATE user_mission_runs SET hunter_orb_tag = '' WHERE serial = $1 AND user_id = $2;",
				resent.Serial, identity.UserID); err != nil {
				return nil, err
			}
		}
		logInfo("chargeHunterOrbForStart: " + identity.UserID + " resent the start of " +
			itoa(missionID) + "; already paid, " + itoa(orbs) + " orb(s) left")
	} else {
		if orbs <= 0 {
			return nil, nil
		}
		if orbs >= HunterOrbCap() || restTs <= 0 {
			restTs = now + int64(HunterOrbRegenSeconds()) // the clock starts below the cap
		}
		orbs--
		restTimer = int32(max(restTs-now, 0))

		if _, err := transaction.Exec(ctx,
			"UPDATE user_info SET hunter_orbs = $1, hunter_orb_rest_ts = $2 WHERE id = $3;",
			orbs, restTs, identity.UserID); err != nil {
			return nil, err
		}
		logInfo("chargeHunterOrbForStart: " + identity.UserID + " spent a Hunter Orb on " +
			itoa(missionID) + ", " + itoa(orbs) + " left, next in " + itoa(restTimer) + "s")
	}

	if _, err := transaction.Exec(ctx,
		"UPDATE user_mission_runs SET hunter_orb_paid_at = $1, hunter_orb_tag = $2"+
			" WHERE serial = $3 AND user_id = $4;",
		paidAt, requestTag, serial, identity.UserID); err != nil {
		return nil, err
	}
	if _, err := transaction.Exec(ctx,
		"UPDATE user_info SET open_mission_id = $1, open_mission_serial = $2 WHERE id = $3;",
		int64(missionID), serial, identity.UserID); err != nil {
		return nil, err
	}

	return &packets.HunterOrbRefresh{Aube: packets.I32Str(orbs), AubeRestTimer: packets.I32Str(restTimer)}, nil
}

// AppendHunterOrbs is appendHunterOrbs(body, orbs); it adds the orb block (kN2i7qds) to an
// already written response. Never throws: the orb is already spent.
func AppendHunterOrbs(body *string, orbs packets.HunterOrbRefresh) {
	block := string(packets.Marshal(&orbs))
	b := *body
	if len(block) < 2 || len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		logWarn("appendHunterOrbs: reply left without the orb block")
		return
	}
	b = b[:len(b)-1]
	if len(b) > 1 {
		b += ","
	}
	*body = b + `"kN2i7qds":` + block + "}"
}

// RestoreHunterOrbsToCap is restoreHunterOrbsToCap(database, identity): the orbs restored to
// the cap and the clock stopped (ShopUse type 5). A database failure is logged.
func RestoreHunterOrbsToCap(ctx context.Context, database db.Database, identity gme.UserIdentity) error {
	caught, err := tryDb(func() error {
		_, err := database.Exec(ctx,
			"UPDATE user_info SET hunter_orbs = $1, hunter_orb_rest_ts = 0 WHERE id = $2;",
			HunterOrbCap(), identity.UserID)
		return err
	})
	if caught != nil {
		logWarn("restoreHunterOrbsToCap: " + caught.Msg)
	}
	return err
}
