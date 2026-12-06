package unit

// Port of gme/handlers/UnitMix.cpp: UnitMix (Mw08CIg2), fusion: material units feed a base
// unit, which gains EXP.
//
//	"mCE3rUu5": [{"Rs7bCE3t":"<zel>"}]  the CLIENT's price, logged, never charged
//	"Km35HAXv": base (mnZ5K4Ii 1) and materials (mnZ5K4Ii 2)
//
// Response: 1ZbHB6Im (the result screen), 4ceMWH6k (full roster), fEi17cnx, and the COMPLETE
// helper lists (never a single row under xZH6EIQ7).
//
// Special materials: burst frogs (burst_level_boost), imps (+stat capped per unit, in
// ext_*), Sphere Frog (second sphere slot), Elgif / Void Tablet (Elgif skill), elemental
// golems (DBB slot), mystery frogs (unit type), enhancement SP of Omni units. The rolls
// (success, BB, SP, type, type growth) go through the process engine, in the C++ order.
//
// ISO C++: the C++ float computations stay in float32 (explicit conversions, no FMA
// fusion), rounded like lround / llroundf.

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("UnitMix", UnitMix) }

const (
	// kSphereFrogUnitId is the Sphere Frog (20302), which opens the second slot.
	kSphereFrogUnitID int32 = 20302

	kOmniFrogUnitID    int32 = 750003
	kBurstQueenUnitID  int32 = 750004
	kOmniEmperorUnitID int32 = 750005
	kOmniEmperorSp     int32 = 5   // SP and limit, each
	kOmniEmperorMinLvl int32 = 3   // Omni+3
	kOmniEmperorLimCap int32 = 130 // checkElemUnit's 0x82

	// The BB chances of ordinary materials (our own values).
	kBurstChanceSameElement  uint32 = 20
	kBurstChanceOtherElement uint32 = 10
	// kMaxBurstLevel is the cap of a BB / SBB, and the SBB required of Omni units.
	kMaxBurstLevel int32 = 10
)

// unitMixIsSpChance is unitMix_isSpChance(base, mat), the "SPUP!?" units: an ordinary unit
// with a BB, of another category.
func unitMixIsSpChance(base, mat *packets.UnitMst) bool {
	return int32(mat.Kind) == 0 && int32(mat.SkillID) != 0 && int32(mat.Category) != int32(base.Category)
}

// unitMixIsDoubleSphereTrigger is unitMix_isDoubleSphereTrigger(unitId).
func unitMixIsDoubleSphereTrigger(unitID int32) bool {
	for _, ext := range theCache().UnitExtMst() {
		if int32(ext.UnitID) == unitID {
			return int32(ext.DoubleSphereTrigger) != 0
		}
	}
	return false
}

// unitMixMaterialSp is unitMix_materialSp(base, mat, baseHasSecondSlot), the guaranteed
// enhancement SP of a material (the client's table, getUserUnitListEfPoint).
func unitMixMaterialSp(base, mat *packets.UnitMst, baseHasSecondSlot bool) int32 {
	sp := int32(0)
	adjust := int32(mat.BurstLevelBoost)
	if adjust >= 1 {
		switch {
		case adjust <= 4:
			if adjust == 2 {
				sp += 2
			} else {
				sp++
			}
		case adjust == 20 && int32(mat.ID) == kBurstQueenUnitID:
			sp += 20
		default:
			sp += 5
		}
	}
	if baseHasSecondSlot && unitMixIsDoubleSphereTrigger(int32(mat.ID)) {
		sp += 10
	}
	if int32(base.Category) == int32(mat.Category) {
		sp += 5
	}
	if int32(mat.ID) == kOmniFrogUnitID {
		sp += 30
	}
	return sp
}

// unitMixSkillMaxLevel is unitMix_skillMaxLevel(skillId), the last step of SkillLevelMst
// ("1:<cost>:<params>|2:…|…|10:…"); 10 by default. Moved into gme.UnitSkillMaxLevel
// (batch W5), shared with the admin.
func unitMixSkillMaxLevel(skillID string) int32 { return gme.UnitSkillMaxLevel(skillID) }

// impBonus is ImpBonus.
type impBonus struct{ hp, atk, def, rec int32 }

// unitMixImpBonus is unitMix_impBonus(unitId), what an imp adds; false for anything else.
func unitMixImpBonus(unitID int32) (impBonus, bool) {
	switch unitID {
	case 40432: // Vigor Imp Molin      +50 HP
		return impBonus{50, 0, 0, 0}, true
	case 10452: // Power Imp Pakpak     +20 ATK
		return impBonus{0, 20, 0, 0}, true
	case 20442: // Guard Imp Ganju      +20 DEF
		return impBonus{0, 0, 20, 0}, true
	case 30432: // Healing Imp Fwahl    +20 REC
		return impBonus{0, 0, 0, 20}, true
	case 50612: // Almighty Imp Arton all four
		return impBonus{150, 60, 60, 60}, true
	}
	return impBonus{}, false
}

// unitMixImpCaps is unitMix_impCaps(paramMax), HP:ATK:DEF:REC; a short list: no imps.
func unitMixImpCaps(paramMax []int32) impBonus {
	var caps [4]int32
	for i := 0; i < 4 && i < len(paramMax); i++ {
		caps[i] = paramMax[i]
	}
	return impBonus{caps[0], caps[1], caps[2], caps[3]}
}

// unitMixExpForLevel is unitMix_expForLevel(pat, patternId, level), the cumulative EXP to
// REACH level from level 1 (gme.UnitExpForLevel, batch W5).
func unitMixExpForLevel(pat []packets.UnitExpPatternMst, patternID, level int32) int32 {
	return gme.UnitExpForLevel(pat, patternID, level)
}

