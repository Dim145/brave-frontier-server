// Package social holds the gme/common modules of batch L5 (friends, guilds, account
// reset): one Go file per C++ file, same function names in CamelCase, SQL copied word for
// word.
//
//	account_reset.go  AccountReset.hpp/.cpp  reset through the friend search (000000)
//	guilds.go         Guilds.hpp/.cpp        founding, IkdSufj5 block, members, ranks,
//	                                         invitable friends
//	guild_social.go   GuildSocial.hpp/.cpp   guilds between real players: search, requests,
//	                                         invitations, leaving, settings, board, ranking
//
// The friends/gifts cycle (Relations, Friends, FriendPoints, HelperLends, Gifts) is in the
// core (internal/gme). The handlers of the batch are in internal/gme/handlers/social,
// whose friend_get.go holds gme::buildHelperLists.
//
// # For the other batches
//
//   - GuildTrade (Exchange.cpp, batch L8, internal/gme/handlers/events) calls LoadGuild
//     and GuildRoster of this package directly;
//   - gme.BuildHelperLists (declared in Relations.hpp, defined in FriendGet.cpp): assigned
//     by internal/gme/handlers/social, which holds FriendGet.cpp (the core cannot import a
//     handlers package).
//
// No startup loader: GimuServer::initAndStart calls nothing from these files.
//
// # Conventions
//
// As in internal/gme: a C++ exception becomes a returned error (a *db.Error for a
// DrogonDbException), the getters of internal/db panic like as<T>(), the C++ default
// parameters are passed explicitly, a std::optional<T> becomes (T, bool). Times come from
// gme.UnixNow (std::time, system_clock) and gme.GameClock (GameClock::nowSeconds), which
// tests can replace; the reset confirmation code comes from gme.RandomDevice
// (std::random_device).
package social
