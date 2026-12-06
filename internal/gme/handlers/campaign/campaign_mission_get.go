package campaign

// Port of gme/handlers/CampaignMissionGet.cpp: CampaignMissionGet (RSm6p2d4), the
// state of each Grand Mission (2I9V0o6J) and the ten Grand Quest master tables,
// which must arrive BEFORE a run starts.

import (
	"context"

	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
)

func init() { handlers.Register("CampaignMissionGet", CampaignMissionGet) }

// CampaignMissionGet ports HANDLEF(CampaignMissionGet).
func CampaignMissionGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignMissionGet: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignMissionGetReq
	_ = handlers.ReadRequest("CampaignMissionGet", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.CampaignMissionGetResp

	// Grand Missions only, with the rewards already earned.
	caught, err := tryDb(func() error {
		var err error
		resp.Missions, err = gmemission.LoadCampaignMissions(ctx, theDb(), identity)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("CampaignMissionGet: SELECT failed: " + caught.Msg)
		return handlers.Success("{}"), nil
	}

	// The Grand Quest master tables (fillCampaignMst).
	mst := gmemission.LoadCampaignMst()
	resp.MissionMst = mst.MissionMst
	resp.MapMst = mst.MapMst
	resp.SpotMst = mst.SpotMst
	resp.RouteMst = mst.RouteMst
	resp.IconMst = mst.IconMst
	resp.TreasureMst = mst.TreasureMst
	resp.FlgMst = mst.FlgMst
	resp.EndCndMst = mst.EndCndMst
	resp.EventMst = mst.EventMst
	resp.RewardBonusMst = mst.RewardBonusMst

	logInfo("CampaignMissionGet: " + itoa(len(resp.Missions)) + " mission(s) and the " +
		itoa(len(resp.SpotMst)) + " map spots behind them")

	return handlers.SuccessPacket(&resp), nil
}
