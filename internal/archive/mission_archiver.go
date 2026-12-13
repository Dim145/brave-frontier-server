package archive

// Port of archive/MissionArchiver.hpp and MissionArchiver.cpp: the archived battles
// (mission.json), the AIs (ai.json), the Mimic chests (mimic.json), the enemies rolled per
// battle (mission_variants.json), the boss captures (boss_drops.json), and the seven blocks
// MissionStart derives from them.

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"bfserver/internal/cache"
	"bfserver/internal/config"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

// MissionID is MissionArchiver::MissionId.
type MissionID = uint32

// Limits of the AI encoder and of the MissionStart blocks.
const (
	kMaxPartyConditions = 4
	kMaxSelfConditions  = 5
	// kMaxAiActions is the number of actions of an overlay AI. 64 in the C++; 72 since
	// extension X11, the longest AI of the 2017 client table (13970). The client has no bound:
	// AIMstList::getObjectList and BattleUnit::addAIExecuteList store the rows in vectors.
	kMaxAiActions        = 72
	kMaxActionFlagCount  = 12
	kMaxMonstersPerStage = 6
	kMinCaptureChance    = 40 // Identical to the C++: declared, never read
)

var _ = kMinCaptureChance

// SlotVariant is an enemy a mission slot can roll at MissionStart
// (archive/mission_variants.json); it replaces the slot entirely, capture and chest
// included, at its position.
type SlotVariant struct {
	Stage   uint32 // index in MissionRecord.stages
	Slot    uint32 // index in battle_monsters of this wave
	Weight  uint32
	Monster packets.BattleMonster
}

// BossDropPolicy is the policy of the bosses that can be captured (ticket #82,
// archive/boss_drops.json); the file is optional.
type BossDropPolicy struct {
	// ChanceByLineRarity: index = max rarity of the evolution line, 1 to 8; 0 unused.
	ChanceByLineRarity []uint32
	DropMeritPercent   uint32
	Note               string
}

// DefaultBossDropPolicy returns the defaults of BossDropPolicy.
func DefaultBossDropPolicy() BossDropPolicy {
	return BossDropPolicy{ChanceByLineRarity: []uint32{0, 20, 20, 20, 20, 15, 8, 4, 2}, DropMeritPercent: 25}
}

// bossLine is what a boss drawn as unit X can drop (the evolution line of X).
type bossLine struct {
	base      uint32   // lowest-rarity form, the one that drops
	topRarity uint32   // the chance is read per battle (bossChance)
	names     []string // the name of each form, in lowercase
}

// MissionArchiver serves the archived battles.
type MissionArchiver struct {
	log   *slog.Logger
	cache *cache.ServerCache
	forge ForgeHooks
	ctx   context.Context
	base  string // BaseDir of the options

	randomMimics *packets.RandomMimicChests
	bossDrops    BossDropPolicy
	bossLines    map[uint32]bossLine
	missionCache map[MissionID]packets.MissionRecord
	variants     map[MissionID][]SlotVariant
	// ais: the AIs in service (the archive's ai.json merged with the overlay's), replaced as a
	// whole by CheckAIs (Go extension X23); read without lock.
	ais atomic.Pointer[map[uint32]packets.AiRecord]
	// For CheckAIs, under aiMu: the archive's ai.json (baseAIs), the overlay's file (aiFile,
	// "" without balance_root) and its identity at the last merge (aiKey, nil: absent).
	aiMu    sync.Mutex
	baseAIs []packets.AiRecord
	aiFile  string
	aiKey   *fileKey

	skillOnce  sync.Once
	skillIndex map[int32]*packets.SkillMst

	// Overlay (mission_overlay.go): set by setupOverlay, then only read.
	overlayDirShown string // as written (logs)
	overlayDir      string // resolved (reads)
	overlayRefs     overlayRefs
	// stopOverlay stops the reload started by setupOverlay and waits for it; nil without
	// reload. Read and written by Setup only.
	stopOverlay func()

	// The served overlay: the mutex guards only the pointer.
	snapshotMu sync.Mutex
	overlay    map[MissionID]*packets.MissionRecord

	// State of the passes, under scanMu by the sole refresher.
	scanMu        sync.Mutex
	seen          map[string]fileKey
	misnamed      map[string]bool
	lastScanError string
	// recheck: the passes reread every file after the AIs changed (CheckAIs); a file then
	// rejected leaves the served overlay, as at a restart.
	recheck bool
}

var missionArchiver = &MissionArchiver{}

// MissionArchiverInstance returns MissionArchiver::instance().
func MissionArchiverInstance() *MissionArchiver { return missionArchiver }

func (a *MissionArchiver) logger() *slog.Logger {
	if a.log == nil {
		return slog.Default()
	}
	return a.log
}

// ---------------------------------------------------------------------------
// Monster groups

// missionMonsterGroups returns the groups of waves 1..N, then a group of one monster per
// Mimic chest (fixed, then rolled if the chance is not zero).
func missionMonsterGroups(record *packets.MissionRecord) [][]packets.BattleMonster {
	groups := make([][]packets.BattleMonster, 0, len(record.Stages))
	for i := range record.Stages {
		groups = append(groups, record.Stages[i].BattleMonsters)
	}
	if record.MimicChests != nil {
		for i := range *record.MimicChests {
			groups = append(groups, []packets.BattleMonster{(*record.MimicChests)[i].Monster})
		}
	}
	if record.RandomMimics != nil && record.RandomMimics.Chance != 0 {
		for i := range record.RandomMimics.Monsters {
			groups = append(groups, []packets.BattleMonster{record.RandomMimics.Monsters[i]})
		}
	}
	return groups
}

// describedMonsters returns the groups above plus the monsters the mission script brings
// in mid-battle.
func describedMonsters(record *packets.MissionRecord) [][]packets.BattleMonster {
	monsters := missionMonsterGroups(record)
	if record.ScriptMonsters != nil && len(*record.ScriptMonsters) > 0 {
		monsters = append(monsters, *record.ScriptMonsters)
	}
	return monsters
}

// validScriptMonsters checks that a script monster designates a single monster of the
// response (MonsterParty::changeMonster searches by id alone).
func (a *MissionArchiver) validScriptMonsters(record *packets.MissionRecord) bool {
	if record.ScriptMonsters == nil {
		return true
	}
	var waveIDs util.SortedSet[uint32]
	for _, monsters := range missionMonsterGroups(record) {
		for i := range monsters {
			waveIDs.Insert(uint32(monsters[i].ID))
		}
	}
	var seen util.SortedSet[uint32]
	for i := range *record.ScriptMonsters {
		m := &(*record.ScriptMonsters)[i]
		if m.ID == 0 || m.Hp == 0 || waveIDs.Contains(uint32(m.ID)) || !seen.Insert(uint32(m.ID)) {
			a.logger().Error(fmt.Sprintf("Invalid scripted monster %d in mission %d", m.ID, record.ID))
			return false
		}
	}
	return true
}

func validMimicMonster(m *packets.BattleMonster) bool {
	return m.ID != 0 && m.Hp != 0 && m.UnitDropChance <= 100 &&
		(m.UnitDropChance == 0 ||
			(m.UnitDropID != 0 && m.UnitDropID == m.UnitID && m.UnitDropLevel > 0 && m.UnitDropType <= 6)) &&
		m.TreasureChestChance == 0 && len(m.TreasureDrops) == 0
}

