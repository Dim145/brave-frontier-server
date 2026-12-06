package summon

// Port of gme/common/BraveSlots.hpp and BraveSlots.cpp: the Brave Slots machine (Rewards >
// Slots). The SERVER decides the result and the client animates up to it: the reels of the
// response are what the machine stops on. Prize table: archive_root/brave_slots.json; medals:
// user_brave_medals.

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KBraveSlotMedalID is kBraveSlotMedalId, the medal the machine spends (an ID, not a cost:
// b5yeVr61 of deploy/system/brave_slots.json).
const KBraveSlotMedalID = "1"

// KBraveSlotSeedMedals is kBraveSlotSeedMedals, the medals given on the first visit to the
// machine.
const KBraveSlotSeedMedals int32 = 100

// KBraveSlotPullCost is kBraveSlotPullCost, the medals of one pull (three, to keep in step
// with the "cost" half of b5yeVr61).
const KBraveSlotPullCost int32 = 3

// KBraveSlotMedalCap is kBraveSlotMedalCap, the most medals a player can hold.
const KBraveSlotMedalCap int32 = 9999

// KBraveSlotDailyGift is kBraveSlotDailyGift, the medals given each day through the Presents
// box.
const KBraveSlotDailyGift int32 = 120

// KBraveSlotDailyGiftReceiptType is kBraveSlotDailyGiftReceiptType, the receipt_type of the
// daily medal gift, to find it again.
const KBraveSlotDailyGiftReceiptType int32 = 2

// KBraveSlotMaxPulls is kBraveSlotMaxPulls, the most pulls a SlotAction can play
// (RandallSlotScene::SLOT_SEQUENCE_MAX).
const KBraveSlotMaxPulls int32 = 10

// gPrizes is g_prizes, the prize table loaded at startup.
var gPrizes []packets.BraveSlotPrize

// splitIds is splitIds(csv), a list of comma-separated ids (std::stoul; an unreadable piece
// is skipped).
func splitIds(csv string) []uint32 {
	var out []uint32
	cur := ""
	for i := 0; i <= len(csv); i++ {
		if i == len(csv) || csv[i] == ',' {
			if cur != "" {
				if v, err := util.Stoul(cur); err == nil {
					out = append(out, uint32(v))
				}
			}
			cur = ""
		} else {
			cur += csv[i : i+1]
		}
	}
	return out
}

// joinSymbols is joinSymbols(reels), the reel stops as h6smq0WE and D20kuSLy carry them: IMAGE
// ids. A symbol the machine cannot draw would crash the client: it is replaced by the first
// drawable symbol of the strip.
func joinSymbols(reels []packets.U32Int) string {
	stored := theCache().BraveSlotsResp()

	// The strip of reel 1 applies to all of them: they are written identical.
	var strip []uint32
	if len(stored.Reels) > 0 {
		strip = splitIds(stored.Reels[0].ReelData)
	}

	// id is an i32::str: int32_t in C++, quoted only on the wire.
	var drawable []uint32
	for _, picture := range stored.Pictures {
		drawable = append(drawable, uint32(int32(picture.ID)))
	}
	canDraw := func(symbol uint32) bool { return slices.Contains(drawable, symbol) }

	out := ""
	for _, reel := range reels {
		symbol := uint32(reel)
		if !canDraw(symbol) {
			// The first symbol of the strip that the machine can draw.
			safe := uint32(0)
			if i := slices.IndexFunc(strip, canDraw); i >= 0 {
				safe = strip[i]
			}
			logger().Error("BraveSlots: reel symbol " + utoa(symbol) +
				" is not in the picture list - the client would dereference a" +
				" null SlotgamePictureInfo; substituting " + utoa(safe))
			symbol = safe
		} else if !slices.Contains(strip, symbol) {
			// Not fatal: the reel stops somewhere other than planned.
			logger().Warn("BraveSlots: reel symbol " + utoa(symbol) +
				" is drawable but absent from the reel strip - the reel will" +
				" stop somewhere other than where it was authored")
		}
		if out != "" {
			out += ","
		}
		out += utoa(symbol)
	}
	return out
}

// popupPrizeType is popupPrizeType(presentType), the prize code of the result popup (1 unit,
// 2 item, 5 medal), "0" when it cannot draw it.
func popupPrizeType(presentType uint32) string {
	switch presentType {
	case 6:
		return "1" // unit -> UnitMstList
	case 4, 5, 7:
		return "2" // items -> ItemMstList
	case 12:
		return "5" // medal -> MedalMstList
	}
	return "0" // nothing the popup can draw
}

// rollPrize is rollPrize(), a result drawn by weight; nil without a prize table.
func rollPrize() *packets.BraveSlotPrize {
	var total uint32
	for i := range gPrizes {
		total += uint32(gPrizes[i].Weight)
	}
	if total == 0 {
		return nil
	}
	roll := util.RandomUInt(1, total)
	for i := range gPrizes {
		if roll <= uint32(gPrizes[i].Weight) {
			return &gPrizes[i]
		}
		roll -= uint32(gPrizes[i].Weight)
	}
	return &gPrizes[len(gPrizes)-1]
}

// LoadBraveSlotArchive is loadBraveSlotArchive(archiveRoot); it loads the prize table
// archive_root/brave_slots.json. Every row must be displayable (the machine cannot say "no
// prize"): a row without a popup code is discarded.
func LoadBraveSlotArchive(archiveRoot string) {
	if archiveRoot == "" {
		logger().Warn("BraveSlots: archive_root is empty, payout table not loaded")
		return
	}

	prizes, err := util.LoadJSONSlice[packets.BraveSlotPrize](util.JoinRoot(archiveRoot, "brave_slots.json"))
	if err != nil {
		logger().Error("BraveSlots: failed to load brave_slots.json: " + err.Error())
		return
	}
	gPrizes = slices.DeleteFunc(prizes, func(p packets.BraveSlotPrize) bool {
		if popupPrizeType(uint32(p.PresentType)) != "0" {
			return false
		}
		logger().Error("BraveSlots: dropping payout row '" + p.Key +
			"' — present_type " + utoa(uint32(p.PresentType)) +
			" has no prize-popup code, and sending it CRASHES the client")
		return true
	})

	logger().Info("BraveSlots: loaded " + itoa(len(gPrizes)) +
		" payout rows from " + archiveRoot + "/brave_slots.json")
}

// LoadBraveMedals is loadBraveMedals(database, identity), the player's medals, ready for
// 6C0kzwM5; the starting stock is seeded on the first read.
func LoadBraveMedals(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserBraveMedalInfo, error) {
	read, err := db.DatabaseInterface.Read(ctx, database, "user_brave_medals",
		db.Data("medal_id"),
		db.Data("possession"),
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return nil, err
	}
	rows := read.Data

	if rows.Empty() {
		// Nothing offline earns medals: the starting stock is seeded here.
		if _, err := db.DatabaseInterface.Insert(ctx, database, "user_brave_medals",
			db.Data("user_id", identity.UserID),
			db.Data("medal_id", KBraveSlotMedalID),
			db.Data("possession", itoa(KBraveSlotSeedMedals))); err != nil {
			return nil, err
		}
		logger().Info("BraveSlots: seeded " + itoa(KBraveSlotSeedMedals) + " medals for " + identity.UserID)

		medalID, _ := util.Stoi(KBraveSlotMedalID)
		return []packets.UserBraveMedalInfo{{
			UserID:     identity.UserID,
			MedalID:    packets.I32Str(medalID),
			Possession: packets.I32Str(KBraveSlotSeedMedals),
		}}, nil
	}

	var out []packets.UserBraveMedalInfo
	for _, row := range rows.Rows() {
		medalID, err := util.Stoi(row.String("medal_id"))
		if err != nil {
			return nil, err
		}
		out = append(out, packets.UserBraveMedalInfo{
			UserID:     identity.UserID,
			MedalID:    packets.I32Str(medalID),
			Possession: packets.I32Str(row.Int32("possession")),
		})
	}
	return out, nil
}

// GrantDailyBraveMedals is grantDailyBraveMedals(database, identity); it puts the day's medal
// gift in the Presents box, once a day. The gift itself is the record: we look for a gift of
// this receipt_type dated today. The lookup and the gift share ONE transaction (ticket #166).
// True if THIS call added the gift.
//
// Intended deviation E44: the day starts at midnight in the server's time zone (game day); the
// C++ server takes midnight UTC ((now / 86400) * 86400).
func GrantDailyBraveMedals(ctx context.Context, database db.Database, identity gme.UserIdentity) (bool, error) {
	now := gme.UnixNow()
	startOfDay := gme.GameDayStart(gme.GameDayAt(now))

	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return false, err
	}
	defer tx.Release()

	existing, err := tx.Exec(ctx,
		"SELECT 1 FROM user_presents"+
			" WHERE user_id = $1 AND receipt_type = $2 AND present_date >= $3 LIMIT 1;",
		identity.UserID, KBraveSlotDailyGiftReceiptType, startOfDay)
	if err != nil {
		return false, err
	}
	if !existing.Empty() {
		return false, nil
	}

	// present_type 12: the MEDAL type, target_id names the medal.
	if err := gme.AddUserPresent(ctx, tx, identity,
		12, KBraveSlotMedalID, KBraveSlotDailyGift,
		KBraveSlotDailyGiftReceiptType, "Daily Raid Medals", 0); err != nil {
		return false, err
	}

	logger().Info("BraveSlots: queued " + itoa(KBraveSlotDailyGift) + " daily medal(s) for " + identity.UserID)
	return true, nil
}

