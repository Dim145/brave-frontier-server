package challenge

// Port of gme/handlers/ChallengeUserInfo.cpp (jF3AS4cp / Nst6MK5m): the per-event state the
// Frontier Hunter lobby runs on. Request: a7HQ9sEB group with the event (c5yZnpB4) and the
// viewed mission (j28VNcUW). Response: an s7A3bGLe row (ChallengeInfo) and the kN2i7qds orb
// block (ChallengeHeaderInfo), plus the week's bests per quest (cv9rC2KN). frohun_stat is
// the only field that decides: 1 the week is running, 3 the rewards of a finished week are
// waiting.

import (
	"context"

	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ChallengeUserInfo", ChallengeUserInfo) }

// ChallengeUserInfo implements HANDLEF(ChallengeUserInfo).
func ChallengeUserInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ChallengeUserInfo: " + redacted(json))

	var req packets.ChallengeUserInfoReq
	_ = handlers.ReadRequest("ChallengeUserInfo", json, &req)

	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The event the client asked for when it names one, otherwise the one this server
	// considers open.
	activeID := gmechallenge.Frohun.EventAt(gmechallenge.Frohun.CycleNow()) // the week's event (rotation, X30)
	eventID := req.Challenge.FrohunID
	if eventID == "" || eventID == "0" {
		if activeID == 0 {
			// Nothing to describe: an empty success still answers, the session survives.
			logWarn("ChallengeUserInfo: no Frontier Hunter event available")
			return handlers.Success("{}"), nil
		}
		eventID = itoa(activeID)
	}

	var resp packets.ChallengeUserInfoResp
	resp.SignalKey = req.SignalKey

	// Phase, period, line, service and place of the week come from the investigation
	// state; frohun_flg and frohun_try have no reader and go out as 0.
	lobby, err := gmechallenge.Frohun.LoadLobbyState(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.ChallengeUser.FrohunID = eventID
	resp.ChallengeUser.FrohunStat = packets.I32Str(lobby.Stat)
	resp.ChallengeUser.Search = packets.I64Str(lobby.Search)
	resp.ChallengeUser.Order = packets.I32Str(lobby.Order)
	resp.ChallengeUser.FrohunFlg = 0
	resp.ChallengeUser.FrohunTry = 0
	resp.ChallengeUser.FrohunTerm = lobby.Term
	resp.ChallengeUser.Comment = lobby.Comment

	hunterRank, err := gmechallenge.Frohun.LoadHunterRank(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.UserTeam, err = gmechallenge.LoadChallengeHeader(ctx, database, identity, hunterRank, 0); err != nil {
		return handlers.HandleResult{}, err
	}

	// The week's bests per quest (cv9rC2KN): ChallengeRewardScene marks a points reward as
	// obtained based on them.
	body := string(packets.Marshal(&resp))
	bests, err := gmechallenge.Frohun.MissionBestJSON(ctx, database, identity.UserID, gmechallenge.Frohun.CycleNow())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	gmechallenge.Frohun.AppendMembers(&body, `"cv9rC2KN":`+bests)

	logInfo("ChallengeUserInfo: event " + eventID + " stat " + itoa(lobby.Stat) + " for " +
		identity.UserID + "; HR " + itoa(hunterRank) + ", " + itoa(lobby.Search) + " service, " +
		itoa(int32(resp.UserTeam.Aube)) + " Hunter Orb(s), " + itoa(int32(resp.UserTeam.AubeRestTimer)) + "s to the next")
	return handlers.Success(body), nil
}
