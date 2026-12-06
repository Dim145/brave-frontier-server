package mission

// Port of gme/handlers/MissionBreak.cpp: the two halves of "your battle was
// interrupted".
//
//	MissionContinue  p8B2i9rJ  the squad has fallen: pay to revive it
//	MissionRestart   IP96ys7T  resume the battle at the next login
//
// See gme/common/MissionBreak.hpp (internal/gme/mission/mission_break.go) for what
// the server holds and does not hold.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("MissionContinue", MissionContinue)
	handlers.Register("MissionRestart", MissionRestart)
}

// continueGemCost is continueGemCost(), the price of a revival: DefineMst
// continu_dia_cnt (QW3HiNv8), 1 gem by default.
func continueGemCost() int32 {
	cost := int32(theCache().InitializeResp().Defines.ContinueDiaCount)
	if cost > 0 {
		return cost
	}
	return 1
}

// revivalFingerprint is revivalFingerprint(status, blob), drogon::utils::getSha256 of
// "status:blob" (uppercase hexadecimal, like drogon's binaryStringToHex). A
// resend repeats status and blob byte for byte; a real following revival carries a
// new blob.
func revivalFingerprint(status int32, blob string) string {
	sum := sha256.Sum256([]byte(itoa(status) + ":" + blob))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// revival is enum class Revival, the verdict on a MissionContinue.
type revival int

const (
	revivalAccepted      revival = iota // debited, stored, marked "continued"
	revivalRepeated                     // copy of a revival already accepted in this run
	revivalSuperseded                   // copy of a rejected revival that the run has moved past
	revivalNoGems                       // rejected: the balance does not cover the price
	revivalNotOpenBattle                // rejected: not the open battle, or a body that names two
)

// catchAll is a try { … } catch (const std::exception&) { … } catch (...) { … } block:
// any returned error and any panic become the returned error.
func catchAll(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
				return
			}
			err = fmt.Errorf("%v", r)
		}
	}()
	return fn()
}

