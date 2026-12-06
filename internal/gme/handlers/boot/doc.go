// Package boot ports the game handlers of the "login, home, player, tutorial, transfer"
// domain (gme/handlers of the C++), batch L1.
//
// Each handler registers from init() and so replaces its stub (see
// internal/gme/handlers/README.md):
//
//	func init() { handlers.Register("Initialize", Initialize) }
//
//	// Initialize : HANDLEF(Initialize).
//	func Initialize(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// Ported, one Go file per C++ file:
//   - Initialize.cpp (initialize.go): Initialize
//   - UserInfo.cpp (user_info.go): UserInfo
//   - GetPlayerInfo.cpp (get_player_info.go): GetPlayerInfo
//   - HomeInfo.cpp (home_info.go): HomeInfo
//   - UpdateInfoLight.cpp (update_info_light.go): UpdateInfoLight, UpdateInfo, NoticeUpdate,
//     UserLoginCampaignInfo
//   - Tutorial.cpp (tutorial.go): NgwordCheck, CreateUser, TutorialSkip, TutorialUpdate
//   - BadgeInfo.cpp (badge_info.go): BadgeInfo
//   - Notice.cpp (notice.go): BannerClick, NoticeList, NoticeReadUpdate
//   - Transfer.cpp (transfer.go): TransferCodeIssue, TransferCodeCheck, Transfer
//   - UserEnteredFeature.cpp (user_entered_feature.go): UserEnteredFeature
//   - UserGemShardInfo.cpp (user_gem_shard_info.go): UserGemShardInfo
//
// Registered here rather than with the missions, because they are on the startup
// path:
//   - AreaInfo.cpp (area_info.go): AreaInfo
//   - Scenario.cpp (scenario.go): GetScenarioPlayingInfo, RaidUpScenarioInfo
//
// ControlCenterEnter and VideoAdSlotsClaimBonus are registered by batch L8
// (internal/gme/handlers/events).
//
// The gme/common modules specific to the batch (MstVersions, NewsPosts, FeatureGates,
// FeatureVisits, Trophies) are in internal/gme/boot. The aggregators call the modules of the
// other batches directly (internal/gme/inventory, challenge, raid, summon, events, mission),
// and gme::dungeonKeyState in internal/gme/handlers/mission, where DungeonKey.cpp defines it.
package boot