func validRandomMimics(p *packets.RandomMimicChests) bool {
	if p.Chance > 100 || (p.Chance != 0 && len(p.Monsters) == 0) {
		return false
	}
	for i := range p.Monsters {
		if !validMimicMonster(&p.Monsters[i]) {
			return false
		}
	}
	return true
}

func (a *MissionArchiver) validMimicChests(record *packets.MissionRecord) bool {
	if record.RandomMimics != nil && !validRandomMimics(record.RandomMimics) {
		a.logger().Error(fmt.Sprintf("Invalid random Mimic policy in mission %d", record.ID))
		return false
	}
	if record.MimicChests == nil {
		return true
	}
	type host struct{ stage, order uint32 }
	hosts := map[host]bool{}
	for i := range *record.MimicChests {
		chest := &(*record.MimicChests)[i]
		h := host{uint32(chest.Stage), uint32(chest.MonsterOrder)}
		bad := chest.Stage == 0 || int(chest.Stage) > len(record.Stages) ||
			int(chest.MonsterOrder) >= len(record.Stages[chest.Stage-1].BattleMonsters) ||
			chest.Chance > 100 || hosts[h]
		if !bad {
			hosts[h] = true
			bad = !validMimicMonster(&chest.Monster)
		}
		if bad {
			a.logger().Error(fmt.Sprintf("Invalid Mimic chest in mission %d", record.ID))
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// AI and loot encoding

// encodeAIConditions returns the condition string of an AI action; "non" replaces an empty
// string.
func encodeAIConditions(action *packets.AiAction) string {
	nonIfEmpty := func(v string) string {
		if v == "" {
			return "non"
		}
		return v
	}
	var b strings.Builder
	partyCnt := min(len(action.PartyConditions), kMaxPartyConditions)
	for i := 0; i < partyCnt; i++ {
		c := &action.PartyConditions[i]
		fmt.Fprintf(&b, "%d:%s:%s:%s@", c.TargetID, nonIfEmpty(c.TargetParameter), nonIfEmpty(c.Type), nonIfEmpty(c.Parameters))
	}
	for i := partyCnt; i < kMaxPartyConditions; i++ {
		b.WriteString("0:non:non:non@")
	}
	b.WriteByte('#')
	selfCnt := min(len(action.SelfConditions), kMaxSelfConditions)
	for i := 0; i < selfCnt; i++ {
		c := &action.SelfConditions[i]
		fmt.Fprintf(&b, "%s:%s@", nonIfEmpty(c.Type), c.Parameter.String())
	}
	for i := selfCnt; i < kMaxSelfConditions; i++ {
		b.WriteString("non:0@")
	}
	return b.String()
}

// encodeAIAction returns the command string of an AI action.
func encodeAIAction(action *packets.Action) string {
	var b strings.Builder
	b.WriteString(action.Type)
	b.WriteByte('@')
	flagCnt := min(len(action.FlagChanges), kMaxActionFlagCount)
	for i := 0; i < flagCnt; i++ {
		b.WriteString(strconv.FormatInt(int64(action.FlagChanges[i]), 10))
		b.WriteByte(',')
	}
	for i := flagCnt; i < kMaxActionFlagCount; i++ {
		b.WriteString("-1,")
	}
	counts := 0
	if action.CountsAsAction {
		counts = 1
	}
	fmt.Fprintf(&b, "@%d@%d@%d", counts, action.MoveWaitFrames, action.EndWaitFrames)
	return b.String()
}

// parseRate reads a decimal rate from F_UNIT_TYPE_MST ("23.00"); 0 if it does not parse
// (std::stod).
func parseRate(rate string) float64 {
	v, err := util.Stod(rate)
	if err != nil {
		return 0
	}
	return v
}

// RollUnitType is MissionArchiver::rollUnitType: a personality type rolled according to the
// appearance rates of F_UNIT_TYPE_MST (23/23/22/22/10/0); 1 (Lord) without a usable rate.
func (a *MissionArchiver) RollUnitType() uint32 {
	types := a.cache.UnitTypeMst()
	total := 0.0
	for i := range types {
		total += parseRate(types[i].AppearanceRate)
	}
	if total <= 0 {
		return 1
	}
	// Roll in hundredths of a percent, to keep the 22/23 difference.
	ticket := float64(util.RandomUInt(1, uint32(total*100.0))) / 100.0
	for i := range types {
		rate := parseRate(types[i].AppearanceRate)
		if rate <= 0 {
			continue
		}
		if ticket <= rate {
			return uint32(int32(types[i].UnitTypeID))
		}
		ticket -= rate
	}
	return 1
}

// encodeUnitDrop returns the capture of a monster, resolved server-side, or "".
func (a *MissionArchiver) encodeUnitDrop(monsterIdx int, m *packets.BattleMonster) string {
	if m.UnitDropID == 0 || util.RandomUInt(1, 100) > uint32(m.UnitDropChance) {
		return ""
	}
	// Each captured unit receives a rolled type, like a summon (ticket #21); unit_drop_type
	// is no longer read.
	dropType := a.RollUnitType()
	return fmt.Sprintf("%d:0:%d:%d:%d", monsterIdx, m.UnitDropID, m.UnitDropLevel, dropType)
}

// encodeMimicDrop returns a side-group chest, with its possible capture.
func (a *MissionArchiver) encodeMimicDrop(host, group int, m *packets.BattleMonster) string {
	drop := fmt.Sprintf("%d/2/%d", host, group)
	if capture := a.encodeUnitDrop(0, m); capture != "" {
		drop += ":" + capture
	}
	return drop
}

// validTreasureType reports whether a loot type is encodable (1 to 4).
func (a *MissionArchiver) validTreasureType(targetType uint32) bool {
	switch targetType {
	case 1, 2, 3, 4:
		return true
	}
	a.logger().Error(fmt.Sprintf("Unsupported treasure drop target type %d", targetType))
	return false
}

// encodeTreasureDrop returns the chest of a monster, resolved server-side, or "".
func (a *MissionArchiver) encodeTreasureDrop(monsterIdx int, m *packets.BattleMonster) string {
	if len(m.TreasureDrops) == 0 || m.TreasureChestChance == 0 ||
		util.RandomUInt(1, 100) > uint32(m.TreasureChestChance) {
		return ""
	}
	var total uint32
	var drops []*packets.TreasureDrop
	for i := range m.TreasureDrops {
		d := &m.TreasureDrops[i]
		if d.Weight == 0 || d.Amount == 0 || !a.validTreasureType(uint32(d.TargetType)) {
			continue
		}
		if d.TargetType == 4 && d.TargetID == "" {
			continue
		}
		total += uint32(d.Weight)
		drops = append(drops, d)
	}
	if len(drops) == 0 {
		return ""
	}
	roll := util.RandomUInt(1, total)
	for _, d := range drops {
		if roll > uint32(d.Weight) {
			roll -= uint32(d.Weight)
			continue
		}
		// A loot with a range (amount_max) rolls its count here.
		var top uint32
		if d.AmountMax != nil {
			top = uint32(*d.AmountMax)
		}
		amount := uint32(d.Amount)
		if top > amount {
			amount = util.RandomUInt(amount, top)
		}
		if d.TargetType == 4 {
			return fmt.Sprintf("%d/1/%d:%d:%s:%d", monsterIdx, d.TargetType, d.Weight, d.TargetID, amount)
		}
		return fmt.Sprintf("%d/1/%d:%d:%d", monsterIdx, d.TargetType, d.Weight, amount)
	}
	return ""
}

// encodeMissionDropInfo returns all the loot rolled for MissionNumInfo.
func (a *MissionArchiver) encodeMissionDropInfo(record *packets.MissionRecord) string {
	var b strings.Builder
	for stageIdx := range record.Stages {
		stage := &record.Stages[stageIdx]
		stageID := uint32(stageIdx + 1)
		if stageIdx != 0 {
			b.WriteByte('@')
		}
		b.WriteString(strconv.FormatUint(uint64(stageID), 10))
		b.WriteByte('|')

		var unitDrops, treasureDrops string
		for monsterIdx := range stage.BattleMonsters {
			unitDrop := a.encodeUnitDrop(monsterIdx, &stage.BattleMonsters[monsterIdx])
			if unitDrop != "" && unitDrops != "" {
				unitDrops += "-"
			}
			unitDrops += unitDrop

			var treasureDrop string
			mimicHost := false
			if record.MimicChests != nil {
				for i := range *record.MimicChests {
					chest := &(*record.MimicChests)[i]
					if uint32(chest.Stage) != stageID || int(chest.MonsterOrder) != monsterIdx {
						continue
					}
					mimicHost = true
					if chest.Chance != 0 && util.RandomUInt(1, 100) <= uint32(chest.Chance) {
						treasureDrop = a.encodeMimicDrop(monsterIdx, len(record.Stages)+i+1, &chest.Monster)
					}
					break
				}
			}
			if !mimicHost {
				treasureDrop = a.encodeTreasureDrop(monsterIdx, &stage.BattleMonsters[monsterIdx])
			}
			// The rolled Mimic is only decided AFTER an ordinary chest.
			if !mimicHost && treasureDrop != "" && record.RandomMimics != nil &&
				record.RandomMimics.Chance != 0 &&
				util.RandomUInt(1, 100) <= uint32(record.RandomMimics.Chance) {
				pool := record.RandomMimics.Monsters
				selected := util.RandomUInt(0, uint32(len(pool)-1))
				fixedCount := 0
				if record.MimicChests != nil {
					fixedCount = len(*record.MimicChests)
				}
				treasureDrop = a.encodeMimicDrop(monsterIdx, len(record.Stages)+fixedCount+int(selected)+1, &pool[selected])
			}
			if treasureDrop != "" && treasureDrops != "" {
				treasureDrops += "-"
			}
			treasureDrops += treasureDrop
		}

		if unitDrops == "" {
			unitDrops = " "
		}
		if treasureDrops == "" {
			treasureDrops = " "
		}
		b.WriteString(unitDrops)
		b.WriteByte('|')
		b.WriteString(treasureDrops)
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Loading

// forgeAiProblem returns why an overlay ai.json record cannot be used (limits of the
// encoder), or nil.
func forgeAiProblem(ai *packets.AiRecord) *string {
	id := strconv.FormatUint(uint64(ai.ID), 10)
	separator := func(text string) bool { return strings.ContainsAny(text, ":@#") }
	problem := func(s string) *string { return &s }
	if ai.ID == 0 {
		return problem("An AI id must be above 0.")
	}
	if len(ai.Actions) == 0 || len(ai.Actions) > kMaxAiActions {
		return problem("AI " + id + " must have from 1 to " + strconv.Itoa(kMaxAiActions) + " actions.")
	}
	priorities := map[uint32]bool{}
	for i := range ai.Actions {
		act := &ai.Actions[i]
		where := "AI " + id + ", action with priority " + strconv.FormatUint(uint64(act.Priority), 10)
		if priorities[uint32(act.Priority)] {
			return problem("AI " + id + " has two actions with priority " + strconv.FormatUint(uint64(act.Priority), 10) + ".")
		}
		priorities[uint32(act.Priority)] = true
		percent := float64(act.Percent)
		if !(percent >= 0.0 && percent <= 100.0) {
			return problem(where + ": the chance must be from 0 to 100 percent.")
		}
		if act.ActTarget < 1 || act.ActTarget > 4 {
			return problem(where + ": act_target must be from 1 to 4.")
		}
		if len(act.SelfConditions) > 5 {
			return problem(where + ": at most 5 conditions on the enemy itself.")
		}
		if len(act.PartyConditions) > 4 {
			return problem(where + ": at most 4 conditions on the party.")
		}
		if len(act.Action.FlagChanges) > 12 {
			return problem(where + ": at most 12 flag changes.")
		}
		if act.Action.Type == "" {
			return problem(where + ": the action needs a type.")
		}
		bad := separator(act.SearchTerm) || separator(act.Action.Type)
		for _, c := range act.SelfConditions {
			bad = bad || separator(c.Type) || separator(c.Parameter.String())
		}
		for _, c := range act.PartyConditions {
			bad = bad || separator(c.TargetParameter) || separator(c.Type) || separator(c.Parameters)
		}
		if bad {
			return problem(where + ": no text may contain ':', '@' or '#'.")
		}
	}
	return nil
}

func validBossDropPolicy(p *BossDropPolicy) bool {
	if len(p.ChanceByLineRarity) != 9 || p.DropMeritPercent > 100 {
		return false
	}
	for _, c := range p.ChanceByLineRarity {
		if c > 100 {
			return false
		}
	}
	return true
}

// readStrict is forge::readStrict: kStrictOpts read; the error text, or nil.
func readStrict[R any, P util.PacketPtr[R]](h *ForgeHooks, text string, out *R) *string {
	err := packets.UnmarshalWith([]byte(text), P(out), packets.Options{
		ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true,
	})
	if err == nil {
		return nil
	}
	s := h.plainReadError(err, []byte(text))
	return &s
}

// Setup loads mission.json and ai.json from archive_root, then (with balance_root) the
// hand-built overlay, which it then watches: MissionArchiver::setup. The cache must be
// ready (unit_mst, unit_evo_mst, skill_mst…). ctx stops the watching (drogon's timer).
func (a *MissionArchiver) Setup(ctx context.Context, serverObj config.Value, c *cache.ServerCache, opts Options) {
	// A second Setup (tests) first stops the reload started by the previous one: it reads the
	// fields this one is about to rewrite.
	if a.stopOverlay != nil {
		a.stopOverlay()
		a.stopOverlay = nil
	}
	// And forgets what it had read (batch AT6): a battle rejected against the previous tables
	// (its mission was not in them) is reread against the new ones, as at the startup of a new
	// process. On the first Setup, there is nothing to forget.
	a.scanMu.Lock()
	a.seen = nil
	a.scanMu.Unlock()
	a.snapshotMu.Lock()
	a.overlay = nil
	a.snapshotMu.Unlock()
	a.log = opts.logger()
	a.cache = c
	a.forge = opts.Forge
	a.ctx = ctx
	a.base = opts.BaseDir
	a.log.Info("Setting up mission archiver cache. If you see this after initialization, it is a bug.")

	archiveRoot, err := config.IndexString(serverObj, "archive_root")
	if err != nil {
		a.log.Error("Unable to set up mission archiver cache: " + err.Error())
		return
	}
	if archiveRoot == "" {
		a.log.Error("Unable to set up mission archiver cache: archive_root is empty")
		return
	}
	archiveDir := opts.resolve(archiveRoot)

	missions, err := util.LoadJSONSlice[packets.MissionRecord](util.JoinRoot(archiveDir, "mission.json"))
	if err != nil {
		a.log.Error("Unable to set up mission archiver cache: " + err.Error())
		return
	}
	ais, err := util.LoadJSONSlice[packets.AiRecord](util.JoinRoot(archiveDir, "ai.json"))
	if err != nil {
		a.log.Error("Unable to set up mission archiver cache: " + err.Error())
		return
	}

	// A shared Mimic policy, optional.
	a.randomMimics = nil
	if policyPath := util.JoinRoot(archiveDir, "mimic.json"); exists(policyPath) {
		policy, err := util.LoadJSON[packets.RandomMimicChests](policyPath)
		switch {
		case err != nil:
			a.log.Error("Unable to load mimic.json: " + err.Error())
		case validRandomMimics(&policy):
			a.randomMimics = &policy
		default:
			a.log.Error("Invalid mimic.json: random chest substitution disabled")
		}
	}

	// The overlay's ai.json records, before the hand-built battles are checked against the
	// cache. Go extension X23: CheckAIs merges again when the file changes.
	a.aiMu.Lock()
	a.baseAIs = ais
	a.aiFile = ""
	if root := c.ServerConfig().BalanceRoot; root != "" {
		a.aiFile = opts.resolve(root + "/server/archive/ai.json")
	}
	a.aiKey = nil
	if a.aiFile != "" {
		a.aiKey = statKey(a.aiFile)
	}
	a.aiMu.Unlock()
	ais = MergeRecords(&a.forge, a.log, "ai.json", ais, aiID, a.parseAi, forgeAiProblem, false)
	a.setAIs(ais)

	a.missionCache = make(map[MissionID]packets.MissionRecord, len(missions))
	for _, m := range missions {
		a.missionCache[MissionID(m.ID)] = m
	}
	a.log.Info(fmt.Sprintf("Loaded %d mission archive records and %d AI archive records from %s",
		len(a.missionCache), len(a.aiMap()), archiveRoot))

	a.loadVariants(archiveDir)
	a.loadBossDrops(archiveDir)

	// Last: a hand-built battle is checked against the whole AI cache.
	a.setupOverlay()
}

func exists(path string) bool {
	_, err := storage.Stat(path)
	return err == nil
}

// ApplyCaptureFloor is applyCaptureFloor: each capturable monster without authored_capture
// is raised to floor percent (tuning.json capture_floor_pct, ticket #164). Never tutorial
// missions 1 and 2.
func (a *MissionArchiver) ApplyCaptureFloor(mission *packets.MissionRecord, floor uint32) int {
	if mission.ID == 1 || mission.ID == 2 {
		return 0
	}
	raised := 0
	for s := range mission.Stages {
		for m := range mission.Stages[s].BattleMonsters {
			if a.floorMonster(&mission.Stages[s].BattleMonsters[m], floor) {
				raised++
			}
		}
	}
	return raised
}

// floorMonster applies the floor to a monster; true if it was raised.
func (a *MissionArchiver) floorMonster(m *packets.BattleMonster, floor uint32) bool {
	if m.AuthoredCapture != nil && *m.AuthoredCapture {
		return false
	}
	unitID := uint32(m.UnitID)
	if m.UnitDropID != 0 {
		unitID = uint32(m.UnitDropID)
	}
	if unitID == 0 || floor == 0 || uint32(m.UnitDropChance) >= floor {
		return false
	}
	if _, ok := UnitArchiverInstance().Lookup(unitID); !ok {
		return false
	}
	m.UnitDropID = packets.U32Int(unitID)
	m.UnitDropLevel = max(m.UnitDropLevel, 1)
	m.UnitDropChance = packets.U32Int(floor)
	return true
}

// decodeSlotVariants reads std::map<std::string, std::vector<SlotVariant>> (glz::opts{}:
// an unknown key of SlotVariant is an error).
func decodeSlotVariants(data []byte) (*util.SortedMap[string, []SlotVariant], error) {
	out := &util.SortedMap[string, []SlotVariant]{}
	r := util.NewJSONReader(data)
	err := r.Object(func(rawKey []byte) error {
		key, ok := util.UnescapeJSONString(rawKey)
		if !ok {
			return r.UnknownKey()
		}
		var list []SlotVariant
		err := r.Array(func() error {
			var v SlotVariant
			err := r.Object(func(field []byte) error {
				var err error
				switch string(field) {
				case "stage":
					v.Stage, err = r.Uint32()
				case "slot":
					v.Slot, err = r.Uint32()
				case "weight":
					v.Weight, err = r.Uint32()
				case "monster":
					err = r.Packet(&v.Monster)
				default:
					err = r.UnknownKey()
				}
				return err
			})
			list = append(list, v)
			return err
		})
		out.Set(key, list)
		return err
	})
	return out, err
}

// loadVariants reads archive/mission_variants.json (optional) once the archive is cached;
// only the variants whose wave and slot exist are kept.
func (a *MissionArchiver) loadVariants(archiveDir string) {
	a.variants = map[MissionID][]SlotVariant{}
	path := util.JoinRoot(archiveDir, "mission_variants.json")
	if !exists(path) {
		return
	}
	data, err := util.LoadJSONBytes(path)
	var file *util.SortedMap[string, []SlotVariant]
	if err == nil {
		file, err = decodeSlotVariants(data)
		if err != nil {
			err = &util.LoadError{Path: path, Err: err}
		}
	}
	if err != nil {
		a.log.Error("Unable to load mission_variants.json, enemies will not roll: " + err.Error())
		return
	}

	kept, dropped := 0, 0
	for key, variants := range file.All() {
		missionID, n, ec := util.FromCharsUint32(key)
		record, found := a.missionCache[missionID]
		if ec != util.FromCharsOK || n != len(key) || !found {
			dropped += len(variants)
			continue
		}
		var valid []SlotVariant
		for _, variant := range variants {
			stages := record.Stages
			placed := int(variant.Stage) < len(stages) && int(variant.Slot) < len(stages[variant.Stage].BattleMonsters)
			m := &variant.Monster
			if !placed || variant.Weight == 0 || m.ID == 0 || m.Hp == 0 || m.UnitDropChance > 100 || m.Visuals != nil {
				dropped++
				continue
			}
			if _, ok := UnitArchiverInstance().Lookup(uint32(m.UnitID)); !ok {
				dropped++
				continue
			}
			m.Position = stages[variant.Stage].BattleMonsters[variant.Slot].Position
			valid = append(valid, variant)
		}
		util.StableSort(valid, func(x, y SlotVariant) bool {
			if x.Stage != y.Stage {
				return x.Stage < y.Stage
			}
			return x.Slot < y.Slot
		})
		kept += len(valid)
		if len(valid) > 0 {
			a.variants[missionID] = valid
		}
	}
	msg := fmt.Sprintf("Mission variants: %d alternative enemies in %d missions", kept, len(a.variants))
	if dropped != 0 {
		msg += ", " + strconv.Itoa(dropped) + " rejected"
	}
	a.log.Info(msg)
}

// RollVariants is rollVariants: rolls the enemy of each slot that has variants. Hand-built
// battles are served as is.
func (a *MissionArchiver) RollVariants(record *packets.MissionRecord) int {
	variants, found := a.variants[MissionID(record.ID)]
	if !found || a.snapshotContains(MissionID(record.ID)) {
		return 0
	}
	rolled := 0
	for begin := 0; begin < len(variants); {
		end := begin
		var total uint32
		for end < len(variants) && variants[end].Stage == variants[begin].Stage && variants[end].Slot == variants[begin].Slot {
			total += variants[end].Weight
			end++
		}
		ticket := util.RandomUInt(1, total)
		for i := begin; i < end; i++ {
			if ticket > variants[i].Weight {
				ticket -= variants[i].Weight
				continue
			}
			stage := atIndex(record.Stages, int(variants[i].Stage))
			*atIndex(stage.BattleMonsters, int(variants[i].Slot)) = util.DeepCopy(variants[i].Monster)
			rolled++
			break
		}
		begin = end
	}
	return rolled
}

// atIndex is std::vector::at: panics std::out_of_range out of bounds.
func atIndex[T any](s []T, i int) *T {
	if i < 0 || i >= len(s) {
		util.Throw(util.OutOfRange, fmt.Sprintf("vector::_M_range_check: __n (which is %d) >= this->size() (which is %d)", i, len(s)))
	}
	return &s[i]
}

// lowerTrimmed returns the text without blanks at the ends, in lowercase, Latin-1 letters
// (UTF-8 C3 80..C3 BF) folded to ASCII ("Natalamé" = "natalame").
func lowerTrimmed(text string) string {
	for len(text) > 0 && util.IsSpace(text[0]) {
		text = text[1:]
	}
	for len(text) > 0 && util.IsSpace(text[len(text)-1]) {
		text = text[:len(text)-1]
	}
	const latin1Fold = "AAAAAAACEEEEIIIIDNOOOOO*OUUUUYTs" +
		"aaaaaaaceeeeiiiidnooooo/ouuuuyty"
	out := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == 0xC3 && i+1 < len(text) {
			if next := text[i+1]; next >= 0x80 && next <= 0xBF {
				out = append(out, util.ToLower(latin1Fold[next-0x80]))
				i++
				continue
			}
		}
		out = append(out, util.ToLower(c))
	}
	return string(out)
}

// forEachBoss visits the monsters of boss waves that have at least half the HP of the
// strongest of their wave; the others are minions.
func forEachBoss(record *packets.MissionRecord, fn func(m *packets.BattleMonster)) {
	for s := range record.Stages {
		stage := &record.Stages[s]
		if !stage.IsBoss {
			continue
		}
		var top uint64
		for i := range stage.BattleMonsters {
			top = max(top, uint64(stage.BattleMonsters[i].Hp))
		}
		for i := range stage.BattleMonsters {
			m := &stage.BattleMonsters[i]
			if m.Hp != 0 && uint64(m.Hp)*2 >= top {
				fn(m)
			}
		}
	}
}

// decodeBossDropPolicy reads BossDropPolicy (glz::opts{}) starting from p.
func decodeBossDropPolicy(data []byte, p *BossDropPolicy) error {
	r := util.NewJSONReader(data)
	return r.Object(func(field []byte) error {
		var err error
		switch string(field) {
		case "chance_by_line_rarity":
			var list []uint32
			err = r.Array(func() error {
				v, err := r.Uint32()
				list = append(list, v)
				return err
			})
			if list == nil {
				list = []uint32{}
			}
			p.ChanceByLineRarity = list
		case "drop_merit_percent":
			p.DropMeritPercent, err = r.Uint32()
		case "note":
			p.Note, err = r.String()
		default:
			err = r.UnknownKey()
		}
		return err
	})
}

// loadBossDrops reads archive/boss_drops.json (defaults if it is missing or invalid) and
// builds the evolution lines. After ServerCache::Setup (unit tables).
func (a *MissionArchiver) loadBossDrops(archiveDir string) {
	a.bossDrops = DefaultBossDropPolicy()
	// The overlay first, strictly: if rejected, it is reported and the image file is read
	// as always.
	fromForge := false
	if a.forge.ReadFileOverlay != nil {
		if overlay, ok := a.forge.ReadFileOverlay("boss_drops.json"); ok {
			policy := DefaultBossDropPolicy()
			why := ""
			missing, isMissing := "", false
			if a.forge.MissingTopKey != nil {
				missing, isMissing = a.forge.MissingTopKey(overlay.Bytes, []string{"chance_by_line_rarity", "drop_merit_percent"})
			}
			if isMissing {
				why = missing
			} else if err := decodeBossDropPolicy(overlay.Bytes, &policy); err != nil {
				why = "The file does not read: " + a.forge.plainReadError(err, overlay.Bytes)
			} else if !validBossDropPolicy(&policy) {
				why = "chance_by_line_rarity must list 9 chances from 0 to 100, and drop_merit_percent must be from 0 to 100."
			}
			if why == "" {
				a.bossDrops = policy
				fromForge = true
			}
			if a.forge.RecordFileOverlay != nil {
				a.forge.RecordFileOverlay("boss_drops.json", overlay.Sha256, why == "", why)
			}
		}
	}
	policyPath := util.JoinRoot(archiveDir, "boss_drops.json")
	if !fromForge && exists(policyPath) {
		policy := DefaultBossDropPolicy()
		data, err := util.LoadJSONBytes(policyPath)
		if err == nil {
			if err = decodeBossDropPolicy(data, &policy); err != nil {
				err = &util.LoadError{Path: policyPath, Err: err}
			}
		}
		switch {
		case err != nil:
			a.log.Error("Unable to load boss_drops.json, using the defaults: " + err.Error())
		case validBossDropPolicy(&policy):
			a.bossDrops = policy
		default:
			a.log.Error("Invalid boss_drops.json (9 chances of 0-100, drop_merit_percent 0-100): using the defaults")
		}
	}

	type form struct {
		rarity, kind int32
		name         string
	}
	forms := map[uint32]form{}
	for _, row := range a.cache.UnitMst() {
		forms[uint32(int32(row.ID))] = form{int32(row.Rarity), int32(row.Kind), lowerTrimmed(row.UnitName)}
	}
	next := map[uint32]uint32{}
	prev := map[uint32][]uint32{}
	for _, row := range a.cache.UnitEvoMst() {
		from, to := uint32(int32(row.UnitID)), uint32(int32(row.EvoUnitID))
		_, okFrom := forms[from]
		_, okTo := forms[to]
		if !okFrom || !okTo {
			continue
		}
		if _, dup := next[from]; dup {
			continue
		}
		next[from] = to
		prev[to] = append(prev[to], from)
	}

	a.bossLines = map[uint32]bossLine{}
	for unitID, f := range forms {
		if f.kind != 0 {
			continue // farm units keep their own loot
		}
		// All forms before and after this one; the set avoids cycles.
		var line util.SortedSet[uint32]
		line.Insert(unitID)
		open := []uint32{unitID}
		for len(open) > 0 {
			at := open[len(open)-1]
			open = open[:len(open)-1]
			for _, from := range prev[at] {
				if line.Insert(from) {
					open = append(open, from)
				}
			}
		}
		for at := unitID; ; {
			to, ok := next[at]
			if !ok || !line.Insert(to) {
				break
			}
			at = to
		}

		var boss bossLine
		baseRarity, topRarity := int32(2147483647), int32(0)
		for _, id := range line.Values() {
			fm := forms[id]
			topRarity = max(topRarity, fm.rarity)
			if fm.kind == 0 && fm.rarity < baseRarity { // increasing ids: equality keeps the smallest
				baseRarity = fm.rarity
				boss.base = id
			}
			boss.names = append(boss.names, fm.name)
		}
		if boss.base == 0 || topRarity < 1 || int(topRarity) >= len(a.bossDrops.ChanceByLineRarity) ||
			!UnitArchiverInstance().Contains(boss.base) {
			continue
		}
		// Every evolution line is kept, even at 0%: tuning.json can raise it.
		boss.topRarity = uint32(topRarity)
		a.bossLines[unitID] = boss
	}

	slots := 0
	for id, record := range a.missionCache {
		if id == 1 || id == 2 {
			continue
		}
		forEachBoss(&record, func(m *packets.BattleMonster) {
			if (m.UnitDropID == 0 || m.UnitDropChance == 0) && a.bossLine(m) != nil {
				slots++
			}
		})
	}
	var chances strings.Builder
	for rarity := 1; rarity < len(a.bossDrops.ChanceByLineRarity); rarity++ {
		if chances.Len() > 0 {
			chances.WriteByte(' ')
		}
		fmt.Fprintf(&chances, "%d:%d%%", rarity, a.bossDrops.ChanceByLineRarity[rarity])
	}
	a.log.Info(fmt.Sprintf("Boss drops: %d units can drop their base form; %d archive boss slots; chance by line top rarity %s; dropped copies trade in at %d%% Merit",
		len(a.bossLines), slots, chances.String(), a.bossDrops.DropMeritPercent))
}

// bossChance returns the chance of an evolution line that peaks at rarity (tuning.json,
// otherwise boss_drops.json).
func (a *MissionArchiver) bossChance(rarity uint32) uint32 {
	if int(rarity) >= len(a.bossDrops.ChanceByLineRarity) {
		return 0
	}
	tune := a.forge.tuning()
	if int(rarity) < len(tune.BossDropPct) && tune.BossDropPct[rarity] != nil {
		return *tune.BossDropPct[rarity]
	}
	return a.bossDrops.ChanceByLineRarity[rarity]
}

// BossDropPolicy returns the loaded policy.
func (a *MissionArchiver) BossDropPolicy() *BossDropPolicy { return &a.bossDrops }

// BossDropMeritPercent returns what a captured copy yields, in percent (tuning.json
// boss_drop_merit_pct, otherwise the policy).
func (a *MissionArchiver) BossDropMeritPercent() uint32 {
	if p := a.forge.tuning().BossDropMeritPct; p != nil {
		return *p
	}
	return a.bossDrops.DropMeritPercent
}

// bossLine returns the evolution line of a boss drawn as m, or nil if it can drop nothing
// (a double — "Thief Leon's Double" — is not the unit).
func (a *MissionArchiver) bossLine(m *packets.BattleMonster) *bossLine {
	if m.Visuals != nil {
		return nil
	}
	line, ok := a.bossLines[uint32(m.UnitID)]
	if !ok {
		return nil
	}
	if slices.Contains(line.names, lowerTrimmed(m.Name)) {
		return &line
	}
	return nil
}

// ApplyBossDrops is applyBossDrops: the capture of the base form for the bosses of this
// battle. Neither hand-built battles nor missions 1 and 2.
func (a *MissionArchiver) ApplyBossDrops(record *packets.MissionRecord) int {
	if record.ID == 1 || record.ID == 2 || a.snapshotContains(MissionID(record.ID)) {
		return 0
	}
	given := 0
	forEachBoss(record, func(m *packets.BattleMonster) {
		if m.UnitDropID != 0 && m.UnitDropChance != 0 {
			return // an attested capture (#47) stays as is
		}
		line := a.bossLine(m)
		if line == nil || a.bossChance(line.topRarity) == 0 {
			return
		}
		m.UnitDropID = packets.U32Int(line.base)
		m.UnitDropLevel = 1
		m.UnitDropType = 0 // encodeUnitDrop rolls the type
		m.UnitDropChance = packets.U32Int(a.bossChance(line.topRarity))
		m.AuthoredCapture = packets.Ptr(true)
		given++
	})
	return given
}

// HandBuilt reports whether the hand-built overlay serves this mission.
func (a *MissionArchiver) HandBuilt(missionID MissionID) bool { return a.snapshotContains(missionID) }

// Archived reports whether a record exists (archive or overlay), without copy or log.
func (a *MissionArchiver) Archived(missionID MissionID) bool {
	if _, ok := a.missionCache[missionID]; ok {
		return true
	}
	return a.snapshotContains(missionID)
}

// Lookup returns a copy of the served record (the hand-built overlay before the archive),
// Mimic policy applied; false, with an error in the log, if it is missing. Never any disk
// access.
func (a *MissionArchiver) Lookup(missionID MissionID) (packets.MissionRecord, bool) {
	var record packets.MissionRecord
	if hit, ok := a.snapshot()[missionID]; ok {
		record = util.DeepCopy(*hit)
	} else if rec, ok := a.missionCache[missionID]; ok {
		record = util.DeepCopy(rec)
	} else {
		a.logger().Error(fmt.Sprintf("Unable to find mission archive record %d", missionID))
		return packets.MissionRecord{}, false
	}
	a.applyMimicPolicy(&record)
	return record, true
}

// applyMimicPolicy merges the shared pool of mimic.json into a record that has chests and
// no random_mimics of its own.
func (a *MissionArchiver) applyMimicPolicy(record *packets.MissionRecord) {
	if record.RandomMimics != nil || a.randomMimics == nil || a.randomMimics.Chance == 0 {
		return
	}
	hasChests := false
	for s := range record.Stages {
		for _, m := range record.Stages[s].BattleMonsters {
			hasChests = hasChests || (m.TreasureChestChance != 0 && len(m.TreasureDrops) > 0)
		}
	}
	if !hasChests {
		return
	}

	selected := packets.RandomMimicChests{Chance: a.randomMimics.Chance}
	for c := range a.randomMimics.Monsters {
		candidate := &a.randomMimics.Monsters[c]
		var existing *packets.BattleMonster
		for s := range record.Stages {
			for i := range record.Stages[s].BattleMonsters {
				if existing == nil && record.Stages[s].BattleMonsters[i].UnitID == candidate.UnitID {
					existing = &record.Stages[s].BattleMonsters[i]
				}
			}
		}
		if existing != nil {
			// The stats of the battle, the capture policy of the catalogue.
			m := util.DeepCopy(*existing)
			m.UnitDropID = candidate.UnitDropID
			m.UnitDropLevel = candidate.UnitDropLevel
			m.UnitDropType = candidate.UnitDropType
			m.UnitDropChance = candidate.UnitDropChance
			m.TreasureChestChance = 0
			m.TreasureDrops = nil
			selected.Monsters = append(selected.Monsters, m)
		}
	}
	if len(selected.Monsters) == 0 {
		selected.Monsters = append(selected.Monsters, util.DeepCopy(a.randomMimics.Monsters[0]))
	}
	record.RandomMimics = &selected
}

// ---------------------------------------------------------------------------
// MissionStart blocks

// PopulatePacketAIMst is populatePacket(record, std::vector<AiMst>&): the AI rows of each
// ai_id of the described monsters, increasing ids.
func (a *MissionArchiver) PopulatePacketAIMst(record *packets.MissionRecord, msts *[]packets.AIMst) bool {
	var ids util.SortedSet[uint32]
	for _, monsters := range describedMonsters(record) {
		for i := range monsters {
			ids.Insert(uint32(monsters[i].AiID))
		}
	}
	if ids.Empty() {
		a.logger().Error(fmt.Sprintf("Unable to populate AI MST rows: mission %d does not reference any AI", record.ID))
		return false
	}
	*msts = (*msts)[:0]
	cache := a.aiMap()
	for _, id := range ids.Values() {
		ai, ok := cache[id]
		if !ok {
			a.logger().Error(fmt.Sprintf("Unable to populate AI MST rows: missing AI archive record %d", id))
			return false
		}
		if len(ai.Actions) == 0 {
			a.logger().Error(fmt.Sprintf("Unable to populate AI MST rows: AI archive record %d has no actions", id))
			return false
		}
		appendAiRows(&ai, msts)
	}
	return true
}

// UnitAiRows is unitAiRows: the AI rows of each ai_id of unit_mst, for battles where the
// units act on their own (Arena).
func (a *MissionArchiver) UnitAiRows() []packets.AIMst {
	var ids util.SortedSet[uint32]
	for _, unit := range a.cache.UnitMst() {
		if unit.AiID > 0 {
			ids.Insert(uint32(int32(unit.AiID)))
		}
	}
	var msts []packets.AIMst
	cache := a.aiMap()
	for _, id := range ids.Values() {
		ai, ok := cache[id]
		if !ok || len(ai.Actions) == 0 {
			a.logger().Warn(fmt.Sprintf("Unit AI %d has no AI archive record: units with it never cast a BB", id))
			continue
		}
		appendAiRows(&ai, &msts)
	}
	return msts
}

// appendAiRows appends the rows of an AI, in the order the client evaluates them.
func appendAiRows(record *packets.AiRecord, msts *[]packets.AIMst) {
	for i := range record.Actions {
		action := &record.Actions[i]
		*msts = append(*msts, packets.AIMst{
			AiID:       packets.U32Str(record.ID),
			Priority:   packets.U32Str(action.Priority),
			Name:       record.Name,
			Conditions: encodeAIConditions(action),
			ActTarget:  packets.U32Str(action.ActTarget),
			SearchTerm: action.SearchTerm,
			Action:     encodeAIAction(&action.Action),
			Percent:    packets.F32Str(action.Percent),
		})
	}
}

// monsterSkillList returns BattleMonster.skills for MonsterMst.monster_skill_id
// ("id[:1]@…", BattleUnit::setUnitSkill).
func monsterSkillList(m *packets.BattleMonster) string {
	if m.Skills == nil || len(*m.Skills) == 0 {
		return ""
	}
	var b strings.Builder
	for _, skill := range *m.Skills {
		if b.Len() > 0 {
			b.WriteByte('@')
		}
		b.WriteString(strconv.FormatUint(uint64(skill.SkillID), 10))
		if skill.ShowName {
			b.WriteString(":1")
		}
	}
	return b.String()
}

// monsterAilmentResists returns BattleMonster.ailment_resists for
// MonsterMst.bad_state_resists (six percentages).
func monsterAilmentResists(m *packets.BattleMonster) string {
	if m.AilmentResists == nil {
		return "0:0:0:0:0:0"
	}
	r := m.AilmentResists
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d", r.Poison, r.Weak, r.Sick, r.Injury, r.Curse, r.Paralysis)
}

// PopulatePacketMonsterMst is populatePacket(record, std::vector<MonsterMst>&), script
// monsters included.
func (a *MissionArchiver) PopulatePacketMonsterMst(record *packets.MissionRecord, msts *[]packets.MonsterMst) bool {
	if !a.validScriptMonsters(record) {
		return false
	}
	*msts = (*msts)[:0]
	for _, monsters := range describedMonsters(record) {
		for i := range monsters {
			m := &monsters[i]
			// A special monster (boss) carries its own visuals: its unit_id must NOT resolve
			// client-side.
			visuals := m.Visuals
			var unit *packets.UnitRecord
			if visuals == nil {
				rec, ok := UnitArchiverInstance().Lookup(uint32(m.UnitID))
				if !ok {
					a.logger().Error(fmt.Sprintf("Unable to populate monster MST rows: missing unit archive record %d for mission %d", m.UnitID, record.ID))
					return false
				}
				unit = &rec
			} else if visuals.ImgA == "" || visuals.AnmCgg == "" {
				a.logger().Error(fmt.Sprintf("Unable to populate monster MST rows: monster %d in mission %d has visuals but img_a or anm_cgg is empty", m.ID, record.ID))
				return false
			}

			row := packets.MonsterMst{
				MonsterID: packets.U32Str(m.ID),
				// The fallback name when MST_MONSTERS_<id>_NAME is missing.
				BaseName:        m.Name,
				Hp:              packets.U32Str(m.Hp),
				Atk:             packets.U32Str(m.Atk),
				Def:             packets.U32Str(m.Def),
				AiID:            packets.U32Str(m.AiID),
				MaxActCount:     packets.U32Str(m.ActMax),
				MinActCount:     packets.U32Str(m.ActMin),
				ActRate:         100,
				MonsterSkillID:  monsterSkillList(m),
				BadStateResists: monsterAilmentResists(m),
				MaxZelDrop:      packets.U32Str(m.ZelMaxDrop),
				ZelDropCount:    packets.U32Str(m.ZelDropCount),
				MaxKarmaDrop:    packets.U32Str(m.KarmaMaxDrop),
				KarmaDropCount:  packets.U32Str(m.KarmaDropCount),
				MoveOffset:      "0,0",
				DebuffResist:    "0,0,0",
				Wait:            packets.I32Str(m.Wait),
			}
			if m.ActRate != nil {
				row.ActRate = packets.F32Str(*m.ActRate)
			}
			if m.PassiveProcs != nil {
				row.PassiveProcessID = *m.PassiveProcs
			}
			if m.PassiveParams != nil {
				row.PassiveProcessParam = *m.PassiveParams
			}
			if visuals != nil {
				row.Element = packets.U32Str(visuals.Element)
				row.EffectFrame = visuals.EffectFrame
				row.DamageFrame = visuals.DamageFrame
				row.DropCheckCount = packets.U32Str(visuals.DropCheckCount)
				row.ImgA = visuals.ImgA
				row.AnmCgg = visuals.AnmCgg
				// The WRITTEN id, the one that must fail client-side.
				row.UnitID = packets.U32Str(m.UnitID)
				row.MoveSpeed = packets.I32Str(visuals.MoveSpeed)
				row.AttackMoveType = packets.I32Str(visuals.AttackMoveType)
				row.BackMoveType = packets.I32Str(visuals.BackMoveType)
				row.AfterImage = packets.I32Str(visuals.AfterImage)
				row.SkillMoveType = packets.I32Str(visuals.SkillMoveType)
				row.HpDispPos = visuals.HpDispPos
				row.CursorDispPos = visuals.CursorDispPos
			} else {
				row.Element = packets.U32Str(unit.Element)
				row.EffectFrame = unit.EffectFrame
				row.DamageFrame = unit.DamageFrame
				row.DropCheckCount = packets.U32Str(unit.DropCheckCount)
				row.UnitID = packets.U32Str(unit.ID)
				row.MoveSpeed = packets.I32Str(unit.MoveSpeed)
				row.AttackMoveType = packets.I32Str(unit.AttackMoveType)
				row.BackMoveType = packets.I32Str(unit.BackMoveType)
				row.AfterImage = packets.I32Str(unit.AfterImage)
				row.SkillMoveType = packets.I32Str(unit.SkillMoveType)
				row.CursorDispPos = unit.CursorDispPos
			}
			*msts = append(*msts, row)
		}
	}
	if len(*msts) == 0 {
		a.logger().Error(fmt.Sprintf("Unable to populate monster MST rows: mission %d has no monsters", record.ID))
		return false
	}
	return true
}

// cgsSlot designates an animation of MonsterVisuals.
type cgsSlot int

const (
	cgsIdle cgsSlot = iota
	cgsMove
	cgsAtk
	cgsSkill
)

func (s cgsSlot) of(v *packets.MonsterVisuals) string {
	switch s {
	case cgsIdle:
		return v.CgsIdle
	case cgsMove:
		return v.CgsMove
	case cgsAtk:
		return v.CgsAtk
	}
	return v.CgsSkill
}

// kSlots gives, for each animation type, the fallback order when the animation is not
// written (a missing row makes the client read a folder).
var kSlots = []struct {
	cgsType    uint32
	preference [4]cgsSlot
}{
	{1, [4]cgsSlot{cgsIdle, cgsAtk, cgsSkill, cgsMove}},
	{2, [4]cgsSlot{cgsMove, cgsIdle, cgsAtk, cgsSkill}},
	{3, [4]cgsSlot{cgsAtk, cgsSkill, cgsIdle, cgsMove}},
	{4, [4]cgsSlot{cgsSkill, cgsAtk, cgsIdle, cgsMove}},
}

// PopulatePacketMonsterCgsMst is populatePacket(record,
// std::optional<std::vector<MonsterCgsMst>>&): nil (block absent) without a special monster.
func (a *MissionArchiver) PopulatePacketMonsterCgsMst(record *packets.MissionRecord, msts **[]packets.MonsterCgsMst) bool {
	var rows []packets.MonsterCgsMst
	for _, monsters := range describedMonsters(record) {
		for i := range monsters {
			m := &monsters[i]
			if m.Visuals == nil {
				continue
			}
			for _, slot := range kSlots {
				pick := ""
				for _, p := range slot.preference {
					if v := p.of(m.Visuals); v != "" {
						pick = v
						break
					}
				}
				if pick == "" {
					a.logger().Error(fmt.Sprintf("Unable to populate monster cgs rows: monster %d in mission %d has visuals but no cgs file", m.ID, record.ID))
					return false
				}
				rows = append(rows, packets.MonsterCgsMst{
					MonsterID: packets.U32Str(m.ID),
					CgsType:   packets.U32Str(slot.cgsType),
					AnmCgs:    pick,
				})
			}
		}
	}
	if len(rows) == 0 {
		*msts = nil
	} else {
		*msts = &rows
	}
	return true
}

// PopulatePacketSkillMst is populatePacket(record,
// std::optional<std::vector<SkillMst>>&): the skill_mst rows of the battle skills
// (ToZj4zyn "0") of the monsters, which the client forgets at each home screen; nil without
// such a skill.
func (a *MissionArchiver) PopulatePacketSkillMst(record *packets.MissionRecord, msts **[]packets.SkillMst) bool {
	a.skillOnce.Do(func() {
		a.skillIndex = map[int32]*packets.SkillMst{}
		skills := a.cache.SkillMst()
		for i := range skills {
			if _, dup := a.skillIndex[int32(skills[i].ID)]; !dup {
				a.skillIndex[int32(skills[i].ID)] = &skills[i]
			}
		}
	})

	var rows []packets.SkillMst
	seen := map[int32]bool{}
	for _, monsters := range describedMonsters(record) {
		for i := range monsters {
			m := &monsters[i]
			if m.Skills == nil {
				continue
			}
			for _, skill := range *m.Skills {
				id := int32(uint32(skill.SkillID))
				if seen[id] {
					continue
				}
				seen[id] = true
				row, ok := a.skillIndex[id]
				if !ok {
					a.logger().Error(fmt.Sprintf("Unable to populate battle skill rows: monster %d in mission %d uses skill %d, which skill_mst.json does not have", m.ID, record.ID, id))
					return false
				}
				if row.Permanent == "0" {
					rows = append(rows, util.DeepCopy(*row))
				}
			}
		}
	}
	if len(rows) == 0 {
		*msts = nil
	} else {
		*msts = &rows
	}
	return true
}

// PopulatePacketBattleMonsterGroupMst is populatePacket(record,
// std::vector<BattleMonsterGroupMst>&): waves and chest groups.
func (a *MissionArchiver) PopulatePacketBattleMonsterGroupMst(record *packets.MissionRecord, msts *[]packets.BattleMonsterGroupMst) bool {
	*msts = (*msts)[:0]
	for stageIdx, monsters := range missionMonsterGroups(record) {
		stageID := uint32(stageIdx + 1)
		for monsterIdx := range monsters {
			m := &monsters[monsterIdx]
			// The client does not resolve captures with this field (that is MissionNumInfo):
			// it only says which resources to load.
			unitDrop := "0:0:0:0"
			if m.UnitDropID != 0 && m.UnitDropChance != 0 {
				unitDrop = fmt.Sprintf("0:%d:0:0", m.UnitDropID)
			}
			*msts = append(*msts, packets.BattleMonsterGroupMst{
				BattleMonsterGroupID: packets.U32Str(stageID),
				MonsterID:            packets.U32Str(m.ID),
				GroupOrder:           packets.U32Str(monsterIdx),
				Position:             m.Position,
				UnitDrop:             unitDrop,
			})
		}
	}
	if len(*msts) == 0 {
		a.logger().Error(fmt.Sprintf("Unable to populate battle monster group MST rows: mission %d has no monsters", record.ID))
		return false
	}
	return true
}

// PopulatePacketBattleGroupMst is populatePacket(record,
// std::vector<BattleGroupMst>&): one row per wave.
func (a *MissionArchiver) PopulatePacketBattleGroupMst(record *packets.MissionRecord, msts *[]packets.BattleGroupMst) bool {
	if len(record.Stages) == 0 {
		a.logger().Error(fmt.Sprintf("Unable to populate battle group MST rows: mission %d has no stages", record.ID))
		return false
	}
	*msts = (*msts)[:0]
	for stageIdx := range record.Stages {
		stage := &record.Stages[stageIdx]
		stageID := packets.U32Str(stageIdx + 1)
		*msts = append(*msts, packets.BattleGroupMst{
			BattleGroupID:        stageID,
			BattleMonsterGroupID: stageID,
			MissionID:            packets.U32Str(record.ID),
			BattleOrder:          stageID,
			FirstAttackRate:      packets.U32Str(stage.FirstAttackRate),
			BossFlag:             packets.BoolStr(stage.IsBoss),
		})
	}
	return true
}

// PopulatePacketMissionNumInfo is populatePacket(record, MissionNumInfo&): the serial
// number and the rolled loot.
func (a *MissionArchiver) PopulatePacketMissionNumInfo(record *packets.MissionRecord, mst *packets.MissionNumInfo) bool {
	if !a.validMimicChests(record) {
		return false
	}
	mst.SerialID = packets.U32Str(record.ID)
	mst.DropInfo = a.encodeMissionDropInfo(record)
	return true
}
