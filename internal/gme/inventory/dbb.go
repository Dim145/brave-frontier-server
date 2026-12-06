package inventory

// Port of gme/common/Dbb.hpp: Dual Brave Burst, two of the player's units bonded to share a
// skill.
//
//	fTV3A0By  DbbMst              the 141 pairs of the catalog
//	keTrog0p  DbbBondRecipeMst    the price of ranks 2..6, per (element pair, rank)
//	sxorQ3Mb  UserUnitDbbInfo     the player's bonds, ONE ROW PER SIDE
//	tR4katob  UserUnitDbbLevelInfo  each one's rank, per DBB id
//
// All four are REPLACED lists, and an empty array never reaches readParam: "no more bond" is
// not said by omission. FillDbb therefore names the units an unbonding has just freed, with
// an empty partner.

import (
	"context"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// dbbBond is detail::DbbBond, a stored bond, joined to the DbbMst row of its two species.
type dbbBond struct {
	mainUserUnitID int32
	subUserUnitID  int32
	dbbID          string
	mainUnitID     string // species, for UserUnitDbbLevelInfo
	bondLevel      int32
}

// dbbBonds is detail::dbbBonds(database, identity), the player's bonds, in user_unit_id
// order.
func dbbBonds(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]dbbBond, error) {
	rows, err := database.Exec(ctx,
		"SELECT d.user_unit_id, d.bonded_user_unit_id, d.dbb_id, d.bond_level,"+
			"       u.unit_id AS main_unit_id"+
			" FROM user_unit_dbb d"+
			" JOIN user_units u ON u.user_unit_id = d.user_unit_id"+
			" WHERE d.user_id = $1 ORDER BY d.user_unit_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	var bonds []dbbBond
	for _, row := range rows.Rows() {
		bonds = append(bonds, dbbBond{
			mainUserUnitID: row.Int32("user_unit_id"),
			subUserUnitID:  row.Int32("bonded_user_unit_id"),
			dbbID:          row.String("dbb_id"),
			mainUnitID:     row.String("main_unit_id"),
			bondLevel:      row.Int32("bond_level"),
		})
	}
	return bonds, nil
}

// DbbIDForPair is dbbIdForPair(speciesA, speciesB), the DbbMst id that bonds these two
// species (in either direction), "" if they cannot be bonded.
func DbbIDForPair(speciesA, speciesB string) string {
	for _, row := range theCache().DbbMst() {
		one := itoa(int32(row.UnitID1))
		two := itoa(int32(row.UnitID2))
		if (one == speciesA && two == speciesB) || (one == speciesB && two == speciesA) {
			return itoa(int32(row.ID))
		}
	}
	return ""
}

// KDbbMaxBondLevel is kDbbMaxBondLevel, the highest rank DbbBondRecipeMst prices.
const KDbbMaxBondLevel int32 = 6

// DbbGolemElement is dbbGolemElement(speciesId, tier = nullptr), the element (1 to 6) of an
// elemental Golem, 0 if the species is not one. The eighteen golems are numbered
// 87<element>026<tier>; tier receives the tier (1 Golem, 2 Greater, 3 Grand) if it is not
// nil.
func DbbGolemElement(speciesID string, tier *int32) int32 {
	head := speciesID
	if i := strings.IndexByte(speciesID, '_'); i >= 0 {
		head = speciesID[:i]
	}
	id, err := util.Stol(head) // std::stoll
	if err != nil {
		return 0
	}
	if id < 87102601 || id > 87602603 {
		return 0
	}
	element := int32((id / 100000) % 10)
	band := int32((id / 100) % 1000)
	step := int32(id % 100)
	if element < 1 || element > 6 || band != 26 || step < 1 || step > 3 {
		return 0
	}
	if tier != nil {
		*tier = step
	}
	return element
}

// DbbEligible is dbbEligible(speciesId, rarity, sbbLevel, level, maxLevel), true if a golem
// of the right element would open the unit's DBB slot: the client's test
// (UserUnitInfo::isDbbEligible: a partner in the catalog, rarity 8, SBB 10) plus the maximum
// level (the filter of the fusion screen).
func DbbEligible(speciesID string, rarity, sbbLevel, level, maxLevel int32) bool {
	if rarity < 8 || sbbLevel < 10 {
		return false
	}
	if maxLevel > 0 && level < maxLevel {
		return false
	}
	for _, row := range theCache().DbbMst() {
		if itoa(int32(row.UnitID1)) == speciesID || itoa(int32(row.UnitID2)) == speciesID {
			return true
		}
	}
	return false
}

// DbbElementOf is dbbElementOf(speciesId, stored), the element (1 to 6) of a unit taken from
// its SPECIES (the unit archive), with the user_units.element column (often empty) as
// fallback; 0 if neither says.
func DbbElementOf(speciesID, stored string) int32 {
	// try { lookup(std::stoul(speciesId)) } catch (const std::exception&) {}
	if id, err := util.Stoul(speciesID); err == nil {
		if record, ok := archive.UnitArchiverInstance().Lookup(uint32(id)); ok &&
			uint32(record.Element) >= 1 && uint32(record.Element) <= 6 {
			return int32(uint32(record.Element))
		}
	}

	switch stored {
	case "fire":
		return 1
	case "water":
		return 2
	case "earth":
		return 3
	case "thunder":
		return 4
	case "light":
		return 5
	case "dark":
		return 6
	}
	return 0
}

// DbbElementPair is dbbElementPair(a, b), the element pair key of DbbBondRecipeMst
// (iNy0ZU5M): two digits, the smaller first; 0 outside 1..6.
func DbbElementPair(a, b int32) int32 {
	if a < 1 || a > 6 || b < 1 || b > 6 {
		return 0
	}
	return min(a, b)*10 + max(a, b)
}

// FillDbb, fillDbb(database, identity, resp, released = {}), fills the Dual Brave Burst
// blocks of a response (dbb_info, dbb_level_info), passed by pointer (the C++ template takes
// any response that declares them; a std::optional member is assigned by the caller).
//
//   - each bond gives a row ON EACH SIDE ("this unit's partner") and a rank row;
//   - each unit whose slot is open has its row, bonded or not (empty partner: "fused, not
//     bonded");
//   - a unit that an unbonding has just freed (released) is named with an empty partner if
//     it does not already have its row.
func FillDbb(ctx context.Context, database db.Database, identity gme.UserIdentity,
	dbbInfo *[]packets.UserUnitDbbInfo, dbbLevelInfo *[]packets.UserUnitDbbLevelInfo, released []int32) error {
	bonds, err := dbbBonds(ctx, database, identity)
	if err != nil {
		return err
	}

	var emitted util.SortedSet[int32]
	info := []packets.UserUnitDbbInfo{}
	levels := []packets.UserUnitDbbLevelInfo{}
	for _, bond := range bonds {
		for _, pair := range [2][2]int32{
			{bond.mainUserUnitID, bond.subUserUnitID},
			{bond.subUserUnitID, bond.mainUserUnitID},
		} {
			info = append(info, packets.UserUnitDbbInfo{
				UserUnitID:       packets.I32Str(pair[0]),
				BondedUserUnitID: itoa(pair[1]),
			})
			emitted.Insert(pair[0])
		}
		levels = append(levels, packets.UserUnitDbbLevelInfo{
			UserID:     identity.UserID,
			DbbID:      bond.dbbID,
			MainUnitID: bond.mainUnitID,
			BondLevel:  packets.I32Str(bond.bondLevel),
		})
	}

	open, err := database.Exec(ctx,
		"SELECT user_unit_id FROM user_units"+
			" WHERE user_id = $1 AND dbb_unlocked = 1;",
		identity.UserID)
	if err != nil {
		return err
	}
	for _, row := range open.Rows() {
		unitID := row.Int32("user_unit_id")
		if emitted.Insert(unitID) {
			info = append(info, packets.UserUnitDbbInfo{UserUnitID: packets.I32Str(unitID)})
		}
	}

	for _, unitID := range released {
		if !emitted.Insert(unitID) {
			continue
		}
		info = append(info, packets.UserUnitDbbInfo{UserUnitID: packets.I32Str(unitID)})
	}

	*dbbInfo = info
	*dbbLevelInfo = levels
	return nil
}

// FillDbbOptional is FillDbb for a response whose two blocks are std::optional
// (DbbBondResp, UnitBondBoostResp, UnitMixResp): the C++ assignment engages them even when
// empty.
func FillDbbOptional(ctx context.Context, database db.Database, identity gme.UserIdentity,
	dbbInfo **[]packets.UserUnitDbbInfo, dbbLevelInfo **[]packets.UserUnitDbbLevelInfo, released []int32) error {
	var info []packets.UserUnitDbbInfo
	var levels []packets.UserUnitDbbLevelInfo
	if err := FillDbb(ctx, database, identity, &info, &levels, released); err != nil {
		return err
	}
	*dbbInfo = &info
	*dbbLevelInfo = &levels
	return nil
}
