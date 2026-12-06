package campaign

// Port of gme/handlers/CampaignStart.cpp: CampaignStart (6Y0gaPQN), at the start of a
// new run, once the mission and squads are chosen (CampaignFieldInitScene): the
// mission state, the squads, the items and the squads' positions on the map. The run
// opens here. The master tables are no longer in it (intended deviation E46).

import (
	"context"

	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
)

func init() { handlers.Register("CampaignStart", CampaignStart) }

// CampaignStart ports HANDLEF(CampaignStart).
func CampaignStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignStart: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	// Intended deviation (E46): the chosen mission and the composed squads are read too.
	var req packets.CampaignStartRunReq
	_ = handlers.ReadRequest("CampaignStart", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	// Intended deviation (E46): the response no longer carries the ten master tables
	// (fillCampaignMst in the C++ server). The client has already chosen its mission and
	// keeps a raw pointer to it; a mission list sent back here replaces it and leaves
	// that pointer on a freed mission (see packets.CampaignStartRunResp).
	// CampaignMissionGet sends them before any choice.
	var resp packets.CampaignStartRunResp

	// Mission progress (Grand Missions only).
	caught, err := tryDb(func() error {
		missions, err := gmemission.LoadCampaignMissions(ctx, theDb(), identity)
		if err == nil {
			resp.Missions = missions
		}
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("CampaignStart: mission SELECT failed: " + caught.Msg)
	}

	// The campaign squads, or the ordinary squads as long as those do not
	// exist. The unit and the slot go too.
	caught, err = tryDb(func() error {
		rows, err := theDb().Exec(ctx,
			"SELECT deck_num, member_type, user_unit_id, disporder"+
				" FROM user_campaign_decks WHERE user_id=$1 ORDER BY deck_num, disporder;",
			kUserID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			if rows, err = theDb().Exec(ctx,
				"SELECT deck_num, member_type, user_unit_id, disp_order AS disporder"+
					" FROM user_decks WHERE user_id=$1 AND deck_type = 1 ORDER BY deck_num, disp_order;",
				kUserID); err != nil {
				return err
			}
		}
		for _, r := range rows.Rows() {
			resp.PartyDecks = append(resp.PartyDecks, packets.CampaignStartDeckEntry{
				DeckNum:    packets.I32Str(r.Int32("deck_num")),
				MemberType: packets.I32Str(r.Int32("member_type")),
				UserUnitID: r.String("user_unit_id"),
				DispOrder:  packets.I32Str(r.Int32("disporder")),
			})
		}
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("CampaignStart: deck SELECT failed: " + caught.Msg)
	}

	// Where each squad stands on the map (Yusr3Zg5).
	caught, err = tryDb(func() error {
		// Intended deviation (E46): the new run starts from the starting points of the
		// requested mission (map_init_point), not from the previous run's positions nor
		// from zeros, which the client takes as is (squads off the map).
		if len(req.Mission) > 0 {
			nums := make([]int32, 0, len(req.Members))
			for _, m := range req.Members {
				nums = append(nums, int32(m.DeckNum))
			}
			if decks, ok := gmemission.CampaignStartDeckPos(req.Mission[0].MissionID, nums); ok {
				resp.MissionDecks = decks
				return gmemission.ResetCampaignDeckPos(ctx, theDb(), identity, decks)
			}
		}
		decks, err := gmemission.LoadCampaignDeckPos(ctx, theDb(), identity)
		if err == nil {
			resp.MissionDecks = decks
		}
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("CampaignStart: deck position SELECT failed: " + caught.Msg)
	}

	// The item list, and the run opens: a CampaignEnd pays once per
	// opened run.
	caught, err = tryDb(func() error {
		if err := gmemission.EnsureCampaignState(ctx, theDb(), identity); err != nil {
			return err
		}
		if _, err := theDb().Exec(ctx,
			"UPDATE user_campaign_state SET run_open = 1 WHERE user_id = $1;", identity.UserID); err != nil {
			return err
		}
		state, err := theDb().Exec(ctx,
			"SELECT eqp_items, rsv_items FROM user_campaign_state WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if !state.Empty() {
			resp.EqpItems = gmemission.ParseCampaignItems(state.At(0).String("eqp_items"))
			resp.RsvItems = gmemission.ParseCampaignItems(state.At(0).String("rsv_items"))
		}
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("CampaignStart: state read failed: " + caught.Msg)
	}

	logInfo("CampaignStart: " + itoa(len(resp.Missions)) + " mission(s), " +
		itoa(len(resp.EqpItems)) + "+" + itoa(len(resp.RsvItems)) + " item slot(s), " +
		"master tables left to CampaignMissionGet") // Intended deviation (E46)

	return handlers.SuccessPacket(&resp), nil
}
