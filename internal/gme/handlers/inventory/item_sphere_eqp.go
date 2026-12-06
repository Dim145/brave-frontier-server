package inventory

// Port of gme/handlers/ItemSphereEqp.cpp: ItemSphereEqp, equipping spheres.
//
// wx1ZLFj9.a2utCvs8 = frame1:frame2:unit:item1:item2[,…]: one segment per unit that the
// screen changed, each field being that unit's string. A frame names the item storage row of
// the slot's copy (real row, provisional id INT32_MAX - item of a copy crafted by the client,
// 0 empty, -1 for the second slot of a unit without Sphere Frog); an item is an ItemMst id,
// or 0/"".
//
// The copy keeps its identity (and its lock) while it is equipped. The whole batch is
// atomic; each changed slot is released before any new assignment, so that swapping a
// sphere between two units works in both orders.

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("ItemSphereEqp", ItemSphereEqp) }

// sphereSplitKeepEmpty is splitKeepEmpty(in, sep), KEEPING the empty pieces: an unequip
// arrives as "0:0:1000::", five fields whose last two are empty.
func sphereSplitKeepEmpty(in string, sep byte) []string {
	var out []string
	start := 0
	for {
		at := strings.IndexByte(in[start:], sep)
		if at < 0 {
			return append(out, in[start:])
		}
		out = append(out, in[start:start+at])
		start += at + 1
	}
}

// sphereParseField is parseField(token), a field of a segment. "" is 0; the sign is kept
// (frame2 is "-1" without Sphere Frog); any other text is malformed.
func sphereParseField(token string) (int64, bool) {
	if token == "" {
		return 0, true
	}
	value, n, ec := fromCharsInt64(token)
	if ec != util.FromCharsOK || n != len(token) {
		return 0, false
	}
	return value, true
}

// kSphereTypeIgnoreProcess is kSphereTypeIgnoreProcess, the Extra Skill process that lifts
// the "one sphere per category" rule (no shipped row carries it).
const kSphereTypeIgnoreProcess int64 = 99

// liftsSphereTypeRule is liftsSphereTypeRule(skillId).
func liftsSphereTypeRule(skillID int64) bool {
	if skillID <= 0 {
		return false
	}
	skills := theCache().InitializeResp().ExtraPassiveSkills
	i := slices.IndexFunc(skills, func(s packets.ExtraPassiveSkillMst) bool { return int64(int32(s.ID)) == skillID })
	if i < 0 {
		return false
	}
	for _, process := range sphereSplitKeepEmpty(skills[i].ProcessID, '@') {
		head := process
		if c := strings.IndexByte(process, ','); c >= 0 {
			head = process[:c]
		}
		if id, ok := sphereParseField(head); ok && id == kSphereTypeIgnoreProcess {
			return true
		}
	}
	return false
}

// sphereTypeOf is sphereTypeOf(item), ItemMst.sphere_type (92udyUrJ), 0 outside the table.
func sphereTypeOf(item uint32) int32 {
	mst := theCache().ItemMst()
	i := slices.IndexFunc(mst, func(r packets.ItemMst) bool { return uint32(int32(r.ID)) == item })
	if i < 0 {
		return 0
	}
	return int32(mst[i].SphereType)
}

// sphereChange is struct Change.
type sphereChange struct {
	unit, slot, item, wire uint32
	frame                  int32
	hasSlot2               bool
}

