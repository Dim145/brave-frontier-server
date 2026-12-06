package boot

// Port of gme/handlers/UpdateInfoLight.cpp: UpdateInfoLight (ynB7X5P9, the "anything
// new for me?" poll on every return to the home screen), UpdateInfo (RUV94Dqz, the
// 30-minute refresh), NoticeUpdate (68pTQAJv, the announcement list, empty) and
// UserLoginCampaignInfo (5fc8bf2c, the 12-hour login calendar check).

import (
	"context"

	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/challenge"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("UpdateInfoLight", UpdateInfoLight)
	handlers.Register("UpdateInfo", UpdateInfo)
	handlers.Register("NoticeUpdate", NoticeUpdate)
	handlers.Register("UserLoginCampaignInfo", UserLoginCampaignInfo)
}

// UpdateInfoLight ports HANDLEF(UpdateInfoLight). Squad, cleared missions, visited
// screens and partial snapshot of the Hunter Orbs; NEVER the unit list
// (4ceMWH6k empties a list the home screen holds pointers into).
func UpdateInfoLight(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UpdateInfoLightReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.UpdateInfoLightResp

	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.ClearMissionInfo, err = gme.GetClearedMissions(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.EnteredFeatures, err = gmeboot.LoadFeatureVisits(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.HunterOrbs, err = challenge.LoadHunterOrbRefresh(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	logInfo("UpdateInfoLight: refreshed team info + " +
		itoa(len(resp.ClearMissionInfo)) + " cleared mission(s)")

	return handlers.SuccessPacket(&resp), nil
}

// UpdateInfo ports HANDLEF(UpdateInfo), the same payload as UpdateInfoLight plus the
// server time that restarts the client's timer.
func UpdateInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UpdateInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// A player who reaches rank 50 during a session receives the selector within
	// 30 minutes (see Initialize).
	if _, err := summon.GrantStarterSelectorIfDue(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.UpdateInfoResp
	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.ClearMissionInfo, err = gme.GetClearedMissions(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.EnteredFeatures, err = gmeboot.LoadFeatureVisits(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.HunterOrbs, err = challenge.LoadHunterOrbRefresh(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	resp.UpdateInfo.ServerTime = packets.I32Str(int32(gme.UnixNow()))

	logInfo("UpdateInfo: 30-minute refresh — team info + " +
		itoa(len(resp.ClearMissionInfo)) + " cleared mission(s)")

	return handlers.SuccessPacket(&resp), nil
}

// NoticeUpdate ports HANDLEF(NoticeUpdate), the announcement list. None offline: the
// empty lists tell the client that loading is done.
func NoticeUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.NoticeUpdateReq
	_ = handlers.ReadRequest("NoticeUpdate", json, &req)

	if _, err := userIdentity(ctx, req.LoginInfo); err != nil {
		return handlers.HandleResult{}, err
	}

	kind := int32(-1)
	if len(req.Notice) > 0 {
		kind = int32(req.Notice[0].NoticeKind)
	}
	logInfo("NoticeUpdate: kind " + itoa(kind) + " — no notices")

	return handlers.SuccessPacket(&packets.NoticeUpdateResp{}), nil
}

// UserLoginCampaignInfo ports HANDLEF(UserLoginCampaignInfo); it turns the login
// calendar of a client left open past the day change (08:00 UTC).
// advanceLoginCampaign is idempotent within the day. A database error still answers
// with SUCCESS (an error response would close the client).
func UserLoginCampaignInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UserLoginCampaignInfoReq
	_ = handlers.ReadRequest("UserLoginCampaignInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.UserLoginCampaignInfoResp
	var state ev.LoginCampaignState
	caught, err := tryDb(func() error {
		var err error
		state, err = ev.AdvanceLoginCampaign(ctx, handlers.TheDb(), identity)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("UserLoginCampaignInfo: DB error: " + caught.Msg)
		return handlers.Success("{}"), nil
	}
	resp.CampaignInfo = ev.LoginCampaignInfo(state)
	firstDay := ""
	if state.FirstForTheDay {
		firstDay = " (new day, granted)"
	}
	logInfo("UserLoginCampaignInfo: day " + itoa(state.CurrentDay) + "/" + itoa(state.TotalDays) + firstDay)

	return handlers.SuccessPacket(&resp), nil
}
