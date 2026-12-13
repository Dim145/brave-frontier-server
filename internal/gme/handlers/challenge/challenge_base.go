package challenge

// Port of gme/handlers/ChallengeBase.cpp (nUAW2B0a / uE5Tsv6P): sent when the player opens
// the exploration desk (Frontier Hunter, behind which lies the entrance to the Frontier
// Gate). Response: cvg8hzp9 with the current Frontier Hunter event, the kN2i7qds orb block
// (gme::loadChallengeHeader) and, grafted, the lobby phase (s7A3bGLe) and the week's bests
// per quest (cv9rC2KN).

import (
	"context"

	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ChallengeBase", ChallengeBase) }

// ChallengeBase implements HANDLEF(ChallengeBase).
func ChallengeBase(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ChallengeBase: " + redacted(json))

	activeID := gmechallenge.Frohun.EventAt(gmechallenge.Frohun.CycleNow()) // the week's event (rotation, X30)
	if activeID == 0 {
		// No catalogue to show: an empty success rather than an invented event 0.
		logWarn("ChallengeBase: no Frontier Hunter event available")
		return handlers.Success("{}"), nil
	}

	var resp packets.ChallengeBaseResp
	resp.ChallengeInfo.FrohunID = packets.I32Str(activeID)

	// Hunter orbs live here, not in team_info (fight_point is the ARENA orbs). The
	// Hunter Rank is the saved one: it only rises through the HR +N rewards of the
	// investigation.
	var idOnly packets.FriendGetReq // "identity only" form: IKqx1Cn9 and nothing else
	_ = handlers.ReadRequest("ChallengeBase", json, &idOnly)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, idOnly.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	hunterRank, err := gmechallenge.Frohun.LoadHunterRank(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.UserTeam, err = gmechallenge.LoadChallengeHeader(ctx, database, identity, hunterRank, 0); err != nil {
		return handlers.HandleResult{}, err
	}

	// THE LOBBY PHASE ALSO GOES THROUGH HERE: ChallengeLobbyScene sends only this request,
	// and the only writer of frohun_stat, of the period and of the navigator's line is
	// s7A3bGLe. The client reads any key of any response.
	lobby, err := gmechallenge.Frohun.LoadLobbyState(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	body := string(packets.Marshal(&resp))
	// With the week's bests per quest (cv9rC2KN): the client keeps them for the list of
	// points rewards.
	bests, err := gmechallenge.Frohun.MissionBestJSON(ctx, database, identity.UserID, gmechallenge.Frohun.CycleNow())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	gmechallenge.Frohun.AppendMembers(&body, `"s7A3bGLe":`+gmechallenge.Frohun.UserInfoJSON(lobby, activeID)+
		`,"cv9rC2KN":`+bests)

	logInfo("ChallengeBase: event " + itoa(activeID) + " for " + identity.UserID + ": stat " + itoa(lobby.Stat) +
		", HR " + itoa(hunterRank) + ", " + itoa(lobby.Search) + " service, rank " + itoa(lobby.Order))
	return handlers.Success(body), nil
}
