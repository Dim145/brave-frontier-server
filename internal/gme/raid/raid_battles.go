package raid

// Port of gme/common/RaidBattles.hpp and RaidBattles.cpp: the content of raid battles.
//
// The original server drew the battles from RaidBattleGroupMst, but the monster groups
// they name were never shipped to the client. This server therefore WRITES them:
//   - a route battle is a wave of a story mission from the archive, taken from the
//     point's battle list (RaidMapPointMst 8f4NYKxb), scaled to the raid class of the
//     mission;
//   - a boss battle is the boss's RaidBossPartsMst parts as special monsters with the
//     raid sprites, and HP kept per run.
// Both go out like the ordinary battle groups of MissionStart, under the id of the RAID
// mission.

import (
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// DESIGN NUMBERS, not recovered data: a solo player with an ordinary squad of their class
// finishes a run in a few battles, and each number grows with the raid class.
const (
	kBossHpPerRc     int64  = 40000
	kBossAtkBase     uint32 = 300
	kBossAtkPerRc    uint32 = 150
	kBossDefPerRc    uint32 = 80
	kRouteHpScalePct uint32 = 100 // archive HP x RC x this / 100
	// The client reads hp as int32: the scaling caps instead of overflowing.
	kMaxRouteHp           uint64 = 2147483647
	kFallbackRouteMission int32  = 10100 // "Lava Rock Furnace", Moize
	// The frames of Juggernaut (archive mission 85), borrowed for the boss parts, since
	// RaidBossPartsMst carries only the sprites.
	kBossEffectFrame        = "24:124:1"
	kBossDamageFrame        = "30:100:2:1"
	kBossAiID        uint32 = 1 // ai.json "Attack random"
)

// BossPart is struct BossPart, a part of a boss's body as the server tracks it.
type BossPart struct {
	MonsterID uint32 // monsterId
	Body      bool   // body
	MaxHp     int64  // maxHp
	NowHp     int64  // nowHp
}

// clampRc is clampRc(rc), the class bounded to 1..7.
func clampRc(rc int32) int32 { return min(max(rc, 1), 7) }

// battleToInt is toInt(text, fallback = 0) of RaidBattles.cpp: std::from_chars of an
// int64_t (a numeric prefix is enough), fallback on error.
func battleToInt(text string, fallback int64) int64 {
	if v, _, ok := fromCharsInt64(text); ok {
		return v
	}
	return fallback
}

// pointMissions is pointMissions(mapId, point), the story missions named by a point's
// battle list ("weight:missionId,..."), plus the fallback mission.
func pointMissions(mapID, point int32) []int32 {
	var out []int32
	for _, row := range theCache().RaidPointMst() {
		if int32(row.MapID) != mapID || int32(row.PointID) != point {
			continue
		}
		for _, entry := range row.BattleEffect {
			if colon := strings.IndexByte(entry, ':'); colon >= 0 {
				out = append(out, int32(battleToInt(entry[colon+1:], 0)))
			}
		}
	}
	return append(out, kFallbackRouteMission)
}

// stripDrops is stripDrops(monster): it removes everything a raid battle must not pay out:
// the server credits raid rewards only at MissionEnd.
func stripDrops(monster *packets.BattleMonster) {
	monster.UnitDropID = 0
	monster.UnitDropLevel = 0
	monster.UnitDropType = 0
	monster.UnitDropChance = 0
	monster.AuthoredCapture = packets.Ptr(true)
	monster.ZelMaxDrop = 0
	monster.ZelDropCount = 0
	monster.KarmaMaxDrop = 0
	monster.KarmaDropCount = 0
	monster.TreasureChestChance = 0
	monster.TreasureDrops = []packets.TreasureDrop{}
}

// oneStageRecord is oneStageRecord(missionId, stage), a one-wave record in the name of the
// raid mission (populatePacket writes record.id into each group).
func oneStageRecord(missionID int32, stage packets.MissionStage) packets.MissionRecord {
	return packets.MissionRecord{
		ID:     packets.U32Int(uint32(missionID)),
		Name:   "Raid battle",
		Stages: []packets.MissionStage{stage},
	}
}

// populate is populate(record), the MissionStart blocks of a record.
func populate(record packets.MissionRecord) *packets.RaidBattleContentResp {
	var resp packets.RaidBattleContentResp
	a := archive.MissionArchiverInstance()
	if !a.PopulatePacketAIMst(&record, &resp.Ais) ||
		!a.PopulatePacketMonsterMst(&record, &resp.Monsters) ||
		!a.PopulatePacketMonsterCgsMst(&record, &resp.MonsterCgs) ||
		!a.PopulatePacketBattleMonsterGroupMst(&record, &resp.BattleMonsterGroups) ||
		!a.PopulatePacketBattleGroupMst(&record, &resp.BattleGroups) ||
		!a.PopulatePacketMissionNumInfo(&record, &resp.MissionNum) {
		logError("Raid battle: could not build battle content for raid mission " + itoa(uint32(record.ID)))
		return nil
	}
	return &resp
}

// partsOf is partsOf(bossId), the boss parts sorted by z_order (std::sort).
func partsOf(bossID int32) []*packets.RaidBossPartsMst {
	var out []*packets.RaidBossPartsMst
	parts := theCache().RaidBossPartsMst()
	for i := range parts {
		if int32(parts[i].BossID) == bossID {
			out = append(out, &parts[i])
		}
	}
	util.Sort(out, func(a, b *packets.RaidBossPartsMst) bool { return a.ZOrder < b.ZOrder })
	return out
}

// findBoss is findBoss(bossId).
func findBoss(bossID int32) *packets.RaidBossMst {
	bosses := theCache().RaidBossMst()
	for i := range bosses {
		if int32(bosses[i].ID) == bossID {
			return &bosses[i]
		}
	}
	return nil
}

// partMonster is partMonster(part, name, rc, maxHp), a boss part as a special monster: raid
// sprites, no lookup in the unit archive.
//
// Go extension (X8, docs/intended-deviations.md): origin, the part's figures in
// server/raids.json (nil without the file: the design numbers, like the C++).
func partMonster(part *packets.RaidBossPartsMst, name string, rc int32, maxHp int64, origin *forge.RaidMonster) packets.BattleMonster {
	var monster packets.BattleMonster
	monster.ID = packets.U32Int(uint32(part.MonsterID))
	monster.Name = name
	monster.UnitID = 0
	if part.BodyFlg == 1 {
		monster.Position = "180:330"
	} else {
		monster.Position = "120:300"
	}
	monster.Hp = packets.U32Int(uint32(max(int64(1), maxHp)))
	monster.Atk = packets.U32Int(kBossAtkBase + kBossAtkPerRc*uint32(rc))
	monster.Def = packets.U32Int(kBossDefPerRc * uint32(rc))
	monster.AiID = packets.U32Int(kBossAiID)
	monster.ActMin = 1
	monster.ActMax = 2
	monster.ActRate = packets.Ptr(packets.F32Int(50))
	monster.Wait = 5
	stripDrops(&monster)

	// The parts table names only the idle animation: reusing it for the attacks keeps every
	// requested file among those the client's MST promises.
	monster.Visuals = &packets.MonsterVisuals{
		ImgA:           part.ImgA,
		AnmCgg:         part.AnmCgg,
		CgsIdle:        part.CgsIdle,
		CgsAtk:         part.CgsIdle,
		CgsSkill:       part.CgsIdle,
		Element:        1,
		EffectFrame:    kBossEffectFrame,
		DamageFrame:    kBossDamageFrame,
		DropCheckCount: 1,
		MoveSpeed:      2,
		AttackMoveType: 1,
		BackMoveType:   1,
		AfterImage:     1,
		SkillMoveType:  1,
		CursorDispPos:  "0,-40",
		HpDispPos:      "0,-60",
	}
	// Go extension (X8): the name, ATK, DEF, AI, actions, skills, resistances and element
	// from the capture; the HP stay those kept for the run.
	if origin != nil {
		applyOrigin(&monster, origin)
		monster.Visuals.Element = packets.U32Int(origin.Element)
	}
	return monster
}

// EncodeParts is encodeParts(parts), the parts column ("monsterId:max:now:body,...").
func EncodeParts(parts []BossPart) string {
	var b strings.Builder
	for _, part := range parts {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		body := "0"
		if part.Body {
			body = "1"
		}
		b.WriteString(strconv.FormatUint(uint64(part.MonsterID), 10) + ":" +
			strconv.FormatInt(part.MaxHp, 10) + ":" + strconv.FormatInt(part.NowHp, 10) + ":" + body)
	}
	return b.String()
}

// DecodeParts is decodeParts(text). A line with fewer than four fields (getline) is
// skipped.
func DecodeParts(text string) []BossPart {
	var out []BossPart
	for _, row := range getlineSplit(text, ',') {
		cols := getlineSplit(row, ':')
		if len(cols) < 4 {
			continue
		}
		out = append(out, BossPart{
			MonsterID: uint32(battleToInt(cols[0], 0)),
			Body:      cols[3] == "1",
			MaxHp:     battleToInt(cols[1], 0),
			NowHp:     battleToInt(cols[2], 0),
		})
	}
	return out
}

// InitialBossParts is initialBossParts(bossId, rc), the fresh parts of a boss at a raid
// class; empty without a parts row.
func InitialBossParts(bossID, rc int32) []BossPart {
	var out []BossPart
	hp := kBossHpPerRc * int64(clampRc(rc))
	// Go extension (X8, docs/intended-deviations.md): the HP of each part in the original capture
	// (server/raids.json); without the file, the design numbers.
	origin := originBoss(bossID)
	for _, part := range partsOf(bossID) {
		// The side parts take a third of the body's HP: breaking them is optional, the body
		// is what the victory condition requires.
		partHp := hp / 3
		if part.BodyFlg == 1 {
			partHp = hp
		}
		if m, ok := origin[uint32(part.MonsterID)]; ok {
			partHp = int64(m.Hp)
		}
		out = append(out, BossPart{MonsterID: uint32(part.MonsterID), Body: part.BodyFlg == 1, MaxHp: partHp, NowHp: partHp})
	}
	return out
}

// RouteBattle is routeBattle(missionId, mapId, point, rc, seed), the content of a route
// battle at the point of the raid mission; seed (the battle number) varies the wave. nil
// when no archive mission is usable.
func RouteBattle(missionID, mapID, point, rc int32, seed uint32) *packets.RaidBattleContentResp {
	// Go extension (X8, docs/intended-deviations.md): the route enemies of the original capture
	// (server/raids.json), one group picked by the battle number, at the capture's figures
	// (no scaling). Without the file: the archive wave, below.
	if groups := originRoute(missionID); len(groups) > 0 {
		group := groups[uint64(seed)%uint64(len(groups))]
		logInfo("Raid battle: route battle at point " + itoa(point) + " of raid mission " + itoa(missionID) +
			" uses origin group \"" + group.Name + "\" (raids.json)")
		return populate(oneStageRecord(missionID, originRouteStage(group)))
	}
	missions := archive.MissionArchiverInstance()
	for _, archiveID := range pointMissions(mapID, point) {
		// A point can name a story mission without a battle record (80100, 30200…): we
		// skip it silently, rather than letting lookup() log an ERROR for an expected
		// gap.
		if !missions.Archived(uint32(archiveID)) {
			continue
		}
		source, ok := missions.Lookup(uint32(archiveID))
		if !ok || len(source.Stages) == 0 {
			continue
		}
		// Ordinary waves only: a story boss belongs to its mission.
		var waves []packets.MissionStage
		for _, stage := range source.Stages {
			if !stage.IsBoss && len(stage.BattleMonsters) > 0 {
				waves = append(waves, stage)
			}
		}
		if len(waves) == 0 {
			continue
		}

		stage := util.DeepCopy(waves[uint64(seed)%uint64(len(waves))])
		stage.IsBoss = false
		stage.FirstAttackRate = 0
		for i := range stage.BattleMonsters {
			monster := &stage.BattleMonsters[i]
			monster.Hp = packets.U32Int(uint32(min(
				uint64(monster.Hp)*uint64(clampRc(rc))*uint64(kRouteHpScalePct)/100, kMaxRouteHp)))
			stripDrops(monster)
		}
		logInfo("Raid battle: route battle at point " + itoa(point) + " of raid mission " + itoa(missionID) +
			" uses a wave of archive mission " + itoa(archiveID))
		return populate(oneStageRecord(missionID, stage))
	}
	logError("Raid battle: no archive mission usable for point " + itoa(point) + " of map " + itoa(mapID))
	return nil
}

// BossBattle is bossBattle(missionId, bossId, rc, parts), the content of a boss battle:
// one monster per part, at the HP kept for this run (Fx60pCaU carries the same numbers for
// the client).
func BossBattle(missionID, bossID, rc int32, parts []BossPart) *packets.RaidBattleContentResp {
	boss := findBoss(bossID)
	partRows := partsOf(bossID)
	if boss == nil || len(partRows) == 0 {
		logError("Raid battle: boss " + itoa(bossID) + " has no RaidBossMst or parts rows")
		return nil
	}

	stage := packets.MissionStage{IsBoss: true, FirstAttackRate: 0}
	var partHp []packets.RaidBattleMonsterGroupInfo
	origin := originBoss(bossID) // Go extension (X8): nil without server/raids.json
	for _, row := range partRows {
		var stored *BossPart
		for i := range parts {
			if parts[i].MonsterID == uint32(row.MonsterID) {
				stored = &parts[i]
				break
			}
		}
		if stored == nil {
			continue
		}
		// A broken side part stays off the field; the body is always there (at 0 HP the run
		// is already won and no battle starts).
		if !stored.Body && stored.NowHp <= 0 {
			continue
		}
		stage.BattleMonsters = append(stage.BattleMonsters,
			partMonster(row, boss.Name, clampRc(rc), stored.MaxHp, originPart(origin, uint32(row.MonsterID))))
		var hp packets.RaidBattleMonsterGroupInfo
		hp.MonsterID = itoa(uint32(row.MonsterID))
		if stored.Body {
			hp.BodyFlg = 1
		}
		hp.TotalRecover = 0
		hp.NowHp = packets.I64Str(stored.NowHp)
		partHp = append(partHp, hp)
	}
	if len(stage.BattleMonsters) == 0 {
		return nil
	}

	resp := populate(oneStageRecord(missionID, stage))
	if resp == nil {
		return nil
	}

	// The id of the boss's monster group: MissionScene::downloadFiles fetches the sprites of
	// the parts by RaidBossMst.Qzhp8B40, so the group must carry it.
	for i := range resp.BattleGroups {
		resp.BattleGroups[i].BattleMonsterGroupID = boss.BattleMonsterGroupID
	}
	for i := range resp.BattleMonsterGroups {
		resp.BattleMonsterGroups[i].BattleMonsterGroupID = boss.BattleMonsterGroupID
	}
	resp.BossParts = &partHp
	return resp
}

// battleSkillIndex is the local static of battleSkillRows, skill_mst by id (the first row
// of an id wins, like emplace).
var battleSkillIndex cacheMemo[map[int32]*packets.SkillMst]

// BattleSkillRows is battleSkillRows(monsters), the F_SKILL_MST rows that the monsters of
// a battle request again (8aiBoHg5): each skill named in monster_skill_id
// ("id[:flag]@...") whose row is not permanent (ToZj4zyn "0"). The client empties these
// rows at each home screen and crashes when loading the battle without them. nil when none
// is needed.
func BattleSkillRows(monsters []packets.MonsterMst) *[]packets.SkillMst {
	index := battleSkillIndex.get(func(c *cache.ServerCache) map[int32]*packets.SkillMst {
		byID := map[int32]*packets.SkillMst{}
		skills := c.SkillMst()
		for i := range skills {
			if _, dup := byID[int32(skills[i].ID)]; !dup {
				byID[int32(skills[i].ID)] = &skills[i]
			}
		}
		return byID
	})
	var rows []packets.SkillMst
	seen := map[int32]bool{}
	for _, monster := range monsters {
		for _, entry := range getlineSplit(monster.MonsterSkillID, '@') {
			end := len(entry)
			if colon := strings.IndexByte(entry, ':'); colon >= 0 {
				end = colon
			}
			id, _, ec := util.FromCharsInt32(entry[:end])
			if ec != util.FromCharsOK || id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			skill, ok := index[id]
			if !ok {
				logWarn("Raid battle: monster " + itoa(uint32(monster.MonsterID)) + " uses skill " + itoa(id) +
					", which skill_mst.json does not have")
				continue
			}
			if skill.Permanent == "0" {
				rows = append(rows, util.DeepCopy(*skill))
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return &rows
}
