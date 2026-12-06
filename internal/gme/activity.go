package gme

// Player activity tracking (Go extension, batch W2, docs/web/catalog.md): the last game
// request of each player, kept in memory. It is recorded in a single place, where
// GetUserIdentity has checked the identity of the request; nothing is written to the database
// and no response changes (the game never reads this tracking). The admin uses it to say
// "online 2 min ago" and to count active players.
//
// The table is bounded (MaxTrackedPlayers): beyond it, the oldest entry goes. It starts empty
// again at each process startup (ActivityTrackedSince).

import (
	"cmp"
	"slices"
	"strings"
	"sync"
)

// MaxTrackedPlayers is the maximum number of tracked players.
const MaxTrackedPlayers = 1 << 16

// PlayerActivity is the activity of a player since the process started.
type PlayerActivity struct {
	UserID     string // user_info.id
	GumiUserID string // gumi_live_users.id (the device)
	First      int64  // first request seen, Unix seconds
	Last       int64  // last request seen, Unix seconds
	Requests   int64  // requests seen (one per identity check)
}

var activity = struct {
	sync.Mutex
	since   int64
	players map[string]*PlayerActivity
}{players: map[string]*PlayerActivity{}}

// noteActivity records the request of a checked player (single call, in GetUserIdentity). A
// player not created yet (empty user_id) is not tracked.
func noteActivity(identity UserIdentity) {
	if identity.UserID == "" {
		return
	}
	now := systemSeconds()
	activity.Lock()
	defer activity.Unlock()
	if activity.since == 0 {
		activity.since = now
	}
	p := activity.players[identity.UserID]
	if p == nil {
		if len(activity.players) >= MaxTrackedPlayers {
			evictOldestActivity()
		}
		p = &PlayerActivity{UserID: identity.UserID, First: now}
		activity.players[identity.UserID] = p
	}
	p.GumiUserID = identity.GumiUserID
	p.Last = max(p.Last, now)
	p.Requests++
}

// evictOldestActivity removes the least recently seen player (lock held).
func evictOldestActivity() {
	var oldest *PlayerActivity
	for _, p := range activity.players {
		if oldest == nil || p.Last < oldest.Last || (p.Last == oldest.Last && p.UserID < oldest.UserID) {
			oldest = p
		}
	}
	if oldest != nil {
		delete(activity.players, oldest.UserID)
	}
}

// LastActivity returns the activity of a player, false if they made no request since startup.
func LastActivity(userID string) (PlayerActivity, bool) {
	activity.Lock()
	defer activity.Unlock()
	p := activity.players[userID]
	if p == nil {
		return PlayerActivity{}, false
	}
	return *p, true
}

// RecentActivity returns the players seen since since (Unix seconds), most recent first;
// limit > 0 bounds the list.
func RecentActivity(since int64, limit int) []PlayerActivity {
	activity.Lock()
	out := make([]PlayerActivity, 0, len(activity.players))
	for _, p := range activity.players {
		if p.Last >= since {
			out = append(out, *p)
		}
	}
	activity.Unlock()
	slices.SortFunc(out, func(a, b PlayerActivity) int {
		if c := cmp.Compare(b.Last, a.Last); c != 0 {
			return c
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ActivityTrackedSince returns the first request tracked since startup (Unix seconds), 0
// before the first one: the tracking sees nothing from before.
func ActivityTrackedSince() int64 {
	activity.Lock()
	defer activity.Unlock()
	return activity.since
}

// ResetActivity forgets everything (tests).
func ResetActivity() {
	activity.Lock()
	defer activity.Unlock()
	activity.since = 0
	activity.players = map[string]*PlayerActivity{}
}
