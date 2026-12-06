package inventory

// Port of gme/common/SummonerProgress.hpp/.cpp: what a completed quest pays the Summoner
// Avatar. The rates are the game's (F_MISSION_EP3_MST, one row per Chapter 3 quest:
// "EXP:500,SP:1,ELEM_EXP_RATE:3,ARM_EXP_RATE:10").
//
// BOTH LEVEL TABLES ARE CUMULATIVE THRESHOLDS: user_summoner.exp and expN are lifetime
// totals, and the level is the highest row the total has reached.

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

// kSummonerSpCap is the SP cap ("A maximum of 99,999 SP can be held at a time").
const kSummonerSpCap int64 = 99_999

// KPlayerExpPerSummonerExp is kPlayerExpPerSummonerExp, the lifetime player EXP per summoner
// EXP for RegularQuestGain.
const KPlayerExpPerSummonerExp int64 = 3_200

// SummonerGain is gme::SummonerGain, what a completed quest pays, before the SP of
// level-ups.
type SummonerGain struct {
	Exp           int64 // summoner EXP, first-clear bonus included
	ExpClearBonus int64 // the FIRST_CLEAR_EXP part of Exp
	ElemExp       int64 // EXP of the summoning arts of the current element
	ArmExp        int64 // EXP of the equipped summoner weapon
	Sp            int64 // SP paid by the quest itself
	SummonSlot    int32 // summoning pedestals unlocked (0 = none)
	StPoints      int64 // training points (Chapter 3 helper)
}

// Empty is empty().
func (g SummonerGain) Empty() bool {
	return g.Exp <= 0 && g.ElemExp <= 0 && g.ArmExp <= 0 && g.Sp <= 0 && g.SummonSlot <= 0 && g.StPoints <= 0
}

// SummonerCredit is gme::SummonerCredit, the before/after of a credit, for the response.
type SummonerCredit struct {
	Gain            SummonerGain
	LevelUpSp       int64
	BeforeLevel     int32
	AfterLevel      int32
	BeforeExp       int64
	Element         int32
	BeforeElemLevel int32
	AfterElemLevel  int32
	BeforeElemExp   int64
	ArmLevel        int32
	BeforeArmExp    int64
	ArmCredited     bool
}

// newSummonerCredit returns the C++ struct's default values (levels and element at 1).
func newSummonerCredit() SummonerCredit {
	return SummonerCredit{BeforeLevel: 1, AfterLevel: 1, Element: 1, BeforeElemLevel: 1, AfterElemLevel: 1, ArmLevel: 1}
}

// levelRow is std::pair<int32_t, int64_t> (level, threshold).
type levelRow struct {
	lv        int32
	threshold int64
}

// unpackEp3Params is unpackEp3Params(packed), "EXP:500,SP:1" -> {EXP: 500, SP: 1}.
func unpackEp3Params(packed string) map[string]int64 {
	out := map[string]int64{}
	start := 0
	for start < len(packed) {
		comma := findFrom(packed, ',', start)
		entry := packed[start:]
		if comma >= 0 {
			entry = packed[start:comma]
		}
		if colon := findFrom(entry, ':', 0); colon >= 0 {
			// std::stoll, evaluated before the key is created.
			if v, err := util.Stol(entry[colon+1:]); err == nil {
				out[entry[:colon]] = v
			} else {
				logWarn("SummonerProgress: unreadable mission_ep3_mst entry '" + entry + "'")
			}
		}
		if comma < 0 {
			break
		}
		start = comma + 1
	}
	return out
}

// levelReached, levelReached(rows, exp), walks the thresholds in level order and returns
// the last level reached.
func levelReached(rows []levelRow, exp int64) int32 {
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(a, b levelRow) int {
		if a.lv != b.lv {
			return int(a.lv) - int(b.lv)
		}
		switch {
		case a.threshold < b.threshold:
			return -1
		case a.threshold > b.threshold:
			return 1
		}
		return 0
	})
	level := int32(1)
	for _, row := range rows {
		if row.lv <= level {
			continue
		}
		if exp < row.threshold {
			break
		}
		level = row.lv
	}
	return level
}

// topThreshold is topThreshold(rows), the threshold of the highest row (std::max_element on
// the pairs), where a total stops growing.
func topThreshold(rows []levelRow) int64 {
	if len(rows) == 0 {
		return 0
	}
	top := rows[0]
	for _, row := range rows[1:] {
		if row.lv > top.lv || (row.lv == top.lv && row.threshold > top.threshold) {
			top = row
		}
	}
	return top.threshold
}

// summonerCurve is summonerCurve(), SummonerLevelMst as (level, threshold).
func summonerCurve() []levelRow {
	var rows []levelRow
	for _, row := range theCache().SummonerLevelMst() {
		rows = append(rows, levelRow{int32(row.Lv), int64(int32(row.Exp))})
	}
	return rows
}

// elementCurve is elementCurve(element), an element's SummonerElementLevelMst.
func elementCurve(element int32) []levelRow {
	var rows []levelRow
	for _, row := range theCache().SummonerElementLevelMst() {
		if int32(row.Element) == element {
			rows = append(rows, levelRow{int32(row.Lv), int64(int32(row.Exp))})
		}
	}
	return rows
}

