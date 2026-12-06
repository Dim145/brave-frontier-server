package archive

// "Dry run" validators of the archive overrides (Go extension, batch W3 of the web
// interface, docs/web/overlay.md): the verdict of this package's loaders on given
// bytes, without reading the overlay or touching the report or the live state.
//
//   - gacha.json and ai.json (by records): the same merge function as
//     GachaArchiver.Setup and MissionArchiver.Setup (MergeRecords), with hooks that
//     return the given envelope and keep the report instead of writing it;
//   - boss_drops.json (whole file): the checks of loadBossDrops;
//   - server/missions/<id>.json: those of acceptFile, without I/O.
//
// The reference data (unit archive, cache tables, forge settings) are the live ones,
// as for the loaders; the known gates (gacha_mst) and the pullable rarities
// (gacha_effect_mst) are passed as parameters, to validate against the proposed
// state of the overlay.

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// GachaRefs returns the gates that have a gacha_mst row, and the rarities a pull can
// animate (gacha_effect_mst with a positive weight), as GachaArchiver.Setup computes them.
func GachaRefs(gachas []packets.GachaMst, effects []packets.GachaEffectMst) (gates, effectRarities util.SortedSet[int32]) {
	for i := range gachas {
		gates.Insert(int32(gachas[i].ID))
	}
	for _, effect := range effects {
		if effect.Weight > 0 {
			effectRarities.Insert(int32(uint32(effect.Rarity)))
		}
	}
	return gates, effectRarities
}

// LoadGachaRecords loads the image's archive_root/gacha.json.
func LoadGachaRecords(archiveDir string) ([]packets.GachaRecord, error) {
	return util.LoadJSONSlice[packets.GachaRecord](util.JoinRoot(archiveDir, "gacha.json"))
}

// LoadAiRecords loads the image's archive_root/ai.json.
func LoadAiRecords(archiveDir string) ([]packets.AiRecord, error) {
	return util.LoadJSONSlice[packets.AiRecord](util.JoinRoot(archiveDir, "ai.json"))
}

// mergeDry is MergeRecords with the envelope rf (already accepted) and the report kept.
func mergeDry[R any](h ForgeHooks, file string, rf RecordsFile, base []R, idOf func(*R) string,
	parse func(h *ForgeHooks, text string, out *R) *string, validate func(*R) *string, allowDelete bool) ([]R, ArchiveStatus) {
	var status ArchiveStatus
	h.ReadRecordsOverlay = func(string, bool) (RecordsFile, bool) { return rf, true }
	h.SetArchiveStatus = func(_ string, s ArchiveStatus) { status = s }
	merged := MergeRecords(&h, quietLog, file, base, idOf,
		func(text string, out *R) *string { return parse(&h, text, out) }, validate, allowDelete)
	return merged, status
}

// ValidateGachaRecords returns the report that server/archive/gacha.json would have
// (envelope rf accepted) and the merged gates, against the image's records (base).
// h provides PlainReadError (forge.ArchiveHooks()).
func ValidateGachaRecords(h ForgeHooks, rf RecordsFile, base []packets.GachaRecord,
	gates, effectRarities *util.SortedSet[int32]) ([]packets.GachaRecord, ArchiveStatus) {
	return mergeDry(h, "gacha.json", rf, base,
		func(r *packets.GachaRecord) string { return strconv.FormatUint(uint64(r.ID), 10) },
		func(h *ForgeHooks, text string, out *packets.GachaRecord) *string { return readStrict(h, text, out) },
		func(r *packets.GachaRecord) *string { return forgeGachaProblem(r, gates, effectRarities) },
		false)
}

// ValidateAiRecords returns the report that server/archive/ai.json would have.
func ValidateAiRecords(h ForgeHooks, rf RecordsFile, base []packets.AiRecord) ([]packets.AiRecord, ArchiveStatus) {
	return mergeDry(h, "ai.json", rf, base,
		func(r *packets.AiRecord) string { return strconv.FormatUint(uint64(r.ID), 10) },
		func(h *ForgeHooks, text string, out *packets.AiRecord) *string { return readStrict(h, text, out) },
		forgeAiProblem, false)
}

// ValidateBossDropsOverlay says why server/archive/boss_drops.json would be rejected
// (loadBossDrops), "" if it is taken.
func ValidateBossDropsOverlay(h ForgeHooks, b []byte) string {
	policy := DefaultBossDropPolicy()
	if h.MissingTopKey != nil {
		if missing, isMissing := h.MissingTopKey(b, []string{"chance_by_line_rarity", "drop_merit_percent"}); isMissing {
			return missing
		}
	}
	if err := decodeBossDropPolicy(b, &policy); err != nil {
		return "The file does not read: " + h.plainReadError(err, b)
	}
	if !validBossDropPolicy(&policy) {
		return "chance_by_line_rarity must list 9 chances from 0 to 100, and drop_merit_percent must be from 0 to 100."
	}
	return ""
}

// MissionOverlayID returns the mission id of a file name in server/missions
// ("<id>.json", with no sign or leading zero); false for a name the server ignores.
func MissionOverlayID(name string) (uint32, bool) { return overlayID(name) }

// ValidateMissionOverlay says why server/missions/<name> would not be served
// (acceptFile, without I/O), "" if it would be. The overlay must be live
// (balance_root set: references built at startup).
func (a *MissionArchiver) ValidateMissionOverlay(name string, text []byte) (why string) {
	return a.ValidateMissionOverlayWith(name, text, nil)
}

