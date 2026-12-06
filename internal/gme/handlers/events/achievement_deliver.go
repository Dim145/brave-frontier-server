package events

// Port of gme/handlers/AchievementDeliver.cpp: AchievementDeliver (vsaXI4M0), delivering
// goods to Randall for Merit Points. One request serves the four Dedicate screens,
// told apart by the cond_type it carries: 4 Zel, 5 Karma, 6 Sphere, 8 Unit. The price is
// recomputed here (the client's number is only logged), and each flow is CAPPED PER DAY in
// points earned (user_achievement_deliver); a delivery that would earn nothing is REJECTED
// before consuming anything.

import (
	"context"
	"math"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("AchievementDeliver", AchievementDeliver) }

// splitIDs returns the request's id lists separated by ",", empty pieces removed.
func splitIDs(packed string) []string { return subjectIDList(packed) }

// mstIDOf returns the MST id: user_units.unit_id carries a "_100" suffix on evolved forms.
func mstIDOf(raw string) int32 {
	if sep := strings.IndexByte(raw, '_'); sep >= 0 {
		raw = raw[:sep]
	}
	v, err := util.Stoi(raw)
	if err != nil {
		return 0
	}
	return v
}

// parseID parses an integer id, rejected rather than replaced by a default (> 0).
func parseID(text string) (int64, bool) {
	v, err := util.Stol(text)
	if err != nil {
		return 0, false
	}
	return v, v > 0
}

// kItemBoxCap is max_warehouse_count from the data (3,200), the largest item box.
const kItemBoxCap = 3200

// maxDeliverRows is the most item storage rows a sphere delivery can name, the largest
// item box (DefineMst max_warehouse_count, kItemBoxCap at least).
func maxDeliverRows() int {
	return max(int(theCache().InitializeResp().Defines.MaxWarehouseCount), kItemBoxCap)
}

