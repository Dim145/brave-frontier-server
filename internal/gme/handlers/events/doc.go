// Package events holds the game handlers of the "events, exchanges, achievements, Brave
// Points, rewards menu" domain (gme/handlers of the C++).
//
// Each handler registers itself from init() and so replaces its stub (see
// internal/gme/handlers/README.md):
//
//	func init() { handlers.Register("EventTokenInfo", EventTokenInfo) }
//
//	// EventTokenInfo implements HANDLEF(EventTokenInfo).
//	func EventTokenInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// One Go file per C++ file. Ported (batch L8, modules in internal/gme/events):
//   - EventTokenInfo.cpp (event_token_info.go): EventTokenInfo
//   - Exchange.cpp (exchange.go): EventExchangeInfo, EventExchangePurchase, GuildTrade
//     (gme::loadGuild and gme::guildRoster: internal/gme/social, batch L5)
//   - Achievement.cpp (achievement.go): GetAchievementInfo
//   - AchievementAction.cpp (achievement_action.go): AchievementRewardReceive,
//     AchievementTrade, AchievementAccept
//   - AchievementDeliver.cpp (achievement_deliver.go): AchievementDeliver
//   - DailyTask.cpp (daily_task.go): DailyTaskUserInfo
//   - DailyTaskClaimReward.cpp (daily_task_claim_reward.go): DailyTaskClaimReward
//   - VideoAdSlotsClaimBonus.cpp (video_ad_slots_claim_bonus.go): VideoAdSlotsClaimBonus
//   - ControlCenterEnter.cpp (control_center_enter.go): ControlCenterEnter (brave_slots.json
//     from the cache)
//
// Elsewhere (do not register them here: double registration, panic at startup):
//   - RewardsMenu.cpp (SlotAction, MysteryBoxList, MysteryBoxClaim, DailyLogin): ported
//     by batch L4 in internal/gme/handlers/summon (rewards_menu.go);
//   - SummonerJournal.cpp (SummonerJournalInfo, SummonerJournalTaskRewards,
//     SummonerJournalMilestoneRewards): ported by batch L2 in
//     internal/gme/handlers/unit (summoner_journal.go).
//
// Tests: events_test.go (fresh SQLite database); comparison with the oracle through bfdiff
// (cmd/bfdiff/scenarios/l8-reads.json, data/diff/l8-events.json).
package events
