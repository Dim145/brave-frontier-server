// Package social holds the game handlers of the "friends, gifts between friends, Presents
// box, guilds" domain (gme/handlers of the C++ server, batch L5). The shared modules of the
// batch (AccountReset, Guilds, GuildSocial) are in internal/gme/social; the
// Relations/Friends/Gifts cycle is in the core (internal/gme).
//
// Each handler registers itself from init() and so replaces its stub (see
// internal/gme/handlers/README.md). One Go file per C++ file:
//   - FriendGet.cpp (friend_get.go): FriendGet, and gme::buildHelperLists, assigned to
//     gme.BuildHelperLists from init() (UnitMix, UnitEvo, UnitOmniEvo, UnitFavorite
//     attach these lists too);
//   - FriendDelete.cpp (friend_delete.go): FriendDelete;
//   - FriendApply.cpp (friend_apply.go): FriendApply;
//   - FriendSocial.cpp (friend_social.go): FriendGetAgree, FriendAgree, FriendRefuse,
//     FriendSearch (and the account reset through "000000"), FriendRandomSearch,
//     FriendFavorite;
//   - FixGiftInfo.cpp (fix_gift_info.go): FixGiftInfo;
//   - GetGiftInfo.cpp (get_gift_info.go): GetGiftInfo;
//   - Present.cpp (present.go): PresentList, PresentReceipt (the batch split gives them
//     to batch L5);
//   - Guild.cpp (guild.go): GuildInfo, GuildCreate, GuildRecomendedMember,
//     GuildMemberUpdate, GuildJoin, GuildRanking, GuildRankingDetail, GuildUnimplemented
//     (34 requests);
//   - GuildSocialHandlers.cpp (guild_social_handlers.go): GuildSearch,
//     GuildMemberGuildInfo, GuildJoinedList, GuildUpdate, GuildBoardInfo, GuildBoardPost,
//     GuildInviteManage, InboxMessageManage.
//
// A C++ "catch (const drogon::orm::DrogonDbException&)" becomes catchDb: a returned or
// thrown *db.Error is caught, any other error leaves as an exception.
//
// Dependency on another batch: PresentReceipt of a dungeon key (type 9) answers with
// gme::dungeonKeyState, defined in DungeonKey.cpp and called directly in
// internal/gme/handlers/mission (batch L3).
//
// Tests: scripts/go.sh test ./internal/gme/social/ ./internal/gme/handlers/social/;
// bfdiff: cmd/bfdiff/scenarios/l5-*.json (procedure in their description).
package social
