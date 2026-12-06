package gme

// Port of gme/common/ExtraSkills.hpp and ExtraSkills.cpp: the Extra Skills
// (ExtraPassiveSkillMst) of the player's units, ticket #38, and the UserUnitInfo
// PacketReadHook that fills in the unit's own skill on every read.

import (
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KElgifUnitID is kElgifUnitId, "Imbued Tablet Elgif".
const KElgifUnitID int32 = 50792

// KVoidTabletUnitID is kVoidTabletUnitId, "Void Tablet Emgif" (removes the Elgif skill
// from the unit it is fused into).
const KVoidTabletUnitID int32 = 60812

// KElgifDropSkills is kElgifDropSkills, the skills of an Elgif whose source names none
// (monster drop, Elgif from before #38).
var KElgifDropSkills = [15]int32{
	1012700, 1012710, 1012720, 1012730, 1012740,
	1012750, 1012760, 1012770, 1012780, 1012790,
	1015800, 1015810, 1015820, 1015830, 1015840,
}

// RandomElgifSkillSQL is randomElgifSkillSql(), the SQL expression that picks one of
// KElgifDropSkills per row (migration backfills).
func RandomElgifSkillSQL() string {
	var sql strings.Builder
	sql.WriteString("CASE abs(random()) % " + strconv.Itoa(len(KElgifDropSkills)))
	for i, skill := range KElgifDropSkills {
		sql.WriteString(" WHEN " + strconv.Itoa(i) + " THEN " + itoa(skill))
	}
	sql.WriteString(" END")
	return sql.String()
}

// RandomElgifSkill is randomElgifSkill(), one of KElgifDropSkills drawn by the process
// engine (uniform_int_distribution<size_t> under RandomMutex).
func RandomElgifSkill() int32 {
	pick := randomEngineSize(0, uint64(len(KElgifDropSkills)-1))
	return KElgifDropSkills[pick]
}

// ExtraSkillFromParam is extraSkillFromParam(packed), the Extra Skill named by the last
// ":" field of a reward ('6:50792:1:1:1:1030000', '1:0:1012700'); 0 if it is not a
// known row of ExtraPassiveSkillMst.
func ExtraSkillFromParam(packed string) int32 {
	colon := strings.LastIndexByte(packed, ':')
	if colon < 0 {
		return 0
	}
	text := packed[colon+1:]
	id, n, ec := util.FromCharsInt32(text)
	if ec != util.FromCharsOK || n != len(text) || id <= 0 {
		return 0
	}
	if knownSkills().Contains(id) {
		return id
	}
	return 0
}

// ElgifRewardSkill returns the skill carried by a unit given as a reward.
//
// Intended deviation (E40): only the Elgif (KElgifUnitID) carries one, the one named by the last
// field of its parameter (ExtraSkillFromParam); any other unit carries none. The C++ server
// read the last field of every unit: "6:30022:1:1:2" (Level Up Campaign, level 5) and the
// Frontier Gate parameter "1:1" gave the unit test skills 2 and 1 of ExtraPassiveSkillMst,
// with no text, which the client shows as a raw key (MST_EXTRAPASSIVESKILL_2_NAME) on the
// fusion screen, then passes on through fusion.
func ElgifRewardSkill(unitID string, packed string) int32 {
	id, n, ec := util.FromCharsInt32(unitID)
	if ec != util.FromCharsOK || n != len(unitID) || id != KElgifUnitID {
		return 0
	}
	return ExtraSkillFromParam(packed)
}

// AchievementRewardSkill returns the skill carried by the packed reward of an achievement
// (JQ23rIvk, "type:target:count:…").
//
// Intended deviation (E40): a unit (type 6) in six fields, "6:50792:1:1:0:1012800", the form
// the client reads (sixth field), and only the Elgif; 0 otherwise. The C++ server read the
// last field of every unit reward.
func AchievementRewardSkill(packed string) int32 {
	fields := strings.Split(packed, ":")
	if len(fields) != 6 || fields[0] != "6" {
		return 0
	}
	return ElgifRewardSkill(fields[1], packed)
}

// CarriesElgifSkill reports whether the unit can carry a skill to pass on through fusion
// (add_extra_passive_skill_id). Intended deviation (E40): only the Elgif.
func CarriesElgifSkill(unitID uint32) bool {
	return unitID == uint32(KElgifUnitID)
}

// UnitOwnExtraSkill is unitOwnExtraSkill(unitId), the unit's own Extra Skill in UnitMst,
// 0 if none.
func UnitOwnExtraSkill(unitID uint32) int32 {
	return ownSkillByUnit()[unitID]
}

var (
	ownSkillByUnitMemo cacheMemo[map[uint32]int32]
	knownSkillsMemo    cacheMemo[*util.SortedSet[int32]]
)

// ownSkillByUnit is the unit -> own Extra Skill index, built once.
// ISO C++: emplace does not replace, the first row of an id wins.
func ownSkillByUnit() map[uint32]int32 {
	return ownSkillByUnitMemo.get(func(c *cache.ServerCache) map[uint32]int32 {
		out := map[uint32]int32{}
		for _, unit := range c.UnitMst() {
			if unit.ExtraPassiveSkillID > 0 {
				id := uint32(int32(unit.ID))
				if _, dup := out[id]; !dup {
					out[id] = int32(unit.ExtraPassiveSkillID)
				}
			}
		}
		return out
	})
}

// knownSkills returns the ids of ExtraPassiveSkillMst (InitializeResp.extra_passive_skills).
func knownSkills() *util.SortedSet[int32] {
	return knownSkillsMemo.get(func(c *cache.ServerCache) *util.SortedSet[int32] {
		out := &util.SortedSet[int32]{}
		for _, skill := range c.InitializeResp().ExtraPassiveSkills {
			out.Insert(int32(skill.ID))
		}
		return out
	})
}

// userUnitReadHook is db::PacketReadHook<::UserUnitInfo>::apply. Every UserUnitInfo read
// from the database leaves with the unit's own Extra Skill (MST data, not a column).
//
// Intended deviation (E40): a unit that is not the Elgif leaves with no carried skill. A row
// written before the fix (Marksman Lario from the Level Up Campaign, test skill 2) no longer
// shows the raw key on the fusion screen; the database is not rewritten.
func userUnitReadHook(unit *packets.UserUnitInfo) {
	unit.ExtraPassiveSkillID = packets.I32Str(UnitOwnExtraSkill(uint32(unit.UnitID)))
	if !CarriesElgifSkill(uint32(unit.UnitID)) {
		unit.AddExtraPassiveSkillID = 0
	}
}

func init() {
	// The C++ specialisation applies wherever gme is linked; here, as soon as the package
	// is imported.
	db.RegisterPacketReadHook[packets.UserUnitInfo](userUnitReadHook)
}
