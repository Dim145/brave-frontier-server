package events

// Port of gme/handlers/Achievement.cpp: GetAchievementInfo (YPBU7MD8), the Randall
// achievements screen. The request is a QUESTION: mode 1 wants the achievement list, 2 the
// shop, filtered by category and subcategory; without a selector, both.
// The MST tables (H9ATfJ38, 82CcMZhp, 1tJiqKgZ) go out too, as in the C++.

import (
	"context"
	"strconv"

	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("GetAchievementInfo", GetAchievementInfo) }

// GetAchievementInfo implements HANDLEF(GetAchievementInfo).
func GetAchievementInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GetAchievementInfoReq
	_ = handlers.ReadRequest("GetAchievementInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The selector. A body without a node asks for everything (first visit of a session).
	var mode, category, condType int32
	for _, node := range req.Nodes {
		mode = int32(node.Mode)
		category = int32(node.Category)
		condType = int32(node.SubCategory)
		handlers.Logger().Info("GetAchievementInfo: mode=" + itoa(mode) + " category=" + itoa(category) +
			" sub_category=" + itoa(condType))
	}

	var resp packets.GetAchievementInfoResp
	resp.SignalKey.Key = "5EdKHavF"

	// The catalogues: cheap to repeat.
	c := theCache()
	subjectMst := c.AchievementSubjectMst()
	tradeMst := c.AchievementTradeMst()
	rateMst := c.AchievementDeliverRateMst()
	resp.SubjectMst = &subjectMst
	resp.TradeMst = &tradeMst
	resp.DeliverRateMst = &rateMst

	// The balance the screen shows, which only this block writes.
	if resp.AchievementInfo, err = ev.LoadAchievementInfo(ctx, handlers.TheDb(), identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// Mode 2: the shop; everything else (empty selector included): the list.
	if mode != 2 {
		subjects, err := ev.LoadAchievementSubjects(ctx, handlers.TheDb(), identity, category, condType)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.Subjects = &subjects
	}
	if mode != 1 {
		trades, err := ev.LoadAchievementTrades(ctx, handlers.TheDb(), identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.Trades = &trades
	}

	// LcFCx1Uz stays empty: the conditions of the SP tab are Trials.
	sentSubjects, sentTrades := 0, 0
	if resp.Subjects != nil {
		sentSubjects = len(*resp.Subjects)
	}
	if resp.Trades != nil {
		sentTrades = len(*resp.Trades)
	}
	handlers.Logger().Info("GetAchievementInfo: " + strconv.Itoa(len(subjectMst)) + " achievement(s), " +
		strconv.Itoa(len(tradeMst)) + " shop offer(s); sent " + strconv.Itoa(sentSubjects) +
		" progress row(s) and " + strconv.Itoa(sentTrades) + " purchase row(s) for " + identity.UserID +
		" (" + itoa(int32(resp.AchievementInfo.ID)) + " merit points)")

	return handlers.SuccessPacket(&resp), nil
}
