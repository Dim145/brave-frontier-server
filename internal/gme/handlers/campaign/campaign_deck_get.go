package campaign

// Port of gme/handlers/CampaignDeckGet.cpp: CampaignDeckGet (C3a0VnQK), the Grand
// Quest squads for the squad screen (w5vHLT0q). With no campaign squad configured,
// the ordinary squads.
//
// Intended deviation (E53): the same squads also go under hT95cq8K, the list that the
// "Edit Squad" screen draws (see packets.CampaignDeckGetRunResp). The C++ server sent
// w5vHLT0q only: on the first mission chosen since the game started, squads 2 and 3
// came back empty.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("CampaignDeckGet", CampaignDeckGet) }

// CampaignDeckGet ports HANDLEF(CampaignDeckGet).
func CampaignDeckGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignDeckGet: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignDeckGetReq
	_ = handlers.ReadRequest("CampaignDeckGet", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	// The client's cutscene progress (createDungeonEventUserInfoTag).
	if err := gme.StoreClientScenarioMarkers(ctx, theDb(), identity,
		req.LoginInfo.SpecialScenarioInfo, scenarioInfo(&req.LoginInfo)); err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.CampaignDeckGetRunResp

	caught, err := tryDb(func() error {
		rows, err := theDb().Exec(ctx,
			"SELECT deck_num, user_unit_id, member_type, disporder"+
				" FROM user_campaign_decks WHERE user_id=$1 ORDER BY deck_num, disporder;",
			kUserID)
		if err != nil {
			return err
		}

		// Fallback to the ordinary squad as long as the campaign one does not exist.
		if rows.Empty() {
			if rows, err = theDb().Exec(ctx,
				"SELECT deck_num, user_unit_id, member_type, disp_order AS disporder"+
					" FROM user_decks WHERE user_id=$1 AND deck_type = 1 ORDER BY deck_num, disp_order;",
				kUserID); err != nil {
				return err
			}
		}

		resp.Members = make([]packets.CampaignDeckMember, 0, rows.Len())
		for _, r := range rows.Rows() {
			resp.Members = append(resp.Members, packets.CampaignDeckMember{
				DeckNum:    packets.I32Str(r.Int32("deck_num")),
				UserUnitID: packets.I32Str(r.Int32("user_unit_id")),
				MemberType: packets.I32Str(r.Int32("member_type")),
				Disporder:  packets.I32Str(r.Int32("disporder")),
				// HP and gauges at 0: the client fills them from its unit cache.
			})
			// Intended deviation (E53): the same member for the "Edit Squad" screen, in
			// the layout of the squads of CampaignStart.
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
		logWarn("CampaignDeckGet: SELECT failed: " + caught.Msg)
		return handlers.Success("{}"), nil
	}

	return handlers.SuccessPacket(&resp), nil
}
