package gme

// Unit calculations shared by fusion (handlers/unit/unit_mix.go) and the web admin
// (internal/admincore, batch W5, docs/web/units.md). Moved from unit_mix.go unchanged
// (unitMix_expForLevel, unitMix_levelFromExp, unitMix_statAtLevel, unitMix_skillMaxLevel):
// UnitMix still calls them, identically (tests and bfdiff l2-units).

import (
	"strings"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KMaxBurstLevel is the cap of a BB / SBB when there is no SkillLevelMst row, and the SBB
// required of Omni units.
const KMaxBurstLevel int32 = 10

// UnitExpForLevel is unitMix_expForLevel(pat, patternId, level), the cumulative EXP to
// REACH level from level 1.
func UnitExpForLevel(pat []packets.UnitExpPatternMst, patternID, level int32) int32 {
	acc := int32(0)
	for _, e := range pat {
		if int32(e.ID) != patternID {
			continue
		}
		if int32(e.Lv) <= 1 {
			continue
		}
		if int32(e.Lv) > level {
			break
		}
		acc += int32(e.NeedExp)
	}
	return acc
}

// UnitStatAtLevel is unitMix_statAtLevel(minV, maxV, level, maxLv), the linear curve of
// base stats (identical to BalanceSync and scaleUnitBaseStats).
func UnitStatAtLevel(minV, maxV, level, maxLv int32) int32 {
	if maxLv <= 1 || level <= 1 {
		return minV
	}
	if level >= maxLv {
		return maxV
	}
	return minV + int32(float64(maxV-minV)*float64(level-1)/float64(maxLv-1))
}

// UnitLevelFromExp is unitMix_levelFromExp(pat, patternId, maxLevel, totalExp), the highest
// level reached with totalExp under the cap.
func UnitLevelFromExp(pat []packets.UnitExpPatternMst, patternID, maxLevel, totalExp int32) int32 {
	acc, level := int32(0), int32(1)
	for _, e := range pat {
		if int32(e.ID) != patternID {
			continue
		}
		if int32(e.Lv) <= 1 {
			continue
		}
		if int32(e.Lv) > maxLevel {
			break
		}
		if acc+int32(e.NeedExp) <= totalExp {
			acc += int32(e.NeedExp)
			level = int32(e.Lv)
		} else {
			break
		}
	}
	return level
}

// UnitSkillMaxLevel is unitMix_skillMaxLevel(skillId), the last tier of SkillLevelMst
// ("1:<cost>:<params>|2:…|…|10:…"); 10 by default.
func UnitSkillMaxLevel(skillID string) int32 {
	id, _, _ := util.FromCharsInt32(skillID) // std::from_chars: id stays 0 on failure
	if id <= 0 {
		return KMaxBurstLevel
	}
	for _, row := range theCache().SkillLevelMst() {
		if int32(row.SkillID) != id {
			continue
		}
		info := row.LevelInfo
		top := int32(0)
		for pos := 0; pos < len(info); {
			lv, _, _ := util.FromCharsInt32(info[pos:])
			top = max(top, lv)
			bar := strings.IndexByte(info[pos:], '|')
			if bar < 0 {
				break
			}
			pos += bar + 1
		}
		if top > 0 {
			return top
		}
		return KMaxBurstLevel
	}
	return KMaxBurstLevel
}

// IsExtraPassiveSkill reports whether id is a row of ExtraPassiveSkillMst (the skill of an
// Elgif). False when the table is not loaded.
func IsExtraPassiveSkill(id int32) bool { return id > 0 && knownSkills().Contains(id) }
