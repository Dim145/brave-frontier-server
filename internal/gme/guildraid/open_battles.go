package guildraid

import "sync"

// OpenBattle is a battle a member started on the map (GuildRaidMissionBattleStart, AP paid)
// and has not ended yet: the point and the opposing guardian named at the start. Only one
// per member and room; a new start replaces it. Kept in memory, like the real-time channel
// (a restart drops the battles in flight: their end is then refused).
type OpenBattle struct {
	Point    int32
	Guardian string
}

type openBattleKey struct {
	room int64
	user string
}

var openBattles = struct {
	sync.Mutex
	m map[openBattleKey]OpenBattle
}{m: map[openBattleKey]OpenBattle{}}

// OpenBattleStarted records the battle a member has just started.
func OpenBattleStarted(roomID int64, userID string, b OpenBattle) {
	openBattles.Lock()
	defer openBattles.Unlock()
	openBattles.m[openBattleKey{roomID, userID}] = b
}

// TakeOpenBattle returns and clears the member's open battle; ok false: no battle started.
func TakeOpenBattle(roomID int64, userID string) (OpenBattle, bool) {
	openBattles.Lock()
	defer openBattles.Unlock()
	k := openBattleKey{roomID, userID}
	b, ok := openBattles.m[k]
	delete(openBattles.m, k)
	return b, ok
}
