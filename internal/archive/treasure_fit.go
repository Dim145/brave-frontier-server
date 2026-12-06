package archive

// The chest weights of a battle copied from the archive (batch AT6, docs/web/workshop.md): the
// archive serves battles in which a loot item weighs more than the cap of hand-built battles
// (2,500 for a battle of 100660: "treasure weight 2500 (1-1000)", seen during the AT6 proof).
// This cap is the C++ one (MissionOverlay.cpp, kMaxTreasureWeight = 1000: 64 rows of 1,000 do
// not overflow the u32 sum): it stays. A copy under another id goes through the loader of
// hand-built battles; its weights that are too high are scaled down to the cap, proportions
// kept, and the editor says so.

import (
	"math"

	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// MaxTreasureWeight is the highest weight of a chest row of a hand-built battle.
const MaxTreasureWeight = kMaxTreasureWeight

// TreasureScaled is an enemy whose chest weights have been scaled down to the cap.
type TreasureScaled struct {
	Where i18n.Msg // "wave 1, enemy 2 (monster 100800)", "Mimic chest 1"…
	Max   uint32   // its highest weight before
	Rows  int      // its chest rows
}

// Text returns the editor line.
func (t TreasureScaled) Text() i18n.Msg {
	return tr.M("%s: %d chest row(s), the heaviest %d → %d", t.Where, t.Rows, t.Max, kMaxTreasureWeight)
}

// FitTreasureWeights scales down to the cap of hand-built battles the chest weights of rec
// that exceed it: for each enemy (waves, Mimic chests, rolled Mimics, script monsters) with a
// weight above 1,000, each weight is multiplied by 1,000 / its highest weight, rounded, at
// least 1; the proportions between its rows stay (up to rounding), the other enemies do not
// change. Returns the changed enemies, in battle order. rec is changed in place: for an
// archive battle (ArchivedMission), pass a deep copy (util.DeepCopy), its waves being those
// the game serves.
func FitTreasureWeights(rec *packets.MissionRecord) []TreasureScaled {
	var out []TreasureScaled
	eachMonster(rec, func(where i18n.Msg, m *packets.BattleMonster) {
		var top uint32
		for _, d := range m.TreasureDrops {
			top = max(top, uint32(d.Weight))
		}
		if top <= kMaxTreasureWeight {
			return
		}
		for i := range m.TreasureDrops {
			w := math.Round(float64(m.TreasureDrops[i].Weight) * kMaxTreasureWeight / float64(top))
			m.TreasureDrops[i].Weight = packets.U32Int(max(1, min(kMaxTreasureWeight, uint32(w))))
		}
		out = append(out, TreasureScaled{Where: where, Max: top, Rows: len(m.TreasureDrops)})
	})
	return out
}

// eachMonster visits each enemy of rec, in firstMonsterProblem order, with where it is.
func eachMonster(rec *packets.MissionRecord, f func(where i18n.Msg, m *packets.BattleMonster)) {
	for s := range rec.Stages {
		for i := range rec.Stages[s].BattleMonsters {
			m := &rec.Stages[s].BattleMonsters[i]
			f(tr.M("wave %d, enemy %d (monster %d)", s+1, i+1, m.ID), m)
		}
	}
	if rec.MimicChests != nil {
		for i := range *rec.MimicChests {
			f(tr.M("Mimic chest %d", i+1), &(*rec.MimicChests)[i].Monster)
		}
	}
	if rec.RandomMimics != nil {
		for i := range rec.RandomMimics.Monsters {
			f(tr.M("rolled Mimic %d", i+1), &rec.RandomMimics.Monsters[i])
		}
	}
	if rec.ScriptMonsters != nil {
		for i := range *rec.ScriptMonsters {
			m := &(*rec.ScriptMonsters)[i]
			f(tr.M("script monster %d (monster %d)", i+1, m.ID), m)
		}
	}
}
