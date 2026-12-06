package events

// Port of gme/handlers/DailyTask.cpp: DailyTaskUserInfo (m7g0Ekb5, 7-character key
// Hd8c3Y6), the "Brave Points & Rewards" screen: daily tasks, tiers and prizes. The screen
// empties the lists it is about to receive: the three tables always go out, with the
// player's state laid on them when they are identified.

import (
	"context"
	"slices"

	"bfserver/internal/gme"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("DailyTaskUserInfo", DailyTaskUserInfo) }

// DailyTaskUserInfo implements HANDLEF(DailyTaskUserInfo).
func DailyTaskUserInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.DailyTaskUserInfoReq
	_ = handlers.ReadRequest("DailyTaskUserInfo", json, &req)

	init := theCache().InitializeResp()

	var resp packets.DailyTaskUserInfoResp
	resp.SignalKey.Key = "5EdKHavF"
	resp.DailyTaskBonuses = init.DailyTaskBonuses
	resp.DailyTaskPrizes = slices.Clone(init.DailyTaskPrizes)
	resp.DailyTasks = slices.Clone(init.DailyTasks)

	// The player's state, otherwise the bare catalogue (tutorial, new player).
	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), req.LoginInfo, false, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if res.Data.UserID != "" {
		if err := ev.FillDailyTaskTables(ctx, handlers.TheDb(), res.Data,
			&resp.DailyTasks, &resp.DailyTaskPrizes); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	// Go extension (batch 104, X14): in the language of the request; in English, nothing changes.
	handlers.LocalizeDailyTaskTables(ctx, resp.DailyTasks, resp.DailyTaskPrizes)

	return handlers.SuccessPacket(&resp), nil
}
