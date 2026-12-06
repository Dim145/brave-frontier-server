// Package events ports the modules of gme/common from batch L8 (events, tokens, exchange,
// login campaign, achievements, daily challenges and daily tasks): one Go file per C++ file,
// same function names in CamelCase, SQL copied word for word.
//
//	event_tokens.go      EventTokens.hpp      event tokens (l234vdKs)
//	exchange.go          Exchange.hpp/.cpp    event Bazaar, guild exchange
//	event_rotation.go    EventRotation.*      event featured each week; typed views
//	                                          from batch W2 (EventScheduleAt, EventRotation)
//	login_campaign.go    LoginCampaign.*      login calendar (3da6bd0a)
//	merit_shop.go        MeritShop.hpp        weekly restock of the Merit shop
//	achievements.go      Achievements.hpp     achievements, Merit Points, exchange, badges
//	daily_challenges.go  DailyChallenges.*    daily challenges (category 2)
//	daily_task.go        DailyTask.*          daily tasks and Brave Points
//	sound_room.go        SoundRoom.hpp        Music House (song purchases)
//
// The handlers are in internal/gme/handlers/events.
//
// # Startup (GimuServer::initAndStart, cmd/bfserver)
//
//	events.LoadLoginCampaignArchive(archiveRoot)  // after gme::loadFriendArchive
//	err := events.LoadEventRotation(archiveRoot)   // after the cache (mission -> dungeon)
//	err = events.LoadExchangeArchive(archiveRoot)  // right after: merges the event Bazaar
//
// An error returned by the last two is the C++ exception that stops the startup.
//
// # Entry points for the other batches
//
// Tokens and Bazaar:
//   - LoadEventTokens (UserInfo, MissionEnd, PresentReceipt, FrontierGateRun),
//     GrantEventToken and IsKnownEventToken (Present, FrontierGate),
//     PayFeaturedEventTokens and IsDailyPayoutMission (MissionEnd);
//   - LoadGuildExchangeStock and GuildExchangeOffer (Guild, GuildSocialHandlers).
//
// Login campaign: AdvanceLoginCampaign then LoginCampaignInfo (UserInfo,
// UserLoginCampaignInfo).
//
// Achievements and Merit Points: LoadAchievementInfo (FrontierGateRun…),
// AchievementBadgeData (BadgeInfo), AchievementBadge and WithCurrentBadge
// (MissionEnd, ArenaBattleEnd, RaidMissionEnd).
//
// Daily challenges: Challenge.ProgressFromMissionEnd, Challenge.ProgressFromArenaEnd and
// AdvanceDailyChallenges (MissionEnd, ArenaBattleEnd, RaidMissionEnd).
//
// Daily tasks: AdvanceDailyTask (codes of KDailyTaskCodes), DailyTaskToday,
// DailyTaskQuestAreas, MissionAreaID (MissionEnd, UnitMix, UnitEvo, ItemMix,
// ArenaBattleEnd); FillDailyTaskTables (Initialize).
//
// Music House: LoadOwnedSounds (UserInfo), RecordBoughtSounds (TownUpdate).
//
// # Dependencies on other batches
//
// GuildTrade (internal/gme/handlers/events) calls gme::loadGuild and
// gme::guildRoster (Guilds.cpp, batch L5) directly in internal/gme/social.
//
// # Conventions
//
// As in internal/gme: a C++ exception becomes a returned error, the internal/db getters
// panic like as<T>(), the C++ default parameters are passed explicitly. The namespaces
// gme::merit_shop and gme::challenge become the variables MeritShop and Challenge (methods)
// and prefixed names (ChallengeProgress, MeritShopEvolutionUnitKind…).
package events
