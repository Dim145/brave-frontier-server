package raid

// Go extension (X8 validated against the proposed state, batch AT8b: docs/intended-deviations.md,
// X8 and X21). OriginSource validates server/raids.json against the raid tables IN SERVICE: a
// quest or a boss that a server/mst/raid_*.json override adds exists there only at the next
// startup, and their raids.json entry would be rejected in a dry run although startup will
// take it. OriginSourceWith validates against the next startup's tables that the admin gives
// it (the image and the overrides of the proposed state): a new quest and its battles are
// published at once. Nothing here is called by the game; no response changes.

import (
	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// ProposedRaidTables holds the raid tables of the next startup; a nil table means the one in
// service.
type ProposedRaidTables struct {
	Missions   []packets.RaidMissionMst
	Placements []packets.RaidMissionBossMst
	Bosses     []packets.RaidBossMst
	Parts      []packets.RaidBossPartsMst
}

// OriginSourceWith is OriginSource, with the quests, placements, bosses and their parts read
// from t (in service for a nil table). Items, AIs and units remain those in service.
func OriginSourceWith(t ProposedRaidTables) forge.RaidsSource {
	missions, placements, bosses, parts := t.Missions, t.Placements, t.Bosses, t.Parts
	if missions == nil {
		missions = theCache().RaidMissionMst()
	}
	if placements == nil {
		placements = theCache().RaidMissionBossMst()
	}
	if bosses == nil {
		bosses = theCache().RaidBossMst()
	}
	if parts == nil {
		parts = theCache().RaidBossPartsMst()
	}
	findBossIn := func(bossID int32) *packets.RaidBossMst {
		for i := range bosses {
			if int32(bosses[i].ID) == bossID {
				return &bosses[i]
			}
		}
		return nil
	}
	partsIn := func(bossID int32) []*packets.RaidBossPartsMst {
		var out []*packets.RaidBossPartsMst
		for i := range parts {
			if int32(parts[i].BossID) == bossID {
				out = append(out, &parts[i])
			}
		}
		util.Sort(out, func(a, b *packets.RaidBossPartsMst) bool { return a.ZOrder < b.ZOrder })
		return out
	}
	src := OriginSource()
	src.MissionBosses = func(missionID int32) ([]int32, bool) {
		found := false
		for i := range missions {
			found = found || int32(missions[i].ID) == missionID
		}
		if !found {
			return nil, false
		}
		var out []int32
		for _, placement := range placements {
			if int32(placement.MissionID) == missionID {
				out = append(out, int32(placement.BossID))
			}
		}
		return out, true
	}
	src.BossParts = func(bossID int32) (map[uint32]bool, bool) {
		rows := partsIn(bossID)
		if findBossIn(bossID) == nil || len(rows) == 0 {
			return nil, false
		}
		out := map[uint32]bool{}
		for _, row := range rows {
			out[uint32(row.MonsterID)] = row.BodyFlg == 1
		}
		return out, true
	}
	src.BossProblem = func(missionID, bossID int32, origin map[uint32]forge.RaidMonster) string {
		boss := findBossIn(bossID)
		if boss == nil {
			return "the boss is not in RaidBossMst"
		}
		stage := packets.MissionStage{IsBoss: true}
		for _, row := range partsIn(bossID) {
			m := originPart(origin, uint32(row.MonsterID))
			if m == nil {
				continue
			}
			stage.BattleMonsters = append(stage.BattleMonsters, partMonster(row, boss.Name, 1, int64(m.Hp), m))
		}
		return archive.MissionArchiverInstance().RaidStageProblem(uint32(missionID), &stage)
	}
	return src
}
