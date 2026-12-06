package events

// Port of gme/handlers/DailyTaskClaimReward.cpp: DailyTaskClaimReward (oP3bn47e), the
// Claim button of the Milestone Rewards and Redeem Prizes tabs. The prize id is the only
// input: tier or purchase, the server reads it on the MST row.

import (
	"context"

	"bfserver/internal/db"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("DailyTaskClaimReward", DailyTaskClaimReward) }

// DailyTaskClaimReward implements HANDLEF(DailyTaskClaimReward).
func DailyTaskClaimReward(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.DailyTaskClaimRewardReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		handlers.Logger().Error("DailyTaskClaimReward deserialization failed: " + err.Error())
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.DailyTaskClaimRewardResp
	resp.SignalKey = req.SignalKey
	resp.DailyTaskBonuses = theCache().InitializeResp().DailyTaskBonuses

	refusal, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		// The debit, the count and the gift together.
		result, err := ev.ClaimDailyTaskPrize(ctx, tx, identity, int32(req.Claim.PrizeID))
		if err != nil {
			return nil, err
		}
		switch result {
		case ev.DailyTaskClaimUnknownPrize:
			_ = tx.Rollback()
			return refuse(handlers.Error("Invalid claim", "no such prize"))
		case ev.DailyTaskClaimNotEnoughPoints:
			_ = tx.Rollback()
			return refuse(handlers.Error("Invalid claim", "not enough Brave Points"))
		case ev.DailyTaskClaimAlreadyClaimed:
			_ = tx.Rollback()
			return refuse(handlers.Error("Invalid claim", "that prize is already claimed"))
		}

		// The catalogue sent back in the SAME transaction that changed it.
		return nil, ev.FillDailyTaskTables(ctx, tx, identity, &resp.DailyTasks, &resp.DailyTaskPrizes)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}
	// Go extension (batch 104, X14): in the language of the request; in English, nothing changes.
	handlers.LocalizeDailyTaskTables(ctx, resp.DailyTasks, resp.DailyTaskPrizes)

	return handlers.SuccessPacket(&resp), nil
}