// AchievementDeliver implements HANDLEF(AchievementDeliver).
func AchievementDeliver(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.AchievementDeliverReq
	if err := handlers.ReadRequest("AchievementDeliver", json, &req); err != nil {
		return handlers.Error("Deserialization error"), nil
	}
	if len(req.Nodes) == 0 || len(req.Goods) == 0 {
		return handlers.Error("Invalid deliver request", "no node or goods"), nil
	}

	node := req.Nodes[0]
	goods := req.Goods[0]
	condType := int32(node.CondType)
	if !ev.IsDeliverKind(condType) {
		handlers.Logger().Warn("AchievementDeliver: cond_type " + itoa(condType) +
			" is not one of the four deliver flows")
		return handlers.Error("Invalid deliver request", "unknown deliver flow"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	today := ev.DeliverToday()
	limit := ev.DeliverDailyCap(condType)

	var resp packets.AchievementDeliverResp
	resp.SignalKey.Key = "5EdKHavF"
	var body string
	var paidPoints int32
	var deliveredAmount int64

	refusal, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		// What this flow has already earned today, against which the cap is measured.
		var earnedToday int32
		rows, err := tx.Exec(ctx,
			"SELECT points FROM user_achievement_deliver"+
				" WHERE user_id = $1 AND kind = $2 AND day = $3;",
			identity.UserID, condType, today)
		if err != nil {
			return nil, err
		}
		if !rows.Empty() {
			earnedToday = rows.At(0).Int32("points")
		}
		headroom := max(limit-earnedToday, 0)
		if headroom <= 0 {
			_ = tx.Rollback()
			handlers.Logger().Info("AchievementDeliver: " + identity.UserID +
				" is at the daily ceiling for flow " + itoa(condType) +
				" (" + itoa(earnedToday) + "/" + itoa(limit) + "); nothing taken")
			return refuse(handlers.Error("Invalid deliver request", "daily Merit Point limit reached"))
		}

		// ---- the price, and taking the goods ----
		var unitIDList string // filled for the units flow only
		touchedWarehouse := false

		switch ev.DeliverKind(condType) {
		case ev.DeliverZel, ev.DeliverKarma:
			isZel := ev.DeliverKind(condType) == ev.DeliverZel
			defines := &theCache().InitializeResp().Defines
			perPoint := int32(defines.KarmaPerAchievePoint)
			if isZel {
				perPoint = int32(defines.ZelPerAchievePoint)
			}
			if perPoint <= 0 || goods.Amount <= 0 {
				_ = tx.Rollback()
				return refuse(handlers.Error("Invalid deliver request", "nothing to trade"))
			}

			// Only whole points are bought; the remainder under one point stays with the player.
			points := min(int32(goods.Amount)/perPoint, headroom)
			if points <= 0 {
				_ = tx.Rollback()
				return refuse(handlers.Error("Invalid deliver request", "not enough to earn a Merit Point"))
			}
			charged := int64(points) * int64(perPoint)

			column := "karma"
			if isZel {
				column = "zel"
			}
			spent, err := tx.Exec(ctx,
				"UPDATE user_info SET "+column+" = "+column+
					" - $1 WHERE id = $2 AND "+column+" >= $1 RETURNING id;",
				charged, identity.UserID)
			if err != nil {
				return nil, err
			}
			if spent.Empty() {
				_ = tx.Rollback()
				handlers.Logger().Warn("AchievementDeliver: " + identity.UserID + " cannot afford " +
					itoa(charged) + " " + column)
				return refuse(handlers.Error("Invalid deliver request", "not enough currency"))
			}

			paidPoints = points
			deliveredAmount = charged

		case ev.DeliverUnit:
			wanted := splitIDs(goods.UserUnitIds)
			var inClause strings.Builder
			for _, raw := range wanted {
				id, ok := parseID(raw)
				if !ok {
					continue
				}
				if inClause.Len() > 0 {
					inClause.WriteByte(',')
				}
				inClause.WriteString(itoa(id))
			}
			if inClause.Len() == 0 {
				_ = tx.Rollback()
				return refuse(handlers.Error("Invalid deliver request", "no unit named"))
			}

			// A LOCKED UNIT IS NOT DELIVERED (favorite_flg).
			rows, err := tx.Exec(ctx,
				"SELECT user_unit_id, unit_id, unit_lvl, source FROM user_units"+
					" WHERE user_id = $1 AND favorite_flg = 0"+
					" AND user_unit_id IN ("+inClause.String()+");",
				identity.UserID)
			if err != nil {
				return nil, err
			}
			if rows.Empty() {
				_ = tx.Rollback()
				return refuse(handlers.Error("Invalid deliver request", "no deliverable unit in that list"))
			}

			unitMst := theCache().UnitMst()
			// A copy captured in a mission is worth drop_merit_percent of a summoned one, at
			// least 1 unless the percentage is 0 (#82).
			dropPercent := int64(archive.MissionArchiverInstance().BossDropMeritPercent())
			var points, counted int64
			for _, row := range rows.Rows() {
				mstID := mstIDOf(row.String("unit_id"))
				var unit *packets.UnitMst
				for i := range unitMst {
					if int32(unitMst[i].ID) == mstID {
						unit = &unitMst[i]
						break
					}
				}
				if unit == nil {
					continue
				}
				worth := int64(ev.UnitDeliverPoints(unit, row.Int32("unit_lvl")))
				if worth > 0 && row.String("source") == "drop" {
					if dropPercent == 0 {
						worth = 0
					} else {
						worth = max(1, worth*dropPercent/100)
					}
				}
				points += worth
				counted++

				if unitIDList != "" {
					unitIDList += ","
				}
				unitIDList += itoa(row.Int64("user_unit_id"))
			}
			points = min(points, int64(headroom))
			if points <= 0 || unitIDList == "" {
				_ = tx.Rollback()
				handlers.Logger().Info("AchievementDeliver: " + identity.UserID +
					" offered units worth no Merit Points; nothing taken")
				return refuse(handlers.Error("Invalid deliver request", "those units are worth no Merit Points"))
			}

			// The spheres first, otherwise they die with the row.
			if _, err := gme.ReturnEquippedSpheres(ctx, tx, identity, unitIDList); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_units WHERE user_id = $1"+
					" AND user_unit_id IN ("+unitIDList+");",
				identity.UserID); err != nil {
				return nil, err
			}

			paidPoints = int32(points)
			deliveredAmount = counted
			touchedWarehouse = true

		default: // sphere
			// THE IDS ARE ITEM STORAGE ROWS, NOT ITEMS (n6E8iMf3); a row the client added
			// itself arrives under its provisional id.
			which := "n6E8iMf3"
			packed := goods.ItemIds
			if packed == "" {
				packed = goods.UserUnitIds
				which = "edy7fq3L"
			}
			wanted := splitIDs(packed)
			if len(wanted) == 0 {
				_ = tx.Rollback()
				return refuse(handlers.Error("Invalid deliver request", "no sphere named"))
			}
			// Review 127 (3-4): each piece, duplicates included, made its query inside the
			// transaction, a sweep of ItemMst and a log line; "1,1,1,…" (1 MiB) held the single
			// connection nearly 3 s and wrote 51 MB of log, then was rejected without spending
			// anything (replayable endlessly). The C++ does the same. Here:
			//   - at most one item box of rows (DefineMst max_warehouse_count): each id names
			//     one of the player's rows, and a repeated provisional id names another one;
			//   - one query per distinct id, one per item for the rows not seen;
			//   - a single log line for the rows set aside.
			// A client list gives the same deliveries, in the same order.
			if limit := maxDeliverRows(); len(wanted) > limit {
				_ = tx.Rollback()
				handlers.Logger().Warn("AchievementDeliver: " + identity.UserID + " named " + itoa(len(wanted)) +
					" sphere rows, more than an item box holds (" + itoa(limit) + "); nothing taken")
				return refuse(handlers.Error("Invalid deliver request", "too many spheres named"))
			}
			handlers.Logger().Info("AchievementDeliver: sphere rows arrived under " + which)

			if err := gme.SyncWarehouse(ctx, tx, identity); err != nil {
				return nil, err
			}
			itemMst := theCache().ItemMst()
			mstByID := make(map[int64]*packets.ItemMst, len(itemMst))
			for i := range itemMst {
				if _, dup := mstByID[int64(itemMst[i].ID)]; !dup {
					mstByID[int64(itemMst[i].ID)] = &itemMst[i] // the first one, like the sweep
				}
			}
			// The exact row of each id, read once: a row changes here only through the
			// delivery itself, which usedRows tracks.
			type lookup struct {
				exact       db.Result
				placeholder int64 // without an exact row: the item of the provisional id (0: none)
			}
			lookups := map[int64]*lookup{}
			unseenByItem := map[int64][]gme.UnseenWarehouseRow{}
			usedRows := map[int64]bool{}
			perItem := util.SortedMap[int64, int64]{} // item -> copies delivered
			var points, taken int64
			skipped, firstSkipped := 0, int64(0)
			for _, raw := range wanted {
				id, ok := parseID(raw)
				if !ok || id > math.MaxInt32 {
					continue
				}

				var row, item, count int64
				look := lookups[id]
				if look == nil {
					exact, err := tx.Exec(ctx,
						"SELECT item_id, item_num, favorite_flg, equip_unit_id FROM user_warehouse_rows"+
							" WHERE user_id = $1 AND instance_id = $2;",
						identity.UserID, id)
					if err != nil {
						return nil, err
					}
					look = &lookup{exact: exact}
					if exact.Empty() {
						look.placeholder, _ = gme.WarehousePlaceholderItem(uint32(id))
					}
					lookups[id] = look
				}
				if !look.exact.Empty() {
					e := look.exact.At(0)
					if e.Int32("favorite_flg") == 0 && e.Int64("equip_unit_id") == 0 &&
						e.Int64("item_num") > 0 && !usedRows[id] {
						row = id
						item = e.Int64("item_id")
						count = e.Int64("item_num")
					}
				} else if placeholder := look.placeholder; placeholder != 0 {
					unseen, loaded := unseenByItem[placeholder]
					if !loaded {
						var err error
						if unseen, err = gme.UnseenWarehouseRows(ctx, tx, identity, placeholder); err != nil {
							return nil, err
						}
						unseenByItem[placeholder] = unseen
					}
					for _, r := range unseen {
						if r.Favorite || r.EquipUnitID != 0 || r.Count <= 0 || usedRows[r.InstanceID] {
							continue
						}
						row = r.InstanceID
						item = placeholder
						count = r.Count
						break
					}
				}
				mst := mstByID[item]
				if row == 0 || mst == nil {
					if skipped == 0 {
						firstSkipped = id
					}
					skipped++
					continue
				}

				usedRows[row] = true
				if _, err := tx.Exec(ctx,
					"UPDATE user_warehouse_rows SET item_num = 0 WHERE instance_id = $1;", row); err != nil {
					return nil, err
				}
				before, _ := perItem.Get(item)
				perItem.Set(item, before+count)
				points += int64(ev.ItemDeliverPoints(mst)) * count
				taken += count
			}
			if skipped > 0 {
				handlers.Logger().Info("AchievementDeliver: " + itoa(skipped) + " row(s), first " + itoa(firstSkipped) +
					", are not deliverable (held, unlocked, unequipped) spheres; skipped")
			}
			for item, count := range perItem.All() {
				spent, err := tx.Exec(ctx,
					"UPDATE user_items SET item_num = item_num - $1"+
						" WHERE user_id = $2 AND item_id = $3 AND item_num >= $1 RETURNING item_num;",
					count, identity.UserID, item)
				if err != nil {
					return nil, err
				}
				if spent.Empty() {
					return nil, &util.Exception{Type: util.RuntimeError,
						What: "AchievementDeliver: warehouse rows and stock disagree"}
				}
			}

			points = min(points, int64(headroom))
			if points <= 0 || taken <= 0 {
				_ = tx.Rollback()
				handlers.Logger().Info("AchievementDeliver: " + identity.UserID +
					" offered spheres worth no Merit Points; nothing taken")
				return refuse(handlers.Error("Invalid deliver request", "those spheres are worth no Merit Points"))
			}

			if _, err := tx.Exec(ctx,
				"DELETE FROM user_items WHERE user_id = $1 AND item_num <= 0;",
				identity.UserID); err != nil {
				return nil, err
			}

			paidPoints = int32(points)
			deliveredAmount = taken
			touchedWarehouse = true
		}

		// ---- pay, and record against the daily cap ----
		maxPoint := int32(theCache().InitializeResp().Defines.MaxAchievePoint)
		if maxPoint <= 0 {
			maxPoint = 999999
		}
		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET achieve_point = MIN(achieve_point + $1, $2),"+
				" achieve_point_total = achieve_point_total + $1 WHERE id = $3;",
			paidPoints, maxPoint, identity.UserID); err != nil {
			return nil, err
		}

		if _, err := tx.Exec(ctx,
			"INSERT INTO user_achievement_deliver (user_id, kind, day, points, amount)"+
				" VALUES ($1, $2, $3, $4, $5)"+
				" ON CONFLICT(user_id, kind, day) DO UPDATE SET"+
				" points = points + $4, amount = amount + $5;",
			identity.UserID, condType, today, paidPoints, deliveredAmount); err != nil {
			return nil, err
		}

		// ---- and tell the client what moved ----
		// ALWAYS the header: an empty optional is written [null], not a missing key.
		res, err := gme.GetTeamInfo(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		team, err := res.NonEmpty()
		if err != nil {
			return nil, err
		}
		resp.TeamInfo = &team

		if resp.AchievementInfo, err = ev.LoadAchievementInfo(ctx, tx, identity); err != nil {
			return nil, err
		}
		if resp.Subjects, err = ev.LoadAchievementSubjects(ctx, tx, identity,
			int32(node.Category), condType); err != nil {
			return nil, err
		}
		if resp.Badge.BadgeData, err = ev.AchievementBadgeData(ctx, tx, identity); err != nil {
			return nil, err
		}

		if unitIDList != "" {
			// FULL REPLACEMENT: the delivered units are gone.
			units, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, tx, "user_units",
				db.Lookup("user_id", identity.UserID))
			if err != nil {
				return nil, err
			}
			resp.UnitRefresh = &units.Data
		}
		if touchedWarehouse {
			snapshot, err := gme.LoadWarehouseSnapshot(ctx, tx, identity)
			if err != nil {
				return nil, err
			}
			resp.WarehouseInfo = &snapshot.Warehouse
			resp.ItemFavorite = &snapshot.Favorites
		}

		// Serialize before the transaction closes.
		body = string(packets.Marshal(&resp))
		return nil, nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}

	if int32(goods.ClaimedPoint) != paidPoints {
		handlers.Logger().Info("AchievementDeliver: client claimed " + itoa(int32(goods.ClaimedPoint)) +
			" point(s), server priced it at " + itoa(paidPoints) + " (flow " + itoa(condType) + ")")
	}
	handlers.Logger().Info("AchievementDeliver: " + identity.UserID + " delivered " +
		itoa(deliveredAmount) + " to flow " + itoa(condType) + " for " + itoa(paidPoints) +
		" Merit Point(s); balance " + itoa(int32(resp.AchievementInfo.ID)))

	return handlers.Success(body), nil
}
