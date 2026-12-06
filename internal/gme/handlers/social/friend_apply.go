package social

// Port of gme/handlers/FriendApply.cpp: FriendApply (WUNi08YL), "add this Summoner", and
// the moment a developer encounter is caught.
//
// TWO KINDS OF OTHER SIDE. A REAL player (an id of user_info) receives a real request
// (gme::sendRequest); if they had already asked me, asking back makes us friends. An
// NPC (encounter or suggested stranger) has nobody to accept: the request is completed
// on their behalf (gme::recruitFriend). NEVER A REJECTION: the mission result screen
// ignores -4000.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/push"
)

func init() { handlers.Register("FriendApply", FriendApply) }

// FriendApply is HANDLEF(FriendApply).
func FriendApply(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FriendApply: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FriendApplyReq
	_ = handlers.ReadRequest("FriendApply", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.FriendApplyResp
	added := int32(0)
	// Go extension (push notifications): the players to notify, once everything is written.
	var requested, accepted []string
	caught, err := catchDb(func() error {
		database := handlers.TheDb()
		for _, node := range req.Nodes {
			if node.UserID == "" || node.UserID == identity.UserID {
				continue
			}
			real, err := gme.IsRealPlayer(ctx, database, node.UserID)
			if err != nil {
				return err
			}
			if real {
				outcome, err := gme.SendRequest(ctx, database, identity.UserID, node.UserID)
				if err != nil {
					return err
				}
				logInfo("FriendApply: " + identity.UserID + " -> " + node.UserID + " outcome " + itoa(int(outcome)))
				if outcome == gme.ApplyOutcomeSent || outcome == gme.ApplyOutcomeAutoAccepted {
					added++
				}
				if outcome == gme.ApplyOutcomeSent {
					requested = append(requested, node.UserID)
				} else if outcome == gme.ApplyOutcomeAutoAccepted {
					accepted = append(accepted, node.UserID)
				}
				continue
			}
			recruited, err := gme.RecruitFriend(ctx, database, identity, node.UserID)
			if err != nil {
				return err
			}
			if recruited {
				added++
			} else {
				logInfo("FriendApply: " + node.UserID +
					" was not addable (unknown id, chain already taken, or roster full)")
			}
		}

		// THE LIST THAT JUST CHANGED: FriendInfoList is a client singleton that nothing
		// reloads after a request. Always sent.
		friends, err := gme.BuildSocialList(ctx, database, identity, nil)
		if err != nil {
			return err
		}
		resp.FriendInfo = friends
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendApply: DB error: " + caught.Msg)
		// SUCCESS anyway: an error response closes the session. An empty body does not empty
		// what the client already holds.
		return handlers.Success("{}"), nil
	}

	for _, to := range requested {
		push.NotifyFriendRequest(identity.UserID, to)
	}
	for _, applicant := range accepted {
		push.NotifyFriendAccepted(identity.UserID, applicant)
	}

	// The Honor rates that the redrawn cards read.
	resp.FriendPointInfo = gme.FriendPointInfo()

	logInfo("FriendApply: " + itoa(added) + " request(s)/friend(s) added for " + identity.UserID +
		"; returning " + itoa(len(resp.FriendInfo)) + "-row roster")
	return handlers.SuccessPacket(&resp), nil
}
