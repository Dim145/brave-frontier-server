package raid

// Go extension (X8, docs/intended-deviations.md): origin raids. The C++ server has nothing like it:
// its raid battles are written (a wave of a story mission for the route, design numbers for
// the bosses) and it pays no part loot.
//
// When <balance_root>/server/raids.json is taken at startup (forge.LoadRaidsAtBoot):
//   - a route battle of a described quest is an enemy group from the capture, picked by the
//     battle number, with its stats (RouteBattle);
//   - the parts of a described boss have the HP, ATK, DEF, AI, actions, skills, resistances
//     and element of the capture (InitialBossParts, BossBattle);
//   - a won run pays, to each member who collects it, the loot of each destroyed part of the
//     bosses that have some: the guaranteed loot, and each rolled loot with its chance
//     (PayRun).
//
// Without a file (or with a rejected file), forge.RaidsApplied() is nil and nothing here
// changes a response.

import (
	"context"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// kOriginWait is the wait of an origin route enemy. The capture does not carry it: that of
// the archive's captured monsters, and of partMonster.
const kOriginWait = 5

// originRoute returns the origin route enemy groups of a raid mission; nil without a file,
// or for a mission it does not describe.
func originRoute(missionID int32) []forge.RaidGroup {
	if r := forge.RaidsApplied(); r != nil {
		return r.Routes[missionID]
	}
	return nil
}

// originBoss returns the origin stats of a boss's parts, by monster; nil without a file, or
// for a boss it does not describe.
func originBoss(bossID int32) map[uint32]forge.RaidMonster {
	if r := forge.RaidsApplied(); r != nil {
		return r.Bosses[bossID]
	}
	return nil
}

// originPart returns the part monsterID of parts, nil if it is not there.
func originPart(parts map[uint32]forge.RaidMonster, monsterID uint32) *forge.RaidMonster {
	if m, ok := parts[monsterID]; ok {
		return &m
	}
	return nil
}

// originDrops returns the origin loot of a boss's parts; nil without a file, or for a boss
// without loot.
func originDrops(bossID int32) map[uint32]forge.RaidPartDrops {
	if r := forge.RaidsApplied(); r != nil {
		return r.Drops[bossID]
	}
	return nil
}

// applyOrigin sets on a battle monster what a raids.json monster carries apart from its HP:
// name, ATK, DEF, AI, number of actions, skills, resistances. The action rate is not in the
// capture: 100, that of every captured row.
func applyOrigin(monster *packets.BattleMonster, m *forge.RaidMonster) {
	monster.Name = m.Name
	monster.Atk = packets.U32Int(m.Atk)
	monster.Def = packets.U32Int(m.Def)
	monster.AiID = packets.U32Int(m.AiID)
	monster.ActMin = packets.U32Int(m.ActMin)
	monster.ActMax = packets.U32Int(m.ActMax)
	monster.ActRate = nil
	monster.Skills = nil
	if len(m.Skills) > 0 {
		skills := append([]packets.MonsterSkill(nil), m.Skills...)
		monster.Skills = &skills
	}
	monster.AilmentResists = nil
	if m.Resists != nil {
		resists := *m.Resists
		monster.AilmentResists = &resists
	}
}

// originRouteStage turns an origin route group into a battle wave. Like an archive wave, it
// pays nothing in battle (stripDrops).
func originRouteStage(group forge.RaidGroup) packets.MissionStage {
	stage := packets.MissionStage{IsBoss: false, FirstAttackRate: 0}
	for i := range group.Monsters {
		m := &group.Monsters[i]
		var monster packets.BattleMonster
		monster.ID = packets.U32Int(m.ID)
		monster.UnitID = packets.U32Int(m.UnitID)
		monster.Position = m.Position
		monster.Hp = packets.U32Int(m.Hp)
		monster.Wait = kOriginWait
		applyOrigin(&monster, m)
		stripDrops(&monster)
		stage.BattleMonsters = append(stage.BattleMonsters, monster)
	}
	return stage
}

// OriginSource returns what the server/raids.json reader consults, on the tables in service:
// the raid missions and their bosses, the boss parts, the items, and the dry run of each
// battle as RouteBattle and BossBattle would build it.
func OriginSource() forge.RaidsSource {
	return forge.RaidsSource{
		MissionBosses: func(missionID int32) ([]int32, bool) {
			if FindMission(itoa(missionID)) == nil {
				return nil, false
			}
			var bosses []int32
			for _, placement := range theCache().RaidMissionBossMst() {
				if int32(placement.MissionID) == missionID {
					bosses = append(bosses, int32(placement.BossID))
				}
			}
			return bosses, true
		},
		BossParts: func(bossID int32) (map[uint32]bool, bool) {
			rows := partsOf(bossID)
			if findBoss(bossID) == nil || len(rows) == 0 {
				return nil, false
			}
			parts := map[uint32]bool{}
			for _, row := range rows {
				parts[uint32(row.MonsterID)] = row.BodyFlg == 1
			}
			return parts, true
		},
		Item: itemExists,
		RouteProblem: func(missionID int32, group forge.RaidGroup) string {
			stage := originRouteStage(group)
			return archive.MissionArchiverInstance().RaidStageProblem(uint32(missionID), &stage)
		},
		BossProblem: func(missionID, bossID int32, parts map[uint32]forge.RaidMonster) string {
			boss := findBoss(bossID)
			if boss == nil {
				return "the boss is not in RaidBossMst"
			}
			stage := packets.MissionStage{IsBoss: true}
			for _, row := range partsOf(bossID) {
				origin := originPart(parts, uint32(row.MonsterID))
				if origin == nil {
					continue
				}
				stage.BattleMonsters = append(stage.BattleMonsters, partMonster(row, boss.Name, 1, int64(origin.Hp), origin))
			}
			return archive.MissionArchiverInstance().RaidStageProblem(uint32(missionID), &stage)
		},
	}
}

// originRoll is a roll from 1 to 10,000 (replaced by the tests).
var originRoll = func() uint32 { return util.RandomUInt(1, forge.KRaidDropRateBase) }

// RollPartDrops returns the loot of a destroyed part. The guaranteed loot, then each rolled
// loot, independently of the others, when the roll (1 to 10,000) does not exceed its rate.
func RollPartDrops(drops forge.RaidPartDrops, roll func() uint32) []forge.RaidDropLine {
	out := append([]forge.RaidDropLine(nil), drops.Guaranteed...)
	for _, line := range drops.Random {
		if roll() <= line.Rate {
			out = append(out, forge.RaidDropLine{ItemID: line.ItemID, Count: line.Count})
		}
	}
	return out
}

// payOriginDrops pays the origin loot of a won run, to the Presents box: for each boss of the
// run that has loot in raids.json, each destroyed part (HP at 0) pays its own. An item
// obtained from several parts makes a single row, capped like battle loot. In the caller's
// transaction, once per member (the collection of MissionEnd).
func payOriginDrops(ctx context.Context, database db.Database, identity gme.UserIdentity, run RaidRun, payout *RaidPayout) error {
	if forge.RaidsApplied() == nil {
		return nil
	}
	bosses, err := LoadBosses(ctx, database, run.ID)
	if err != nil {
		return err
	}
	totals := &util.SortedMap[int32, int32]{}
	for i := range bosses {
		drops := originDrops(bosses[i].BossID)
		if drops == nil {
			continue
		}
		for _, part := range bosses[i].Parts {
			partDrops, ok := drops[part.MonsterID]
			if !ok || part.NowHp > 0 {
				continue
			}
			for _, line := range RollPartDrops(partDrops, originRoll) {
				if !itemExists(line.ItemID) {
					continue
				}
				cur, _ := totals.Get(line.ItemID)
				totals.Set(line.ItemID, min(forge.KRaidDropMaxCount, cur+line.Count))
			}
		}
	}
	for itemID, count := range totals.All() {
		if err := gme.AddUserPresent(ctx, database, identity, kPresentItem, itoa(itemID), count, 0,
			"Raid Battle: boss part", 0); err != nil {
			return err
		}
		payout.Rewards = append(payout.Rewards, rewardRow(kPresentItem, itoa(itemID), count, kRewardMaterial))
	}
	return nil
}
