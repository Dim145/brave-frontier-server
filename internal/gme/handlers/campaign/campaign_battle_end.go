package campaign

// Port of gme/handlers/CampaignBattleEnd.cpp: CampaignBattleEnd (pTNB6yw3), a battle
// of a Grand Quest run is over, not the run. The run's archive (wVTBA6b5: zel and
// karma picked up, cumulative) is kept; a successful CampaignEnd pays it.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
)

func init() { handlers.Register("CampaignBattleEnd", CampaignBattleEnd) }

// CampaignBattleEnd ports HANDLEF(CampaignBattleEnd).
func CampaignBattleEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignBattleEnd: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignBattleEndReq
	_ = handlers.ReadRequest("CampaignBattleEnd", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	if req.MissionId != "" {
		if err := gmemission.OpenCampaignRun(ctx, theDb(), identity, req.MissionId); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	if len(req.Archive) > 0 {
		archive := req.Archive[0]
		if err := gmemission.EnsureCampaignState(ctx, theDb(), identity); err != nil {
			return handlers.HandleResult{}, err
		}
		if _, err := theDb().Exec(ctx,
			"UPDATE user_campaign_state SET run_zel = $1, run_karma = $2, run_open = 1 WHERE user_id = $3;",
			int64(max(int32(archive.GetZel), 0)),
			int64(max(int32(archive.GetKarma), 0)),
			identity.UserID); err != nil {
			return handlers.HandleResult{}, err
		}
		logInfo("CampaignBattleEnd: run so far " + itoa(int32(archive.GetZel)) + " zel, " +
			itoa(int32(archive.GetKarma)) + " karma")
	}

	// The battle moved the squad: the new cell is kept too.
	if req.DeckPos != nil {
		if err := gmemission.StoreCampaignDeckPos(ctx, theDb(), identity, *req.DeckPos); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	var resp packets.CampaignBattleEndResp
	teamInfo, err := gme.GetTeamInfo(ctx, theDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = teamInfo.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}
