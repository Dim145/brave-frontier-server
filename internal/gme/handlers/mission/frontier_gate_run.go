package mission

// Port of gme/handlers/FrontierGateRun.cpp: the decision between two Frontier Gate
// floors.
//
//	Continue  uiFIMUH6  continue; returns only the run number
//	Save      Ng73nFHJ  suspend; returns the squad, status 4
//	End       cAJp7U4l  give up and cash in; status 3, the response is the result
//	Retry     9pzHMBzq  restart the floor (one Hunter Orb)
//	Restart   v0m1FU0g  abandon the run
//
// Continue returns the run under Mg8K8Y1a like Start, Save an empty response; End returns
// the result (mu0kXAlV) and the rewards (QXFCkE67).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("FrontierGateContinue", FrontierGateContinue)
	handlers.Register("FrontierGateSave", FrontierGateSave)
	handlers.Register("FrontierGateEnd", FrontierGateEnd)
	handlers.Register("FrontierGateRetry", FrontierGateRetry)
	handlers.Register("FrontierGateRestart", FrontierGateRestart)
}

// storedRun is struct StoredRun, the player's run as FrontierGateNum and its squad.
type storedRun struct {
	num   packets.FrontierGateNum
	deck  []packets.FrontierGatePartyDeckInfo
	units []packets.FrontierGateUserUnitInfo
}

// loadRun is loadRun(identity), the active run; false with no run.
func loadRun(ctx context.Context, identity gme.UserIdentity) (*storedRun, error) {
	rows, err := db.DatabaseInterface.Read(ctx, theDb(), "user_frontier_gate_run",
		db.Data("frogate_id"),
		db.Data("frogate_num"),
		db.Data("mission_status"),
		db.Data("sel_support_id"),
		db.Data("party_deck_json"),
		db.Data("party_units_json"),
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return nil, err
	}
	if rows.Affected == 0 {
		return nil, nil
	}

	front32 := func(key string) packets.I32Str {
		v, _ := db.Front[int32](rows, key)
		return packets.I32Str(v)
	}
	out := &storedRun{}
	out.num.FrogateID = front32("frogate_id")
	out.num.FrogateNum = front32("frogate_num")
	out.num.MissionStatus = front32("mission_status")
	out.num.SelSupportID = front32("sel_support_id")
	// Neutral multipliers (the client divides by 100).
	out.num.PowerUpRateHp = 100.0
	out.num.PowerUpRateAtk = 100.0
	out.num.PowerUpRateDef = 100.0

	// The squad, stored as JSON (glz::read_json: default options); unreadable,
	// logged and read as best it can.
	deckJSON, _ := db.Front[string](rows, "party_deck_json")
	unitsJSON, _ := db.Front[string](rows, "party_units_json")
	if deckJSON != "" {
		deck, err := util.DecodeJSONSlice[packets.FrontierGatePartyDeckInfo]([]byte(deckJSON))
		out.deck = deck
		if err != nil {
			logWarn("FrontierGate: stored party deck did not parse; continuing without it")
		}
	}
	if unitsJSON != "" {
		units, err := util.DecodeJSONSlice[packets.FrontierGateUserUnitInfo]([]byte(unitsJSON))
		out.units = units
		if err != nil {
			logWarn("FrontierGate: stored party units did not parse; continuing without it")
		}
	}
	return out, nil
}

