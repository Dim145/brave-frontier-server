package boot

// Port of gme/handlers/GetPlayerInfo.cpp: GetPlayerInfo (vUQrAV65), the read of the Records /
// Archive screens: the two archive blocks (zI2tJB7R, PQ56vbkI), the trophy tiers, the arena
// ranking and the squad. The request carries nothing more than the identity.

import (
	"context"

	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("GetPlayerInfo", GetPlayerInfo) }

// GetPlayerInfo is HANDLEF(GetPlayerInfo).
func GetPlayerInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("GetPlayerInfo: " + redacted(json))

	var req packets.GetPlayerInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("GetPlayerInfo: bad request JSON: " + err.Error())
		return handlers.Error("Deserialization error"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	d := handlers.TheDb()
	var resp packets.GetPlayerInfoResp
	if resp.Archive, err = gme.LoadTeamArchive(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The tiers next to the counters: without a list, each trophy stays at 0.
	if len(resp.Archive) > 0 {
		if resp.TrophyGrades, err = gmeboot.LoadTrophyGrades(ctx, d, identity, &resp.Archive[0]); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if resp.ArenaArchive, err = challenge.Arena.LoadArenaArchive(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.ArenaInfo, err = challenge.Arena.LoadArenaInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.SuccessPacket(&resp), nil
}