// ValidateMissionOverlayWith (extension X20, batch AT6) is ValidateMissionOverlay, with the
// id and the energy validated against energies (mission_mst id -> energy_use) when it is not
// nil: the table of the next startup, which the admin derives from the proposed state of the
// overlay (server/mst/mission_mst.json). The fight of a mission added in the same write is
// thus validated with it. nil: the live cache, like the loader.
func (a *MissionArchiver) ValidateMissionOverlayWith(name string, text []byte, energies map[uint32]int32) (why string) {
	if energies == nil {
		energies = a.overlayRefs.missionEnergy
	}
	stemID, ok := overlayID(name)
	if !ok {
		return "only files named <mission id>.json are read"
	}
	if len(text) > kMaxFileBytes {
		return fmt.Sprintf("%d bytes, at most %d are read", len(text), kMaxFileBytes)
	}
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			if e, ok := r.(*util.Exception); ok {
				msg = e.What
			}
			why = "check failed: " + msg
		}
	}()
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith(text, &rec, packets.Options{
		ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true,
	}); err != nil {
		return "does not parse: " + parseError(err, text)
	}
	if p := a.identityProblemIn(&rec, stemID, energies); p != nil {
		return *p
	}
	if p := structureProblem(&rec, &a.overlayRefs); p != nil {
		return *p
	}
	checked := util.DeepCopy(rec)
	a.ApplyCaptureFloor(&checked, a.forge.tuning().CaptureFloorPct)
	if p := firstMonsterProblem(&checked, func(m *packets.BattleMonster) *string { return captureProblem(m, &a.overlayRefs) }); p != nil {
		return *p
	}
	served := util.DeepCopy(checked)
	a.applyMimicPolicy(&served)
	if p := a.dryRunProblem(&served); p != nil {
		return *p
	}
	return ""
}

// OverlayServes reports whether a hand-made fight of server/missions is served for this
// mission.
func (a *MissionArchiver) OverlayServes(id uint32) bool { return a.snapshotContains(id) }

// MissionInService reports whether the mission is in mission_mst of the live cache (the
// loader of hand-made fights accepts only those, until the next startup).
func (a *MissionArchiver) MissionInService(id uint32) bool {
	_, ok := a.overlayRefs.missionEnergy[id]
	return ok
}

// ArchivedMission returns the record of mission.json (the image), without the overlay.
func (a *MissionArchiver) ArchivedMission(id uint32) (packets.MissionRecord, bool) {
	rec, ok := a.missionCache[id]
	if !ok {
		return packets.MissionRecord{}, false
	}
	return util.DeepCopy(rec), true
}

// SlotVariants returns the enemies that the slots of this mission can draw at
// MissionStart (mission_variants.json), in the order RollVariants reads them; nil for a
// mission without variants or served by a hand-made fight (never drawn). Read only,
// without a draw: the slice is the archiver's, not to be modified.
func (a *MissionArchiver) SlotVariants(id uint32) []SlotVariant {
	if a.snapshotContains(id) {
		return nil
	}
	return a.variants[id]
}

// IDs returns the archived gates (after the startup overlay), in the order of
// gacha.json, without logging anything.
func (a *GachaArchiver) IDs() []uint32 { return slices.Clone(a.order) }

// Has reports whether the gate is archived (Lookup without a log).
func (a *GachaArchiver) Has(id uint32) bool {
	_, ok := a.cache[id]
	return ok
}

// RaidStageProblem: Go extension (X8, docs/intended-deviations.md). Why a wave of a
// raid fight from server/raids.json would not start, "" if it would: the rules
// for a hand-made fight monster (monsterProblem), then the dry run of the blocks that
// the start of a raid fight builds (populate of gme/raid) and of the fight
// skills. An AI missing from ai.json, a unit missing from unit.json or a skill
// missing from skill_mst rejects the wave. Without I/O.
func (a *MissionArchiver) RaidStageProblem(missionID uint32, stage *packets.MissionStage) (why string) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			if e, ok := r.(*util.Exception); ok {
				msg = e.What
			}
			why = "check failed: " + msg
		}
	}()
	if len(stage.BattleMonsters) == 0 || len(stage.BattleMonsters) > kMaxEnemiesPerWave+2 {
		return fmt.Sprintf("%d monsters", len(stage.BattleMonsters))
	}
	record := packets.MissionRecord{ID: packets.U32Int(missionID), Name: "Raid battle",
		Stages: []packets.MissionStage{*stage}}
	refs := a.overlayRefs
	if p := firstMonsterProblem(&record, func(m *packets.BattleMonster) *string { return monsterProblem(m, &refs) }); p != nil {
		return *p
	}
	var missionNum packets.MissionNumInfo
	var ais []packets.AIMst
	var monsters []packets.MonsterMst
	var monsterCgs *[]packets.MonsterCgsMst
	var battleSkills *[]packets.SkillMst
	var monsterGroups []packets.BattleMonsterGroupMst
	var battleGroups []packets.BattleGroupMst
	switch {
	case !a.PopulatePacketAIMst(&record, &ais):
		return "dry run: ais (an ai_id is not in ai.json)"
	case !a.PopulatePacketMonsterMst(&record, &monsters):
		return "dry run: monsters (a unit_id is not in unit.json)"
	case !a.PopulatePacketMonsterCgsMst(&record, &monsterCgs):
		return "dry run: monster_cgs"
	case !a.PopulatePacketSkillMst(&record, &battleSkills):
		return "dry run: battle_skills (a skill_id is not in skill_mst)"
	case !a.PopulatePacketBattleMonsterGroupMst(&record, &monsterGroups):
		return "dry run: battle_monster_groups"
	case !a.PopulatePacketBattleGroupMst(&record, &battleGroups):
		return "dry run: battle_groups"
	case !a.PopulatePacketMissionNumInfo(&record, &missionNum):
		return "dry run: mission_num"
	}
	return ""
}
