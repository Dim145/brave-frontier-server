package gme

// Port of gme/common/Gifts.hpp: the friend gift box. A gift costs the sender
// nothing; the simulated friend sends one per game day, drawn by weight in favour
// of the player's wishes (deterministic per player and day). Real friends send through
// the same table (SendGifts).

import (
	"context"
	"fmt"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KGiftSenderID is kGiftSenderId, the sender of simulated gifts.
const KGiftSenderID = KSyntheticHelperUserID

// KGiftSenderName is kGiftSenderName.
const KGiftSenderName = "DecompFriend"

// KWantedGiftWeight is kWantedGiftWeight, how many times more likely a wish is.
const KWantedGiftWeight int32 = 4

// KWantedGiftSlots is kWantedGiftSlots, the wish slots of the screen.
const KWantedGiftSlots = 3

// KMaxGiftSendsPerRequest is kMaxGiftSendsPerRequest, the pairs read from a FixGiftInfo.
const KMaxGiftSendsPerRequest = 200

// KGiftUnknownSenderName is kGiftUnknownSenderName, the name of a sender who is gone.
const KGiftUnknownSenderName = "Summoner"

// GiftToday is giftToday(), the shared day key "YYYY-MM-DD" (gift box, login
// bonus, helper loans, friend picks): the GAME DAY (08:00 UTC),
// numbered with the saved shift of DayClockGifts.
func GiftToday() string { return DayKey(CurrentDay(DayClockGifts)) }

// wantedGiftIDs is detail::wantedGiftIds(catalogue, wantGift), the gifts asked for by
// want_gift (list "a,b,c") read the way the screen reads them: each piece, leading
// whitespace skipped, is a number ("0", empty or non-numeric: empty slot); an id outside
// the catalogue is dropped and the next one takes its place. KWantedGiftSlots slots at
// most, without repetition.
func wantedGiftIDs(catalogue []packets.GiftItemMst, wantGift string) []int32 {
	var wanted []int32
	slots := 0
	for at := 0; at <= len(wantGift) && slots < KWantedGiftSlots; {
		end := findFrom(wantGift, ',', at)
		if end < 0 {
			end = len(wantGift)
		}
		first, last := at, end
		at = end + 1

		for first != last && util.IsSpace(wantGift[first]) {
			first++
		}
		id, _, ec := util.FromCharsInt32(wantGift[first:last])
		if ec == util.FromCharsOutOfRange {
			continue // non-zero for StrToInt, and in no catalogue: dropped
		}
		if ec != util.FromCharsOK {
			id = 0 // from_chars writes nothing with no digit
		}
		if id == 0 {
			slots++ // an empty slot
			continue
		}

		if !slices.ContainsFunc(catalogue, func(g packets.GiftItemMst) bool { return int32(g.ID) == id }) {
			continue // dropped; the next piece takes the slot
		}
		slots++
		if !slices.Contains(wanted, id) {
			wanted = append(wanted, id)
		}
	}
	return wanted
}

// rollGift is detail::rollGift(catalogue, wantGift, userId, day), the gift of the day,
// deterministic per (player, day), each wish put KWantedGiftWeight times into the draw.
func rollGift(catalogue []packets.GiftItemMst, wantGift, userID, day string) int32 {
	if len(catalogue) == 0 {
		return 0
	}

	wanted := wantedGiftIDs(catalogue, wantGift)

	pool := make([]int32, 0, len(catalogue)+len(wanted)*int(KWantedGiftWeight-1))
	for _, row := range catalogue {
		pool = append(pool, int32(row.ID))
		// Several times rather than forced: a better chance, not a guarantee.
		if slices.Contains(wanted, int32(row.ID)) {
			for i := int32(1); i < KWantedGiftWeight; i++ {
				pool = append(pool, int32(row.ID))
			}
		}
	}

	rng := seededEngine(hash32(userID), hash32(day))
	return pool[pickIndex(rng, len(pool))]
}

// giftItem is detail::giftItem(catalogue, giftId), the catalogue row, nil if none.
func giftItem(catalogue []packets.GiftItemMst, giftID int32) *packets.GiftItemMst {
	for i := range catalogue {
		if int32(catalogue[i].ID) == giftID {
			return &catalogue[i]
		}
	}
	return nil
}

// giftLeaderUnit is detail::giftLeaderUnit(database, userId), a player's leader for the
// thumbnail of a gift; 0 with no unit.
func giftLeaderUnit(ctx context.Context, database db.Database, userID string) (int32, error) {
	rows, err := database.Exec(ctx,
		"SELECT CAST(u.unit_id AS INTEGER) AS unit_id FROM user_info i"+
			" JOIN user_units u ON u.user_id = i.id"+
			" LEFT JOIN user_decks d ON d.user_id = i.id AND d.user_unit_id = u.user_unit_id"+
			"  AND d.deck_type = 1 AND d.deck_num = i.active_deck AND d.member_type = 0"+
			" WHERE i.id = $1"+
			" ORDER BY (d.user_unit_id IS NOT NULL) DESC, u.unit_lvl DESC LIMIT 1;",
		userID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 0, nil
	}
	return rows.At(0).Int32("unit_id"), nil
}

// LoadGiftInbox is loadGiftInbox(database, identity): creates the simulated gift of the
// day if it is missing, then reads the box: the unclaimed gifts received, then those sent
// today (which remove those friends from the client's send list).
func LoadGiftInbox(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UserGiftInfo, error) {
	var inbox []packets.UserGiftInfo

	catalogue := theCache().UserInfoResp().Gift
	if len(catalogue) == 0 {
		Logger().Warn("loadGiftInbox: no GiftItemMst rows loaded; the gift screen " +
			"would open on an empty inbox -- check deploy/mst/gift_item_mst.json")
		return inbox, nil
	}

	day := GiftToday()

	// THE SIMULATED FRIEND'S DAILY GIFT, counted per sender; a row dated
	// AFTER today counts as today's (day >= $).
	existing, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_gifts WHERE user_id = $1 AND from_user_id = $2 AND day >= $3;",
		identity.UserID, KGiftSenderID, day)
	if err != nil {
		return nil, err
	}
	if !existing.Empty() && existing.At(0).Int64("n") == 0 {
		var wantGift string
		want, err := database.Exec(ctx, "SELECT want_gift FROM user_info WHERE id = $1;", identity.UserID)
		if err != nil {
			return nil, err
		}
		if !want.Empty() {
			wantGift = want.At(0).String("want_gift")
		}

		if giftID := rollGift(catalogue, wantGift, identity.UserID, day); giftID != 0 {
			minted, err := database.Exec(ctx,
				"INSERT INTO user_gifts (user_id, from_user_id, gift_id, day, received)"+
					" SELECT $1, $2, $3, $4, 0 WHERE NOT EXISTS (SELECT 1 FROM user_gifts"+
					" WHERE user_id = $1 AND from_user_id = $2 AND day >= $4);",
				identity.UserID, KGiftSenderID, giftID, day)
			if err != nil {
				return nil, err
			}
			if minted.AffectedRows() > 0 {
				wanted := ""
				if wantGift != "" {
					wanted = " (wanted: " + wantGift + ")"
				}
				Logger().Info(fmt.Sprintf("loadGiftInbox: %s sent gift %d to %s for %s%s",
					KGiftSenderName, giftID, identity.UserID, day, wanted))
			}
		}
	}

	// The leaders' thumbnails, one lookup per real sender.
	leaders := map[string]int32{}

	// RECEIVED: unclaimed gifts, with the sender's name.
	received, err := database.Exec(ctx,
		"SELECT g.id, g.from_user_id, g.gift_id, g.day, i.username"+
			" FROM user_gifts g LEFT JOIN user_info i ON i.id = g.from_user_id"+
			" WHERE g.user_id = $1 AND g.received = 0 ORDER BY g.id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range received.Rows() {
		giftID := row.Int32("gift_id")
		item := giftItem(catalogue, giftID)
		if item == nil {
			continue // the catalogue changed under a stored row
		}

		from := row.String("from_user_id")
		simulated := from == KGiftSenderID
		realSender := !simulated && !row.IsNull("username")

		var gift packets.UserGiftInfo
		gift.GiftIdentifyID = packets.I32Str(row.Int32("id"))
		gift.UserIDFrom = from
		gift.UserIDTo = identity.UserID
		gift.GiftID = packets.I32Str(giftID)
		gift.GiftType = item.Type
		gift.ItemID = item.ItemID
		gift.Possession = item.Possession
		gift.GiftDate = row.String("day") + " 00:00:00" // chrono_time takes the text form
		gift.GiftYmd = 0
		gift.RecieveFlg = 0
		switch {
		case simulated:
			gift.HandleName = KGiftSenderName
		case realSender:
			gift.HandleName = row.String("username")
		default:
			gift.HandleName = KGiftUnknownSenderName
		}
		if realSender {
			leader, ok := leaders[from]
			if !ok {
				if leader, err = giftLeaderUnit(ctx, database, from); err != nil {
					return nil, err
				}
				leaders[from] = leader
			}
			gift.UnitID = packets.I32Str(leader)
		}
		inbox = append(inbox, gift)
	}

	// SENT TODAY: what keeps a friend out of the send list.
	sent, err := database.Exec(ctx,
		"SELECT g.id, g.user_id AS to_id, g.gift_id, g.day, i.username"+
			" FROM user_gifts g LEFT JOIN user_info i ON i.id = g.from_user_id"+
			" WHERE g.from_user_id = $1 AND g.day >= $2 ORDER BY g.id;",
		identity.UserID, day)
	if err != nil {
		return nil, err
	}
	if !sent.Empty() {
		myLeader, err := giftLeaderUnit(ctx, database, identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range sent.Rows() {
			giftID := row.Int32("gift_id")
			item := giftItem(catalogue, giftID)

			var gift packets.UserGiftInfo
			gift.GiftIdentifyID = packets.I32Str(row.Int32("id"))
			gift.UserIDFrom = identity.UserID
			gift.UserIDTo = row.String("to_id")
			gift.GiftID = packets.I32Str(giftID)
			// A row outside the catalogue is sent anyway: the friend received a gift today.
			if item != nil {
				gift.GiftType = item.Type
				gift.ItemID = item.ItemID
				gift.Possession = item.Possession
			}
			gift.GiftDate = row.String("day") + " 00:00:00"
			gift.GiftYmd = 0
			gift.RecieveFlg = 1
			if row.IsNull("username") {
				gift.HandleName = KGiftUnknownSenderName
			} else {
				gift.HandleName = row.String("username")
			}
			gift.UnitID = packets.I32Str(myLeader)
			inbox = append(inbox, gift)
		}
	}
	return inbox, nil
}

// GiftSend is a "toUserId:giftId" pair from qD74LPXb (FixGiftInfo).
type GiftSend struct {
	ToUserID string // toUserId
	GiftID   int32  // giftId
}

// ParseGiftSends is parseGiftSends(pairs), the send list of FixGiftInfo: malformed pieces
// dropped, a recipient named twice keeps their first gift, at most
// KMaxGiftSendsPerRequest pairs.
func ParseGiftSends(pairs string) []GiftSend {
	var sends []GiftSend
	at := 0
	for at <= len(pairs) && len(sends) < KMaxGiftSendsPerRequest {
		comma := findFrom(pairs, ',', at)
		var piece string
		if comma < 0 {
			piece = pairs[at:]
			at = len(pairs) + 1
		} else {
			piece = pairs[at:comma]
			at = comma + 1
		}
		piece = trimSpace(piece)

		colon := -1
		for i := len(piece) - 1; i >= 0; i-- {
			if piece[i] == ':' {
				colon = i
				break
			}
		}
		if colon < 0 || colon == 0 || colon+1 >= len(piece) {
			continue
		}

		send := GiftSend{ToUserID: piece[:colon]}
		giftID, err := util.Stoi(piece[colon+1:])
		if err != nil {
			continue
		}
		send.GiftID = giftID
		if send.GiftID <= 0 || len(send.ToUserID) > 64 {
			continue
		}

		if !slices.ContainsFunc(sends, func(s GiftSend) bool { return s.ToUserID == send.ToUserID }) {
			sends = append(sends, send)
		}
	}
	return sends
}

// SendGifts is sendGifts(database, identity, sends): one gift in each recipient's box, if
// they are a REAL friend (user_relations state 1), once per sender, recipient and game
// day, a catalogue gift, never to oneself. Never rejects the request. The caller holds
// the transaction. Returns the number of gifts delivered.
func SendGifts(ctx context.Context, database db.Database, identity UserIdentity, sends []GiftSend) (int32, error) {
	delivered := int32(0)
	if len(sends) == 0 {
		return delivered, nil
	}

	catalogue := theCache().UserInfoResp().Gift
	day := GiftToday()

	for _, send := range sends {
		if send.ToUserID == identity.UserID || giftItem(catalogue, send.GiftID) == nil {
			continue
		}
		result, err := database.Exec(ctx,
			"INSERT INTO user_gifts (user_id, from_user_id, gift_id, day, received)"+
				" SELECT $1, $2, $3, $4, 0"+
				" WHERE EXISTS (SELECT 1 FROM user_relations WHERE user_id = $2 AND other_id = $1 AND state = 1)"+
				" AND NOT EXISTS (SELECT 1 FROM user_gifts WHERE user_id = $1 AND from_user_id = $2 AND day >= $4);",
			send.ToUserID, identity.UserID, send.GiftID, day)
		if err != nil {
			return 0, err
		}
		if result.AffectedRows() > 0 {
			delivered++
			Logger().Info(fmt.Sprintf("sendGifts: %s sent gift %d to %s for %s",
				identity.UserID, send.GiftID, send.ToUserID, day))
		}
	}
	return delivered, nil
}

// kMaxGiftZelKarma is the cap on the zel and karma of a friend gift, the same as all
// other gains.
const kMaxGiftZelKarma int64 = 99_999_999

// ClaimGifts is claimGifts(database, identity, ids): claims the named gifts
// (gift_identify_id from 23Xi0jom, comma-separated) and pays each according to its type:
// 1 zel, 2 Honor, 3 item, 4 karma. Idempotent (UPDATE … received = 0). The caller
// holds the transaction. Returns the number of gifts paid.
func ClaimGifts(ctx context.Context, database db.Database, identity UserIdentity, ids string) (int32, error) {
	paid := int32(0)
	if ids == "" {
		return paid, nil
	}

	catalogue := theCache().UserInfoResp().Gift

	// The same splitting as AchievementDeliver; empty pieces dropped.
	var tokens []string
	for at := 0; at <= len(ids); {
		comma := findFrom(ids, ',', at)
		piece := ids[at:]
		if comma >= 0 {
			piece = ids[at:comma]
		}
		if piece = trimSpace(piece); piece != "" {
			tokens = append(tokens, piece)
		}
		if comma < 0 {
			break
		}
		at = comma + 1
	}

	// Intended deviation (E5): only the player's pending gifts are claimed, each one
	// once, read in one query. The C++ server made one UPDATE per piece of the list, inside the
	// FixGiftInfo transaction: 1 MiB of ids (about 500,000) held the single
	// connection. An id missing from this list already paid nothing (UPDATE with no row).
	pendingRows, err := database.Exec(ctx,
		"SELECT id FROM user_gifts WHERE user_id = $1 AND received = 0;", identity.UserID)
	if err != nil {
		return 0, err
	}
	pending := make(map[int32]bool, pendingRows.Len())
	for _, row := range pendingRows.Rows() {
		pending[row.Int32("id")] = true
	}

	for _, token := range tokens {
		identifyID, err := util.Stoi(token)
		if err != nil {
			continue
		}
		if identifyID <= 0 {
			continue
		}
		if !pending[identifyID] {
			continue // not pending, or already claimed earlier in the list (E5)
		}
		delete(pending, identifyID)

		// Claim the row FIRST: a repeated id does not pay twice.
		claimed, err := database.Exec(ctx,
			"UPDATE user_gifts SET received = 1"+
				" WHERE id = $1 AND user_id = $2 AND received = 0;",
			identifyID, identity.UserID)
		if err != nil {
			return 0, err
		}
		if claimed.AffectedRows() == 0 {
			continue
		}

		row, err := database.Exec(ctx, "SELECT gift_id FROM user_gifts WHERE id = $1;", identifyID)
		if err != nil {
			return 0, err
		}
		if row.Empty() {
			continue
		}
		giftID := row.At(0).Int32("gift_id")
		it := giftItem(catalogue, giftID)
		if it == nil {
			continue
		}

		// Intended deviation (review 127, 3-7): zel, karma and Honor capped like the other
		// gains (99,999,999, and KMaxHonorPoints for Honor), without lowering a balance already
		// above; the C++ server wrote col = col + n.
		switch it.Type {
		case 1:
			_, err = database.Exec(ctx,
				"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)) WHERE id = $3;",
				int32(it.Possession), kMaxGiftZelKarma, identity.UserID)
		case 2:
			_, err = database.Exec(ctx,
				"UPDATE user_info SET friend_points = MAX(friend_points, MIN(friend_points + $1, $2)) WHERE id = $3;",
				int32(it.Possession), KMaxHonorPoints, identity.UserID)
		case 3:
			// Honor materials: user_items stacks by kind.
			var stack db.Result
			stack, err = database.Exec(ctx,
				"SELECT instance_id FROM user_items"+
					" WHERE user_id = $1 AND item_id = $2 LIMIT 1;",
				identity.UserID, int32(it.ItemID))
			if err != nil {
				break
			}
			if stack.Empty() {
				_, err = database.Exec(ctx,
					"INSERT INTO user_items (user_id, item_id, item_num)"+
						" VALUES ($1, $2, $3);",
					identity.UserID, int32(it.ItemID), int32(it.Possession))
			} else {
				_, err = database.Exec(ctx,
					"UPDATE user_items SET item_num = item_num + $1"+
						" WHERE instance_id = $2;",
					int32(it.Possession), stack.At(0).Int64("instance_id"))
			}
		case 4:
			_, err = database.Exec(ctx,
				"UPDATE user_info SET karma = MAX(karma, MIN(karma + $1, $2)) WHERE id = $3;",
				int32(it.Possession), kMaxGiftZelKarma, identity.UserID)
		default:
			Logger().Warn(fmt.Sprintf("claimGifts: gift %d has unhandled type %d; the row is claimed but nothing was paid",
				giftID, int32(it.Type)))
		}
		if err != nil {
			return 0, err
		}

		paid++
		Logger().Info(fmt.Sprintf("claimGifts: %s claimed gift %d (gift_id %d, type %d, x%d)",
			identity.UserID, identifyID, giftID, int32(it.Type), int32(it.Possession)))
	}
	return paid, nil
}
