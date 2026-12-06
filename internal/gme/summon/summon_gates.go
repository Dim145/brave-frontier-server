package summon

// Port of gme/common/SummonGates.hpp: which gates a player can pull, and how. These are the
// rules the client already applies on its side, kept here so that GachaAction, GachaList and
// UserInfo agree.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// KTutorialGachaID is kTutorialGachaId, gate 2000 (type 20000, "Tutorial Gacha"), reserved
// for the tutorial: tuto15 sends the player there once, opening it elsewhere crashes the
// client.
const KTutorialGachaID uint32 = 2000

// KMaxSummonsPerRequest is kMaxSummonsPerRequest, the most pulls a GachaAction can carry (the
// Multi Summon button sends min(affordable pulls, 10)).
const KMaxSummonsPerRequest uint32 = 10

// KFirstTicketGachaID is kFirstTicketGachaId; below it, the client never offers the "summon
// tickets" option (Honor gates).
const KFirstTicketGachaID uint32 = 2000

// SummonPayment is enum class SummonPayment, what pays for a pull
// (UserState::usingGachaTicket, sent in 324b023k).
type SummonPayment uint32

const (
	// SummonPaymentCurrency: need_gems, or need_friend_point on an Honor gate.
	SummonPaymentCurrency SummonPayment = 0
	// SummonPaymentPlainTicket: user_info.summon_tickets, one per pull.
	SummonPaymentPlainTicket SummonPayment = 1
	// SummonPaymentGateTicket: the V2 tickets specific to the gate (user_summon_tickets_v2).
	SummonPaymentGateTicket SummonPayment = 2
)

// SummonTicketsAccepted is summonTicketsAccepted(gachaId, gachaType): a ticket can pay for a
// pull on this gate (gem gates from 2000 on, except types 10004 and 10005).
func SummonTicketsAccepted(gachaID uint32, gachaType int32) bool {
	return gachaID >= KFirstTicketGachaID && gachaType != 10004 && gachaType != 10005
}

// IsOnSummonRail is isOnSummonRail(gachaId, wholePool = false): a permanent rail tile
// (gacha_category_mst.json) names this gate in its 3rCmq58M list. A gate of the rotation pool
// is only open during its weeks (SummonRotation); wholePool: rail of a Sandbox account, which
// carries the whole pool.
func IsOnSummonRail(gachaID uint32, wholePool bool) bool {
	if IsRotatingGate(gachaID) {
		return wholePool || IsFeaturedNow(gachaID, gme.UnixNow())
	}
	wanted := strconv.FormatUint(uint64(gachaID), 10)
	for _, category := range theCache().GachaListRsp().GachaCategories {
		list := category.GachaIDList
		for list != "" {
			comma := strings.IndexByte(list, ',')
			head := list
			if comma >= 0 {
				head = list[:comma]
			}
			if head == wanted {
				return true
			}
			if comma < 0 {
				break
			}
			list = list[comma+1:]
		}
	}
	return false
}

// TutorialInProgress is tutorialInProgress(database, identity): the player is still in the
// tutorial (tutorial_end_flag at 0); false once the flag is set, or without a row.
func TutorialInProgress(ctx context.Context, database db.Database, identity gme.UserIdentity) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT tutorial_end_flag FROM user_info WHERE id = $1;", identity.UserID)
	if err != nil {
		return false, err
	}
	return !rows.Empty() && rows.At(0).Int32("tutorial_end_flag") == 0, nil
}

// HideTutorialGacha is hideTutorialGacha(categories, gates); it removes the tutorial gate and
// its tile from a summon list (order of the others kept).
func HideTutorialGacha(categories *[]packets.GachaCategory, gates *[]packets.GachaInfoMst) {
	tutorial := strconv.FormatUint(uint64(KTutorialGachaID), 10)
	*categories = slices.DeleteFunc(*categories, func(c packets.GachaCategory) bool {
		return c.GachaIDList == tutorial
	})
	*gates = slices.DeleteFunc(*gates, func(g packets.GachaInfoMst) bool {
		return uint32(int32(g.ID)) == KTutorialGachaID
	})
}