// Ep3QuestGain is ep3QuestGain(missionId, firstClear), a quest's Chapter 3 row; false
// outside Chapter 3. ELEM_EXP / ARM_EXP are fixed; ELEM_EXP_RATE / ARM_EXP_RATE a percentage
// of the base EXP; FIRST_CLEAR_EXP is added on the first clear only.
func Ep3QuestGain(missionID int32, firstClear bool) (SummonerGain, bool) {
	rows := theCache().MissionEp3Mst()
	i := -1
	for j := range rows {
		if int32(rows[j].ID) == missionID {
			i = j
			break
		}
	}
	if i < 0 {
		return SummonerGain{}, false
	}

	params := unpackEp3Params(rows[i].Ep3Params)
	get := func(key string) int64 {
		if v, ok := params[key]; ok {
			return max(v, 0)
		}
		return 0
	}

	var gain SummonerGain
	baseExp := get("EXP")
	if firstClear {
		gain.ExpClearBonus = get("FIRST_CLEAR_EXP")
	}
	gain.Exp = baseExp + gain.ExpClearBonus
	gain.Sp = get("SP")
	if _, ok := params["ELEM_EXP"]; ok {
		gain.ElemExp = get("ELEM_EXP")
	} else {
		gain.ElemExp = baseExp * get("ELEM_EXP_RATE") / 100
	}
	if _, ok := params["ARM_EXP"]; ok {
		gain.ArmExp = get("ARM_EXP")
	} else {
		gain.ArmExp = baseExp * get("ARM_EXP_RATE") / 100
	}
	if firstClear {
		gain.SummonSlot = int32(get("SUMMON_SLOT"))
	}
	return gain, true
}

// RegularQuestGain is regularQuestGain(lifetimeBefore, lifetimeAfter), what a quest OUTSIDE
// Chapter 3 pays: 1 summoner EXP per 3,200 lifetime player EXP, and 1% / 3% of that in arts
// / weapon, paid as the step of floor(total / rate) over the quest.
func RegularQuestGain(lifetimeBefore, lifetimeAfter int64) SummonerGain {
	var gain SummonerGain
	if lifetimeAfter <= lifetimeBefore {
		return gain
	}
	step := func(share, divisor int64) int64 {
		return lifetimeAfter*share/divisor - lifetimeBefore*share/divisor
	}
	gain.Exp = step(1, KPlayerExpPerSummonerExp)
	gain.ElemExp = step(1, KPlayerExpPerSummonerExp*100)
	gain.ArmExp = step(3, KPlayerExpPerSummonerExp*100)
	return gain
}

// LifetimePlayerExp is lifetimePlayerExp(level, exp), the lifetime player EXP: the
// UserLevelMst slices up to the level, plus the remainder.
func LifetimePlayerExp(level, exp uint32) int64 {
	// The levelUp convention: row L holds the slice leading from L-1 to L.
	progression := theCache().InitializeResp().Progression
	total := int64(exp)
	for lv := uint32(2); lv <= level && uint64(lv) <= uint64(len(progression)); lv++ {
		total += int64(progression[lv-1].Exp)
	}
	return total
}

// IsChapter3Quest is isChapter3Quest(missionId), true if the quest has a mission_ep3_mst
// row.
func IsChapter3Quest(missionID int32) bool {
	for _, row := range theCache().MissionEp3Mst() {
		if int32(row.ID) == missionID {
			return true
		}
	}
	return false
}

// SummonerLevelFor is summonerLevelFor(exp), the highest summoner level that a lifetime EXP
// total reaches.
func SummonerLevelFor(exp int64) int32 { return levelReached(summonerCurve(), exp) }

// ElementLevelFor is elementLevelFor(element, exp), the highest arts level that an element
// EXP total reaches.
func ElementLevelFor(element int32, exp int64) int32 {
	return levelReached(elementCurve(element), exp)
}

// SummonerLevelUpSp is summonerLevelUpSp(from, to), the SP that SummonerLevelMst pays for
// levels (from, to].
func SummonerLevelUpSp(from, to int32) int64 {
	sp := int64(0)
	for _, row := range theCache().SummonerLevelMst() {
		if int32(row.Lv) > from && int32(row.Lv) <= to {
			sp += int64(max(int32(row.GetSp), 0))
		}
	}
	return sp
}

