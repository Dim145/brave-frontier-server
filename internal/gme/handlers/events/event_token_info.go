package events

// Port of gme/handlers/EventTokenInfo.cpp: EventTokenInfo (f49als4D), the event token
// balances, sent when the client enters the town Bazaar. The body is only the identity;
// the response is the l234vdKs list (full replacement).

import (
	"context"
	"strconv"

	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("EventTokenInfo", EventTokenInfo) }

// EventTokenInfo implements HANDLEF(EventTokenInfo).
func EventTokenInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.EventTokenInfoReq
	_ = handlers.ReadRequest("EventTokenInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.EventTokenInfoResp
	if resp.EventTokenInfo, err = ev.LoadEventTokens(ctx, handlers.TheDb(), identity); err != nil {
		return handlers.HandleResult{}, err
	}

	handlers.Logger().Info("EventTokenInfo: " + strconv.Itoa(len(resp.EventTokenInfo)) +
		" token balance(s) for " + identity.UserID)

	return handlers.SuccessPacket(&resp), nil
}
