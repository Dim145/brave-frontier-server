package boot

// Port of gme/handlers/Scenario.cpp: the memory of the cutscenes already seen. The cutscenes
// are in the client (F_SCENARIO_MST); the server keeps those the player has seen
// (user_scenarios).
//
//	GetScenarioPlayingInfo  VRfsv4e3  the set of scenarios seen (sBbp47fi)
//	RaidUpScenarioInfo      R38qvphm  stores a scenario seen ("Up" = update)
//
// Registered here, and not with the missions: startup requests (ported by
// batch L1).

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("GetScenarioPlayingInfo", GetScenarioPlayingInfo)
	handlers.Register("RaidUpScenarioInfo", RaidUpScenarioInfo)
}

// GetScenarioPlayingInfo is HANDLEF(GetScenarioPlayingInfo), a bare request (identity
// only).
func GetScenarioPlayingInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("GetScenarioPlayingInfo: " + redacted(json))

	var req packets.GetScenarioPlayingInfoReq
	_ = handlers.ReadRequest("GetScenarioPlayingInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := identity.UserID

	var resp packets.GetScenarioPlayingInfoResp
	rows, err := handlers.TheDb().Exec(ctx,
		"SELECT scenario_id FROM user_scenarios WHERE user_id = $1;", userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	seen := map[uint32]bool{}
	for _, row := range rows.Rows() {
		id := row.Uint32("scenario_id")
		seen[id] = true
		resp.Scenarios = append(resp.Scenarios, packets.UserScenarioInfo{
			ScenarioID: packets.U32Str(id),
		})
	}

	// Intended deviation E47: the scenarios of the won missions and of their dungeons, for the
	// Gate of memories (gme.ReplayableScenarios; BF_SCENARIO_REPLAY=false: nothing).
	if gme.ScenarioReplay() {
		done, err := gme.GetClearedMissions(ctx, handlers.TheDb(), identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		cleared := make([]int32, 0, len(done))
		for _, d := range done {
			cleared = append(cleared, int32(d.MissionID))
		}
		for _, id := range gme.ReplayableScenarios(cleared) {
			if !seen[id] {
				resp.Scenarios = append(resp.Scenarios, packets.UserScenarioInfo{ScenarioID: packets.U32Str(id)})
			}
		}
	}

	return handlers.SuccessPacket(&resp), nil
}

// RaidUpScenarioInfo is HANDLEF(RaidUpScenarioInfo), stores a scenario seen. The format of
// N4XVE1uA is not checked: a non-numeric value is logged and skipped. An unreadable body is
// acknowledged without storing anything (an error response would send the player back to
// the home screen).
func RaidUpScenarioInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("RaidUpScenarioInfo (CAPTURE — N4XVE1uA format unverified): " + redacted(json))

	var req packets.RaidUpScenarioInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("RaidUpScenarioInfo: unreadable body, acknowledged without storing: " + err.Error())
		return handlers.Success("{}"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := identity.UserID

	now := gme.UnixNow()

	for _, node := range req.Nodes {
		if node.ScenarioInfo == "" {
			continue
		}

		// The integer value must be the id: stoul would read "0" in the composite
		// marker "0,0@0@2@1&|0,0".
		scenarioID, n, ec := util.FromCharsUint32(node.ScenarioInfo)
		if ec != util.FromCharsOK || n != len(node.ScenarioInfo) || scenarioID == 0 {
			logWarn("RaidUpScenarioInfo: non-numeric N4XVE1uA payload (composite " +
				"format? capture above): " + node.ScenarioInfo)
			continue
		}

		caught, err := tryDb(func() error {
			_, err := handlers.TheDb().Exec(ctx,
				"INSERT OR IGNORE INTO user_scenarios (user_id, scenario_id, viewed_at) "+
					"VALUES ($1, $2, $3);",
				userID, scenarioID, now)
			return err
		})
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if caught != nil {
			logError("RaidUpScenarioInfo: store failed for " + utoa(scenarioID) + ": " + caught.Msg)
			continue
		}
		logInfo("RaidUpScenarioInfo: stored viewed scenario " + utoa(scenarioID))
	}

	return handlers.Success("{}"), nil
}
