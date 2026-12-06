package challenge

// Port of gme/handlers/ChallengeRanking.cpp (2Kxi7rIB / v1PzNE9f): the Frontier Hunter
// ranking boards, from the lobby's Ranking button. Request: cvg8hzp9 group with c5yZnpB4,
// the event. Response: the Hmiwj75u key, a single array that carries all the rankings,
// told apart by NH65Wj0f (0 friends, 1 total, 2 MVP). Real players only since ticket #8.

import (
	"context"

	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ChallengeRanking", ChallengeRanking) }

// ChallengeRanking implements HANDLEF(ChallengeRanking).
func ChallengeRanking(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("ChallengeRanking: " + redacted(json))

	var req packets.ChallengeRankingReq
	_ = handlers.ReadRequest("ChallengeRanking", json, &req)

	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	// Boards kept between two settled runs, 30 s at most (review 127, 4-03).
	boards, err := gmechallenge.Frohun.KeptRankingJSON(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	logInfo("ChallengeRanking: event " + itoa(int32(req.Challenge.FrohunID)) + " boards for " + identity.UserID +
		" (" + itoa(len(boards)) + " bytes)")
	return handlers.Success(`{"Hmiwj75u":` + boards + "}"), nil
}