// ItemSphereEqp is HANDLEF(ItemSphereEqp).
func ItemSphereEqp(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ItemSphereEqpReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("ItemSphereEqp: unreadable request: " + err.Error())
		return handlers.Success("{}"), nil
	}

	// {frame1, frame2, unit, item1, item2}; a negative frame (-1: the slot does not exist)
	// becomes 0.
	var ops [][5]uint32
	var namedUnits util.SortedSet[uint32]
	for _, node := range req.Nodes {
		for _, segment := range sphereSplitKeepEmpty(node.Packed, ',') {
			// An empty list of changes arrives as an empty string.
			if segment == "" {
				continue
			}
			fields := sphereSplitKeepEmpty(segment, ':')
			var values [5]uint32
			valid := len(fields) == len(values)
			for n := 0; valid && n < len(values); n++ {
				value, ok := sphereParseField(fields[n])
				frame := n < 2
				valid = ok && value <= int64(^uint32(0)) && (frame || value >= 0)
				if valid {
					values[n] = uint32(max(value, 0))
				}
			}
			// Rejected entirely and LOGGED.
			if !valid || values[2] == 0 || !namedUnits.Insert(values[2]) {
				logWarn("ItemSphereEqp: refused malformed batch \"" + node.Packed +
					"\" at segment \"" + segment + "\"")
				return handlers.Success("{}"), nil
			}
			ops = append(ops, values)
		}
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = func() (err error) {
		// catch (const std::invalid_argument&): a thrown exception of this type is returned.
		defer func() {
			if r := recover(); r != nil {
				if e, ok := isCppException(r); ok && isInvalidArgument(e) {
					err = e
					return
				}
				_ = tx.Rollback()
				panic(r)
			}
		}()
		return itemSphereEqpApply(ctx, tx, identity, ops)
	}()
	if err != nil {
		_ = tx.Rollback()
		if isInvalidArgument(err) {
			var batch string
			for _, node := range req.Nodes {
				if batch != "" {
					batch += "|"
				}
				batch += node.Packed
			}
			logWarn("ItemSphereEqp: refused batch \"" + batch + "\": " + what(err))
			return handlers.Success("{}"), nil
		}
		return handlers.HandleResult{}, err
	}
	return handlers.Success("{}"), nil
}

