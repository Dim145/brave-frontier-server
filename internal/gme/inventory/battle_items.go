package inventory

// Port of gme/common/BattleItems.hpp: THE BATTLE ITEM BAR AND THE ITEM STORAGE ARE DISJOINT.
// The client itself moves quantities between the two (ItemEdit only sees the resulting
// bars); in battle, it spends from the BAR and MissionEnd reports the usage (47cJBUxz
// "itemId:count,…"). The server mirrors both movements: ItemEdit deducts the bar difference
// from the item storage, MissionEnd spends the bar (ConsumeLoadoutItems). The bonus bar
// (nAligJSQ) holds the EXP boosters (FindExpBooster, SpendExpBooster).

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// LoadoutSlot is gme::LoadoutSlot, an occupied slot of either bar, as the request or the
// table carries it.
type LoadoutSlot struct {
	DispOrder int32 // dispOrder
	ItemID    int32 // itemId
	Count     int32 // count
}

// ParseUseItemLog is parseUseItemLog(log), MissionEnd's item usage log (47cJBUxz,
// BattleUseItemLogList::getCsv): "itemId:count" separated by commas, two positive decimals.
// Empty: nothing used. Repeated ids add up.
//
// Any other form is a std::runtime_error (returned): a malformed log makes the whole result
// rejected instead of being half applied.
func ParseUseItemLog(log string) (*util.SortedMap[int32, int64], error) {
	used := &util.SortedMap[int32, int64]{}
	if log == "" {
		return used, nil
	}

	number := func(text string) (int32, error) {
		value, n, ec := util.FromCharsInt32(text)
		if ec != util.FromCharsOK || n != len(text) || value <= 0 {
			return 0, runtimeError("Invalid use-item log number: " + text)
		}
		return value, nil
	}

	at := 0
	for {
		comma := findFrom(log, ',', at)
		end := len(log)
		if comma >= 0 {
			end = comma
		}
		entry := log[at:end]
		colon := strings.IndexByte(entry, ':')
		if colon < 0 || strings.IndexByte(entry[colon+1:], ':') >= 0 {
			return nil, runtimeError("Invalid use-item log entry: " + entry)
		}
		// ISO C++: in "used[number(id)] += number(count)", the right operand is evaluated
		// first (C++17); its error therefore comes before the id's.
		count, err := number(entry[colon+1:])
		if err != nil {
			return nil, err
		}
		id, err := number(entry[:colon])
		if err != nil {
			return nil, err
		}
		sortedAdd(used, id, int64(count))
		if comma < 0 {
			break
		}
		at = comma + 1
		if at == len(log) {
			return nil, runtimeError("Trailing use-item log delimiter")
		}
	}
	return used, nil
}

// MissionUsesOwnedLoadout is missionUsesOwnedLoadout(missionId), true if the mission's
// battle spends the player's bar. Dungeons of type 1 and 3 (normal and SP challenges: chosen
// item set) and 6 (battle simulator: 99 of each) supply their items; their log is not taken
// from the bar.
func MissionUsesOwnedLoadout(missionID int32) bool {
	c := theCache()
	for dungeonID, missions := range c.MissionsByDungeon().All() {
		if !slices.Contains(missions, missionID) {
			continue
		}
		for _, dungeon := range c.DungeonMst() {
			if int32(dungeon.DungeonID) != dungeonID {
				continue
			}
			typ := int32(dungeon.DungeonType)
			return typ != 1 && typ != 3 && typ != 6
		}
		break
	}
	return true
}

// ConsumeLoadoutItems, consumeLoadoutItems(database, identity, used), spends from the bar the
// usage reported by a battle. Each item leaves its slots in order, without going below zero;
// the excess is NOT taken from the item storage (it was not in the battle): logged and
// ignored. Empty slots stay at zero. Returns what was taken, item id -> quantity.
func ConsumeLoadoutItems(ctx context.Context, database db.Database, identity gme.UserIdentity, used *util.SortedMap[int32, int64]) (*util.SortedMap[int32, int64], error) {
	taken := &util.SortedMap[int32, int64]{}
	for itemID, count := range used.All() {
		remaining := count
		slots, err := database.Exec(ctx,
			"SELECT disp_order, item_num FROM user_equip_items"+
				" WHERE user_id = $1 AND item_id = $2 ORDER BY disp_order;",
			identity.UserID, itemID)
		if err != nil {
			return nil, err
		}
		for _, slot := range slots.Rows() {
			if remaining <= 0 {
				break
			}
			held := slot.Int64("item_num")
			take := min(held, remaining)
			if take <= 0 {
				continue
			}
			if _, err := database.Exec(ctx,
				"UPDATE user_equip_items SET item_num = item_num - $1"+
					" WHERE user_id = $2 AND disp_order = $3;",
				take, identity.UserID, slot.Int32("disp_order")); err != nil {
				return nil, err
			}
			remaining -= take
			sortedAdd(taken, itemID, take)
		}
		if remaining > 0 {
			logWarn("Battle items: " + identity.UserID + " reported using " + itoa(count) +
				" of item " + itoa(itemID) + " but the owned bar held only " +
				itoa(count-remaining) + "; the rest is not charged to the warehouse")
		}
	}
	return taken, nil
}

