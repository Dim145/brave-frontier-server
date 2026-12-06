// Package challenge holds the game handlers of the domain "exploration desk, Frontier Gate,
// arena, Colosseum" (gme/handlers in the C++).
//
// Each handler registers itself from init() and so replaces its stub (see
// internal/gme/handlers/README.md):
//
//	func init() { handlers.Register("ChallengeArenaResetInfo", ChallengeArenaResetInfo) }
//
//	// ChallengeArenaResetInfo implements HANDLEF(ChallengeArenaResetInfo).
//	func ChallengeArenaResetInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// One Go file per C++ file. Ported (batch L6, modules in internal/gme/challenge):
//   - ChallengeArenaResetInfo.cpp (challenge_arena_reset_info.go): ChallengeArenaResetInfo
//   - ChallengeBase.cpp (challenge_base.go): ChallengeBase
//   - ChallengeRanking.cpp (challenge_ranking.go): ChallengeRanking
//   - ChallengeRankReward.cpp (challenge_rank_reward.go): ChallengeRankReward
//   - ChallengeUserInfo.cpp (challenge_user_info.go): ChallengeUserInfo
//   - Arena.cpp (arena.go): ArenaInfo, ArenaStart, ArenaMatching, ArenaBattleStart,
//     ArenaBattleRestart, ArenaBattleEnd, ArenaRetire, ArenaFriendList
//   - Colosseum.cpp (colosseum.go): ColosseumDeckEdit, ColosseumBattleStart,
//     ColosseumBattleRestart, ColosseumBattleEnd, ColosseumFriendList,
//     ColosseumGetRewardInfo, ColosseumRewardReceipt
//
// helpers.go takes over the helpers of the anonymous namespaces of Arena.cpp and
// Colosseum.cpp (teamInfo, parseInt…), shared by both files.
//
// Elsewhere: FrontierGateInfo.cpp, FrontierGateStart.cpp and FrontierGateRun.cpp
// (FrontierGateInfo, FrontierGateStart, FrontierGateContinue, FrontierGateSave,
// FrontierGateEnd, FrontierGateRetry, FrontierGateRestart) are ported by batch L3 in
// internal/gme/handlers/mission (modules in internal/gme/mission); do not register them
// here (double registration: panic at startup).
package challenge
