package boot

// Intended deviation E62 (docs/intended-deviations.md), Go only: which list of units each
// phone holds.
//
// The client keeps a new favorite, or the artwork chosen with "Switch Display", in its memory
// and only queues the request that saves it (UnitFavorite): the request leaves at the next
// change of menu, and is built from the units held at that moment. Opened from the home
// screen, the unit page goes back to the home screen without a change of menu, and HomeInfo
// comes first: its list of units replaced the client's, and the choice was lost.
//
// HomeInfo therefore leaves the list out when it is the one the phone already received. The
// list stays there as soon as a unit has changed, which is what it is for: a fusion or an
// evolution shows without starting the game again.

import (
	"context"
	"crypto/sha256"
	"sort"
	"sync"

	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// kMaxSentUnits bounds the memory. A forgotten player gets the whole list once more.
const kMaxSentUnits = 20_000

// unitsDigest identifies a list of units.
type unitsDigest [sha256.Size]byte

// sentUnits is the last list of units sent to a player.
type sentUnits struct {
	device string      // the phone it went to
	tag    string      // the request it answered (handlers.RequestTag)
	digest unitsDigest // its content
}

// sentUnitsTable remembers the last list sent to each player. In memory only: after a server
// restart, the next HomeInfo carries the list, as before.
type sentUnitsTable struct {
	mu   sync.Mutex
	rows map[string]sentUnits
}

var sentUnitLists = sentUnitsTable{rows: map[string]sentUnits{}}

// digestUnits identifies the content of a list, whatever the order of its rows (PostgreSQL
// may change it after an update). The artwork does not count: the server only changes it at
// the request of the phone, which therefore already shows it.
func digestUnits(units []packets.UserUnitInfo) unitsDigest {
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		return units[order[a]].UserUnitID < units[order[b]].UserUnitID
	})
	h := sha256.New()
	var buf []byte
	for _, i := range order {
		u := units[i]
		u.UnitImgType = 0
		buf = packets.AppendJSON(buf[:0], &u)
		_, _ = h.Write(buf)
	}
	return unitsDigest(h.Sum(nil))
}

// deviceOf identifies the phone of a request.
func deviceOf(login packets.LoginInfoReq) string { return login.DeviceID + "\n" + login.DeviceName }

// record notes that the answer to this request carries the list.
func (t *sentUnitsTable) record(ctx context.Context, userID string, login packets.LoginInfoReq, digest unitsDigest) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, known := t.rows[userID]; !known && len(t.rows) >= kMaxSentUnits {
		for other := range t.rows { // any one of them
			delete(t.rows, other)
			break
		}
	}
	t.rows[userID] = sentUnits{device: deviceOf(login), tag: handlers.RequestTag(ctx), digest: digest}
}

// holds reports whether the phone already holds this list. A request sent again (same tag as
// the one the list answered) means that the answer was lost: the phone does not hold it.
func (t *sentUnitsTable) holds(ctx context.Context, userID string, login packets.LoginInfoReq, digest unitsDigest) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	last, known := t.rows[userID]
	if !known || last.device != deviceOf(login) || last.digest != digest {
		return false
	}
	tag := handlers.RequestTag(ctx)
	return tag == "" || tag != last.tag
}