// LoadEquipBar is loadEquipBar(database, identity), the battle item bar (71U5wzhI) as stored:
// each slot in order, zero quantities kept. UserInfo reports it, MissionEnd sends it back
// after ConsumeLoadoutItems.
func LoadEquipBar(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserEquipItemInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT disp_order, item_id, item_num FROM user_equip_items"+
			" WHERE user_id=$1 ORDER BY disp_order;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	bar := make([]packets.UserEquipItemInfo, 0, rows.Len())
	for _, row := range rows.Rows() {
		bar = append(bar, packets.UserEquipItemInfo{
			ItemID:    packets.U32Str(row.Uint32("item_id")),
			DispOrder: packets.U32Str(row.Uint32("disp_order")),
			ItemNum:   packets.U32Str(row.Uint32("item_num")),
		})
	}
	return bar, nil
}

// ExpBooster is gme::ExpBooster, an EXP booster of the bonus bar (nAligJSQ): the slot and the
// percentage it adds.
type ExpBooster struct {
	DispOrder int32 // dispOrder
	ItemID    int32 // itemId
	Percent   int32 // percent
}

// kExpBoostSkill is the boosters' skill 79 (passive_skill_info = the percentage).
const kExpBoostSkill = "79"

// FindExpBooster is findExpBooster(database, identity), the EXP booster of the bonus bar, if
// there is one; with two, the strongest. A duration ("50,30", the timed pair) is not a quest
// booster. nil without a booster.
func FindExpBooster(ctx context.Context, database db.Database, identity gme.UserIdentity) (*ExpBooster, error) {
	rows, err := database.Exec(ctx,
		"SELECT disp_order, item_id FROM user_equip_bonus_items"+
			" WHERE user_id = $1 AND item_num > 0 ORDER BY disp_order;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	mst := theCache().ItemMst()
	var best *ExpBooster
	for _, row := range rows.Rows() {
		itemID := row.Int32("item_id")
		i := slices.IndexFunc(mst, func(item packets.ItemMst) bool { return int32(item.ID) == itemID })
		if i < 0 || mst[i].SkillType != kExpBoostSkill {
			continue
		}
		param := mst[i].PassiveSkillInfo
		percent, n, ec := util.FromCharsInt32(param)
		if ec != util.FromCharsOK || n != len(param) || percent <= 0 {
			continue // a duration ("50,30") or no number: not a quest booster
		}
		if best == nil || percent > best.Percent {
			best = &ExpBooster{DispOrder: row.Int32("disp_order"), ItemID: itemID, Percent: percent}
		}
	}
	return best, nil
}

// SpendExpBooster, spendExpBooster(database, identity, booster), consumes a booster from its
// slot, which stays at zero (the response carries the whole bar).
func SpendExpBooster(ctx context.Context, database db.Database, identity gme.UserIdentity, booster ExpBooster) error {
	_, err := database.Exec(ctx,
		"UPDATE user_equip_bonus_items SET item_num = item_num - 1"+
			" WHERE user_id = $1 AND disp_order = $2 AND item_num > 0;",
		identity.UserID, booster.DispOrder)
	return err
}

// LoadBonusBar is loadBonusBar(database, identity), the bonus bar (nAligJSQ) as stored, each
// slot in order, zero quantities kept.
func LoadBonusBar(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserEquipBoostItemInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT disp_order, item_id, item_num FROM user_equip_bonus_items"+
			" WHERE user_id=$1 ORDER BY disp_order;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	bar := make([]packets.UserEquipBoostItemInfo, 0, rows.Len())
	for _, row := range rows.Rows() {
		bar = append(bar, packets.UserEquipBoostItemInfo{
			ItemID:    packets.I32Str(row.Int32("item_id")),
			DispOrder: packets.I32Str(row.Int32("disp_order")),
			ItemNum:   packets.I32Str(row.Int32("item_num")),
		})
	}
	return bar, nil
}

// AppendBonusBar, appendBonusBar(body, bar), grafts the bonus bar (nAligJSQ) into an already
// written response, like appendHunterOrbs. Never throws: a response without the bar is
// better than an error once the EXP is paid.
func AppendBonusBar(body *string, bar []packets.UserEquipBoostItemInfo) {
	b := *body
	if len(bar) == 0 || len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		if len(bar) != 0 {
			logWarn("appendBonusBar: reply left without the bonus bar")
		}
		return
	}
	// glz::write_json(bar): the std::vector written element by element.
	block := []byte{'['}
	for i := range bar {
		if i > 0 {
			block = append(block, ',')
		}
		block = append(block, packets.Marshal(&bar[i])...)
	}
	block = append(block, ']')

	b = b[:len(b)-1]
	if len(b) > 1 {
		b += ","
	}
	b += `"nAligJSQ":` + string(block) + "}"
	*body = b
}