// MissionContinue is HANDLEF(MissionContinue), the revival paid with one gem.
// ONE TRANSACTION: the ownership check, the receipt, the debit, the "continued"
// mark and the resume record commit together or not at all.
func MissionContinue(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("MissionContinue: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.MissionContinueReq
	_ = handlers.ReadRequest("MissionContinue", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// WHICH BATTLE: MissionContinueRequest writes the number in BOTH groups.
	wireSerial := uint32(req.MissionNum.SerialID)
	serialText := itoa(wireSerial)
	breakSerial := req.MissionBreak.MissionSerialID
	blob := req.MissionBreak.MissionBreakInfo

	// A status 0 would disarm the record: treated as a body that names two
	// battles.
	state := int32(4)
	if req.MissionNum.MissionStatus != nil {
		state = int32(*req.MissionNum.MissionStatus)
	}
	fingerprint := revivalFingerprint(state, blob)
	cost := continueGemCost()
	now := gme.UnixNow()

	resp := packets.MissionContinueResp{SignalKey: req.SignalKey}
	var body string
	verdict := revivalNotOpenBattle
	gemsBefore := int64(0)

	var transaction *db.Tx
	err = catchAll(func() error {
		var err error
		if transaction, err = gme.NewTransaction(ctx, theDb()); err != nil {
			transaction = nil
			return err
		}
		rows, err := transaction.Exec(ctx,
			"SELECT gems, open_mission_id, open_mission_serial FROM user_info WHERE id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return runtimeError("MissionContinue: no user_info row")
		}
		user := rows.At(0)
		gemsBefore = user.Int64("gems")

		// ONLY THE OPEN BATTLE CAN BE CONTINUED (same rule as MissionEnd).
		serialEra := !user.IsNull("open_mission_serial")
		openSerial := int64(0)
		if serialEra {
			openSerial = user.Int64("open_mission_serial")
		}
		openUnknown := user.IsNull("open_mission_id")
		openMission := int64(-1)
		if !openUnknown {
			openMission = user.Int64("open_mission_id")
		}
		conflicting := (breakSerial != "" && breakSerial != serialText) || state == 0
		var owned bool
		if wireSerial >= gmemission.KMissionRunSerialFloor {
			owned = serialEra && openSerial == int64(wireSerial)
		} else {
			owned = !serialEra && wireSerial != 0 && (openUnknown || openMission == int64(wireSerial))
		}

		if !owned || conflicting {
			open := "pre-serial"
			if serialEra {
				open = itoa(openSerial)
			}
			logWarn("MissionContinue: " + identity.UserID + " continued serial " + itoa(wireSerial) +
				" (break block \"" + breakSerial + "\", status " + itoa(state) + ") but the open battle is " +
				itoa(openMission) + " (serial " + open + "); refused, nothing charged or recorded")
		} else {
			// ALL THE REVIVALS THIS RUN HAS SEEN.
			seen, err := transaction.Exec(ctx,
				"SELECT seq, accepted FROM user_mission_continue_receipts"+
					" WHERE user_id = $1 AND run_serial = $2 AND fingerprint = $3;",
				identity.UserID, serialText, fingerprint)
			if err != nil {
				return err
			}

			movedOn := false
			if !seen.Empty() && seen.At(0).Int32("accepted") == 0 {
				// A rejection does not judge the following attempts, unless the run has seen a
				// more recent revival since.
				newer, err := transaction.Exec(ctx,
					"SELECT 1 FROM user_mission_continue_receipts"+
						" WHERE user_id = $1 AND run_serial = $2 AND seq > $3 LIMIT 1;",
					identity.UserID, serialText, seen.At(0).Int64("seq"))
				if err != nil {
					return err
				}
				movedOn = !newer.Empty()
			}

			switch {
			case !seen.Empty() && seen.At(0).Int32("accepted") != 0:
				verdict = revivalRepeated
			case movedOn:
				verdict = revivalSuperseded
			case gemsBefore < int64(cost):
				verdict = revivalNoGems
			default:
				verdict = revivalAccepted
			}

			accepted := int32(0)
			charged := int64(0)
			if verdict == revivalAccepted {
				accepted = 1
				charged = int64(cost)
			}
			if seen.Empty() {
				if _, err := transaction.Exec(ctx,
					"INSERT INTO user_mission_continue_receipts"+
						" (user_id, run_serial, fingerprint, seq, accepted, gems_charged, first_seen, last_seen)"+
						" SELECT $1, $2, $3, COALESCE(MAX(seq), 0) + 1, $4, $5, $6, $7"+
						" FROM user_mission_continue_receipts WHERE user_id = $8 AND run_serial = $9;",
					identity.UserID, serialText, fingerprint,
					accepted,
					charged,
					now, now, identity.UserID, serialText); err != nil {
					return err
				}
			} else {
				// $N in strict order of first appearance. A repeat counts only
				// the delivery; an acceptance updates the rejected row it
				// retries.
				updated, err := transaction.Exec(ctx,
					"UPDATE user_mission_continue_receipts SET deliveries = deliveries + 1, last_seen = $1,"+
						" accepted = CASE WHEN $2 THEN 1 ELSE accepted END,"+
						" gems_charged = CASE WHEN $3 THEN $4 ELSE gems_charged END"+
						" WHERE user_id = $5 AND run_serial = $6 AND fingerprint = $7;",
					now, accepted, accepted,
					int64(cost), identity.UserID, serialText, fingerprint)
				if err != nil {
					return err
				}
				if updated.AffectedRows() != 1 {
					return runtimeError("MissionContinue: receipt changed under the request")
				}
			}

			if verdict == revivalAccepted {
				// DEBIT, guarded by the balance read.
				chargedRows, err := transaction.Exec(ctx,
					"UPDATE user_info SET gems = gems - $1 WHERE id = $2 AND gems >= $3;",
					int64(cost), identity.UserID, int64(cost))
				if err != nil {
					return err
				}
				if chargedRows.AffectedRows() != 1 {
					return runtimeError("MissionContinue: balance changed under the charge")
				}

				// THE RUN IS MARKED "CONTINUED", against the MISSION of the open battle.
				missionID := openMission
				if openUnknown {
					missionID = int64(wireSerial)
				}
				if _, err := transaction.Exec(ctx,
					"INSERT INTO user_mission_continues (user_id, mission_id) VALUES ($1, $2)"+
						" ON CONFLICT(user_id, mission_id) DO NOTHING;",
					identity.UserID, itoa(missionID)); err != nil {
					return err
				}

				// THE BATTLE KEPT for the next login (5PR2VmH1).
				if _, err := transaction.Exec(ctx,
					"UPDATE user_info SET mission_break_serial = $1, mission_break_info = $2,"+
						" mission_break_state = $3 WHERE id = $4;",
					serialText, blob, state, identity.UserID); err != nil {
					return err
				}
			}
		}

		teamInfo, err := gme.GetTeamInfo(ctx, transaction, identity)
		if err != nil {
			return err
		}
		if resp.TeamInfo, err = teamInfo.NonEmpty(); err != nil {
			return err
		}
		body = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		if transaction != nil {
			_ = transaction.Rollback()
		}
		logError("MissionContinue: " + identity.UserID + " serial " + itoa(wireSerial) +
			" failed, nothing kept: " + err.Error())
		return handlers.RefuseToRetry("The Continue could not be saved. Please try again.", err.Error()), nil
	}

	if !gme.CommitTransaction(transaction) {
		logError("MissionContinue: " + identity.UserID + " serial " + itoa(wireSerial) + " did not commit")
		return handlers.RefuseToRetry("The Continue could not be saved. Please try again.",
			"commit failed"), nil
	}

	// THE RESPONSE DECIDES WHAT THE CLIENT DOES: an ordinary response IS the
	// revival; a rejection gives a Retry.
	switch verdict {
	case revivalAccepted:
		logInfo("MissionContinue: " + identity.UserID + " serial " + itoa(wireSerial) + " revived for " +
			itoa(cost) + " gem(s); " + itoa(int32(resp.TeamInfo.BraveCoin)) + " left")
		return handlers.Success(body), nil
	case revivalRepeated:
		logInfo("MissionContinue: " + identity.UserID + " serial " + itoa(wireSerial) +
			" repeated a revival already paid for; not charged again, resume record untouched")
		return handlers.Success(body), nil
	case revivalSuperseded:
		logWarn("MissionContinue: " + identity.UserID + " serial " + itoa(wireSerial) +
			" re-sent a refused revival after a newer one; ignored")
		return handlers.RefuseToRetry("This Continue is no longer valid.", "superseded revival"), nil
	case revivalNoGems:
		logWarn("MissionContinue: " + identity.UserID + " has " + itoa(gemsBefore) + " gem(s), the revival costs " +
			itoa(cost) + "; refused, nothing charged or recorded")
		return handlers.RefuseToRetry("You do not have enough Gems to continue.", "insufficient gems"), nil
	default:
		return handlers.RefuseToRetry("This battle can no longer be continued.", "not the open battle"), nil
	}
}

// MissionRestart is HANDLEF(MissionRestart), the resume of an interrupted battle.
// The record IS NOT erased here (MissionEnd does it, MissionStart
// replaces it): the battle is rebuilt from the client's SaveData, which only looks
// at the absence of an error.
func MissionRestart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("MissionRestart: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.MissionRestartReq
	_ = handlers.ReadRequest("MissionRestart", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	resp := packets.MissionRestartResp{SignalKey: req.SignalKey}
	teamInfo, err := gme.GetTeamInfo(ctx, theDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = teamInfo.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}

	logInfo("MissionRestart: " + identity.UserID + " resuming serial " + itoa(uint32(req.MissionNum.SerialID)))

	return handlers.SuccessPacket(&resp), nil
}
