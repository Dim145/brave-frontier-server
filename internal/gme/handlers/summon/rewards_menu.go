package summon

// Port of gme/handlers/RewardsMenu.cpp: the Rewards menu tiles served by the modules of
// this batch: Slots (SlotAction, vChFp73J), mystery chest (MysteryBoxList, pAJ2Xesw;
// MysteryBoxClaim, 2paswUpR) and daily wheel (DailyLogin, 4aClzokO).

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("SlotAction", SlotAction)
	handlers.Register("MysteryBoxList", MysteryBoxList)
	handlers.Register("MysteryBoxClaim", MysteryBoxClaim)
	handlers.Register("DailyLogin", DailyLogin)
}

// SlotAction is HANDLEF(SlotAction), the Brave Slots lever. d04gRmkE is the number of
// medals inserted; the response carries one result per pull, the medal balance,
// team_info and the blocks of the units or items won.
func SlotAction(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	handlers.Logger().Info("SlotAction: " + redacted(json))

	var req packets.SlotActionReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	drawCount := int32(1)
	if len(req.Entries) > 0 {
		drawCount = int32(req.Entries[0].DrawCnt)
	}

	var resp packets.SlotActionResp
	var granted gme.GrantedRewards
	var buffer []byte

	// ONE TRANSACTION for the bet, the prizes of each pull and the response (#27);
	// committed at the end of the handler (destruction of the shared_ptr).
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchRollback(tx, func() error {
		// A rejected pull replies with the balance and the header rather than an error, so
		// that the machine resynchronises.
		results, err := gmesummon.PlayBraveSlot(ctx, tx, identity, drawCount, &granted)
		if err != nil {
			return err
		}
		resp.Results = results

		if resp.MedalInfo, err = gmesummon.LoadBraveMedals(ctx, tx, identity); err != nil {
			return err
		}
		if resp.TeamInfo, err = teamInfo(ctx, tx, identity); err != nil {
			return err
		}
		// A unit or item won has no other path to the client.
		if err := gme.EmitGrantedRewards(ctx, tx, identity, granted, &resp); err != nil {
			return err
		}
		buffer = packets.Marshal(&resp)
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(string(buffer)), nil
}

// MysteryBoxList is HANDLEF(MysteryBoxList), the list of chests. The archive's chests
// are given on the first visit (never given again once opened).
func MysteryBoxList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	handlers.Logger().Info("MysteryBoxList: " + redacted(json))

	var req packets.MysteryBoxListReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	if err := gmesummon.ProvisionMysteryChests(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.MysteryBoxListResp
	if resp.Boxes, err = gmesummon.ListMysteryChests(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	result := handlers.SuccessPacket(&resp)
	handlers.Logger().Info("MysteryBoxList: " + itoa(len(resp.Boxes)) + " chest(s) for " + identity.UserID)
	return result, nil
}

// MysteryBoxClaim is HANDLEF(MysteryBoxClaim); it opens a chest (rEFRefr8). A rejected
// claim (unknown, already opened, expired) still replies with the list and the header,
// so that the screen resynchronises.
func MysteryBoxClaim(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	handlers.Logger().Info("MysteryBoxClaim: " + redacted(json))

	var req packets.MysteryBoxClaimReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}
	if len(req.Entries) == 0 {
		return handlers.Error("MysteryBoxClaim: no chest in request"), nil
	}

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.MysteryBoxClaimResp
	var granted gme.GrantedRewards
	if _, err := gmesummon.ClaimMysteryChest(ctx, d, identity, req.Entries[0].BoxID, &resp.Rewards, &granted); err != nil {
		return handlers.HandleResult{}, err
	}

	if resp.Boxes, err = gmesummon.ListMysteryChests(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	// The chest's units and items have no other path to the client.
	if err := gme.EmitGrantedRewards(ctx, d, identity, granted, &resp); err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.SuccessPacket(&resp), nil
}

// DailyLogin is HANDLEF(DailyLogin), the wheel spin (sent just before wheelSpin(), not
// when the tile opens). The read, the prize and the write share ONE transaction (ticket
// #166): simultaneous copies go through one after another and only the first one spins.
// The response is built after the commit.
func DailyLogin(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	handlers.Logger().Info("DailyLogin: " + redacted(json))

	var req packets.DailyLoginReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The prize BEFORE the consumption: AwardDailySpin reads SpinsUsed (first spin of the
	// day, guaranteed Gem) and ConsumeDailySpin moves SpinDay forward.
	state := gmesummon.NewDailySpinState()
	spunDay := int32(0)
	awarded := "nothing (no spins left)"
	var granted gme.GrantedRewards
	spun := false
	{
		tx, err := gme.NewTransaction(ctx, d)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		err = catchRollback(tx, func() error {
			var err error
			if state, err = gmesummon.LoadDailySpin(ctx, tx, identity); err != nil {
				return err
			}
			// The day played: ConsumeDailySpin moves SpinDay forward.
			spunDay = state.SpinDay

			if state.SpinsUsed < gmesummon.KDailySpinLimit {
				if awarded, err = gmesummon.AwardDailySpin(ctx, tx, identity, &state, &granted); err != nil {
					return err
				}
			}

			spun, err = gmesummon.ConsumeDailySpin(ctx, tx, identity, &state)
			return err
		})
		if err != nil {
			return handlers.HandleResult{}, err
		}

		// Nothing was kept, so nothing can be shown as won.
		if !gme.CommitTransaction(tx) {
			return handlers.RefuseToHome("The Daily Spin could not be saved. Please try again.",
				"DailyLogin: spin transaction did not commit"), nil
		}
	}

	if !spun {
		handlers.Logger().Info("DailyLogin: user " + identity.UserID +
			" has no spins left today (" + itoa(state.SpinsUsed) +
			"/" + itoa(gmesummon.KDailySpinLimit) + ")")
	}

	// ⚠ id and next_reward_id are PRIZE IDS, not days; current_day IS a day ("Days: N"),
	// the one just played.
	var resp packets.DailyLoginResp
	resp.DailyLoginRewards.ID = packets.I32Str(state.LastRewardID)
	resp.DailyLoginRewards.CurrentDay = packets.I32Str(spunDay)
	resp.DailyLoginRewards.UserCurrentCount = packets.I32Str(state.SpinsUsed)
	resp.DailyLoginRewards.UserSpinLimitCount = packets.I32Str(gmesummon.KDailySpinLimit)
	resp.DailyLoginRewards.NextRewardID = packets.I32Str(gmesummon.DailySpinAnchor(spunDay + 1))

	// "N day(s) more to guaranteed Gem!", shared with Initialize; both halves empty after
	// the final row.
	label := gmesummon.GetDailySpinGemLabel(spunDay)
	resp.DailyLoginRewards.RemainingDaysTillGuaranteedReward = label.Counter
	resp.DailyLoginRewards.Message = label.Message

	// The wheel also pays currencies, units and items: the header and the prize blocks
	// go out here.
	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gme.EmitGrantedRewards(ctx, d, identity, granted, &resp); err != nil {
		return handlers.HandleResult{}, err
	}

	result := handlers.SuccessPacket(&resp)
	handlers.Logger().Info("DailyLogin: user " + identity.UserID +
		" reward id " + itoa(state.LastRewardID) +
		", awarded " + awarded +
		", used " + itoa(state.SpinsUsed) + "/" + itoa(gmesummon.KDailySpinLimit) +
		", next day " + itoa(state.SpinDay))
	return result, nil
}
