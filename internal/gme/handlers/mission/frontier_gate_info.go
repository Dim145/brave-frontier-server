package mission

// Port of gme/handlers/FrontierGateInfo.cpp: FrontierGateInfo (M17pPotk), the list
// of Frontier Gate tiles (dPM7oJDl): one entry per gate of the catalogue,
// overlaid with the player's stored progress. Each gate is announced
// open (2014-01-01 → 2037-12-31) and offers the classic supports (type 1, ids
// < 1000). Registered in this package: the challenge package is not part of batch L3.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("FrontierGateInfo", FrontierGateInfo) }

// gateProgress is struct Progress of FrontierGateInfo.
type gateProgress struct {
	state      int32
	progress   int32
	score      int32
	supportID  int32
	missionID  string
	rewardsGot []string
}

// FrontierGateInfo is HANDLEF(FrontierGateInfo).
func FrontierGateInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FrontierGateInfo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FrontierGateInfoReq
	_ = handlers.ReadRequest("FrontierGateInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.FrontierGateInfoResp

	var rows db.InterfaceResult[db.Result]
	caught, err := tryDb(func() error {
		var err error
		rows, err = db.DatabaseInterface.Read(ctx, theDb(), "user_frontier_gates",
			db.Data("frogate_id"),
			db.Data("state"),
			db.Data("progress"),
			db.Data("score"),
			db.Data("mission_id"),
			db.Data("sel_support_id"),
			db.Data("rewards_got"),
			db.Lookup("user_id", identity.UserID))
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		// Empty response rather than a closed session.
		logWarn("FrontierGateInfo: SELECT failed: " + caught.Msg)
		return handlers.SuccessPacket(&resp), nil
	}

	// The stored progress, per gate (unordered_map::emplace: the first one
	// wins).
	savedByID := map[int32]gateProgress{}
	for _, row := range rows.Data.Rows() {
		p := gateProgress{
			state:     row.Int32("state"),
			progress:  row.Int32("progress"),
			score:     int32(min(max(row.Int64("score"), 0), int64(2147483647))),
			supportID: row.Int32("sel_support_id"),
			missionID: row.String("mission_id"),
		}
		for _, id := range getlineSplit(row.String("rewards_got"), ',') {
			if id != "" {
				p.rewardsGot = append(p.rewardsGot, id)
			}
		}
		key := row.Int32("frogate_id")
		if _, ok := savedByID[key]; !ok {
			savedByID[key] = p
		}
	}

	c := theCache()
	gateMst := c.FrontierGateMst()

	// WINDOW: each gate announced open, in the "YYYY-MM-DD HH:MM:SS" format.
	const (
		kOpenedAt  = "2014-01-01 00:00:00"
		kFarFuture = "2037-12-31 23:59:59"
	)

	// THE CHRISTMAS SUPPORTS: the classic boosts (support_type 1, ids < 1000).
	var offeredSupports []int32
	for _, support := range c.FrontierGateSupportMst() {
		if support.SupportType == 1 && support.ID < 1000 {
			offeredSupports = append(offeredSupports, int32(support.ID))
		}
	}

	resp.Gates = make([]packets.FrontierGateInfo, 0, len(gateMst))
	for _, gate := range gateMst {
		entry := packets.FrontierGateInfo{
			FrogateID: gate.ID,
			StartDate: kOpenedAt,
			EndDate:   kFarFuture,
		}
		entry.SupportIDList = append(packets.I32CommaList{}, offeredSupports...)

		// ENTRY MISSION AND BATTLE COUNT: the missions of the gate's dungeon.
		if missions, ok := c.MissionsByDungeon().Get(int32(gate.DungeonID)); ok && len(missions) > 0 {
			entry.MissionID = itoa(missions[0])
			entry.ProgressMax = packets.I32Str(int32(len(missions)))
		} else {
			logWarn("FrontierGateInfo: gate " + itoa(int32(gate.ID)) + " has no missions under dungeon " +
				itoa(int32(gate.DungeonID)) + ", skipping")
			continue
		}

		if saved, ok := savedByID[int32(gate.ID)]; ok {
			entry.State = packets.I32Str(saved.state)
			entry.Progress = packets.I32Str(saved.progress)
			entry.Score = packets.I32Str(saved.score)
			if saved.missionID != "" {
				entry.MissionID = saved.missionID
			}
			// The run's support stays offered; 0 (none) is never listed.
			if saved.supportID != 0 {
				listed := false
				for _, id := range entry.SupportIDList {
					if id == saved.supportID {
						listed = true
						break
					}
				}
				if !listed {
					entry.SupportIDList = append(entry.SupportIDList, saved.supportID)
				}
			}
			// The rewards already paid on this gate.
			entry.RewardInfoList = append(packets.StrCommaList{}, saved.rewardsGot...)
		} else {
			// Gate never started: 1 = available.
			entry.State = 1
		}

		resp.Gates = append(resp.Gates, entry)
	}

	return handlers.SuccessPacket(&resp), nil
}
