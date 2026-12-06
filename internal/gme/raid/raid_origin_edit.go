package raid

// Go extension (batch AT8a, forms for server/raids.json: docs/web/challenges.md, X8 of
// docs/intended-deviations.md). What the admin forms read from the game: the bosses of a raid
// mission and their parts, and what the code serves without a file, in raids.json form, so
// that a quest starts from the code's values. Read-only: nothing here is called by the game,
// no response changes.

import (
	"strconv"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

// kMaxEditGroups, kMaxEditMonsters, kMaxEditName are the caps of the raids.json reader
// (forge) that the code's groups must respect.
const (
	kMaxEditGroups   = 64
	kMaxEditMonsters = 6
	kMaxEditName     = 64
)

// OriginPartInfo is a boss part (RaidBossPartsMst), in z_order order.
type OriginPartInfo struct {
	MonsterID uint32
	Body      bool
}

// OriginBossInfo is a boss of a raid mission (RaidMissionBossMst), its name (RaidBossMst) and
// its parts.
type OriginBossInfo struct {
	ID    int32
	Name  string
	Parts []OriginPartInfo
}

// MissionBosses returns the bosses of a raid mission, in RaidMissionBossMst order, each once;
// those without a RaidBossMst row are named by their id.
func MissionBosses(missionID int32) []OriginBossInfo {
	var out []OriginBossInfo
	seen := map[int32]bool{}
	for _, placement := range theCache().RaidMissionBossMst() {
		boss := int32(placement.BossID)
		if int32(placement.MissionID) != missionID || seen[boss] {
			continue
		}
		seen[boss] = true
		info := OriginBossInfo{ID: boss, Name: itoa(boss)}
		if row := findBoss(boss); row != nil && row.Name != "" {
			info.Name = row.Name
		}
		for _, part := range partsOf(boss) {
			info.Parts = append(info.Parts, OriginPartInfo{MonsterID: uint32(part.MonsterID), Body: part.BodyFlg == 1})
		}
		out = append(out, info)
	}
	return out
}

// missionRc returns the raid class of a mission, bounded like the code (0: unknown mission).
func missionRc(missionID int32) int32 {
	if m := FindMission(itoa(missionID)); m != nil {
		return clampRc(int32(m.RcID))
	}
	return 0
}

// CodeBossParts returns the parts of a boss as the code serves them without a file, at the
// mission's raid class, as raids.json parts: the boss's name, the HP of InitialBossParts (the
// whole body, a side part one third), the ATK, DEF and AI of partMonster, element 1 of its
// images, one to two actions, no skill and no resistance. The code's action rate (50) is not
// written in raids.json: a part of the file takes the capture's (100). nil for an unknown
// mission or boss.
func CodeBossParts(missionID, bossID int32) []forge.RaidMonster {
	rc := missionRc(missionID)
	boss := findBoss(bossID)
	if rc == 0 || boss == nil {
		return nil
	}
	hp := kBossHpPerRc * int64(rc)
	var out []forge.RaidMonster
	for _, part := range partsOf(bossID) {
		partHp := hp / 3
		if part.BodyFlg == 1 {
			partHp = hp
		}
		name := boss.Name
		if name == "" {
			name = itoa(bossID)
		}
		out = append(out, forge.RaidMonster{ID: uint32(part.MonsterID), Name: clipName(name), Element: 1,
			Hp: uint32(max(partHp, 1)), Atk: kBossAtkBase + kBossAtkPerRc*uint32(rc), Def: kBossDefPerRc * uint32(rc),
			AiID: kBossAiID, ActMin: 1, ActMax: 2})
	}
	return out
}

// clipName returns a name held to the reader's 64 bytes, cut on a whole character.
func clipName(name string) string {
	if len(name) <= kMaxEditName {
		return name
	}
	cut := kMaxEditName
	for cut > 0 && name[cut]&0xC0 == 0x80 {
		cut--
	}
	return name[:cut]
}

// CodeRouteGroups returns the route battles the code serves without a file (RouteBattle), as
// raids.json groups: for each point of the mission's map, all the ordinary waves of the
// archive mission the point serves, HP scaled to the raid class. Each wave is a group (once,
// even when served by several points). The enemies are held to the reader's rules (6 at
// most, distinct ids, 64-byte name, at least one action) and a group that would not start
// (the reader's dry run) is left out. The code picks one wave per point; raids.json picks
// among all its groups at each point. nil for an unknown mission.
func CodeRouteGroups(missionID int32) []forge.RaidGroup {
	mission := FindMission(itoa(missionID))
	if mission == nil {
		return nil
	}
	rc := clampRc(int32(mission.RcID))
	mapID := int32(mission.MapID)
	var points []int32
	seenPoint := map[int32]bool{}
	for _, row := range theCache().RaidPointMst() {
		if int32(row.MapID) == mapID && !seenPoint[int32(row.PointID)] {
			seenPoint[int32(row.PointID)] = true
			points = append(points, int32(row.PointID))
		}
	}
	if len(points) == 0 {
		points = []int32{0} // the fallback mission only
	}
	missions := archive.MissionArchiverInstance()
	var out []forge.RaidGroup
	seenMission := map[int32]bool{}
	for _, point := range points {
		// The archive mission RouteBattle would take at this point.
		for _, archiveID := range pointMissions(mapID, point) {
			if !missions.Archived(uint32(archiveID)) {
				continue
			}
			source, ok := missions.Lookup(uint32(archiveID))
			if !ok {
				continue
			}
			var waves []packets.MissionStage
			for _, stage := range source.Stages {
				if !stage.IsBoss && len(stage.BattleMonsters) > 0 {
					waves = append(waves, stage)
				}
			}
			if len(waves) == 0 {
				continue
			}
			if !seenMission[archiveID] {
				seenMission[archiveID] = true
				for i := range waves {
					group := codeGroup(source.Name, archiveID, i, waves[i], rc)
					if len(group.Monsters) == 0 || len(out) >= kMaxEditGroups {
						continue
					}
					stage := originRouteStage(group)
					if missions.RaidStageProblem(uint32(missionID), &stage) != "" {
						continue
					}
					out = append(out, group)
				}
			}
			break
		}
	}
	return out
}

// codeGroup turns an archive wave into a raids.json group, at the raid class's HP.
func codeGroup(missionName string, archiveID int32, wave int, stage packets.MissionStage, rc int32) forge.RaidGroup {
	label := missionName
	if label == "" {
		label = "mission " + itoa(archiveID)
	}
	group := forge.RaidGroup{Name: clipName(label + " · wave " + strconv.Itoa(wave+1))}
	seen := map[uint32]bool{}
	for i := range stage.BattleMonsters {
		m := &stage.BattleMonsters[i]
		id := uint32(m.ID)
		// What the reader would reject from a route enemy: it is left out.
		if id == 0 || seen[id] || len(group.Monsters) >= kMaxEditMonsters || m.UnitID == 0 || m.AiID == 0 ||
			uint64(m.AiID) > kMaxRouteHp || !editPosition(m.Position) {
			continue
		}
		seen[id] = true
		monster := forge.RaidMonster{ID: id, Name: clipName(m.Name), UnitID: uint32(m.UnitID), Position: m.Position,
			Hp:  uint32(min(uint64(m.Hp)*uint64(rc)*uint64(kRouteHpScalePct)/100, kMaxRouteHp)),
			Atk: uint32(min(uint64(m.Atk), kMaxRouteHp)), Def: uint32(min(uint64(m.Def), kMaxRouteHp)),
			AiID: uint32(m.AiID), ActMin: uint32(m.ActMin), ActMax: uint32(m.ActMax)}
		if monster.Name == "" {
			monster.Name = "monster " + itoa(id)
		}
		monster.Hp = max(monster.Hp, 1)
		monster.ActMax = max(monster.ActMax, 1)
		monster.ActMin = min(monster.ActMin, monster.ActMax)
		if m.Skills != nil {
			for _, s := range *m.Skills {
				if s.SkillID != 0 && len(monster.Skills) < 32 {
					monster.Skills = append(monster.Skills, s)
				}
			}
		}
		if m.AilmentResists != nil {
			r := *m.AilmentResists
			for _, v := range []*packets.U32Int{&r.Poison, &r.Weak, &r.Sick, &r.Injury, &r.Curse, &r.Paralysis} {
				*v = min(*v, 100)
			}
			monster.Resists = &r
		}
		group.Monsters = append(group.Monsters, monster)
	}
	return group
}

// editPosition checks "x:y", the form the raids.json reader takes.
func editPosition(position string) bool {
	colon := -1
	for i := 0; i < len(position); i++ {
		switch c := position[i]; {
		case c == ':' && colon < 0 && i > 0:
			colon = i
		case c < '0' || c > '9':
			return false
		}
	}
	return colon > 0 && colon < len(position)-1 && len(position) <= 12
}
