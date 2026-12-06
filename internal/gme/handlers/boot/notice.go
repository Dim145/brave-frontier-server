package boot

// Port of gme/handlers/Notice.cpp: three requests with no state on this side, registered so
// that they do not close the session:
//
//	BannerClick      a5k36D28  a banner of the links screen was tapped (telemetry)
//	NoticeList       5s4aVWfc  the game's announcement board (dead: FUNC_NOTICE_LIST)
//	NoticeReadUpdate cuKwx5rF  an announcement was opened
//
// The operator's announcements go through NoticeInfo (NewsPosts.hpp).

import (
	"context"

	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("BannerClick", BannerClick)
	handlers.Register("NoticeList", NoticeList)
	handlers.Register("NoticeReadUpdate", NoticeReadUpdate)
}

// BannerClick is HANDLEF(BannerClick).
func BannerClick(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.BannerClickReq
	_ = handlers.ReadRequest("BannerClick", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	for _, banner := range req.Banners {
		logInfo("BannerClick: " + identity.UserID + " tapped banner " + banner.BannerID)
	}

	var resp packets.BannerClickResp
	resp.SignalKey.Key = "5EdKHavF"
	return handlers.SuccessPacket(&resp), nil
}

// NoticeList is HANDLEF(NoticeList), an empty array.
func NoticeList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.NoticeListReq
	_ = handlers.ReadRequest("NoticeList", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("NoticeList: empty board for " + identity.UserID +
		" (no notice data was dumped for this fork)")

	var resp packets.NoticeListResp
	resp.SignalKey.Key = "5EdKHavF"
	return handlers.SuccessPacket(&resp), nil
}

// NoticeReadUpdate is HANDLEF(NoticeReadUpdate).
func NoticeReadUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.NoticeReadUpdateReq
	_ = handlers.ReadRequest("NoticeReadUpdate", json, &req)

	if _, err := userIdentity(ctx, req.LoginInfo); err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.NoticeReadUpdateResp
	resp.SignalKey.Key = "5EdKHavF"
	return handlers.SuccessPacket(&resp), nil
}