// itemSphereEqpApply is the body of the try of ItemSphereEqp.
func itemSphereEqpApply(ctx context.Context, tx *db.Tx, identity gme.UserIdentity, ops [][5]uint32) error {
	if err := gme.SyncWarehouse(ctx, tx, identity); err != nil {
		return err
	}
	var changes []sphereChange
	for _, op := range ops {
		unit := op[2]
		owned, err := tx.Exec(ctx,
			"SELECT eqip_item_id,eqip_item_id2,sphere_ext,unit_id,extra_passive_skill_id2"+
				" FROM user_units WHERE user_id=$1 AND user_unit_id=$2;",
			identity.UserID, unit)
		if err != nil {
			return err
		}
		if owned.Empty() {
			return invalidArgument("unit not owned")
		}
		row := owned.At(0)
		slot2 := row.Int32("sphere_ext") != 0
		// ONE SPHERE PER CATEGORY (#166): never the same sphere in both slots, nor two
		// spheres of the same sphere_type, except Extra Skill which lifts the rule.
		// sphere_type 0: only the same id is rejected.
		if slot2 && op[3] != 0 && op[4] != 0 {
			species, ok := sphereParseField(row.String("unit_id"))
			if !ok {
				species = 0
			}
			elgifSkill, ok := sphereParseField(row.String("extra_passive_skill_id2"))
			if !ok {
				elgifSkill = 0
			}
			exempt := (species > 0 && liftsSphereTypeRule(int64(gme.UnitOwnExtraSkill(uint32(species))))) ||
				liftsSphereTypeRule(elgifSkill)
			if !exempt {
				if op[3] == op[4] {
					return invalidArgument("the same sphere in both slots")
				}
				typ := sphereTypeOf(op[3])
				if typ != 0 && typ == sphereTypeOf(op[4]) {
					return invalidArgument("two spheres of one sphere_type")
				}
			}
		}
		for slot := uint32(1); slot <= 2; slot++ {
			item, wire := op[slot+2], op[slot-1]
			col := "eqip_item_id"
			if slot != 1 {
				col = "eqip_item_id2"
			}
			old := row.Uint32(col)
			if slot == 2 && !slot2 && item != 0 {
				return invalidArgument("second sphere slot locked")
			}
			// The frame of an emptied slot; an equipped slot takes the row of its copy,
			// further down.
			frame := int32(0)
			if slot == 2 && !slot2 {
				frame = gme.KNoSecondSphereSlot
			}
			if item != 0 {
				mst := theCache().ItemMst()
				i := slices.IndexFunc(mst, func(r packets.ItemMst) bool { return uint32(int32(r.ID)) == item })
				if i < 0 || (int32(mst[i].ItemType) != 3 && int32(mst[i].ItemType) != 6) {
					return invalidArgument("item is not a sphere")
				}
			}
			prior, err := tx.Exec(ctx,
				"SELECT instance_id FROM user_warehouse_rows WHERE user_id=$1 AND equip_unit_id=$2 AND equip_slot=$3;",
				identity.UserID, unit, slot)
			if err != nil {
				return err
			}
			// Unchanged: the same copy, or a copy equipped before the client received its
			// real id and that it still names by the provisional id.
			placeholder, isPlaceholder := gme.WarehousePlaceholderItem(wire)
			if old == item && (wire == 0 || (!prior.Empty() && prior.At(0).Uint32("instance_id") == wire) ||
				(isPlaceholder && placeholder == int64(item))) {
				continue
			}
			changes = append(changes, sphereChange{unit, slot, item, wire, frame, slot2})
			if old != 0 {
				if err := gme.ReleaseWarehouseSphere(ctx, tx, identity, unit, int32(slot)); err != nil {
					return err
				}
				if _, err := gme.AddUserItem(ctx, tx, identity, old, 1); err != nil {
					return err
				}
			}
		}
	}
	for _, change := range changes {
		frame := change.frame
		if change.item != 0 {
			// A null item storage id is the old per-species form; a non-null id must
			// designate the chosen copy.
			chosen, err := tx.Exec(ctx,
				"SELECT instance_id FROM user_warehouse_rows WHERE user_id=$1 AND item_id=$2"+
					" AND item_num>0 AND equip_unit_id=0 AND ($3=0 OR instance_id=$3)"+
					" ORDER BY instance_id LIMIT 1;", identity.UserID, change.item, change.wire)
			if err != nil {
				return err
			}
			row := int64(0)
			if !chosen.Empty() {
				row = chosen.At(0).Int64("instance_id")
			}
			if placeholder, ok := gme.WarehousePlaceholderItem(change.wire); row == 0 && change.wire != 0 &&
				ok && placeholder == int64(change.item) {
				// Not a real row: a copy crafted by the client and equipped before it
				// received its real id. The oldest free unsent copy, an unlocked one first.
				real, err := tx.Exec(ctx,
					"SELECT 1 FROM user_warehouse_rows WHERE user_id=$1 AND instance_id=$2;",
					identity.UserID, change.wire)
				if err != nil {
					return err
				}
				if real.Empty() {
					unseen, err := gme.UnseenWarehouseRows(ctx, tx, identity, int64(change.item))
					if err != nil {
						return err
					}
					for _, locked := range []bool{false, true} {
						for _, r := range unseen {
							if r.Count <= 0 || r.EquipUnitID != 0 || r.Favorite != locked {
								continue
							}
							row = r.InstanceID
							break
						}
						if row != 0 {
							break
						}
					}
				}
			}
			if row == 0 {
				return invalidArgument("sphere copy unavailable")
			}
			spent, err := tx.Exec(ctx,
				"UPDATE user_items SET item_num=item_num-1 WHERE user_id=$1 AND item_id=$2"+
					" AND item_num>0 RETURNING item_num;", identity.UserID, change.item)
			if err != nil {
				return err
			}
			if spent.Empty() {
				return invalidArgument("sphere stock unavailable")
			}
			if _, err := tx.Exec(ctx,
				"UPDATE user_warehouse_rows SET item_num=0,equip_unit_id=$1,equip_slot=$2 WHERE instance_id=$3;",
				change.unit, change.slot, row); err != nil {
				return err
			}
			// THE FRAME IS THE ROW OF THE COPY, not its sphere_type.
			frame = int32(row)
		}
		columns := "eqip_item_id2=$1,eqip_item_frame_id2=$2"
		if change.slot == 1 {
			columns = "eqip_item_id=$1,eqip_item_frame_id=$2"
		}
		if _, err := tx.Exec(ctx,
			"UPDATE user_units SET "+columns+" WHERE user_id=$3 AND user_unit_id=$4;",
			change.item, frame, identity.UserID, change.unit); err != nil {
			return err
		}
	}
	return nil
}
