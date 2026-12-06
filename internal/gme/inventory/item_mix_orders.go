package inventory

// Port of gme/common/ItemMixOrders.hpp: the list of synthesis orders that the two crafting
// requests send (ItemMix in town, RaidItemMix at the raid camp): "<recipeId>:<count>,…", the
// ids being ReceipeMst ids (4HqhTf3a), not items. The functions of the gme::mixcsv namespace
// are prefixed (mixcsvSplitOn, mixcsvToInt).

import (
	"math"

	"bfserver/internal/util"
)

// MixOrder is gme::MixOrder, a recipe to craft, and how many times.
type MixOrder struct {
	RecipeID int32 // recipeId
	Count    int32 // count
}

// mixcsvSplitOn is mixcsv::splitOn(in, sep), keeping empty fields ("a,,b" has an empty
// field in the middle).
func mixcsvSplitOn(in string, sep byte) []string {
	var out []string
	start := 0
	for {
		at := findFrom(in, sep, start)
		if at < 0 {
			return append(out, in[start:])
		}
		out = append(out, in[start:at])
		start = at + 1
	}
}

// mixcsvToInt is mixcsv::toInt(in), a strictly positive decimal int32, 0 for anything else
// (sign, text, overflow).
func mixcsvToInt(in string) int32 {
	value, n, ec := util.FromCharsInt32(in)
	if ec == util.FromCharsOK && n == len(in) && value > 0 {
		return value
	}
	return 0
}

// ParseMixOrders is parseMixOrders(csv). A malformed batch is rejected entirely (false):
// never reread as a single craft. The total of the quantities stays within an int32.
func ParseMixOrders(csv string) ([]MixOrder, bool) {
	if csv == "" || len(csv) > 65536 {
		return nil, false
	}
	var orders []MixOrder
	var total int64
	for _, pair := range mixcsvSplitOn(csv, ',') {
		parts := mixcsvSplitOn(pair, ':')
		if len(parts) != 2 {
			return nil, false
		}
		order := MixOrder{RecipeID: mixcsvToInt(parts[0]), Count: mixcsvToInt(parts[1])}
		total += int64(order.Count)
		if order.RecipeID == 0 || order.Count == 0 || total > math.MaxInt32 {
			return nil, false
		}
		orders = append(orders, order)
	}
	return orders, true
}

// ParseMixMaterials is parseMixMaterials(materials), ReceipeMst.materials
// ("<itemId>:<count>,…" consumed by ONE craft) summed per item. Empty fields are skipped;
// any other field that is not a pair of positive integers makes the list malformed (false).
func ParseMixMaterials(materials string) (*util.SortedMap[int32, int64], bool) {
	cost := &util.SortedMap[int32, int64]{}
	for _, pair := range mixcsvSplitOn(materials, ',') {
		if pair == "" {
			continue
		}
		parts := mixcsvSplitOn(pair, ':')
		if len(parts) != 2 {
			return nil, false
		}
		itemID := mixcsvToInt(parts[0])
		qty := int64(mixcsvToInt(parts[1]))
		if itemID <= 0 || qty <= 0 {
			return nil, false
		}
		sortedAdd(cost, itemID, qty)
	}
	return cost, true
}
