package mission

// Port of gme/handlers/DungeonKey.cpp: the Vortex dungeon keys (the parade
// economy). The player claims a Metal or Jewel key on the days that
// DungeonKeyMst.distribute_days allows, then spends 1 / 3 / 5 of them to open
// better and better parades (usage_pattern). The three handlers return the same
// shape: the key inventory after mutation, under eFU7Qtb0.
//
// gme::dungeonKeyState, declared in Common.hpp, is defined here (DungeonKeyState):
// UserInfo and BadgeInfo (handlers/boot) and PresentReceipt (handlers/social) call it
// directly. This package imports no other handlers package: no cycle.

import (
	"context"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("GetDistributeDungeonKeyInfo", GetDistributeDungeonKeyInfo)
	handlers.Register("DungeonKeyReceipt", DungeonKeyReceipt)
	handlers.Register("DungeonKeyUse", DungeonKeyUse)
}

// calendarDay is CalendarDay, the reading of the LOCAL calendar of this file.
type calendarDay struct {
	isoWeekday    int   // 1 = Monday … 7 = Sunday (DungeonKeyMst.distribute_days)
	epochDay      int64 // days since the epoch: the day's receipt token
	midnightEpoch int64 // local midnight of this day, in Unix seconds
}

// keyToday is today(), the local day (std::time, localtime, mktime at midnight).
func keyToday() calendarDay {
	local := time.Unix(gme.UnixNow(), 0).In(gme.LocalZone())
	day := calendarDay{isoWeekday: int(local.Weekday())}
	if day.isoWeekday == 0 {
		day.isoWeekday = 7
	}
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).Unix()
	day.midnightEpoch = midnight
	day.epochDay = midnight / 86400
	return day
}

// nextReceiptDate is nextReceiptDate(key, day, claimableToday), the next local midnight
// when the key can be claimed; 0 when it is never distributed (Imps key).
func nextReceiptDate(key *packets.DungeonKeyMst, day calendarDay, claimableToday bool) int64 {
	if key.DistributeFlag == 0 || len(key.DistributeDays) == 0 {
		return 0
	}
	if claimableToday {
		return day.midnightEpoch
	}
	// Moving forward from tomorrow: a non-empty calendar falls within the week.
	for ahead := 1; ahead <= 7; ahead++ {
		weekday := ((day.isoWeekday - 1 + ahead) % 7) + 1
		for _, allowed := range key.DistributeDays {
			if int(allowed) == weekday {
				// Intended deviation E44: the local midnight of this day, daylight saving
				// included; the C++ adds ahead × 86,400 s (one hour off after a clock change).
				return gme.GameDayStart(gme.GameDayAt(day.midnightEpoch) + int64(ahead))
			}
		}
	}
	return 0
}

// formatWireDate is formatWireDate(epochSeconds), "YYYY-MM-DD hh:mm:ss" in local
// time; "" for 0 (no calendar).
func formatWireDate(epochSeconds int64) string {
	if epochSeconds <= 0 {
		return ""
	}
	return time.Unix(epochSeconds, 0).In(gme.LocalZone()).Format("2006-01-02 15:04:05")
}

// distributedOn is distributedOn(key, isoWeekday).
func distributedOn(key *packets.DungeonKeyMst, isoWeekday int) bool {
	if key.DistributeFlag == 0 {
		return false
	}
	for _, allowed := range key.DistributeDays {
		if int(allowed) == isoWeekday {
			return true
		}
	}
	return false
}

