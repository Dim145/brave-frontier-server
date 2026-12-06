package raid

// Port of gme/common/RaidItems.hpp and RaidItems.cpp: the three raid item lists (round 2,
// "camp_items" strip).
//
//   - the SET (Fihk73ZR) and the RESERVE (GvV1w4yM): per player, persistent, slots 0..4,
//     kept in raid_equip_items (kind 0 / 1); OUTSIDE item storage, like the ordinary item
//     bar;
//   - the BAG (UsDq1E6o): per player and per run (raid_mission_bag), stacks of
//     1..ItemMst max_stack, at most DefineMst raid_bag_cnt (50) with a count.
//
// The client changes all three in place and only announces the result (RaidItemEdit and
// RaidItemMix leave later, queued): the server REPLAYS the same calculation and responds with
// its own lists. The pure functions below follow RaidUtils::incBagItem / decBagItem and work
// on copies; loading and writing are in raid_items_store.go.

import (
	"sort"

	"bfserver/internal/gme"
	"bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KItemSetKind, KItemReserveKind are raid_equip_items.kind, the raid set (Fihk73ZR) and the
// reserve (GvV1w4yM).
const (
	KItemSetKind     int32 = 0
	KItemReserveKind int32 = 1
)

// KItemSetSlots is kItemSetSlots, slots per set or reserve (getObjectWithDispOrder(0..4)).
const KItemSetSlots int32 = 5

// kBagAddStackLimit is the safety bound on the stacks a bagAdd can add: only a corrupt count
// reaches it.
const kBagAddStackLimit int32 = 1000

// BagStack is struct BagStack, a bag stack (UsDq1E6o row). num 0 is an emptied stack: kept
// and sent at 0, as the client keeps it.
type BagStack struct {
	FrameID int32 // frameId
	ItemID  int32 // itemId
	Num     int32 // num
	NewFlg  int32 // newFlg
}

// SetSlot is struct SetSlot, a slot of the set or the reserve (kixHbe54 item, XuJL4pc5 slot,
// wgV86x1q count).
type SetSlot struct {
	Slot   int32 // slot
	ItemID int32 // itemId
	Num    int32 // num
}

// findItem is findItem(itemId), the ItemMst row, nil for an id <= 0 or unknown.
func findItem(itemID int32) *packets.ItemMst {
	if itemID <= 0 {
		return nil
	}
	items := theCache().ItemMst()
	for i := range items {
		if int32(items[i].ID) == itemID {
			return &items[i]
		}
	}
	return nil
}

// findRecipe is findRecipe(recipeId), in the list where ItemMix.cpp resolves the ids
// (initializeResp().receipe).
func findRecipe(recipeID int32) *packets.ReceipeMst {
	recipes := theCache().InitializeResp().Receipe
	for i := range recipes {
		if int32(recipes[i].ID) == recipeID {
			return &recipes[i]
		}
	}
	return nil
}

// toCount is toCount(value), bounded to 0..INT32_MAX.
func toCount(value int64) int32 {
	return int32(min(max(value, 0), 2147483647))
}

// narrow is narrow(value), the value if it fits in an int32, -1 otherwise.
func narrow(value int64) int32 {
	if value >= -2147483648 && value <= 2147483647 {
		return int32(value)
	}
	return -1
}

// nextFrameId is nextFrameId(bag), the largest frame id plus one.
func nextFrameId(bag []BagStack) int32 {
	top := int32(0)
	for _, stack := range bag {
		top = max(top, stack.FrameID)
	}
	return top + 1
}

// mixPlan is struct MixPlan, a recipe a raid mix can use.
type mixPlan struct {
	productID int32
	cost      *util.SortedMap[int32, int64]
}

// planMix is mixPlan(recipeId, permittedRecipes), the CAMP_ITEMS 4.3 checks that do not
// depend on the bag; nil (logged) stops the order.
func planMix(recipeID int32, permitted *util.SortedSet[int32]) *mixPlan {
	recipe := findRecipe(recipeID)
	if recipe == nil || !permitted.Contains(recipeID) {
		if recipe != nil {
			logWarn("Raid mix: recipe " + itoa(recipeID) + " is not unlocked")
		} else {
			logWarn("Raid mix: recipe " + itoa(recipeID) + " is unknown")
		}
		return nil
	}
	// The mix list only offers recipes whose product is a consumable (1) or a material (2).
	product := findItem(int32(recipe.ItemID))
	materials, materialsOK := inventory.ParseMixMaterials(recipe.Materials)
	// A single-use recipe (cap >= 1: Memory Fragment, Toy Medal) is crafted in town, where its
	// cap is counted; the bag does not see that count.
	if recipe.RequiredMaterialAmount > 0 {
		logWarn("Raid mix: recipe " + itoa(recipeID) + " is once-only; refused in a raid")
		return nil
	}
	if product == nil || (product.ItemType != 1 && product.ItemType != 2) || !materialsOK || materials.Empty() {
		// An empty material list would craft from nothing: never in a raid.
		logWarn("Raid mix: recipe " + itoa(recipeID) + " (item " + itoa(int32(recipe.ItemID)) + ") cannot be mixed in a raid")
		return nil
	}
	return &mixPlan{productID: int32(recipe.ItemID), cost: materials}
}

// drainMaterials is drainMaterials(bag, cost), the materials of one craft taken from the bag,
// smallest stacks first; false when one is missing.
func drainMaterials(bag []BagStack, cost *util.SortedMap[int32, int64]) ([]BagStack, bool) {
	out := bag
	for itemID, qty := range cost.All() {
		taken, ok := BagTake(out, itemID, toCount(qty))
		if !ok {
			return nil, false
		}
		out = taken
	}
	return out, true
}

// ItemMaxStack is itemMaxStack(itemId), ItemMst max_stack (m9gd5h1u), at least 1 for a known
// item; 0 for an unknown one.
func ItemMaxStack(itemID int32) int32 {
	item := findItem(itemID)
	if item == nil {
		return 0
	}
	return max(1, int32(item.MaxStack))
}

// ItemMaxEquipped is itemMaxEquipped(itemId), ItemMst max_equipped (t1i2vIbT); 0 for an
// unknown item or one that cannot be carried (materials).
func ItemMaxEquipped(itemID int32) int32 {
	item := findItem(itemID)
	if item == nil {
		return 0
	}
	return max(0, int32(item.MaxEquipped))
}

// SlotCap is enum class SlotCap, the ItemMst column that caps a slot's count.
type SlotCap int

const (
	// SlotCapEquipped is max_equipped, the set (as ItemEdit caps the bar).
	SlotCapEquipped SlotCap = iota
	// SlotCapStack is max_stack, the reserve.
	SlotCapStack
)

// ValidateSetRows is validateSetRows(slots, list, capKind), CAMP_ITEMS 4.2 rule 2: rows with
// item 0 or count 0 are empty slots the client still lists, dropped; every other row needs a
// slot 0..4 used once, a known item and 1..cap. Returns the kept rows sorted by slot, or the
// reason for the rejection (ok false).
func ValidateSetRows(slots []SetSlot, list string, capKind SlotCap) ([]SetSlot, string, bool) {
	var out []SetSlot
	used := map[int32]bool{}
	for _, slot := range slots {
		if slot.ItemID == 0 || slot.Num == 0 {
			continue
		}
		where := list + " slot " + itoa(slot.Slot)
		if slot.Slot < 0 || slot.Slot >= KItemSetSlots {
			return nil, where + " is outside 0.." + itoa(KItemSetSlots-1), false
		}
		if used[slot.Slot] {
			return nil, where + " is repeated", false
		}
		used[slot.Slot] = true
		if findItem(slot.ItemID) == nil {
			return nil, where + " names unknown item " + itoa(slot.ItemID), false
		}
		limit := ItemMaxStack(slot.ItemID)
		if capKind == SlotCapEquipped {
			limit = ItemMaxEquipped(slot.ItemID)
		}
		if slot.Num < 0 || slot.Num > limit {
			return nil, where + " holds " + itoa(slot.Num) + " of item " + itoa(slot.ItemID) +
				" (cap " + itoa(limit) + ")", false
		}
		out = append(out, slot)
	}
	// Unique slots: std::sort and a stable sort give the same order.
	sort.SliceStable(out, func(a, b int) bool { return out[a].Slot < out[b].Slot })
	return out, "", true
}

// SetTotals is setTotals(slots), the per-item totals of the non-empty slots (std::map).
func SetTotals(slots []SetSlot) *util.SortedMap[int32, int64] {
	out := &util.SortedMap[int32, int64]{}
	for _, slot := range slots {
		if slot.ItemID > 0 && slot.Num > 0 {
			sortedAdd(out, slot.ItemID, int64(slot.Num))
		}
	}
	return out
}

// sortedAdd is m[k] += v of a std::map (the key created at 0 if needed).
func sortedAdd(m *util.SortedMap[int32, int64], k int32, v int64) {
	cur, _ := m.Get(k)
	m.Set(k, cur+v)
}

// BagAdd is bagAdd(bag, itemId, n), adds n of an item like RaidUtils::incBagItem: fill the
// item's stacks up to max_stack in list order, then add new stacks of at most max_stack. No
// bag cap. New stacks get real frame ids (max + 1) and newFlg 1. An unknown item or n <= 0
// leaves the bag as it is.
func BagAdd(bag []BagStack, itemID, n int32) []BagStack {
	out := append([]BagStack(nil), bag...)
	maxStack := ItemMaxStack(itemID)
	if n <= 0 || maxStack <= 0 {
		if n > 0 {
			logWarn("Raid bag: dropped " + itoa(n) + " of unknown item " + itoa(itemID))
		}
		return out
	}
	left := n
	// Fill the item's stacks in list order (emptied ones included: the client keeps them at 0
	// until the next response)…
	for i := range out {
		if left == 0 {
			break
		}
		if out[i].ItemID != itemID || out[i].Num >= maxStack {
			continue
		}
		moved := min(left, maxStack-max(out[i].Num, 0))
		out[i].Num = max(out[i].Num, 0) + moved
		left -= moved
	}
	// … then new stacks. The client names them 0x7fffffff - itemId until the next response;
	// the server mints real ids.
	frame := nextFrameId(out)
	for appended := int32(0); left > 0 && appended < kBagAddStackLimit; appended++ {
		moved := min(left, maxStack)
		out = append(out, BagStack{FrameID: frame, ItemID: itemID, Num: moved, NewFlg: 1})
		frame++
		left -= moved
	}
	if left > 0 {
		logWarn("Raid bag: dropped " + itoa(left) + " of item " + itoa(itemID) + " past " +
			itoa(kBagAddStackLimit) + " new stacks")
	}
	return out
}

// BagTake is bagTake(bag, itemId, n), removes n of an item like RaidUtils::decBagItem:
// smallest stacks first. Emptied stacks stay at 0. False when the bag holds fewer than n (or
// n < 0).
func BagTake(bag []BagStack, itemID, n int32) ([]BagStack, bool) {
	if n < 0 || BagCount(bag, itemID) < n {
		return nil, false
	}
	// decBagItem sorts the item's stacks by ascending (count, pointer) and empties the smallest
	// first; list order stands in for allocation order.
	var order []int
	for i := range bag {
		if bag[i].ItemID == itemID && bag[i].Num > 0 {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return bag[order[a]].Num < bag[order[b]].Num })

	out := append([]BagStack(nil), bag...)
	left := n
	for _, index := range order {
		if left == 0 {
			break
		}
		moved := min(left, out[index].Num)
		out[index].Num -= moved
		left -= moved
	}
	return out, true
}

// BagDrop is bagDrop(bag, frameId, n), RaidItemDelete (dead code in this client): removes up
// to n from a stack. An unknown stack or n <= 0 leaves the bag as it is.
func BagDrop(bag []BagStack, frameID, n int32) []BagStack {
	out := append([]BagStack(nil), bag...)
	if n <= 0 {
		return out
	}
	for i := range out {
		if out[i].FrameID == frameID && out[i].Num > 0 {
			out[i].Num -= min(n, out[i].Num)
		}
	}
	return out
}

// BagActiveStacks is bagActiveStacks(bag), the stacks with a count: what the cap of 50
// measures.
func BagActiveStacks(bag []BagStack) int32 {
	n := int32(0)
	for _, stack := range bag {
		if stack.Num > 0 {
			n++
		}
	}
	return n
}

// BagCount is bagCount(bag, itemId), how many of an item the bag holds in total.
func BagCount(bag []BagStack, itemID int32) int32 {
	total := int64(0)
	for _, stack := range bag {
		if stack.ItemID == itemID && stack.Num > 0 {
			total += int64(stack.Num)
		}
	}
	return toCount(total)
}

// SetEdit is struct SetEdit, an accepted RaidItemEdit: the new validated set (by slot) and
// the bag after the exchange.
type SetEdit struct {
	Set []SetSlot  // set
	Bag []BagStack // bag
}

// ApplySetEdit is applySetEdit(oldSet, newSet, bag), CAMP_ITEMS 4.2 rules 2 to 4: validate
// newSet, then exchange the per-item difference with oldSet between the set and the bag
// (gains drain the bag, losses go back into it). Nothing touches item storage in the field.
// Returns the new set and the bag, or the reason for the rejection (ok false).
func ApplySetEdit(oldSet, newSet []SetSlot, bag []BagStack) (SetEdit, string, bool) {
	set, reason, ok := ValidateSetRows(newSet, "set", SlotCapEquipped)
	if !ok {
		return SetEdit{}, reason, false
	}

	delta := &util.SortedMap[int32, int64]{}
	for itemID, count := range SetTotals(set).All() {
		sortedAdd(delta, itemID, count)
	}
	for itemID, count := range SetTotals(oldSet).All() {
		sortedAdd(delta, itemID, -count)
	}

	// Gains leave the bag first, then losses go back into it: a returned stack never lands
	// in a stack the same edit empties.
	out := bag
	for itemID, change := range delta.All() {
		if change <= 0 {
			continue
		}
		taken, ok := BagTake(out, itemID, toCount(change))
		if !ok {
			return SetEdit{}, "the set gains " + itoa(change) + " of item " + itoa(itemID) +
				" but the bag holds " + itoa(BagCount(out, itemID)), false
		}
		out = taken
	}
	for itemID, change := range delta.All() {
		if change < 0 {
			out = BagAdd(out, itemID, toCount(-change))
		}
	}
	return SetEdit{Set: set, Bag: out}, "", true
}

// MixOutcome is struct MixOutcome, what a RaidItemMix did: the bag afterwards and the number
// of products crafted.
type MixOutcome struct {
	Bag     []BagStack // bag
	Crafted int32      // crafted
}

// MixInBag is mixInBag(orders, permittedRecipes, bag), CAMP_ITEMS 4.3: craft with the bag's
// materials only (no karma, no item storage). Each craft adds ONE product. An order stops at
// its first impossible craft (unknown or unpermitted recipe, product not of type 1/2, bag
// already at 50 active stacks, missing material); the next order still runs.
func MixInBag(orders []inventory.MixOrder, permitted *util.SortedSet[int32], bag []BagStack) MixOutcome {
	out := MixOutcome{Bag: bag}
	for _, order := range orders {
		plan := planMix(order.RecipeID, permitted)
		if plan == nil {
			continue
		}
		made := int32(0)
		// Bounded by the bag: each craft empties at least one material.
		for ; made < order.Count; made++ {
			// continueMix rejects (RAID_ITEMMIX_NG) as soon as the bag already holds
			// raid_bag_cnt active stacks.
			if BagActiveStacks(out.Bag) >= KBagCapacity {
				break
			}
			drained, ok := drainMaterials(out.Bag, plan.cost)
			if !ok {
				break
			}
			out.Bag = BagAdd(drained, plan.productID, 1)
		}
		if made < order.Count {
			logInfo("Raid mix: recipe " + itoa(order.RecipeID) + " made " + itoa(made) + " of " +
				itoa(order.Count) + " (bag full or materials short)")
		}
		out.Crafted += made
	}
	return out
}

// ReadSetRows is readSetRows(req, group), the set or reserve rows of a group (71U5wzhI,
// Fihk73ZR, GvV1w4yM), read leniently: a value outside int32 becomes -1 and fails validation
// later.
func ReadSetRows(req *gme.RaidRequest, group string) []SetSlot {
	var out []SetSlot
	for _, row := range req.Rows(group) {
		out = append(out, SetSlot{
			ItemID: narrow(gme.RaidRequestNumberOf(row, "kixHbe54", 0)),
			Slot:   narrow(gme.RaidRequestNumberOf(row, "XuJL4pc5", -1)),
			Num:    narrow(gme.RaidRequestNumberOf(row, "wgV86x1q", 0)),
		})
	}
	return out
}

// BagRows is bagRows(userId, bag), the bag's UsDq1E6o rows, emptied stacks included at 0. An
// empty bag goes out as one row with an EMPTY item id: an empty list does not clear the
// client's, and the bag scenes skip a row with an empty id.
func BagRows(userID string, bag []BagStack) []packets.RaidUserBagInfo {
	var out []packets.RaidUserBagInfo
	for _, stack := range bag {
		// An emptied stack goes out at 0, as RaidUtils::decBagItem keeps it.
		if stack.Num < 0 || stack.ItemID <= 0 {
			continue
		}
		var row packets.RaidUserBagInfo
		row.FrameID = packets.I32Str(stack.FrameID)
		row.UserID = userID
		row.ItemID = itoa(stack.ItemID)
		row.ItemNum = packets.I32Str(stack.Num)
		row.DiffType = 0 // no reader found (CAMP_ITEMS 4.1)
		row.NewFlg = packets.I32Str(stack.NewFlg)
		row.EventTokenID = "" // non-empty: the icon becomes an event token
		out = append(out, row)
	}
	if len(out) == 0 {
		var none packets.RaidUserBagInfo
		none.FrameID = 0
		none.UserID = userID
		none.ItemID = ""
		none.ItemNum = 0
		out = append(out, none)
	}
	return out
}

// SetRows is setRows(set), the Fihk73ZR / GvV1w4yM rows (empty slots dropped; a slot emptied
// in the field goes out at 0).
func SetRows(set []SetSlot) []packets.UserEquipItemInfo {
	var out []packets.UserEquipItemInfo
	for _, slot := range set {
		if slot.ItemID <= 0 || slot.Num < 0 || slot.Slot < 0 {
			continue
		}
		out = append(out, packets.UserEquipItemInfo{
			ItemID:    packets.U32Str(uint32(slot.ItemID)),
			DispOrder: packets.U32Str(uint32(slot.Slot)),
			ItemNum:   packets.U32Str(uint32(slot.Num)),
		})
	}
	return out
}