// FrontierGateContinue is HANDLEF(FrontierGateContinue).
func FrontierGateContinue(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateContinue: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateContinueReq
	_ = handlers.ReadRequest("FrontierGateContinue", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.FrontierGateRunStateResp
	noRun := false
	caught, err := tryDb(func() error {
		run, err := loadRun(ctx, identity)
		if err != nil {
			return err
		}
		if run == nil {
			// Nothing to continue: empty response, the client goes back to the list.
			logWarn("FrontierGateContinue: no active run for " + identity.UserID)
			noRun = true
			return nil
		}

		if run.num.FrogateNum != req.Run.FrogateNum {
			logWarn("FrontierGateContinue: client sent run handle " + itoa(int32(req.Run.FrogateNum)) +
				" but the stored run is " + itoa(int32(run.num.FrogateNum)) + "; continuing the stored one")
		}

		// The squad returned: Continue carries none.
		resp.Num = run.num
		resp.PartyDeck = run.deck
		resp.Units = run.units
		logInfo("FrontierGateContinue: restored " + itoa(len(resp.PartyDeck)) +
			" deck member(s), " + itoa(len(resp.Units)) + " unit(s)")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FrontierGateContinue: read failed: " + caught.Msg)
		return handlers.Success("{}"), nil
	}
	if noRun {
		return handlers.Success("{}"), nil
	}
	return handlers.SuccessPacket(&resp), nil
}

// FrontierGateSave is HANDLEF(FrontierGateSave), the suspension AND the squad with
// which it happens (Save is, with Start, the only one carrying the units).
func FrontierGateSave(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateSave: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateSaveReq
	_ = handlers.ReadRequest("FrontierGateSave", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	caught, err := tryDb(func() error {
		if _, err := db.DatabaseInterface.Update(ctx, theDb(), "user_frontier_gate_run",
			db.Data("mission_status", int32(req.Run.MissionStatus)),
			db.Data("party_deck_json", jsonArray(req.PartyDeck)),
			db.Data("party_units_json", jsonArray(req.Units)),
			db.Lookup("user_id", identity.UserID)); err != nil {
			return err
		}
		logInfo("FrontierGateSave: gate " + itoa(int32(req.Run.FrogateID)) +
			" suspended with status " + itoa(int32(req.Run.MissionStatus)) +
			" (" + itoa(len(req.PartyDeck)) + " deck member(s), " +
			itoa(len(req.Units)) + " unit(s) stored)")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FrontierGateSave: update failed: " + caught.Msg)
	}
	return handlers.Success("{}"), nil
}

// FrontierGateEnd is HANDLEF(FrontierGateEnd), the give-up: the run is paid for what
// its battles announced, closed, and the response carries the result, the
// rewards and the Merit Points.
func FrontierGateEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateEnd: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateEndReq
	_ = handlers.ReadRequest("FrontierGateEnd", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.FrontierGateEndResp
	err = inTransaction(ctx, func(transaction *db.Tx) error {
		run, ok, err := gmemission.LoadFrontierRun(ctx, transaction, identity)
		if err != nil {
			return err
		}
		if ok {
			result, err := gmemission.FinishFrontierRun(ctx, transaction, identity, run)
			if err != nil {
				return err
			}
			resp.FrontierEnd = append(resp.FrontierEnd, result.End)
			resp.FrontierRewards = result.Rewards
			// The gate's currencies are credited: the response carries the balances.
			if result.TokensChanged {
				tokens, err := events.LoadEventTokens(ctx, transaction, identity)
				if err != nil {
					return err
				}
				resp.EventTokenInfo = &tokens
			}
			if result.TicketsChanged {
				tickets, err := summon.LoadSummonTicketsV2(ctx, transaction, identity)
				if err != nil {
					return err
				}
				resp.SummonTicketV2User = &tickets
			}
		} else {
			// Nothing to pay, but the result scene wants a result.
			logWarn("FrontierGateEnd: no open run for " + identity.UserID)
			resp.FrontierEnd = append(resp.FrontierEnd,
				packets.FrontierEndInfo{GradeID: gmemission.FrontierGrade(0), BonusRate: 1.0})
		}
		teamInfo, err := gme.GetTeamInfo(ctx, transaction, identity)
		if err != nil {
			return err
		}
		if resp.TeamInfo, err = teamInfo.NonEmpty(); err != nil {
			return err
		}

		// The Merit Points: the singleton the result screen displays.
		if resp.AchievementInfo, err = events.LoadAchievementInfo(ctx, transaction, identity); err != nil {
			return err
		}

		logInfo("FrontierGateEnd: run " + itoa(int32(req.Run.FrogateNum)) +
			" retired with status " + itoa(int32(req.Run.MissionStatus)) +
			"; merit points now " + itoa(int32(resp.AchievementInfo.ID)))
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.SuccessPacket(&resp), nil
}

// FrontierGateRetry is HANDLEF(FrontierGateRetry), restarting the floor: the new
// squad replaces the old one (the units are kept), a Hunter Orb is debited
// if there is one (never a rejection mid-run).
func FrontierGateRetry(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateRetry: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateRetryReq
	_ = handlers.ReadRequest("FrontierGateRetry", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.FrontierGateRunStateResp
	noRun := false
	caught, err := tryDb(func() error {
		run, err := loadRun(ctx, identity)
		if err != nil {
			return err
		}
		if run == nil {
			logWarn("FrontierGateRetry: no active run for " + identity.UserID)
			noRun = true
			return nil
		}

		// Retry sends back the SQUAD but not the units.
		if len(req.PartyDeck) > 0 {
			if _, err := db.DatabaseInterface.Update(ctx, theDb(), "user_frontier_gate_run",
				db.Data("party_deck_json", jsonArray(req.PartyDeck)),
				db.Lookup("user_id", identity.UserID)); err != nil {
				return err
			}
			run.deck = req.PartyDeck
		}

		resp.Num = run.num
		resp.PartyDeck = run.deck
		resp.Units = run.units

		// THE HUNTER ORB, debited after the run is rebuilt.
		orbPaid, err := challenge.SpendHunterOrb(ctx, theDb(), identity)
		if err != nil {
			return err
		}
		orb := "NOT debited (none held; retry allowed anyway)"
		if orbPaid {
			orb = "debited"
		}
		logInfo("FrontierGateRetry: run " + itoa(int32(run.num.FrogateNum)) +
			" retried with " + itoa(len(resp.PartyDeck)) + " deck member(s), " +
			itoa(len(resp.Units)) + " unit(s); orb " + orb)
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FrontierGateRetry: failed: " + caught.Msg)
		return handlers.Success("{}"), nil
	}
	if noRun {
		return handlers.Success("{}"), nil
	}
	return handlers.SuccessPacket(&resp), nil
}

// FrontierGateRestart is HANDLEF(FrontierGateRestart), abandons the run: a
// FrontierGateStart will open a new one.
func FrontierGateRestart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateRestart: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateRestartReq
	_ = handlers.ReadRequest("FrontierGateRestart", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	caught, err := tryDb(func() error {
		if _, err := db.DatabaseInterface.Remove(ctx, theDb(), "user_frontier_gate_run",
			db.Lookup("user_id", identity.UserID)); err != nil {
			return err
		}
		logInfo("FrontierGateRestart: gate " + itoa(int32(req.Run.FrogateID)) +
			" run discarded; awaiting a fresh Start")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FrontierGateRestart: delete failed: " + caught.Msg)
	}
	return handlers.Success("{}"), nil
}
