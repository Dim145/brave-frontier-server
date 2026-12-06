package raid

// Port of gme/common/RaidItemsStore.cpp: the "database" half of RaidItems.hpp: loading and
// writing the raid item lists, and RoonItemEdit's passage through item storage. Each function
// takes the caller's transaction as database and reads nothing outside it.

import (
	"context"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

// parseItemID is parseItemId(text), raid_mission_bag.item_id is a TEXT: a decimal int32 read
// whole, 0 otherwise.
func parseItemID(text string) int32 {
	v, ok := fromCharsInt32Whole(text)
	if !ok {
		return 0
	}
	return v
}

// LoadBag is loadBag(database, runId, userId), the member's bag in a run, by frame id.
func LoadBag(ctx context.Context, database db.Database, runID int64, userID string) ([]BagStack, error) {
	rows, err := database.Exec(ctx,
		"SELECT frame_id, item_id, num, new_flg FROM raid_mission_bag WHERE room_mission_id = $1 AND user_id = $2"+
			" ORDER BY frame_id;",
		runID, userID)
	if err != nil {
		return nil, err
	}
	var out []BagStack
	for _, row := range rows.Rows() {
		stack := BagStack{
			FrameID: row.Int32("frame_id"),
			ItemID:  parseItemID(row.String("item_id")),
			Num:     row.Int32("num"),
			NewFlg:  row.Int32("new_flg"),
		}
		if stack.ItemID <= 0 || stack.Num < 0 {
			logWarn("Raid bag: ignoring frame " + itoa(stack.FrameID) + " of " + userID + " in run " + itoa(runID) +
				" (item '" + row.String("item_id") + "', num " + itoa(stack.Num) + ")")
			continue
		}
		out = append(out, stack)
	}
	return out, nil
}

// StoreBag is storeBag(database, runId, userId, bag), replaces the member's bag with bag.
func StoreBag(ctx context.Context, database db.Database, runID int64, userID string, bag []BagStack) error {
	if _, err := database.Exec(ctx,
		"DELETE FROM raid_mission_bag WHERE room_mission_id = $1 AND user_id = $2;", runID, userID); err != nil {
		return err
	}
	used := map[int32]bool{}
	spare := int32(1)
	for _, stack := range bag {
		spare = max(spare, stack.FrameID+1)
	}
	for _, stack := range bag {
		// Emptied stacks stay at 0 (see BagRows); harvesting fills them first before
		// opening a new stack (BagAdd).
		if stack.ItemID <= 0 || stack.Num < 0 {
			continue
		}
		// The frame id is the row's key: a missing or repeated id gets a new one instead
		// of failing the insert (and the whole transaction).
		frame := stack.FrameID
		if frame <= 0 || used[frame] {
			frame = spare
			spare++
		} else {
			used[frame] = true
		}
		if _, err := database.Exec(ctx,
			"INSERT INTO raid_mission_bag(room_mission_id, user_id, frame_id, item_id, num, new_flg)"+
				" VALUES ($1, $2, $3, $4, $5, $6);",
			runID, userID, frame, itoa(stack.ItemID), stack.Num, stack.NewFlg); err != nil {
			return err
		}
	}
	return nil
}

// LoadSet is loadSet(database, userId, kind), the player's set (KItemSetKind) or reserve
// (KItemReserveKind), by slot.
func LoadSet(ctx context.Context, database db.Database, userID string, kind int32) ([]SetSlot, error) {
	rows, err := database.Exec(ctx,
		"SELECT disp_order, item_id, item_num FROM raid_equip_items WHERE user_id = $1 AND kind = $2"+
			" ORDER BY disp_order;",
		userID, kind)
	if err != nil {
		return nil, err
	}
	var out []SetSlot
	for _, row := range rows.Rows() {
		out = append(out, SetSlot{Slot: row.Int32("disp_order"), ItemID: row.Int32("item_id"), Num: row.Int32("item_num")})
	}
	return out, nil
}

// StoreSet is storeSet(database, userId, kind, set), replaces a list with set (empty slots
// dropped).
func StoreSet(ctx context.Context, database db.Database, userID string, kind int32, set []SetSlot) error {
	if _, err := database.Exec(ctx,
		"DELETE FROM raid_equip_items WHERE user_id = $1 AND kind = $2;", userID, kind); err != nil {
		return err
	}
	used := map[int32]bool{}
	for _, slot := range set {
		// A slot emptied in the field stays at 0 (see SetRows); a room edit never sends
		// one (ValidateSetRows drops 0 counts).
		if slot.ItemID <= 0 || slot.Num < 0 {
			continue
		}
		if used[slot.Slot] {
			// Callers validate first: this only keeps a bug from failing the
			// transaction.
			logWarn("Raid items: " + userID + " list " + itoa(kind) + " repeats slot " + itoa(slot.Slot) + "; row skipped")
			continue
		}
		used[slot.Slot] = true
		if _, err := database.Exec(ctx,
			"INSERT INTO raid_equip_items(user_id, kind, disp_order, item_id, item_num) VALUES ($1, $2, $3, $4, $5);",
			userID, kind, slot.Slot, slot.ItemID, slot.Num); err != nil {
			return err
		}
	}
	return nil
}

// SpendSetItems is spendSetItems(database, userId, params), a battle's item use (client
// event of type 2, "0:itemId:useNum,..."): removes the counts from the raid set, slot by
// slot, never below 0. Items the set does not hold are ignored (the client has already spent
// them). Returns the number of items removed.
func SpendSetItems(ctx context.Context, database db.Database, userID, params string) (int32, error) {
	set, err := LoadSet(ctx, database, userID, KItemSetKind)
	if err != nil {
		return 0, err
	}
	taken := int32(0)
	start := 0
	for start <= len(params) {
		end := len(params)
		if i := strings.IndexByte(params[start:], ','); i >= 0 {
			end = start + i
		}
		entry := params[start:end]
		start = end + 1
		// "0:itemId:useNum" (BattleUseItemLogList::getCsvForRaid).
		first := strings.IndexByte(entry, ':')
		if first < 0 {
			continue
		}
		second := strings.IndexByte(entry[first+1:], ':')
		if second < 0 {
			continue
		}
		second += first + 1
		itemID := parseItemID(entry[first+1 : second])
		want := max(0, parseItemID(entry[second+1:]))
		for i := range set {
			if set[i].ItemID != itemID || itemID <= 0 || want <= 0 {
				continue
			}
			use := min(set[i].Num, want)
			set[i].Num -= use
			want -= use
			taken += use
		}
	}
	if taken > 0 {
		if err := StoreSet(ctx, database, userID, KItemSetKind, set); err != nil {
			return 0, err
		}
	}
	return taken, nil
}

// StoreRoomItems is storeRoomItems(database, identity, set, reserve), RaidRoonItemEdit
// (CAMP_ITEMS 4.5): stores the room's set and reserve and moves (new set + new reserve) -
// (old set + old reserve) out of / into user_items, the ItemEdit.cpp model. All or nothing:
// false (nothing written) for an invalid row or too little in item storage.
func StoreRoomItems(ctx context.Context, database db.Database, identity gme.UserIdentity, set, reserve []SetSlot) (bool, error) {
	// The reserve is capped by max_stack, not max_equipped: no client cap found, and the
	// conservation below already prevents any duplication.
	newSet, setReason, setOK := ValidateSetRows(set, "room set", SlotCapEquipped)
	newReserve, reserveReason, reserveOK := ValidateSetRows(reserve, "room reserve", SlotCapStack)
	for _, checked := range []struct {
		ok     bool
		reason string
	}{{setOK, setReason}, {reserveOK, reserveReason}} {
		if !checked.ok {
			logWarn("RaidRoonItemEdit: " + identity.UserID + ": " + checked.reason + "; nothing stored")
			return false, nil
		}
	}

	// Both lists are outside item storage: only the per-item difference with what they
	// held before moves (the ItemEdit.cpp rule).
	delta := &util.SortedMap[int32, int64]{}
	for _, list := range [][]SetSlot{newSet, newReserve} {
		for itemID, count := range SetTotals(list).All() {
			sortedAdd(delta, itemID, count)
		}
	}
	oldSet, err := LoadSet(ctx, database, identity.UserID, KItemSetKind)
	if err != nil {
		return false, err
	}
	oldReserve, err := LoadSet(ctx, database, identity.UserID, KItemReserveKind)
	if err != nil {
		return false, err
	}
	for _, list := range [][]SetSlot{oldSet, oldReserve} {
		for itemID, count := range SetTotals(list).All() {
			sortedAdd(delta, itemID, -count)
		}
	}

	for itemID, change := range delta.All() {
		if change <= 0 {
			continue
		}
		stock, err := database.Exec(ctx,
			"SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;", identity.UserID, itemID)
		if err != nil {
			return false, err
		}
		held := int64(0)
		if !stock.Empty() {
			held = stock.At(0).Int64("item_num")
		}
		if held < change {
			logWarn("RaidRoonItemEdit: " + identity.UserID + " asked for " + itoa(change) + " more of item " +
				itoa(itemID) + " but storage holds " + itoa(held) + "; nothing stored")
			return false, nil
		}
	}

	for itemID, change := range delta.All() {
		// A row spent down to zero is kept: the client still references its instance id
		// (the item storage rule, as in ItemEdit.cpp).
		if change > 0 {
			if _, err := database.Exec(ctx,
				"UPDATE user_items SET item_num = item_num - $1 WHERE user_id = $2 AND item_id = $3;",
				change, identity.UserID, itemID); err != nil {
				return false, err
			}
		} else if change < 0 {
			if _, err := gme.AddUserItem(ctx, database, identity, uint32(itemID), uint32(-change)); err != nil {
				return false, err
			}
		}
	}
	if err := StoreSet(ctx, database, identity.UserID, KItemSetKind, newSet); err != nil {
		return false, err
	}
	if err := StoreSet(ctx, database, identity.UserID, KItemReserveKind, newReserve); err != nil {
		return false, err
	}
	logInfo("RaidRoonItemEdit: stored " + itoa(len(newSet)) + " set and " + itoa(len(newReserve)) +
		" reserve slot(s) for " + identity.UserID)
	return true, nil
}