// unitMixStatAtLevel is unitMix_statAtLevel(minV, maxV, level, maxLv), the linear curve of
// base stats (gme.UnitStatAtLevel, batch W5).
func unitMixStatAtLevel(minV, maxV, level, maxLv int32) int32 {
	return gme.UnitStatAtLevel(minV, maxV, level, maxLv)
}

// unitMixLevelFromExp is unitMix_levelFromExp(pat, patternId, maxLevel, totalExp), the
// highest level reached with totalExp under the cap (gme.UnitLevelFromExp, batch W5).
func unitMixLevelFromExp(pat []packets.UnitExpPatternMst, patternID, maxLevel, totalExp int32) int32 {
	return gme.UnitLevelFromExp(pat, patternID, maxLevel, totalExp)
}

// unitMixMixGold is unitMix_mixGold(baseLv, matLevels, baseMst), the fusion price
// (GameUtils::getMixGold): sum of (base level + material level) * 100 as float, * 0.25 if
// the base is at max level, rounded to the nearest integer.
func unitMixMixGold(baseLv int32, matLevels []int32, baseMst *packets.UnitMst) int32 {
	gold := float32(0)
	for _, matLv := range matLevels {
		gold = float32(gold + float32((baseLv+matLv)*100))
	}
	if baseMst != nil && baseLv >= int32(baseMst.MaxLv) {
		gold = float32(gold * 0.25)
	}
	return int32(math.Round(float64(gold))) // std::lround
}

// kRarityBonus is the extra EXP per material rarity.
var kRarityBonus = [...]int32{0, 100, 200, 500, 1000, 1500, 3000, 5000, 10000}

