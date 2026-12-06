// Package raid holds the game handlers of the "classic raids" domain (gme/handlers of the
// C++ server), one Go file per C++ file, registered from init():
//
//	raid.go                       Raid.cpp : RaidUserInfo, RaidAgreement, RaidWorloInfo,
//	                              RaidRoomFriendGet, RaidQuickStart, RaidRoonItemEdit,
//	                              RaidUpDateCash, RaidExit, RaidRoomDissolve, RaidRoomInfo
//	raid_field_handlers.go        RaidFieldHandlers.cpp : RaidMissionStart, RaidMissionInfo,
//	                              RaidMissionInfoLight, RaidMissionHarvest, RaidMissionUseItem,
//	                              RaidLimitedUseItem, RaidMissionExit, RaidMissionSelect
//	raid_battle_handlers.go       RaidBattleHandlers.cpp : RaidMissionBattleStart,
//	                              RaidMissionBattleRestart, RaidUpdateProgress,
//	                              RaidMissionBattleEnd, RaidMissionEnd
//	raid_room_handlers.go         RaidRoomHandlers.cpp : RaidRoomList, RaidUpDataRoomInfo,
//	                              RaidEnter, RaidUpDataUserReady, RaidRoomKick
//	raid_social_handlers.go       RaidSocialHandlers.cpp : RaidSendChat, RaidGetChatLog,
//	                              RaidUpdateBlackList, RaidGetPlayerInfo, RaidFrlendSelect,
//	                              RaidFriendRemove
//	raid_camp_items_handlers.go   RaidCampItemsHandlers.cpp : RaidCampRestStart,
//	                              RaidCampRestGet, RaidCampRestEnd, RaidItemEdit, RaidItemMix,
//	                              RaidItemDelete, RaidShopUse
//	raid_handler_support.go       RaidHandlerSupport.hpp (gme::raid::handlers) : FieldCall,
//	                              RoomCall, midwayRefusal, reply, raidUnitsGroup, noRun
//	common.go                     C conversions, reading of RaidHelperPeek (glz::raw_json)
//
// The modules (state, rooms, field, battles, items…) are in internal/gme/raid; the battle
// serials in internal/gme/mission. RaidUpScenarioInfo is registered by batch L1
// (handlers/boot).
//
// Non-reproducible roll: the harvest (rollHarvest, std::mt19937 seeded by std::random_device)
// goes through HarvestRoll, which tests can replace.
package raid
