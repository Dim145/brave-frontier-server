// Package raid ports the gme/common modules of batch L7 (classic Raids): one Go file per
// C++ file, same function names in CamelCase (namespace gme::raid), SQL copied word for
// word.
//
//	raids.go            Raids.hpp/.cpp          raid player ("dawn" orbs), worlds, solo room
//	raid_rooms.go       RaidRooms.hpp/.cpp      rooms: members, master, lobby, ROOM response
//	raid_room_search.go RaidRoomSearch.*        RaidRoomList (search, friends, auto, guild)
//	raid_field.go       RaidField.hpp/.cpp      the run: map, walking, events, field state
//	raid_battles.go     RaidBattles.hpp/.cpp    battle content (archive waves, boss parts)
//	raid_camp.go        RaidCamp.hpp/.cpp       rest at camp (lazy healing)
//	raid_items.go       RaidItems.hpp/.cpp      set, reserve and bag (pure functions)
//	raid_items_store.go RaidItemsStore.cpp      set, reserve and bag (database)
//	raid_rewards.go     RaidRewards.hpp/.cpp    MissionEnd payout, raid class
//	raid_chat.go        RaidChat.hpp/.cpp       lobby stamps
//	raid_black_list.go  RaidBlackList.*         raid blacklist
//	raid_stats.go       RaidStats.hpp/.cpp      player archives (6nqGvdY1)
//
// ItemMixOrders.hpp comes from batch L2 (internal/gme/inventory: ParseMixOrders,
// ParseMixMaterials). See also README.md (tests, bfdiff, known deviations).
//
// The lenient body reader (RaidRequest.hpp) is in the core (gme.RaidRequest); the battle
// numbers (MissionRuns.hpp) in internal/gme/mission. The handlers are in
// internal/gme/handlers/raid.
//
// # Entry points for the other batches
//
//   - UserInfo (L1): SeedRaidDecks, called directly by
//     internal/gme/handlers/boot.
//
// No startup loader: GimuServer::initAndStart calls nothing from these files. Nothing runs
// in the background: the orbs, the absence of members, the end of the run and the camp
// healing are deduced from the dates at each read, as in C++.
//
// # Conventions
//
// As in internal/gme: a C++ exception becomes a returned error, the getters of internal/db
// panic like as<T>(), the default parameters of the C++ are passed explicitly. A returned
// std::optional<T> becomes a pointer (nil = empty), except for the variant<value, reason>
// (value, reason, ok). Time comes from gme.SystemClock (std::time, system_clock),
// replaceable by the tests; the harvest pull (std::random_device) is in the handler.
package raid