// PlayBraveSlot is playBraveSlot(database, identity, drawCount, granted); it plays drawCount
// pulls (bounded by what is affordable and by KBraveSlotMaxPulls): the medals are taken up
// front in one write, each pull draws a prize and pays it. One result per pull played (the
// client shows a list); empty when nothing is affordable, and then nothing is spent. granted
// records the units and items created.
func PlayBraveSlot(ctx context.Context, database db.Database, identity gme.UserIdentity,
	drawCount int32, granted *gme.GrantedRewards) ([]packets.SlotgameResultInfo, error) {
	// Seeded on the first read: a player who goes straight to the machine can pull.
	medals, err := LoadBraveMedals(ctx, database, identity)
	if err != nil {
		return nil, err
	}

	medalID, _ := util.Stoi(KBraveSlotMedalID)
	balance := int32(0)
	if i := slices.IndexFunc(medals, func(m packets.UserBraveMedalInfo) bool { return int32(m.MedalID) == medalID }); i >= 0 {
		balance = int32(medals[i].Possession)
	}

	var results []packets.SlotgameResultInfo

	// The number is bounded rather than trusted: d04gRmkE comes from the network.
	affordable := int32(0)
	if KBraveSlotPullCost > 0 {
		affordable = balance / KBraveSlotPullCost
	}
	pulls := min(max(drawCount, 1), KBraveSlotMaxPulls, affordable)

	if pulls <= 0 {
		// The client checks it too (RANDALL_SLOTGAME_MEDAL_ERROR): this is the safety net.
		logger().Warn("BraveSlots: " + identity.UserID + " has " + itoa(balance) +
			" medal(s), needs " + itoa(KBraveSlotPullCost))
		return results, nil
	}

	if pulls < drawCount {
		logger().Warn("BraveSlots: " + identity.UserID + " asked for " + itoa(drawCount) +
			" pull(s), playing " + itoa(pulls) +
			" (balance " + itoa(balance) + ", max " + itoa(KBraveSlotMaxPulls) + ")")
	}

	// Taken up front, in one write: a prize that throws does not allow a free pull.
	remaining := balance - pulls*KBraveSlotPullCost
	if _, err := db.DatabaseInterface.Update(ctx, database, "user_brave_medals",
		db.Data("possession", itoa(remaining)),
		db.Lookup("user_id", identity.UserID),
		db.Lookup("medal_id", KBraveSlotMedalID)); err != nil {
		return nil, err
	}

	var zel, gems int64
	medalsWon := int32(0)
	for pull := int32(0); pull < pulls; pull++ {
		prize := rollPrize()
		if prize == nil {
			logger().Warn("BraveSlots: payout table is empty, nothing to roll")
			break
		}

		// Paid through the common vocabulary; present_type 0 pays nothing, it is a legitimate
		// result.
		switch uint32(prize.PresentType) {
		case 0:
		case 3:
			zel += int64(prize.TargetCnt)
		case 8:
			gems += int64(prize.TargetCnt)
		case 6:
			unitMst := theCache().UnitMst()
			i := slices.IndexFunc(unitMst, func(u packets.UnitMst) bool {
				return uint32(int32(u.ID)) == uint32(prize.TargetID)
			})
			if i < 0 {
				logger().Warn("BraveSlots: prize unit " + utoa(uint32(prize.TargetID)) + " not in unit_mst — skipped")
				break
			}
			for n := uint32(0); n < uint32(prize.TargetCnt); n++ {
				userUnitID, err := gme.AddUserUnitMst(ctx, database, identity, &unitMst[i])
				if err != nil {
					return nil, err
				}
				granted.UserUnitIDs = append(granted.UserUnitIDs, userUnitID)
			}
		case 4, 5, 7:
			if _, err := gme.AddUserItem(ctx, database, identity, uint32(prize.TargetID), uint32(prize.TargetCnt)); err != nil {
				return nil, err
			}
			granted.Items = true
		case 12:
			// The medal that gives medals back: ACCUMULATED, not written here (the
			// balance was taken up front and each result carries the balance after the
			// action).
			medalsWon += int32(uint32(prize.TargetCnt))
		default:
			logger().Warn("BraveSlots: present_type " + utoa(uint32(prize.PresentType)) + " not supported — skipped")
		}

		// Derived rather than stored: the prize shown cannot diverge from the prize paid.
		results = append(results, packets.SlotgameResultInfo{
			PrizeType: popupPrizeType(uint32(prize.PresentType)),
			// TWO fields separated by "@": "<targetId>@<count>".
			PrizeData:      utoa(uint32(prize.TargetID)) + "@" + utoa(uint32(prize.TargetCnt)),
			PrizeRank:      prize.PrizeRank,
			PicturePattern: joinSymbols(prize.Reels),
			EffectSam:      "",
			EffectType:     "0",
			EffectParam:    "0",
			ReelStopNum:    joinSymbols(prize.Reels),
			// Each result carries the balance AFTER the whole action.
			MedalNum: itoa(remaining),
		})

		logger().Info("BraveSlots: " + identity.UserID + " pulled '" + prize.Key +
			"' (" + prize.Description + "), reels " + results[len(results)-1].ReelStopNum)
	}

	if medalsWon > 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_brave_medals SET possession = MIN(possession + $1, $2)"+
				" WHERE user_id = $3 AND medal_id = $4;",
			medalsWon, KBraveSlotMedalCap, identity.UserID, KBraveSlotMedalID); err != nil {
			return nil, err
		}

		// All results carry the same final balance: corrected together.
		finalBalance := min(remaining+medalsWon, KBraveSlotMedalCap)
		for i := range results {
			results[i].MedalNum = itoa(finalBalance)
		}
	}

	if zel > 0 || gems > 0 {
		// Bounded to the display widths (handbook §10).
		//
		// Intended deviation (E14): a gem balance already above 9 999 is never
		// lowered, like zel here and like gifts. The C++ server wrote
		// "gems = MIN(gems + $3, $4)" even when only zel was won: a player with
		// 12 000 gems fell back to 9 999.
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET"+
				" zel  = MAX(zel, MIN(zel + $1, $2)),"+
				" gems = MAX(gems, MIN(gems + $3, $4))"+
				" WHERE id = $5;",
			zel, int64(99_999_999), gems, int64(9_999),
			identity.UserID); err != nil {
			return nil, err
		}
	}

	// The Audit log counts the pulls, not the medals.
	if len(results) > 0 {
		if err := inventory.AddJournalProgress(ctx, database, identity, inventory.KJournalTaskBraveSlots, int32(len(results))); err != nil {
			return nil, err
		}
	}

	logger().Info("BraveSlots: " + identity.UserID + " played " + itoa(len(results)) +
		" pull(s), " + itoa(remaining) + " medal(s) left")
	return results, nil
}
