package inventory

// Port of gme/common/OmniPlus.hpp/.cpp: what each Omni+ level gives a unit
// (unit_evo_omni_mst, per (cost, omni level)):
//
//	js95kdsL  stat_award  "HP:ATK:DEF:REC", the raised imp caps, read as the
//	          TOTAL at this level (not a step to add to the previous one);
//	ddD4lsc1  unk1        the enhancement SP gained on REACHING this level (a step),
//	          which UnitOmniEvo adds to fe_sp and fe_max_sp.
//
// user_units.omni_level is 0 for a unit never boosted.

import "bfserver/internal/packets"

// KOmniPlusMaxLevel is kOmniPlusMaxLevel, the highest Omni+ level (+3).
const KOmniPlusMaxLevel int32 = 3

// omniRow returns the (cost, level) row of unit_evo_omni_mst, nil at level 0 or without a
// row.
func omniRow(cost, omniLevel int32) *packets.UnitEvoOmniMst {
	if omniLevel <= 0 {
		return nil
	}
	rows := theCache().UnitEvoOmniMst()
	for i := range rows {
		if int32(rows[i].Cost) == cost && int32(rows[i].OmniLevel) == omniLevel {
			return &rows[i]
		}
	}
	return nil
}

// OmniImpBonus is omniImpBonus(cost, omniLevel), the extra imp cap (HP, ATK, DEF, REC) that
// an Omni+ level gives a unit of this cost; all zero at level 0 or for a cost missing from
// the table.
func OmniImpBonus(cost, omniLevel int32) [4]int32 {
	var bonus [4]int32
	if row := omniRow(cost, omniLevel); row != nil {
		for i, value := range row.StatAward {
			if i >= len(bonus) {
				break
			}
			bonus[i] = value
		}
	}
	return bonus
}

// OmniSpStep is omniSpStep(cost, omniLevel), the enhancement SP gained on reaching this
// level; 0 without a row.
func OmniSpStep(cost, omniLevel int32) int32 {
	if row := omniRow(cost, omniLevel); row != nil {
		return int32(row.Unk1)
	}
	return 0
}
