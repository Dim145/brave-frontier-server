package mission

// Port of gme/handlers/FrontierGateStart.cpp: FrontierGateStart (l3lkDBSc), opens a
// Frontier Gate run, or RESUMES it (the client sends it before each floor): a
// run open on THIS gate resumes without a Hunter Orb; otherwise an orb is
// debited and the run opens (one per player). The response sends back the squad, which
// makes the battle loadable.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("FrontierGateStart", FrontierGateStart) }

// kNeutralPowerUpRate is the neutral multiplier (the client divides by 100).
const kNeutralPowerUpRate packets.F32Str = 100.0

// FrontierGateStart is HANDLEF(FrontierGateStart).
func FrontierGateStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateStart: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateStartReq
	_ = handlers.ReadRequest("FrontierGateStart", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	gateID := int32(req.Frogate.FrogateID)

	// THE SUPPORT IS CHECKED BEFORE BEING STORED OR SENT BACK ("None" sends
	// uninitialised memory, 0xCCCCCCCC): an unknown id becomes 0.
	c := theCache()
	supportKnown := false
	for _, s := range c.FrontierGateSupportMst() {
		if s.ID == req.Frogate.SupportID {
			supportKnown = true
			break
		}
	}
	supportID := int32(0)
	if supportKnown {
		supportID = int32(req.Frogate.SupportID)
	}
	if !supportKnown && req.Frogate.SupportID != 0 {
		hint := ""
		if req.Frogate.SupportID == -858993460 {
			hint = " (0xCCCCCCCC — client sent uninitialised memory, likely \"None\" selected)"
		}
		logWarn("FrontierGateStart: support id " + itoa(int32(req.Frogate.SupportID)) +
			" is not in FrontierGateSupportMst" + hint + "; storing 0 instead")
	}

	// A gate unknown to the catalogue: empty response.
	gateKnown := false
	for _, gate := range c.FrontierGateMst() {
		if int32(gate.ID) == gateID {
			gateKnown = true
			break
		}
	}
	if !gateKnown {
		logWarn("FrontierGateStart: unknown frogate_id " + itoa(gateID) + ", refusing to open a run")
		return handlers.Success("{}"), nil
	}

	var resp packets.FrontierGateStartResp

	refused := false
	caught, err := tryDb(func() error {
		existing, err := db.DatabaseInterface.Read(ctx, theDb(), "user_frontier_gate_run",
			db.Data("frogate_id"),
			db.Data("frogate_num"),
			db.Data("sel_support_id"),
			db.Lookup("user_id", identity.UserID))
		if err != nil {
			return err
		}

		// The squad is always the client's latest.
		deckJSON := jsonArray(req.PartyDeck)
		unitsJSON := jsonArray(req.Units)

		sameGate := false
		if existing.Affected > 0 {
			id, err := db.Front[int32](existing, "frogate_id")
			if err != nil {
				return err
			}
			sameGate = id == gateID
		}
		if sameGate {
			runNum, err := db.Front[int32](existing, "frogate_num")
			if err != nil {
				return err
			}
			// The support is chosen on entry; a resume without support keeps the
			// run's one.
			runSupport := supportID
			if supportID == 0 {
				if runSupport, err = db.Front[int32](existing, "sel_support_id"); err != nil {
					return err
				}
			}

			if _, err := db.DatabaseInterface.Update(ctx, theDb(), "user_frontier_gate_run",
				db.Data("mission_status", int32(0)),
				db.Data("sel_support_id", runSupport),
				db.Data("party_deck_json", deckJSON),
				db.Data("party_units_json", unitsJSON),
				db.Lookup("user_id", identity.UserID)); err != nil {
				return err
			}

			resp.Num.FrogateNum = packets.I32Str(runNum)
			resp.Num.FrogateID = packets.I32Str(gateID)
			resp.Num.SelSupportID = packets.I32Str(runSupport)
			resp.Num.MissionStatus = 0
			logInfo("FrontierGateStart: " + identity.UserID + " resumes run " + itoa(runNum) +
				" on gate " + itoa(gateID) + " (no orb)")
			return nil
		}

		// THE HUNTER ORB: a run costs one, debited by the server on
		// opening.
		paid, err := challenge.SpendHunterOrb(ctx, theDb(), identity)
		if err != nil {
			return err
		}
		if !paid {
			logWarn("FrontierGateStart: " + identity.UserID +
				" has no Hunter Orbs; refusing to open gate " + itoa(gateID))
			refused = true
			return nil
		}

		// frogate_num advances by one with each run opened by this player.
		runNum := int32(1)
		if existing.Affected > 0 {
			num, err := db.Front[int32](existing, "frogate_num")
			if err != nil {
				return err
			}
			runNum = num + 1
		}

		// One run per player: opening one on another gate replaces
		// the old one.
		if _, err := db.DatabaseInterface.Upsert(ctx, theDb(), "user_frontier_gate_run",
			db.Cells{
				db.Data("user_id", identity.UserID),
				db.Data("frogate_id", gateID),
				db.Data("frogate_num", runNum),
				db.Data("mission_status", int32(0)),
				db.Data("sel_support_id", supportID),
				db.Data("party_deck_json", deckJSON),
				db.Data("party_units_json", unitsJSON),
				db.Data("run_score", int32(0)),
				db.Data("run_progress", int32(0)),
				db.Data("run_note", ""),
				db.Data("run_od_info", ""),
				db.Data("run_rewards", ""),
			},
			db.Keys{"user_id"}, nil); err != nil {
			return err
		}

		resp.Num.FrogateNum = packets.I32Str(runNum)
		resp.Num.FrogateID = packets.I32Str(gateID)
		resp.Num.SelSupportID = packets.I32Str(supportID)
		resp.Num.MissionStatus = 0
		logInfo("FrontierGateStart: " + identity.UserID + " opens run " + itoa(runNum) +
			" on gate " + itoa(gateID) + " (1 Hunter Orb)")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FrontierGateStart: run update failed: " + caught.Msg)
		return handlers.Success("{}"), nil
	}
	if refused {
		return handlers.Success("{}"), nil
	}

	resp.Num.PowerUpRateHp = kNeutralPowerUpRate
	resp.Num.PowerUpRateAtk = kNeutralPowerUpRate
	resp.Num.PowerUpRateDef = kNeutralPowerUpRate

	// THE SQUAD SENT BACK: what makes the battle loadable.
	resp.PartyDeck = req.PartyDeck
	resp.Units = req.Units

	logInfo("FrontierGateStart: echoing " + itoa(len(resp.PartyDeck)) +
		" deck member(s) and " + itoa(len(resp.Units)) + " unit(s)")

	return handlers.SuccessPacket(&resp), nil
}
