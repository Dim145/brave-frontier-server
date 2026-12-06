package social

// Port of gme/handlers/FriendDelete.cpp: FriendDelete (SfMN9w4p), remove a friend.
//
// THE RESPONSE IS THE WHOLE LIST: FriendDetailScene does not remove the row itself and
// does not ask for FriendGet again (FRIENDS_SPEC §4.6). A real player is removed ON BOTH
// sides, an NPC from the list only. Never a rejection: FriendDetailScene ignores -4000.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("FriendDelete", FriendDelete) }

// FriendDelete is HANDLEF(FriendDelete).
func FriendDelete(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FriendDelete: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FriendDeleteReq
	_ = handlers.ReadRequest("FriendDelete", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	removed := int32(0)
	caught, err := catchDb(func() error {
		database := handlers.TheDb()
		for _, node := range req.Nodes {
			if node.UserID == "" {
				continue
			}
			real, err := gme.IsRealPlayer(ctx, database, node.UserID)
			if err != nil {
				return err
			}
			var gone bool
			if real {
				gone, err = gme.RemoveRelation(ctx, database, identity.UserID, node.UserID)
			} else {
				gone, err = gme.RemoveFriend(ctx, database, identity, node.UserID)
			}
			if err != nil {
				return err
			}
			if gone {
				removed++
			} else {
				// Not an error: a friend already gone is the requested state.
				logInfo("FriendDelete: " + node.UserID + " was not on " + identity.UserID + "'s roster")
			}
		}
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendDelete: DB error: " + caught.Msg)
		// SUCCESS anyway: an error response closes the session.
		return handlers.Success("{}"), nil
	}

	logInfo("FriendDelete: removed " + itoa(removed) + " friend(s) for " + identity.UserID)
	var reply string
	caught, err = catchDb(func() error {
		var err error
		reply, err = gme.SocialReply(ctx, handlers.TheDb(), identity, nil)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendDelete: DB error building the list: " + caught.Msg)
		return handlers.Success("{}"), nil
	}
	return handlers.Success(reply), nil
}