// UnitMix is HANDLEF(UnitMix).
func UnitMix(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("UnitMix: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.UnitMixReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("UnitMix: bad request JSON: " + err.Error())
		return handlers.Error("Deserialization error"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	// The base and the materials.
	baseID := int32(0)
	var matIDs []int32
	for _, u := range req.Units {
		if u.Role == "1" {
			baseID = int32(u.UserUnitID)
		} else if u.UserUnitID != 0 {
			matIDs = append(matIDs, int32(u.UserUnitID))
		}
	}

	if baseID == 0 {
		logWarn("UnitMix: no base unit in request")
		return handlers.Error("UnitMix: no base unit"), nil
	}

	slices.Sort(matIDs)
	if len(matIDs) == 0 || hasAdjacentDuplicate(matIDs) {
		return handlers.Error("Invalid fusion materials"), nil
	}
	if _, found := slices.BinarySearch(matIDs, baseID); found {
		return handlers.Error("Invalid fusion materials"), nil
	}

	// Compared with the server's price, never charged.
	clientZel := int32(0)
	if len(req.ZelCostList) > 0 {
		clientZel = int32(req.ZelCostList[0].Cost)
	}

	matList := ""
	for i, id := range matIDs {
		if i > 0 {
			matList += ","
		}
		matList += itoa(id)
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		return unitMixApply(ctx, tx, identity, kUserID, baseID, matIDs, matList, clientZel)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return *early, nil
}

// hasAdjacentDuplicate is std::adjacent_find(…) != end, on a sorted slice.
func hasAdjacentDuplicate(sorted []int32) bool {
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			return true
		}
	}
	return false
}

// unitMixApply is the body of UnitMix's try, inside the transaction: reads, computations,
// rolls, writes and response. Always returns a result (success or rejection).
func unitMixApply(ctx context.Context, tx *db.Tx, identity gme.UserIdentity, kUserID string,
	baseID int32, matIDs []int32, matList string, clientZel int32) (*handlers.HandleResult, error) {
	// 1. The base's full stats.
	baseRows, err := tx.Exec(ctx,
		"SELECT user_unit_id, unit_id, unit_lvl, total_exp, bb_id, bb_lvl, sbb_id, sbb_lvl,"+
			" base_hp, base_atk, base_def, base_rec,"+
			" add_hp, add_atk, add_def, add_rec,"+
			" ext_hp, ext_atk, ext_def, ext_rec,"+
			" limit_over_hp, limit_over_atk, limit_over_def, limit_over_rec,"+
			" skill_id, skill_lv, extra_skill_id, extra_skill_lv,"+
			" element, unit_type_id,"+
			" eqip_item_id, eqip_item_frame_id, eqip_item_id2, eqip_item_frame_id2,"+
			" sphere_ext, dbb_unlocked, fe_sp, fe_used_sp, fe_max_sp, omni_level,"+
			" extra_passive_skill_id2"+
			" FROM user_units WHERE user_id=$1 AND user_unit_id=$2 LIMIT 1;",
		kUserID, baseID)
	if err != nil {
		return nil, err
	}
	if baseRows.Empty() {
		logWarn("UnitMix: base unit " + itoa(baseID) + " not found")
		return result(handlers.Error("UnitMix: base unit not found"))
	}
	br := baseRows.At(0)

	rawBaseUnitID := br.String("unit_id")
	baseMstID := stripSuffix(rawBaseUnitID)
	baseMstIDInt, err := util.Stoi(baseMstID)
	if err != nil {
		return nil, err
	}
	baseTotalExp := br.Int32("total_exp")

	baseMstData := findUnitMst(baseMstIDInt)
	baseElement, baseRare, expPatternID, maxLevel := int32(0), int32(0), int32(10), int32(100)
	if baseMstData != nil {
		baseElement = int32(baseMstData.Element)
		baseRare = int32(baseMstData.Rarity)
		expPatternID = int32(baseMstData.ExpPatternID)
		maxLevel = int32(baseMstData.MaxLv)
	}

	// 2. The materials: the EXP, and the special effects that are not EXP.
	gainedExpF := float32(0)
	var burstLevelGain, sureBurstMats, luckyBurstMats int32
	var golemMats, matchingGolems, mismatchedGolemElement int32
	var sphereFrogs int32
	elgifSkill := int32(0) // the skill a material Elgif passes on
	var voidTablets int32  // Void Tablets remove the Elgif skill
	var materialSp int32   // enhancement SP, if the base is entitled to it
	var omniEmperors int32
	var spChanceStars []int32 // rarity of each "SPUP!?" unit
	mysteryKind := int32(0)
	newUnitType := br.Int32("unit_type_id")
	// Counted for the great / super success roll.
	var matCount, sameElementMats int32
	var impGain impBonus
	var matLevels []int32 // unit_lvl of each material, for the price
	if len(matIDs) > 0 {
		matRows, err := tx.Exec(ctx,
			"SELECT unit_id, unit_lvl, total_exp, add_extra_passive_skill_id FROM user_units"+
				" WHERE user_id=$1 AND user_unit_id IN ("+matList+");",
			kUserID)
		if err != nil {
			return nil, err
		}

		if matRows.Len() != len(matIDs) {
			return result(handlers.Error("Fusion material not owned"))
		}
		// Intended deviation (E13): a Void Tablet with nothing to take returns to the Presents
		// box (below) and so counts for nothing: no EXP, no SP, no BB, no price, no success
		// chances. The C++ counted it as an ordinary material and then returned it: a single
		// tablet gave EXP and SP endlessly, even with the game client. Only the tablet that
		// takes the base's Elgif skill (it becomes the returned Elgif) counts, as in the C++.
		tabletsTaken := int32(0)
		if br.Int32("extra_passive_skill_id2") > 0 {
			tabletsTaken = 1
		}
		for _, row := range matRows.Rows() {
			matMstID := stripSuffix(row.String("unit_id"))
			matMstIDInt, err := util.Stoi(matMstID)
			if err != nil {
				return nil, err
			}
			// VOID TABLET: the reverse of an Elgif, it removes the Elgif skill from the base
			// (#78).
			if matMstIDInt == gme.KVoidTabletUnitID {
				voidTablets++
				if voidTablets > tabletsTaken {
					continue // returned (E13)
				}
			}
			matTotalExp := row.Int32("total_exp")
			matLevels = append(matLevels, row.Int32("unit_lvl"))

			matData := findUnitMst(matMstIDInt)
			matAdjust, matCost, matRare, matElem := int32(0), int32(1), int32(1), int32(0)
			if matData != nil {
				matAdjust = int32(matData.AdjustExp)
				matCost = int32(matData.Cost)
				matRare = int32(matData.Rarity)
				matElem = int32(matData.Element)
			}

			matExp := float32(float32(matTotalExp) / 2.5)
			matExp = float32(matExp + float32(matCost*2))
			matExp = float32(matExp + float32(matAdjust))
			if matRare >= 1 && matRare <= 8 {
				matExp = float32(matExp + float32(kRarityBonus[matRare]))
			}
			matCount++
			if baseElement != 0 && matElem == baseElement {
				matExp = float32(matExp * 1.5)
				sameElementMats++
			}

			if matData != nil && int32(matData.Kind) >= 10010 && int32(matData.Kind) <= 10016 {
				// The client limits type change to a single material.
				if len(matIDs) != 1 || baseMstData == nil || int32(baseMstData.MaxLv) <= 1 {
					return result(handlers.Error("Use one Mystery Frog on a levelable unit"))
				}
				mysteryKind = int32(matData.Kind)
			}
			gainedExpF = float32(gainedExpF + matExp)

			// A frog or an imp also gives its EXP; the rest is extra.
			switch {
			case matData != nil && int32(matData.BurstLevelBoost) > 0:
				burstLevelGain += int32(matData.BurstLevelBoost)
			// The BB rules of ordinary materials (#119).
			case matMstIDInt == kOmniFrogUnitID ||
				(matData != nil && baseMstData != nil && int32(matData.Category) == int32(baseMstData.Category)):
				burstLevelGain++
				sureBurstMats++
			case matData != nil && int32(matData.SkillID) > 0 && util.RandomUInt(1, 100) <= burstChance(baseElement, matElem):
				burstLevelGain++
				luckyBurstMats++
			}
			if matMstIDInt == kSphereFrogUnitID {
				sphereFrogs++
			}
			// ELGIF (#38): its skill replaces the base's; with two, the last one.
			// Intended deviation (E40): only an Elgif passes it on; another unit written before the
			// fix with a test skill (Marksman Lario, 2) passes nothing on.
			if carried := row.Int32("add_extra_passive_skill_id"); carried > 0 && gme.CarriesElgifSkill(uint32(matMstIDInt)) {
				elgifSkill = carried
			}
			if matMstIDInt == kOmniEmperorUnitID {
				omniEmperors++
			} else if matData != nil && baseMstData != nil {
				materialSp += unitMixMaterialSp(baseMstData, matData,
					br.Int32("eqip_item_frame_id2") != gme.KNoSecondSphereSlot)
				if unitMixIsSpChance(baseMstData, matData) {
					spChanceStars = append(spChanceStars, int32(matData.Rarity))
				}
			}
			// ELEMENTAL GOLEM -> the DBB slot, of the same element only.
			if golem := ginventory.DbbGolemElement(matMstID, nil); golem != 0 {
				golemMats++
				if golem == baseElement {
					matchingGolems++
				} else {
					mismatchedGolemElement = golem
				}
			}
			if imp, ok := unitMixImpBonus(matMstIDInt); ok {
				impGain.hp += imp.hp
				impGain.atk += imp.atk
				impGain.def += imp.def
				impGain.rec += imp.rec
			}
		}
	}

	// THE PRICE IS THE SERVER'S (unitMixMixGold): a wallet that falls short is rejected
	// before any write, gently (back to the home screen).
	baseUnitLv := br.Int32("unit_lvl")
	zelCost := unitMixMixGold(baseUnitLv, matLevels, baseMstData)
	if clientZel != zelCost {
		logWarn("UnitMix: client priced " + itoa(clientZel) + " zel, getMixGold gives " +
			itoa(zelCost) + " (base lv " + itoa(baseUnitLv) + ", " + itoa(len(matLevels)) +
			" material(s)); charging " + itoa(zelCost))
	}
	{
		wallet, err := tx.Exec(ctx, "SELECT zel FROM user_info WHERE id=$1;", kUserID)
		if err != nil {
			return nil, err
		}
		zelHeld := int64(0)
		if !wallet.Empty() {
			zelHeld = wallet.At(0).Int64("zel")
		}
		if zelHeld < int64(zelCost) {
			logWarn("UnitMix: user " + kUserID + " holds " + itoa(zelHeld) +
				" zel, the fusion costs " + itoa(zelCost) + "; refused")
			_ = tx.Rollback()
			return result(handlers.RefuseToHome("You do not have enough Zel for this fusion.",
				"UnitMix: not enough zel"))
		}
	}

	if mysteryKind != 0 {
		if mysteryKind == 10010 {
			// Ordinary types equal, Rex rarer.
			weights := []float64{1, 1, 1, 1, 1, 0.25}
			if newUnitType >= 1 && newUnitType <= 6 {
				weights[newUnitType-1] = 0
			}
			dist := util.NewDiscreteDistribution(weights)
			newUnitType = 1 + util.WithRandomEngine(func(g *util.MT19937) int32 { return int32(dist.Sample(g)) })
		} else {
			newUnitType = mysteryKind - 10010
		}
		gainedExpF = 0
	}

	// GREAT / SUPER SUCCESS (UnitOpeResult::getSuccessType: 2 super, 1 great, 0 normal).
	// The multipliers are in DefineMst; the chances are our own (10 % / 2 %, doubled when
	// every material has the base's element).
	successType := int32(0)
	{
		allSameElement := matCount > 0 && sameElementMats == matCount
		greatChance, superChance := uint32(10), uint32(2)
		if allSameElement {
			greatChance, superChance = 20, 4
		}
		roll := util.RandomUInt(1, 100)
		if roll <= superChance {
			successType = 2
		} else if roll <= superChance+greatChance {
			successType = 1
		}
	}

	defines := theCache().InitializeResp().Defines
	successRate := float32(1.0)
	switch successType {
	case 2:
		successRate = float32(defines.UnitMixSuperExpRate)
	case 1:
		successRate = float32(defines.UnitMixGreatExpRate)
	}
	if successType != 0 {
		gainedExpF = float32(gainedExpF * successRate)
		tier := "GREAT"
		if successType == 2 {
			tier = "SUPER"
		}
		logInfo("UnitMix: " + tier + " SUCCESS — exp x" + strconv.FormatFloat(float64(successRate), 'g', 6, 32))
	}

	if mysteryKind != 0 {
		successType = 0
	}
	gainedExp := int32(int64(math.Round(float64(gainedExpF)))) // (int)llroundf

	// The new level and the EXP.
	expPat := theCache().InitializeResp().ExpPattern
	maxTotalExp := unitMixExpForLevel(expPat, expPatternID, maxLevel)
	newTotalExp := baseTotalExp + gainedExp
	if mysteryKind != 0 {
		newTotalExp = 0
	}
	if maxTotalExp > 0 && newTotalExp > maxTotalExp {
		newTotalExp = maxTotalExp
	}

	newLevel := unitMixLevelFromExp(expPat, expPatternID, maxLevel, newTotalExp)
	levelExpFlr := unitMixExpForLevel(expPat, expPatternID, newLevel)
	newExp := newTotalExp - levelExpFlr

	// The BEFORE of the result screen, derived like the after.
	oldLevel := unitMixLevelFromExp(expPat, expPatternID, maxLevel, baseTotalExp)
	oldExp := baseTotalExp - unitMixExpForLevel(expPat, expPatternID, oldLevel)

	logInfo("UnitMix: unit=" + itoa(baseID) + " mst=" + baseMstID +
		" totalExp " + itoa(baseTotalExp) + "+" + itoa(gainedExp) + "=" + itoa(newTotalExp) +
		" lv->" + itoa(newLevel) + "/" + itoa(maxLevel))

	// Imps raise the stat up to a cap specific to the RECEIVER (param_max, raised by
	// Omni+). IMPS LIVE IN ext_*, NOT add_*.
	var impCaps impBonus
	if baseMstData != nil {
		impCaps = unitMixImpCaps(baseMstData.ParamMax)
		omni := ginventory.OmniImpBonus(int32(baseMstData.Cost), br.Int32("omni_level"))
		impCaps.hp += omni[0]
		impCaps.atk += omni[1]
		impCaps.def += omni[2]
		impCaps.rec += omni[3]
	}
	oldImpHp := br.Int32("ext_hp")
	oldImpAtk := br.Int32("ext_atk")
	oldImpDef := br.Int32("ext_def")
	oldImpRec := br.Int32("ext_rec")
	clampAdd := func(have, gain, capV int32) int32 {
		if capV <= 0 {
			return have
		}
		return min(have+gain, capV)
	}
	newImpHp := clampAdd(oldImpHp, impGain.hp, impCaps.hp)
	newImpAtk := clampAdd(oldImpAtk, impGain.atk, impCaps.atk)
	newImpDef := clampAdd(oldImpDef, impGain.def, impCaps.def)
	newImpRec := clampAdd(oldImpRec, impGain.rec, impCaps.rec)

	// BB and SBB share the frog. TESTED ON THE SKILL ID, NOT THE LEVEL: a unit without a
	// Brave Burst gains no level.
	hasBb := !br.IsNull("bb_id") && br.String("bb_id") != "" && br.String("bb_id") != "0"
	hasSbb := !br.IsNull("sbb_id") && br.String("sbb_id") != "" && br.String("sbb_id") != "0"
	oldBbLvl := br.Int32("bb_lvl")
	oldSbbLvl := br.Int32("sbb_lvl")
	bbMax, sbbMax := int32(0), int32(0)
	if hasBb {
		bbMax = unitMixSkillMaxLevel(br.String("bb_id"))
	}
	if hasSbb {
		sbbMax = unitMixSkillMaxLevel(br.String("sbb_id"))
	}
	// A single budget of levels, spent in order: BB, then SBB.
	remainingBurstLevels := burstLevelGain
	newBbLvl := oldBbLvl
	if hasBb {
		newBbLvl = min(max(oldBbLvl, 1), bbMax) // std::clamp
		gain := min(remainingBurstLevels, bbMax-newBbLvl)
		newBbLvl += gain
		remainingBurstLevels -= gain
	}
	newSbbLvl := oldSbbLvl
	if hasBb && hasSbb && newBbLvl == bbMax {
		newSbbLvl = min(max(oldSbbLvl, 1)+remainingBurstLevels, sbbMax)
	}

	// THE DBB SLOT: a golem of the unit's OWN element opens it for good (the client cannot
	// force it; gme::dbbEligible repeats its check).
	oldDbbUnlocked := br.Int32("dbb_unlocked")
	newDbbUnlocked := oldDbbUnlocked
	switch {
	case matchingGolems > 0:
		switch {
		case oldDbbUnlocked != 0:
			logInfo("UnitMix: unit " + itoa(baseID) + " already has its DBB slot — " +
				itoa(matchingGolems) + " golem(s) spent as exp fodder only")
		case !ginventory.DbbEligible(baseMstID, baseRare, newSbbLvl, newLevel, maxLevel):
			logInfo("UnitMix: unit " + itoa(baseID) + " (" + baseMstID +
				") is not DBB-eligible yet — needs a catalogued partner, " +
				"rarity 8, Super Brave Burst 10 and level " + itoa(maxLevel) +
				" (it is " + itoa(newLevel) + "); golem spent as exp fodder")
		default:
			newDbbUnlocked = 1
			logInfo("UnitMix: unit " + itoa(baseID) + " (" + baseMstID +
				") DBB SLOT UNLOCKED by an element-" + itoa(baseElement) + " golem")
		}
	case golemMats > 0:
		logWarn("UnitMix: unit " + itoa(baseID) + " is element " + itoa(baseElement) +
			" but was fed an element-" + itoa(mismatchedGolemElement) +
			" golem — no DBB slot, spent as exp fodder")
	}

	if burstLevelGain > 0 && !hasBb {
		logInfo("UnitMix: unit " + itoa(baseID) + " has no Brave Burst (bb_id empty) — " +
			"burst material spent as exp only")
	}

	// A single slot, never more: a second frog is EXP.
	oldSphereExt := br.Int32("sphere_ext")
	newSphereExt := oldSphereExt
	if sphereFrogs > 0 {
		newSphereExt = 1
	}

	// The SLOT itself is eqip_item_frame_id2: -1 hides it, 0 shows it empty.
	oldEqpFrame2 := br.Int32("eqip_item_frame_id2")
	newEqpFrame2 := gme.KNoSecondSphereSlot
	if newSphereExt != 0 {
		newEqpFrame2 = max(0, oldEqpFrame2)
	}

	if sphereFrogs > 0 {
		if oldSphereExt != 0 {
			logWarn("UnitMix: unit " + itoa(baseID) + " already has the extra sphere slot — " +
				itoa(sphereFrogs) + " Sphere Frog(s) spent as exp fodder only")
		} else {
			msg := "UnitMix: unit " + itoa(baseID) + " gains the second sphere slot"
			if sphereFrogs > 1 {
				msg += " (only one of the frogs could grant it)"
			}
			logInfo(msg)
		}
	}

	// ENHANCEMENT SP: judged on the unit as the materials screen saw it.
	oldFeSp := br.Int32("fe_sp")
	feUsedSp := br.Int32("fe_used_sp")
	feMaxSp := br.Int32("fe_max_sp")
	feEligible := baseMstData != nil && baseRare >= 8 && oldSbbLvl == kMaxBurstLevel && oldLevel == maxLevel
	// Each Omni Emperor raises the limit and the SP by 5 together.
	newFeMaxSp := feMaxSp
	emperorSp := int32(0)
	if feEligible && br.Int32("omni_level") >= kOmniEmperorMinLvl {
		for i := int32(0); i < omniEmperors && newFeMaxSp < kOmniEmperorLimCap; i++ {
			newFeMaxSp += kOmniEmperorSp
			emperorSp += kOmniEmperorSp
		}
	}
	// One roll per "SPUP!?" unit, after the guaranteed SP.
	luckySp := int32(0)
	if feEligible && len(spChanceStars) > 0 {
		tune := forge.GetTuning()
		for _, stars := range spChanceStars {
			pct := tune.FusionSpChancePct + float64(tune.FusionSpChancePerStarPct*float64(max(0, stars-1)))
			p := min(max(pct, 0.0), 100.0) / 100.0
			if util.WithRandomEngine(func(g *util.MT19937) bool { return util.Bernoulli(g, p) }) {
				luckySp++
			}
		}
	}
	rolledSp := materialSp + luckySp
	newFeSp := oldFeSp + emperorSp
	if feEligible && rolledSp > 0 {
		newFeSp += min(max(newFeMaxSp-feUsedSp-newFeSp, 0), rolledSp)
	}
	if materialSp > 0 || omniEmperors > 0 || (feEligible && len(spChanceStars) > 0) {
		eligibility := ""
		if !feEligible {
			eligibility = "(base not eligible) "
		}
		logInfo("UnitMix: enhancement SP " + eligibility +
			itoa(oldFeSp) + "+" + itoa(materialSp) + "+" + itoa(emperorSp) +
			"+" + itoa(luckySp) + "/" + itoa(len(spChanceStars)) + " lucky -> " + itoa(newFeSp) +
			" (spent " + itoa(feUsedSp) + ", limit " + itoa(feMaxSp) + " -> " + itoa(newFeMaxSp) + ")")
		if emperorSp < omniEmperors*kOmniEmperorSp {
			logWarn("UnitMix: " + itoa(omniEmperors-emperorSp/kOmniEmperorSp) +
				" Omni Emperor(s) spent as exp (needs Omni+3, limit < " +
				itoa(kOmniEmperorLimCap) + "; omni_level " + itoa(br.Int32("omni_level")) + ")")
		}
	}

	if burstLevelGain != 0 || impGain.hp != 0 || impGain.atk != 0 || impGain.def != 0 || impGain.rec != 0 {
		logInfo("UnitMix: special materials — burst +" + itoa(burstLevelGain) +
			" (" + itoa(sureBurstMats) + " sure, " + itoa(luckyBurstMats) + " rolled)" +
			" (bb " + itoa(oldBbLvl) + "->" + itoa(newBbLvl) + "/" + itoa(bbMax) +
			", sbb " + itoa(oldSbbLvl) + "->" + itoa(newSbbLvl) + ")" +
			", imps +" + itoa(impGain.hp) + "/" + itoa(impGain.atk) + "/" +
			itoa(impGain.def) + "/" + itoa(impGain.rec) +
			" capped to " + itoa(newImpHp) + "/" + itoa(newImpAtk) + "/" +
			itoa(newImpDef) + "/" + itoa(newImpRec) +
			" (caps " + itoa(impCaps.hp) + ":" + itoa(impCaps.atk) + ":" +
			itoa(impCaps.def) + ":" + itoa(impCaps.rec) + ")")
	}

	// BASE STATS FOLLOW THE LEVEL AND ARE REWRITTEN HERE, from the MST min/max (not
	// from base_*, already at the previous level). Type growth already rolled is kept;
	// each level gained rolls its own in UnitTypeMst. A mystery frog starts over from
	// zero at level 1.
	scaleStat := func(minV, maxV int32) int32 {
		return unitMixStatAtLevel(minV, maxV, newLevel, maxLevel)
	}
	var typeGrowth [4][]int32
	var typeData *packets.UnitTypeMst
	unitTypes := theCache().UnitTypeMst()
	for i := range unitTypes {
		if int32(unitTypes[i].UnitTypeID) == newUnitType {
			typeData = &unitTypes[i] // ISO C++: the LAST row of this type (no break)
		}
	}
	var mins, maxs [4]int32
	if baseMstData != nil {
		mins = [4]int32{int32(baseMstData.MinHp), int32(baseMstData.MinAtk), int32(baseMstData.MinDef), int32(baseMstData.MinRec)}
		maxs = [4]int32{int32(baseMstData.MaxHp), int32(baseMstData.MaxAtk), int32(baseMstData.MaxDef), int32(baseMstData.MaxRec)}
	}
	columns := [4]string{"base_hp", "base_atk", "base_def", "base_rec"}
	for stat := 0; stat < 4; stat++ {
		previous := int32(0)
		if mysteryKind == 0 && baseMstData != nil {
			previous = br.Int32(columns[stat]) - unitMixStatAtLevel(mins[stat], maxs[stat], oldLevel, maxLevel)
		}
		// typeGrowth[stat].resize(newLevel + 1, previous)
		typeGrowth[stat] = make([]int32, newLevel+1)
		for i := range typeGrowth[stat] {
			typeGrowth[stat][i] = previous
		}
		if typeData == nil || mysteryKind != 0 {
			continue
		}
		var rng []int32
		switch stat {
		case 0:
			rng = typeData.Unk1
		case 1:
			rng = typeData.Unk2
		case 2:
			rng = typeData.Unk3
		default:
			rng = typeData.Unk4
		}
		for lv := oldLevel + 1; lv <= newLevel; lv++ {
			add := int32(0)
			if len(rng) == 2 {
				lo, hi := rng[0], rng[1]
				add = util.WithRandomEngine(func(g *util.MT19937) int32 { return util.UniformInt(g, lo, hi) })
			}
			typeGrowth[stat][lv] = typeGrowth[stat][lv-1] + add
		}
	}
	newBase := func(stat int) int32 {
		if baseMstData == nil {
			return br.Int32(columns[stat])
		}
		return scaleStat(mins[stat], maxs[stat]) + typeGrowth[stat][newLevel]
	}
	newBaseHp, newBaseAtk, newBaseDef, newBaseRec := newBase(0), newBase(1), newBase(2), newBase(3)

	if newLevel != oldLevel {
		logInfo("UnitMix: base stats rescaled for lv " + itoa(oldLevel) + "->" + itoa(newLevel) +
			" — hp " + itoa(br.Int32("base_hp")) + "->" + itoa(newBaseHp) +
			", atk " + itoa(br.Int32("base_atk")) + "->" + itoa(newBaseAtk) +
			", def " + itoa(br.Int32("base_def")) + "->" + itoa(newBaseDef) +
			", rec " + itoa(br.Int32("base_rec")) + "->" + itoa(newBaseRec))
	}

	// 3. The base: level, EXP, stats, imps, bursts, slots.
	if _, err := tx.Exec(ctx,
		"UPDATE user_units SET unit_lvl=$1, exp=$2, total_exp=$3,"+
			" ext_hp=$4, ext_atk=$5, ext_def=$6, ext_rec=$7, bb_lvl=$8, sbb_lvl=$9,"+
			" sphere_ext=$10, eqip_item_frame_id2=$11,"+
			" base_hp=$12, base_atk=$13, base_def=$14, base_rec=$15,"+
			" dbb_unlocked=$16, unit_type_id=$17, fe_sp=$18, fe_max_sp=$19"+
			" WHERE user_unit_id=$20 AND user_id=$21;",
		newLevel, newExp, newTotalExp,
		newImpHp, newImpAtk, newImpDef, newImpRec, newBbLvl, newSbbLvl,
		newSphereExt, newEqpFrame2,
		newBaseHp, newBaseAtk, newBaseDef, newBaseRec,
		newDbbUnlocked,
		newUnitType, newFeSp, newFeMaxSp, baseID, kUserID); err != nil {
		return nil, err
	}

	// VOID TABLET: the tablet takes the skill and becomes an Elgif that carries it, sent
	// to the Presents box; a tablet with nothing to take returns there.
	if voidTablets > 0 {
		heldSkill := br.Int32("extra_passive_skill_id2")
		returnedTablets := voidTablets
		if heldSkill > 0 {
			if _, err := tx.Exec(ctx,
				"UPDATE user_units SET extra_passive_skill_id2=0 WHERE user_unit_id=$1 AND user_id=$2;",
				baseID, kUserID); err != nil {
				return nil, err
			}
			if err := gme.AddUserPresent(ctx, tx, identity, 6, itoa(gme.KElgifUnitID), 1, 0,
				"Elgif taken off by a Void Tablet", heldSkill); err != nil {
				return nil, err
			}
			returnedTablets--
			logInfo("UnitMix: Void Tablet took Elgif skill " + itoa(heldSkill) + " off unit " + itoa(baseID) +
				" and sent it to the present box")
		}
		if returnedTablets > 0 {
			if err := gme.AddUserPresent(ctx, tx, identity, 6, itoa(gme.KVoidTabletUnitID),
				returnedTablets, 0, "Void Tablet with no Elgif to take", 0); err != nil {
				return nil, err
			}
			logInfo("UnitMix: " + itoa(returnedTablets) + " Void Tablet(s) had no Elgif skill on unit " +
				itoa(baseID) + " to take; returned")
		}
	}
	if elgifSkill > 0 {
		if _, err := tx.Exec(ctx,
			"UPDATE user_units SET extra_passive_skill_id2=$1 WHERE user_unit_id=$2 AND user_id=$3;",
			elgifSkill, baseID, kUserID); err != nil {
			return nil, err
		}
		logInfo("UnitMix: Elgif skill " + itoa(elgifSkill) + " given to unit " + itoa(baseID))
	}

	// 4. The materials' spheres return, then the materials are deleted.
	spheresReturned := uint32(0)
	if len(matIDs) > 0 {
		if spheresReturned, err = gme.ReturnEquippedSpheres(ctx, tx, identity, matList); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			"DELETE FROM user_units WHERE user_id=$1 AND user_unit_id IN ("+matList+");",
			kUserID); err != nil {
			return nil, err
		}
	}

	if mysteryKind != 0 {
		if err := gme.AddUserPresent(ctx, tx, identity, 6, "750006", 3, 0,
			"Mystery Frog fusion: Rainbow Crystals", 0); err != nil {
			return nil, err
		}
	}

	// 5. The Zel: the server's price, already checked; MAX(0, …) is only a safeguard.
	if zelCost > 0 {
		if _, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = MAX(0, zel - $1) WHERE id=$2;",
			zelCost, kUserID); err != nil {
			return nil, err
		}
	}

	// The response. NOTHING UNDER xZH6EIQ7 other than the COMPLETE helper list.
	var resp packets.UnitMixResp

	// FULL REPLACEMENT of the unit cache (4ceMWH6k), reread as at login.
	roster, err := readRoster(ctx, tx, kUserID)
	if err != nil {
		return nil, err
	}
	resp.UnitRefresh = &roster
	logInfo("UnitMix: full-replace unit cache — " + itoa(len(roster)) + " unit(s) under 4ceMWH6k")

	// THE RESULT SCREEN (1ZbHB6Im): each field is a before/after pair.
	{
		var r packets.UnitOpeResult
		r.UnitID = baseMstID
		r.UserUnitID = itoa(baseID)
		r.Zel = packets.I32Str(zelCost)
		r.Exp = packets.I32Str(gainedExp)
		r.SuccessType = packets.I32Str(successType) // 0 normal / 1 great / 2 super
		r.BeforeLv = packets.I32Str(oldLevel)
		r.AfterLv = packets.I32Str(newLevel)
		r.BeforeExp = packets.I32Str(oldExp)
		r.AfterExp = packets.I32Str(newExp)

		// before/after_skill_lv IS THE BRAVE BURST LEVEL; the second slot's frame changes
		// with a Sphere Frog.
		eqpFrame := br.Int32("eqip_item_frame_id")
		r.BeforeSkillLv = packets.I32Str(oldBbLvl)
		r.AfterSkillLv = packets.I32Str(newBbLvl)
		r.BeforeExtraSkillLv = packets.I32Str(oldSbbLvl)
		r.AfterExtraSkillLv = packets.I32Str(newSbbLvl)
		r.BeforeEqpFrameID = packets.I32Str(eqpFrame)
		r.AfterEqpFrameID = packets.I32Str(eqpFrame)
		r.BeforeEqpFrameId2 = packets.I32Str(oldEqpFrame2)
		r.AfterEqpFrameId2 = packets.I32Str(newEqpFrame2)

		// The unspent SP before/after and the limit.
		r.BeforeFeBp = packets.I32Str(oldFeSp)
		r.AfterFeBp = packets.I32Str(newFeSp)
		r.BeforeMaxFeBp = packets.I32Str(feMaxSp)
		r.AfterMaxFeBp = packets.I32Str(newFeMaxSp)
		r.BeforeDbbSkillLevel, r.AfterDbbSkillLevel = 0, 0

		// THE STATS TABLE: lvup_status ("lv:hp:atk:def:heal" per level, WITHOUT this fusion's
		// imps) and param_up_state (the last row, WITH them): the two strings must differ for
		// the screen to animate the difference.
		statRow := func(lv, impHp, impAtk, impDef, impRec int32) string {
			stat := func(i int, minV, maxV, add, imp, limitOver int32) int32 {
				return unitMixStatAtLevel(minV, maxV, lv, maxLevel) + typeGrowth[i][lv] + add + imp + limitOver
			}
			minMax := func(i int) (int32, int32) {
				if baseMstData != nil {
					return mins[i], maxs[i]
				}
				v := br.Int32(columns[i])
				return v, v
			}
			hpMin, hpMax := minMax(0)
			hp := stat(0, hpMin, hpMax, br.Int32("add_hp"), impHp, br.Int32("limit_over_hp"))
			atkMin, atkMax := minMax(1)
			atk := stat(1, atkMin, atkMax, br.Int32("add_atk"), impAtk, br.Int32("limit_over_atk"))
			defMin, defMax := minMax(2)
			def := stat(2, defMin, defMax, br.Int32("add_def"), impDef, br.Int32("limit_over_def"))
			recMin, recMax := minMax(3)
			rec := stat(3, recMin, recMax, br.Int32("add_rec"), impRec, br.Int32("limit_over_rec"))
			return itoa(lv) + ":" + itoa(hp) + ":" + itoa(atk) + ":" + itoa(def) + ":" + itoa(rec)
		}

		var table strings.Builder
		for lv := min(oldLevel, newLevel); lv <= newLevel; lv++ {
			if table.Len() > 0 {
				table.WriteByte(',')
			}
			table.WriteString(statRow(lv, oldImpHp, oldImpAtk, oldImpDef, oldImpRec))
		}
		r.LvupStatus = table.String()
		// The level of the table's last row, so that the lookup succeeds.
		paramUpState := statRow(newLevel, newImpHp, newImpAtk, newImpDef, newImpRec)
		r.ParamUpState = &paramUpState

		// FE not implemented: empty is the honest "no distribution".
		empty1, empty2 := "", ""
		r.BeforeFeInfo = &empty1
		r.AfterFeInfo = &empty2

		resp.OpeResult = append(resp.OpeResult, r)

		// ISO C++: r.lvup_status is read AFTER push_back(std::move(r)), so empty.
		logInfo("UnitMix: result lv " + itoa(oldLevel) + "->" + itoa(newLevel) +
			" exp " + itoa(oldExp) + "->" + itoa(newExp) +
			" (+" + itoa(gainedExp) + "), lvup=")
	}

	// DAILY TASK "PU": counts the fused UNITS, not the fusions.
	if err := gevents.AdvanceDailyTask(ctx, tx, identity, "PU", int32(len(matIDs)), nil); err != nil {
		return nil, err
	}

	if resp.TeamInfo, err = teamInfo(ctx, tx, identity); err != nil {
		return nil, err
	}

	// The spheres returned need the full item storage.
	if spheresReturned > 0 {
		warehouse, err := gme.LoadWarehouseSnapshot(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		resp.WarehouseInfo = &warehouse.Warehouse
		resp.ItemFavorite = &warehouse.Favorites
		resp.ItemDictionaryInfo = &warehouse.Dictionary
	}

	// THE DBB LIST, as soon as the fusion may have changed it (or the unit already has its
	// slot: the response is this screen's only refresh).
	if newDbbUnlocked != 0 {
		if err := ginventory.FillDbbOptional(ctx, tx, identity, &resp.DbbInfo, &resp.DbbLevelInfo, nil); err != nil {
			return nil, err
		}
	}

	// The fused unit may be a favorite own card: the COMPLETE list.
	if err := helperLists(ctx, tx, identity, &resp.HelperList, &resp.HelperFriends); err != nil {
		return nil, err
	}

	buffer := string(packets.Marshal(&resp))

	// Journal: "10 Fusions performed", in consumed units.
	if err := ginventory.AddJournalProgress(ctx, tx, identity, ginventory.KJournalTaskUnitFusion,
		int32(max(len(matIDs), 1))); err != nil {
		return nil, err
	}

	// Trophies 100220 / 100230 / 100040.
	if err := gme.BumpArchiveCounters(ctx, tx, identity, []gme.CounterDelta{
		{Column: "unit_mix_cnt", Delta: 1},
		{Column: "unit_mix_elem_cnt", Delta: int64(len(matIDs))},
		{Column: "zel_use", Delta: int64(zelCost)},
	}, false); err != nil {
		return nil, err
	}

	return result(handlers.Success(buffer))
}

// burstChance is the BB roll percentage of an ordinary material.
func burstChance(baseElement, matElem int32) uint32 {
	if baseElement != 0 && matElem == baseElement {
		return kBurstChanceSameElement
	}
	return kBurstChanceOtherElement
}