// DungeonKeyState is gme::dungeonKeyState(db, identity), the player's key inventory,
// with the rows the MST declares and the player lacks created, with the two derived fields
// (receipt_possible_flg, next_receipt_possible_date) and the active window (cnt).
func DungeonKeyState(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserDungeonKeyInfo, error) {
	keyMst := theCache().DungeonKeyMst()

	read, err := db.PacketInterfaceFor[packets.UserDungeonKeyInfo]{}.Read(ctx, database,
		"user_dungeon_keys", db.Lookup("user_id", identity.UserID))
	if err != nil {
		return nil, err
	}
	stored := read.Data

	day := keyToday()

	state := make([]packets.UserDungeonKeyInfo, 0, len(keyMst))
	for i := range keyMst {
		key := &keyMst[i]
		var row packets.UserDungeonKeyInfo
		match := -1
		for j := range stored {
			if stored[j].DungeonKeyID == key.ID {
				match = j
				break
			}
		}
		if match >= 0 {
			row = stored[match]
		} else {
			row.UserID = identity.UserID
			row.DungeonKeyID = key.ID
			row.Possession = 0
			row.LastReceiptDay = 0
			row.ActiveType = 0

			if _, err := (db.PacketInterfaceFor[packets.UserDungeonKeyInfo]{}).Insert(ctx, database, "user_dungeon_keys", row); err != nil {
				return nil, err
			}
			logInfo("DungeonKey: seeded row for key " + itoa(int32(key.ID)) + " (" + key.Name + ")")
		}

		// THE ACTIVE WINDOW: active_until (absolute Unix seconds, set by
		// DungeonKeyUse); cnt is what the client reads. Expiry evaluated on read.
		{
			nowSec := gme.UnixNow()

			activeUntil := int64(0)
			activeTier := int32(0)
			caught, err := tryDb(func() error {
				rows, err := database.Exec(ctx,
					"SELECT active_until, active_tier FROM user_dungeon_keys"+
						" WHERE user_id = $1 AND dungeon_key_id = $2;",
					identity.UserID, int32(key.ID))
				if err != nil {
					return err
				}
				if rows.Len() > 0 {
					activeUntil = rows.At(0).Int64("active_until")
					activeTier = rows.At(0).Int32("active_tier")
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			if caught != nil {
				logWarn("DungeonKey: active_until read failed: " + caught.Msg)
			}

			// THE TIER, NOT active_type (the Imps key has a valid active_type 0).
			switch {
			case activeTier != 0 && nowSec >= activeUntil:
				// Expired: closed and stored.
				row.ActiveType = 0
				row.Cnt = packets.Ptr(packets.U32Str(0))
				// Conditional write on the window read (review 127, 3-6): the read
				// happens outside a transaction (BadgeInfo, UserInfo…), and a DungeonKeyUse
				// landing between the two saw its new parade erased, keys spent. The
				// C++ writes unconditionally (DungeonKey.cpp).
				caught, err := tryDb(func() error {
					_, err := database.Exec(ctx,
						"UPDATE user_dungeon_keys SET active_type = 0, active_until = 0, active_tier = 0"+
							" WHERE user_id = $1 AND dungeon_key_id = $2 AND active_until = $3 AND active_tier = $4;",
						identity.UserID, int32(key.ID), activeUntil, activeTier)
					return err
				})
				if err != nil {
					return nil, err
				}
				if caught != nil {
					logWarn("DungeonKey: expiry write failed: " + caught.Msg)
				}
			case activeTier != 0:
				row.Cnt = packets.Ptr(packets.U32Str(uint32(activeUntil - nowSec)))
			default:
				row.Cnt = packets.Ptr(packets.U32Str(0))
			}
		}

		// Derived, never stored.
		claimable := distributedOn(key, day.isoWeekday) &&
			int64(row.LastReceiptDay) != day.epochDay &&
			int32(row.Possession) < int32(key.PossessionLimit)

		row.ReceiptPossibleFlg = 0
		if claimable {
			row.ReceiptPossibleFlg = 1
		}
		row.NextReceiptPossibleDate = formatWireDate(nextReceiptDate(key, day, claimable))

		state = append(state, row)
	}
	return state, nil
}

// keyStateBody is keyStateBody(state), the common body of the key handlers: the keys
// and the "key ready" badge (BadgeInfo::setDungeonKeyNum is only written by a badge
// response).
func keyStateBody(state []packets.UserDungeonKeyInfo) string {
	resp := packets.DungeonKeyInfoResp{Keys: state}
	resp.Badge.DungeonKeyNum = packets.I32Str(gme.ClaimableKeyCount(state))
	return string(packets.Marshal(&resp))
}

// claimKey is claimKey(db, identity, key, row, day), claims a key's daily distribution
// into row and stores it. The caller has checked receipt_possible_flg.
func claimKey(ctx context.Context, database db.Database, identity gme.UserIdentity, key *packets.DungeonKeyMst,
	row *packets.UserDungeonKeyInfo, day calendarDay) error {
	granted := int32(1)
	if key.DistributeCount != nil {
		granted = int32(*key.DistributeCount)
	}
	limit := uint32(int32(key.PossessionLimit))

	row.Possession = packets.U32Str(min(uint32(row.Possession)+uint32(granted), limit))
	row.LastReceiptDay = packets.U32Str(uint32(day.epochDay))
	row.ReceiptPossibleFlg = 0
	row.NextReceiptPossibleDate = formatWireDate(nextReceiptDate(key, day, false))

	if _, err := (db.PacketInterfaceFor[packets.UserDungeonKeyInfo]{}).Update(ctx, database,
		"user_dungeon_keys",
		*row,
		db.Lookup("user_id", identity.UserID),
		db.Lookup("dungeon_key_id", int32(row.DungeonKeyID))); err != nil {
		return err
	}

	logInfo("DungeonKeyReceipt: granted " + itoa(granted) + " x " + key.Name +
		" — now holding " + itoa(uint32(row.Possession)) + "/" + itoa(limit))
	return nil
}

// findKeyMst returns the DungeonKeyMst row of this id, or nil.
func findKeyMst(keyMst []packets.DungeonKeyMst, id int32) *packets.DungeonKeyMst {
	for i := range keyMst {
		if int32(keyMst[i].ID) == id {
			return &keyMst[i]
		}
	}
	return nil
}

// GetDistributeDungeonKeyInfo is HANDLEF(GetDistributeDungeonKeyInfo), on opening the
// administration desk: the key inventory.
func GetDistributeDungeonKeyInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("GetDistributeDungeonKeyInfo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.GetDistributeDungeonKeyInfoReq
	_ = handlers.ReadRequest("GetDistributeDungeonKeyInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	state, err := DungeonKeyState(ctx, theDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(keyStateBody(state)), nil
}

// DungeonKeyReceipt is HANDLEF(DungeonKeyReceipt), "Receive Key": claims the day's
// key, or all of them (id 0, type 2: "Receive All").
func DungeonKeyReceipt(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("DungeonKeyReceipt: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.DungeonKeyReceiptReq
	_ = handlers.ReadRequest("DungeonKeyReceipt", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	requestedID := int32(req.Receipt.DungeonKeyID)
	logInfo("DungeonKeyReceipt: key " + itoa(requestedID) + " (i1WQkh4G=" + itoa(int32(req.Receipt.Unk)) + ")")

	keyMst := theCache().DungeonKeyMst()

	// Intended deviation (E15): reading the inventory and the claim form a single
	// transaction, like DungeonKeyUse. The C++ read the state from the database then rewrote
	// the whole row from that copy: a simultaneous DungeonKeyUse (5 keys spent)
	// was erased, the keys given back and the parade kept open.
	var body string
	err = inTransaction(ctx, func(tx *db.Tx) error {
		state, err := DungeonKeyState(ctx, tx, identity)
		if err != nil {
			return err
		}

		switch key := findKeyMst(keyMst, requestedID); {
		// "Receive All": id 0, type 2; every key claimable today is claimed.
		case requestedID == 0 && req.Receipt.Unk == 2:
			day := keyToday()
			claimed := 0
			for i := range state {
				row := &state[i]
				if row.ReceiptPossibleFlg == 0 {
					continue
				}
				mst := findKeyMst(keyMst, int32(row.DungeonKeyID))
				if mst == nil {
					continue
				}
				if err := claimKey(ctx, tx, identity, mst, row, day); err != nil {
					return err
				}
				claimed++
			}
			logInfo("DungeonKeyReceipt: receive all — claimed " + itoa(claimed) + " key type(s)")

		case key == nil:
			// Unknown id: the inventory unchanged rather than an error.
			logWarn("DungeonKeyReceipt: no DungeonKeyMst row for id " + itoa(requestedID))

		default:
			var row *packets.UserDungeonKeyInfo
			for i := range state {
				if int32(state[i].DungeonKeyID) == requestedID {
					row = &state[i]
					break
				}
			}
			// receipt_possible_flg comes from the calendar: we trust it.
			if row == nil || row.ReceiptPossibleFlg == 0 {
				logInfo("DungeonKeyReceipt: key " + itoa(requestedID) + " not claimable today — no change")
			} else if err := claimKey(ctx, tx, identity, key, row, keyToday()); err != nil {
				return err
			}
		}
		body = keyStateBody(state)
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(body), nil
}

// DungeonKeyUse is HANDLEF(DungeonKeyUse), spends keys to open a parade
// tier, in one transaction (balance, spending and full response).
func DungeonKeyUse(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("DungeonKeyUse: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.DungeonKeyUseReq
	_ = handlers.ReadRequest("DungeonKeyUse", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var result handlers.HandleResult
	err = inTransaction(ctx, func(tx *db.Tx) error {
		requestedID := int32(req.Use.DungeonKeyID)
		useCount := int32(req.Use.UseCount)
		logInfo("DungeonKeyUse: key " + itoa(requestedID) + " x " + itoa(useCount))

		state, err := DungeonKeyState(ctx, tx, identity)
		if err != nil {
			return err
		}

		key := findKeyMst(theCache().DungeonKeyMst(), requestedID)
		if key == nil {
			logWarn("DungeonKeyUse: no DungeonKeyMst row for id " + itoa(requestedID))
			result = handlers.Success(keyStateBody(state))
			return nil
		}

		var row *packets.UserDungeonKeyInfo
		for i := range state {
			if int32(state[i].DungeonKeyID) == requestedID {
				row = &state[i]
				break
			}
		}

		// The spending must match a real tier of the ladder.
		tiers := gme.ParseUsagePatternTiers(key.UsagePattern)
		var tier *gme.UsagePatternTier
		for i := range tiers {
			if tiers[i].KeysRequired == useCount {
				tier = &tiers[i]
				break
			}
		}

		if row == nil || tier == nil {
			logWarn("DungeonKeyUse: " + itoa(useCount) + " is not a tier of \"" + key.UsagePattern +
				"\" — no change")
			result = handlers.Success(keyStateBody(state))
			return nil
		}

		if uint32(row.Possession) < uint32(tier.KeysRequired) {
			logInfo("DungeonKeyUse: holding " + itoa(uint32(row.Possession)) + ", tier needs " +
				itoa(tier.KeysRequired) + " — no change")
			result = handlers.Success(keyStateBody(state))
			return nil
		}

		row.Possession = packets.U32Str(uint32(row.Possession) - uint32(tier.KeysRequired))
		row.ActiveType = packets.U32Str(uint32(tier.ActiveType))

		// The parade opens for DungeonKeyMst.limit_sec, as an absolute instant.
		nowSec := gme.UnixNow()
		activeUntil := nowSec + int64(max(int32(key.LimitSec), 0))
		row.Cnt = packets.Ptr(packets.U32Str(uint32(activeUntil - nowSec)))

		if _, err := tx.Exec(ctx,
			"UPDATE user_dungeon_keys SET active_until = $1, active_tier = $2"+
				" WHERE user_id = $3 AND dungeon_key_id = $4;",
			activeUntil, tier.KeysRequired,
			identity.UserID, requestedID); err != nil {
			return err
		}

		if _, err := (db.PacketInterfaceFor[packets.UserDungeonKeyInfo]{}).Update(ctx, tx,
			"user_dungeon_keys",
			*row,
			db.Lookup("user_id", identity.UserID),
			db.Lookup("dungeon_key_id", requestedID)); err != nil {
			return err
		}

		logInfo("DungeonKeyUse: spent " + itoa(tier.KeysRequired) + " x " + key.Name +
			" — active_type " + itoa(uint32(row.ActiveType)) + ", " + itoa(uint32(row.Possession)) + " left")

		// A fresh replacement, which also removes the expired tiers.
		resp := packets.DungeonKeyUseResp{Keys: state}
		body := string(packets.Marshal(&resp))
		permit, err := gmemission.BuildPermitPlace(ctx, tx, identity)
		if err != nil {
			return err
		}
		if err := gmemission.InjectPermitPlace(&body, permit); err != nil {
			return err
		}
		result = handlers.Success(body)
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return result, nil
}
