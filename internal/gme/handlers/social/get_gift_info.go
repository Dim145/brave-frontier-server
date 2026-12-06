package social

// Port of gme/handlers/GetGiftInfo.cpp: GetGiftInfo (ifYoPJ46), sent by
// GiftRecieveConnectScene::initConnect to OPEN the gift screen. The screen is drawn from
// UserGiftInfoList and crashes on an EMPTY list: the box must arrive.
//
// GIFTS ARE NOT THE PRESENTS BOX: UserGiftInfo goes from one player to another (real
// friends, and the daily gift of the simulated friend). The pull, the preference, the
// sends of the day and the claim are in gme.LoadGiftInbox and gme.ClaimGifts.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("GetGiftInfo", GetGiftInfo) }

// GetGiftInfo is HANDLEF(GetGiftInfo).
func GetGiftInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("GetGiftInfo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.GetGiftInfoReq
	_ = handlers.ReadRequest("GetGiftInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.GetGiftInfoResp
	if resp.GiftInfo, err = gme.LoadGiftInbox(ctx, handlers.TheDb(), identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// glz::write_json cannot fail on this packet: the "{}" branch is not used.
	out := handlers.SuccessPacket(&resp)
	logInfo("GetGiftInfo: " + itoa(len(resp.GiftInfo)) + " gift(s) for " + identity.UserID)
	return out, nil
}
