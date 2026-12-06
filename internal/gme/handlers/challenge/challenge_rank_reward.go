package challenge

// Port of gme/handlers/ChallengeRankReward.cpp (m3fr7vxo / 4BuRdgr2): claiming the Frontier
// Hunter rewards (ticket #8), the lobby's blue Reward button when frohun_stat is 3. The body
// is the cvg8hzp9 group with c5yZnpB4 = the event: the client never says what it wants, the
// server decides what is won and pays everything in gme::frohun::claimRankRewards before
// responding.

import (
	"context"

	"bfserver/internal/gme"
	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ChallengeRankReward", ChallengeRankReward) }

// ChallengeRankReward implements HANDLEF(ChallengeRankReward).
func ChallengeRankReward(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ChallengeRankReward: " + redacted(json))

	var idOnly packets.FriendGetReq // "identity only" form: IKqx1Cn9 and nothing else
	_ = handlers.ReadRequest("ChallengeRankReward", json, &idOnly)
	identity, err := userIdentity(ctx, handlers.TheDb(), idOnly.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	request := gme.NewRaidRequest(json)
	eventID := request.Text("cvg8hzp9", "c5yZnpB4")
	if eventID != "" && eventID != itoa(gmechallenge.Frohun.ActiveEventID()) {
		logWarn("ChallengeRankReward: " + identity.UserID + " claimed for event " + eventID +
			", the running one is " + itoa(gmechallenge.Frohun.ActiveEventID()) + "; settling the weeks anyway")
	}

	reply, err := gmechallenge.Frohun.ClaimRankRewards(ctx, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(reply), nil
}