// CreditSummoner, creditSummoner(database, identity, gain), credits a gain to user_summoner
// (and to the equipped weapon), in the caller's transaction. Levels follow the totals, a
// level-up pays SummonerLevelMst.get_sp, SP is capped at 99,999. Weapon EXP only goes to a
// weapon whose row the player has; the weapon level does not move.
func CreditSummoner(ctx context.Context, database db.Database, identity gme.UserIdentity, gain SummonerGain) (SummonerCredit, error) {
	credit := newSummonerCredit()
	credit.Gain = gain

	// A save that has never opened the arc has no row yet.
	if _, err := database.Exec(ctx,
		"INSERT INTO user_summoner (user_id) VALUES ($1) ON CONFLICT(user_id) DO NOTHING;",
		identity.UserID); err != nil {
		return credit, err
	}
	rows, err := database.Exec(ctx,
		"SELECT level, exp, element, arm_id, sp, summon_limit,"+
			" exp1, exp2, exp3, exp4, exp5, exp6,"+
			" level1, level2, level3, level4, level5, level6"+
			" FROM user_summoner WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return credit, err
	}
	if rows.Empty() {
		return credit, runtimeError("user_summoner row missing after insert")
	}
	row := rows.At(0)

	// SUMMONER LEVEL: the total stops at the highest row.
	curve := summonerCurve()
	credit.BeforeLevel = row.Int32("level")
	credit.BeforeExp = row.Int64("exp")
	newExp := min(credit.BeforeExp+gain.Exp, max(topThreshold(curve), credit.BeforeExp))
	credit.AfterLevel = max(credit.BeforeLevel, levelReached(curve, newExp))
	credit.LevelUpSp = SummonerLevelUpSp(credit.BeforeLevel, credit.AfterLevel)

	// SUMMONING ARTS: the current element only.
	credit.Element = min(max(row.Int32("element"), 1), 6)
	n := itoa(credit.Element)
	elemCurve := elementCurve(credit.Element)
	credit.BeforeElemLevel = row.Int32("level" + n)
	credit.BeforeElemExp = row.Int64("exp" + n)
	newElemExp := min(credit.BeforeElemExp+gain.ElemExp, max(topThreshold(elemCurve), credit.BeforeElemExp))
	credit.AfterElemLevel = max(credit.BeforeElemLevel, levelReached(elemCurve, newElemExp))

	newSp := min(row.Int64("sp")+gain.Sp+credit.LevelUpSp, kSummonerSpCap)
	newSlots := max(row.Int32("summon_limit"), gain.SummonSlot)

	// Training points go to the spendable balance and to the lifetime total.
	st := max(gain.StPoints, 0)
	if _, err := database.Exec(ctx,
		"UPDATE user_summoner SET level = $1, exp = $2, sp = $3, summon_limit = $4,"+
			" level"+n+" = $5, exp"+n+" = $6,"+
			" friend_point = friend_point + $7, st_points_total = st_points_total + $7"+
			" WHERE user_id = $8;",
		credit.AfterLevel, newExp, max(newSp, row.Int64("sp")), newSlots,
		credit.AfterElemLevel, newElemExp, st, identity.UserID); err != nil {
		return credit, err
	}

	// SUMMONER WEAPON: only an owned weapon, and only its EXP.
	credit.ArmLevel = 1
	if gain.ArmExp > 0 {
		armID := row.String("arm_id")
		arm, err := database.Exec(ctx,
			"SELECT exp, level FROM user_summoner_arms WHERE user_id = $1 AND summoner_arm_id = $2;",
			identity.UserID, armID)
		if err != nil {
			return credit, err
		}
		if !arm.Empty() {
			credit.BeforeArmExp = arm.At(0).Int64("exp")
			credit.ArmLevel = arm.At(0).Int32("level")
			if _, err := database.Exec(ctx,
				"UPDATE user_summoner_arms SET exp = MIN(exp + $1, 2147483647)"+
					" WHERE user_id = $2 AND summoner_arm_id = $3;",
				gain.ArmExp, identity.UserID, armID); err != nil {
				return credit, err
			}
			credit.ArmCredited = true
		}
	}

	msg := "SummonerProgress: " + identity.UserID + " +" + itoa(gain.Exp) + " EXP (Lv " +
		itoa(credit.BeforeLevel) + " -> " + itoa(credit.AfterLevel) + "), +" + itoa(gain.ElemExp) +
		" element " + itoa(credit.Element) + " EXP (Lv " + itoa(credit.BeforeElemLevel) + " -> " +
		itoa(credit.AfterElemLevel) + "), +" + itoa(gain.Sp+credit.LevelUpSp) + " SP"
	if credit.ArmCredited {
		msg += ", +" + itoa(gain.ArmExp) + " arm EXP"
	}
	if st > 0 {
		msg += ", +" + itoa(st) + " ST points"
	}
	logInfo(msg)
	return credit, nil
}

// SeedSummonerDecks, seedSummonerDecks(database, userId), seeds the Chapter 3 squads
// (deck_type 4) of an account that has none: the leader is the Summoner Avatar
// (user_unit_id -1, member_type 0, in the center, disp_order 2) in each of the ten squads.
func SeedSummonerDecks(ctx context.Context, database db.Database, userID string) error {
	seeded, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_decks"+
			" (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
			" WITH squads(n) AS (VALUES (0),(1),(2),(3),(4),(5),(6),(7),(8),(9))"+
			" SELECT $1, -1, 4, n, 0, 2 FROM squads"+
			" WHERE NOT EXISTS (SELECT 1 FROM user_decks WHERE user_id = $1 AND deck_type = 4);",
		userID)
	if err != nil {
		return err
	}
	if n := seeded.AffectedRows(); n > 0 {
		logInfo("SummonerProgress: seeded " + itoa(n) + " Chapter 3 squad(s) for " + userID)
	}
	return nil
}
