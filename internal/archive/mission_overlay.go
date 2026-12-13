package archive

// Port of archive/MissionOverlay.cpp: the hand-built battles,
// <balance_root>/server/missions/<mission id>.json. Each file holds ONE MissionRecord (the
// shape of an element of archive/mission.json) and replaces (or adds) the archive record as
// long as it is there. The folder is reloaded every 2 s; Lookup and Archived never read the
// disk, but an immutable snapshot that a pass replaces in one go. A file is only served
// after all the checks MissionStart and MissionEnd depend on, up to a dry run of the seven
// MissionStart blocks.

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

// Watch settings.
const (
	kPollInterval      = 2 * time.Second
	kMaxParsesPerPass  = 200 // a big change spreads over several passes
	kMaxFileBytes      = 4 << 20
	kMaxStages         = 30
	kMaxEnemiesPerWave = 6          // the client layouts stop at 6
	kMaxWireInt        = 2147483647 // hp, read as int32 by the client
	kMaxTreasureRows   = 64         // 64 rows x weight 1000 do not overflow the u32 sum
	kMaxTreasureWeight = 1000
	kMaxTreasureAmount = 1_000_000
	kMaxTreasureItems  = 9_999
	kMaxReward         = 100_000_000 // MissionEnd adds zel and karma as u32
	kMaxDropSize       = 1_000_000
	kMaxDropCount      = 30
)

// kReservedIDs are never replaceable (the tutorial, the fallback template of any missing
// battle, the simulator's punching bag).
var kReservedIDs = []uint32{1, 2, 10, 6000000}

// fileKey is the state of a file at the time it was read; a new inode, a different size,
// mtime or ctime signal other bytes. In an S3 bucket, the (hashed) ETag stands in for the
// inode.
type fileKey struct {
	ino     uint64
	size    int64
	mtimeNs int64
	ctimeNs int64
}

// statKeyOf returns keyOf, or for an S3 object the size, the date and the ETag.
func statKeyOf(st fs.FileInfo) *fileKey {
	if etag := storage.ETag(st); etag != "" {
		h := fnv.New64a()
		_, _ = h.Write([]byte(etag))
		return &fileKey{ino: h.Sum64(), size: st.Size(), mtimeNs: st.ModTime().UnixNano()}
	}
	return keyOf(st)
}

// listing holds the well-named files of the folder; nil when their stat failed this pass
// (neither reread nor taken as removed).
type listing map[string]*fileKey

// scanResult is what a pass did.
type scanResult struct {
	accepted, rejected, removed int
}

func (t *scanResult) add(p scanResult) {
	t.accepted += p.accepted
	t.rejected += p.rejected
	t.removed += p.removed
}

// overlayRefs holds the reference tables of a record, built once at startup.
type overlayRefs struct {
	missionEnergy map[uint32]int32 // mission_mst id -> energy_use
	itemIDs       map[uint32]bool  // item_mst
	unitMaxLv     map[uint32]int32 // unit_mst, overlays applied
}

// errnoText is std::error_code(err, generic_category()).message() (strerror text,
// capitalised initial).
func errnoText(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		s := errno.Error()
		if s != "" {
			return strings.ToUpper(s[:1]) + s[1:]
		}
	}
	return err.Error()
}

// statKey is ::stat (links followed).
func statKey(path string) *fileKey {
	st, err := storage.Stat(path)
	if err != nil {
		return nil
	}
	return statKeyOf(st)
}

// readOverlayFile reads a file through ONE descriptor, so that key describes the bytes
// read; nil with an empty why: it disappeared since the listing.
func readOverlayFile(path string, key *fileKey, why *string) []byte {
	// O_NONBLOCK: a FIFO named like a file must not block.
	f, err := storage.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			*why = "cannot open it: " + errnoText(err)
		}
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		*why = "cannot stat it: " + errnoText(err)
		return nil
	}
	*key = *statKeyOf(st)
	if !st.Mode().IsRegular() {
		*why = "not a regular file"
		return nil
	}
	if key.size > kMaxFileBytes {
		*why = fmt.Sprintf("%d bytes, at most %d are read", key.size, kMaxFileBytes)
		return nil
	}
	text := make([]byte, key.size)
	got := 0
	for got < len(text) {
		n, err := f.Read(text[got:])
		got += n
		if errors.Is(err, io.EOF) || (err == nil && n == 0) {
			break // shrunk during reading: its new key brings it back
		}
		if err != nil {
			*why = "cannot read it: " + errnoText(err)
			return nil
		}
	}
	return text[:got]
}

// overlayID returns the mission id of a well-named file, "<id>.json" without sign or
// leading zero.
func overlayID(name string) (uint32, bool) {
	const ext = ".json"
	if len(name) <= len(ext) || !strings.HasSuffix(name, ext) {
		return 0, false
	}
	stem := name[:len(name)-len(ext)]
	id, n, ec := util.FromCharsUint32(stem)
	if ec != util.FromCharsOK || n != len(stem) || strconv.FormatUint(uint64(id), 10) != stem {
		return 0, false
	}
	return id, true
}

// listOverlay lists the folder: if absent, it gives an empty listing; any other error
// abandons the pass. Hidden files (.<name>.XXXX of a writer) are skipped, the other
// misnamed ones reported.
func listOverlay(dir string, misnamed map[string]bool) (listing, string) {
	out := listing{}
	entries, err := storage.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, ""
		}
		return out, fmt.Sprintf("cannot list %s: %s", dir, errnoText(err))
	}
	for _, e := range entries {
		name := e.Name()
		if name == "" || name[0] == '.' {
			continue
		}
		if _, ok := overlayID(name); !ok {
			misnamed[name] = true
			continue
		}
		out[name] = statKey(filepath.Join(dir, name))
	}
	return out, ""
}

// listingChanged reports a file that is new, changed or gone since it was read.
func listingChanged(l listing, seen map[string]fileKey) bool {
	for name := range seen {
		if _, ok := l[name]; !ok {
			return true
		}
	}
	for name, key := range l {
		s, ok := seen[name]
		if key != nil && (!ok || s != *key) {
			return true
		}
	}
	return false
}

// reportMisnamed warns once per misnamed file, as long as it remains.
func (a *MissionArchiver) reportMisnamed(now map[string]bool) {
	names := slices.Sorted(maps.Keys(now))
	for _, name := range names {
		if !a.misnamed[name] {
			a.logger().Warn("balance: ignoring server/missions/" + name + " (only files named <mission id>.json are read)")
		}
	}
	a.misnamed = now
}

// ---------------------------------------------------------------------------
// Checks (no I/O)

func digits(text string) bool {
	if text == "" {
		return false
	}
	for i := 0; i < len(text); i++ {
		if !util.IsDigit(text[i]) {
			return false
		}
	}
	return true
}

// validPosition checks "x:y", the only form of BattleMonsterGroupMst.position.
func validPosition(position string) bool {
	colon := strings.IndexByte(position, ':')
	return colon >= 0 && digits(position[:colon]) && digits(position[colon+1:])
}

// knownItem checks a simple decimal item id (no sign, no leading zero) present in
// item_mst, as MissionEnd rereads it.
func knownItem(text string, refs *overlayRefs) bool {
	id, n, ec := util.FromCharsUint32(text)
	return ec == util.FromCharsOK && n == len(text) && digits(text) && text[0] != '0' && refs.itemIDs[id]
}

func prefix(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func problem(format string, args ...any) *string {
	s := fmt.Sprintf(format, args...)
	return &s
}

// treasureProblem checks the chest rules (RandomUInt(1, 0) throws when the sum of the
// weights overflows).
func treasureProblem(m *packets.BattleMonster, refs *overlayRefs) *string {
	if m.TreasureChestChance > 100 {
		return problem("treasure_chest_chance %d is above 100", m.TreasureChestChance)
	}
	if len(m.TreasureDrops) > kMaxTreasureRows {
		return problem("%d treasure rows, at most %d", len(m.TreasureDrops), kMaxTreasureRows)
	}
	for i := range m.TreasureDrops {
		d := &m.TreasureDrops[i]
		if d.TargetType < 1 || d.TargetType > 4 {
			return problem("treasure target_type %d (1-4)", d.TargetType)
		}
		if d.Weight < 1 || d.Weight > kMaxTreasureWeight {
			return problem("treasure weight %d (1-%d)", d.Weight, kMaxTreasureWeight)
		}
		maxAmount := uint32(kMaxTreasureAmount)
		if d.TargetType == 4 {
			maxAmount = kMaxTreasureItems
		}
		if d.Amount < 1 || uint32(d.Amount) > maxAmount {
			return problem("treasure amount %d (1-%d for target_type %d)", d.Amount, maxAmount, d.TargetType)
		}
		if d.AmountMax != nil && (*d.AmountMax < d.Amount || uint32(*d.AmountMax) > maxAmount) {
			return problem("treasure amount_max %d (%d-%d for target_type %d)", *d.AmountMax, d.Amount, maxAmount, d.TargetType)
		}
		if d.TargetType == 4 && !knownItem(d.TargetID, refs) {
			return problem("treasure item \"%s\" is not in item_mst", prefix(d.TargetID, 24))
		}
	}
	return nil
}

// passiveProblem checks passive_procs / passive_params (#162), which the client splits on
// '@' and ','.
func passiveProblem(m *packets.BattleMonster) *string {
	ids, params := "", ""
	if m.PassiveProcs != nil {
		ids = *m.PassiveProcs
	}
	if m.PassiveParams != nil {
		params = *m.PassiveParams
	}
	if ids == "" && params == "" {
		return nil
	}
	const maxPassives, maxPassiveText = 8, 400
	if len(ids) > maxPassiveText || len(params) > maxPassiveText {
		return problem("passive_procs/params longer than %d characters", maxPassiveText)
	}
	allOf := func(s string, ok func(byte) bool) bool {
		for i := 0; i < len(s); i++ {
			if !ok(s[i]) {
				return false
			}
		}
		return true
	}
	if ids == "" || !allOf(ids, func(c byte) bool { return util.IsDigit(c) || c == '@' }) {
		return problem("passive_procs \"%s\" is not ids joined by @", prefix(ids, 40))
	}
	if !allOf(params, func(c byte) bool { return util.IsDigit(c) || c == '@' || c == ',' || c == '-' || c == '.' }) {
		return problem("passive_params \"%s\" has a character other than digits, -, ., ',' and @", prefix(params, 40))
	}
	groups := func(t string) int { return strings.Count(t, "@") + 1 }
	if groups(ids) > maxPassives {
		return problem("more than %d passives", maxPassives)
	}
	if groups(ids) != groups(params) {
		return problem("%d passive ids but %d param groups", groups(ids), groups(params))
	}
	return nil
}

func monsterProblem(m *packets.BattleMonster, refs *overlayRefs) *string {
	if m.ID == 0 {
		return problem("monster id 0")
	}
	if !validPosition(m.Position) {
		return problem("position \"%s\" is not x:y", prefix(m.Position, 24))
	}
	if m.Hp < 1 || m.Hp > kMaxWireInt {
		return problem("hp %d (1-%d)", m.Hp, kMaxWireInt)
	}
	if m.ActMin > m.ActMax {
		return problem("act_min %d is above act_max %d", m.ActMin, m.ActMax)
	}
	if m.UnitDropChance > 100 {
		return problem("unit_drop_chance %d is above 100", m.UnitDropChance)
	}
	if m.UnitDropType > 6 {
		return problem("unit_drop_type %d (0-6)", m.UnitDropType)
	}
	if m.ZelMaxDrop > kMaxDropSize || m.KarmaMaxDrop > kMaxDropSize {
		return problem("zel/karma_max_drop above %d", kMaxDropSize)
	}
	if m.ZelDropCount > kMaxDropCount || m.KarmaDropCount > kMaxDropCount {
		return problem("zel/karma_drop_count above %d", kMaxDropCount)
	}
	if why := passiveProblem(m); why != nil {
		return why
	}
	return treasureProblem(m, refs)
}

// firstMonsterProblem runs check on each monster (waves, fixed and rolled Mimics, script)
// and names the first rejected one.
func firstMonsterProblem(record *packets.MissionRecord, check func(*packets.BattleMonster) *string) *string {
	for s := range record.Stages {
		for i := range record.Stages[s].BattleMonsters {
			m := &record.Stages[s].BattleMonsters[i]
			if p := check(m); p != nil {
				return problem("wave %d enemy %d (monster %d): %s", s+1, i+1, m.ID, *p)
			}
		}
	}
	if record.MimicChests != nil {
		for i := range *record.MimicChests {
			if p := check(&(*record.MimicChests)[i].Monster); p != nil {
				return problem("mimic chest %d: %s", i+1, *p)
			}
		}
	}
	if record.RandomMimics != nil {
		for i := range record.RandomMimics.Monsters {
			if p := check(&record.RandomMimics.Monsters[i]); p != nil {
				return problem("random mimic %d: %s", i+1, *p)
			}
		}
	}
	if record.ScriptMonsters != nil {
		for i := range *record.ScriptMonsters {
			if p := check(&(*record.ScriptMonsters)[i]); p != nil {
				return problem("script monster %d: %s", i+1, *p)
			}
		}
	}
	return nil
}

func structureProblem(record *packets.MissionRecord, refs *overlayRefs) *string {
	if len(record.Stages) == 0 || len(record.Stages) > kMaxStages {
		return problem("%d waves (1-%d)", len(record.Stages), kMaxStages)
	}
	for s := range record.Stages {
		stage := &record.Stages[s]
		if len(stage.BattleMonsters) == 0 || len(stage.BattleMonsters) > kMaxEnemiesPerWave {
			return problem("wave %d has %d enemies (1-%d)", s+1, len(stage.BattleMonsters), kMaxEnemiesPerWave)
		}
		if stage.FirstAttackRate > 100 {
			return problem("wave %d first_attack_rate %d is above 100", s+1, stage.FirstAttackRate)
		}
	}
	if record.Zel > kMaxReward || record.Karma > kMaxReward || record.Exp > kMaxReward {
		return problem("zel/karma/exp above %d", kMaxReward)
	}
	return firstMonsterProblem(record, func(m *packets.BattleMonster) *string { return monsterProblem(m, refs) })
}

// captureProblem: MissionEnd rereads a capture through fromArchivedUnit and unit_mst; a
// reference not found would throw there, with the energy already spent.
func captureProblem(m *packets.BattleMonster, refs *overlayRefs) *string {
	if m.UnitDropID == 0 || m.UnitDropChance == 0 {
		return nil
	}
	if m.UnitDropLevel < 1 {
		return problem("capture of unit %d at level 0", m.UnitDropID)
	}
	if _, ok := UnitArchiverInstance().Lookup(uint32(m.UnitDropID)); !ok {
		return problem("capture unit %d is not in unit.json", m.UnitDropID)
	}
	if lv, ok := refs.unitMaxLv[uint32(m.UnitDropID)]; !ok || lv < 1 {
		return problem("capture unit %d has no unit_mst row", m.UnitDropID)
	}
	return nil
}

// dryRunProblem runs the seven MissionStart blocks, in throwaway objects, from the served
// record.
func (a *MissionArchiver) dryRunProblem(served *packets.MissionRecord) *string {
	var missionNum packets.MissionNumInfo
	var ais []packets.AIMst
	var monsters []packets.MonsterMst
	var monsterCgs *[]packets.MonsterCgsMst
	var battleSkills *[]packets.SkillMst
	var monsterGroups []packets.BattleMonsterGroupMst
	var battleGroups []packets.BattleGroupMst
	switch {
	case !a.PopulatePacketMissionNumInfo(served, &missionNum):
		return problem("dry run: mission_num (mimic chests)")
	case !a.PopulatePacketAIMst(served, &ais):
		return problem("dry run: ais")
	case !a.PopulatePacketMonsterMst(served, &monsters):
		return problem("dry run: monsters")
	case !a.PopulatePacketMonsterCgsMst(served, &monsterCgs):
		return problem("dry run: monster_cgs")
	case !a.PopulatePacketSkillMst(served, &battleSkills):
		return problem("dry run: battle_skills")
	case !a.PopulatePacketBattleMonsterGroupMst(served, &monsterGroups):
		return problem("dry run: battle_monster_groups")
	case !a.PopulatePacketBattleGroupMst(served, &battleGroups):
		return problem("dry run: battle_groups")
	}
	return nil
}

func scriptIDs(record *packets.MissionRecord) []uint32 {
	var ids util.SortedSet[uint32]
	if record.ScriptMonsters != nil {
		for i := range *record.ScriptMonsters {
			ids.Insert(uint32((*record.ScriptMonsters)[i].ID))
		}
	}
	return ids.Values()
}

// parseError returns the read error on one line (glz::format_error "line:
// column: error" then the context).
func parseError(err error, text []byte) string {
	var pe *packets.Error
	if !errors.As(err, &pe) {
		return err.Error()
	}
	line, col := 1, 1
	for i := 0; i < pe.Offset && i < len(text); i++ {
		if text[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	start := pe.Offset
	for start > 0 && text[start-1] != '\n' {
		start--
	}
	end := pe.Offset
	for end < len(text) && text[end] != '\n' {
		end++
	}
	context := strings.TrimLeft(string(text[start:end]), " ")
	return fmt.Sprintf("%d:%d: %s near: %s", line, col, pe.Code, context)
}

func (a *MissionArchiver) buildRefs() overlayRefs {
	refs := overlayRefs{
		missionEnergy: map[uint32]int32{},
		itemIDs:       map[uint32]bool{},
		unitMaxLv:     map[uint32]int32{},
	}
	for _, row := range a.cache.MissionMst() {
		if _, dup := refs.missionEnergy[uint32(int32(row.ID))]; !dup {
			refs.missionEnergy[uint32(int32(row.ID))] = int32(row.EnergyUse)
		}
	}
	for _, row := range a.cache.ItemMst() {
		refs.itemIDs[uint32(int32(row.ID))] = true
	}
	// emplace keeps the first row, the one MissionEnd's find_if would read.
	for _, row := range a.cache.UnitMst() {
		if _, dup := refs.unitMaxLv[uint32(int32(row.ID))]; !dup {
			refs.unitMaxLv[uint32(int32(row.ID))] = int32(row.MaxLv)
		}
	}
	return refs
}

// ---------------------------------------------------------------------------
// Passes

// setupOverlay builds the references, reads the folder once and arms reloading every
// 2 s. Called only at the end of a successful Setup.
func (a *MissionArchiver) setupOverlay() {
	root := a.cache.ServerConfig().BalanceRoot
	if root == "" {
		return
	}
	a.overlayDirShown = root + "/server/missions"
	a.overlayDir = (&Options{BaseDir: a.base}).resolve(a.overlayDirShown)
	a.overlayRefs = a.buildRefs()
	// All files before the first request: a pass that reached its cap is followed by
	// another (bounded).
	var result scanResult
	for pass := 0; pass < 100; pass++ {
		done := a.refreshOverlay()
		result.add(done)
		if done.accepted+done.rejected < kMaxParsesPerPass {
			break
		}
	}
	served := a.snapshot()
	replaced := 0
	for id := range served {
		if _, ok := a.missionCache[id]; ok {
			replaced++
		}
	}
	a.logger().Info(fmt.Sprintf("balance: %d mission record(s) from %s (%d replace archive records, %d new), %d rejected",
		len(served), a.overlayDirShown, replaced, len(served)-replaced, result.rejected))

	// The drogon main loop (runEvery): here a goroutine, stopped with the Setup context,
	// or by the next Setup (stopOverlay).
	if a.ctx != nil {
		ctx, cancel := context.WithCancel(a.ctx)
		done := make(chan struct{})
		a.stopOverlay = func() {
			cancel()
			<-done
		}
		go func() {
			defer close(done)
			t := time.NewTicker(kPollInterval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					a.refreshOverlay()
				}
			}
		}()
	}
}

// snapshot returns the served overlay (never nil).
func (a *MissionArchiver) snapshot() map[MissionID]*packets.MissionRecord {
	a.snapshotMu.Lock()
	defer a.snapshotMu.Unlock()
	if a.overlay == nil {
		return map[MissionID]*packets.MissionRecord{}
	}
	return a.overlay
}

func (a *MissionArchiver) snapshotContains(id MissionID) bool {
	_, ok := a.snapshot()[id]
	return ok
}

// refreshOverlay rereads what changed and publishes a new snapshot; never panics (the next
// pass retries).
func (a *MissionArchiver) refreshOverlay() (result scanResult) {
	defer func() {
		if r := recover(); r != nil {
			// The scanOverlay lock is already released by its defer.
			msg := fmt.Sprint(r)
			if e, ok := r.(*util.Exception); ok {
				msg = e.What
			}
			a.scanMu.Lock()
			a.reportScanError(fmt.Sprintf("reading %s failed: %s", a.overlayDirShown, msg))
			a.scanMu.Unlock()
			result = scanResult{}
		}
	}()
	return a.scanOverlay()
}

func (a *MissionArchiver) scanOverlay() scanResult {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if a.overlayDir == "" {
		return scanResult{}
	}
	if a.seen == nil {
		a.seen = map[string]fileKey{}
	}

	misnamed := map[string]bool{}
	l, listErr := listOverlay(a.overlayDir, misnamed)
	if listErr != "" {
		// A failed listing is never read as "everything was removed".
		a.reportScanError(strings.Replace(listErr, a.overlayDir, a.overlayDirShown, 1))
		return scanResult{}
	}
	a.reportMisnamed(misnamed)

	var result scanResult
	if listingChanged(l, a.seen) {
		next := maps.Clone(a.snapshot()) // copy of the pointers only
		removed := a.forgetRemoved(l, next, &result)
		parsed := a.parseChanged(l, next, &result)
		if removed || parsed {
			a.snapshotMu.Lock()
			a.overlay = next
			a.snapshotMu.Unlock()
		}
	}
	if a.lastScanError != "" {
		a.logger().Info("balance: " + a.overlayDirShown + " can be read again")
	}
	a.lastScanError = ""
	return result
}

// forgetRemoved removes the disappeared files from next and seen.
func (a *MissionArchiver) forgetRemoved(l listing, next map[MissionID]*packets.MissionRecord, result *scanResult) bool {
	changed := false
	for _, name := range slices.Sorted(maps.Keys(a.seen)) {
		if _, ok := l[name]; ok {
			continue
		}
		id, _ := overlayID(name)
		_, wasServed := next[id]
		delete(next, id)
		changed = changed || wasServed
		result.removed++
		suffix := ""
		if _, inArchive := a.missionCache[id]; inArchive {
			suffix = "; serving the archive record"
		} else if wasServed {
			suffix = "; it has no record now (MissionStart falls back to mission 10)"
		}
		a.logger().Info(fmt.Sprintf("balance: mission %d file removed%s", id, suffix))
		delete(a.seen, name)
	}
	return changed
}

// parseChanged checks new or changed files; the good ones enter next.
func (a *MissionArchiver) parseChanged(l listing, next map[MissionID]*packets.MissionRecord, result *scanResult) bool {
	changed := false
	parsed := 0
	for _, name := range slices.Sorted(maps.Keys(l)) {
		listed := l[name]
		if seen, ok := a.seen[name]; listed == nil || (ok && seen == *listed) {
			continue // unchanged, or stat failed: neither reread nor removed
		}
		if parsed == kMaxParsesPerPass {
			break
		}
		parsed++

		id, _ := overlayID(name)
		key := *listed
		why := ""
		record := a.acceptFile(filepath.Join(a.overlayDir, name), id, &key, &why)
		if record == nil && why == "" {
			continue // disappeared between listing and opening
		}
		a.seen[name] = key // rejected ones included: the same bytes are not reread
		_, inArchive := a.missionCache[id]
		if record == nil {
			result.rejected++
			fallback := "the mission has no record"
			if _, ok := next[id]; ok && a.recheck {
				// The AIs changed (CheckAIs): the previous version no longer passes either, as at
				// a restart.
				delete(next, id)
				changed = true
				if inArchive {
					fallback = "AIs changed; serving the archive record"
				} else {
					fallback = "AIs changed; the mission has no record"
				}
			} else if ok {
				fallback = "keeping the previous version"
			} else if inArchive {
				fallback = "serving the archive record"
			}
			a.logger().Info(fmt.Sprintf("balance: mission %d rejected (%s); %s", id, why, fallback))
			continue
		}
		next[id] = record
		changed = true
		result.accepted++
		suffix := " (new mission)"
		if inArchive {
			suffix = " (replaces the archive record)"
		}
		a.logger().Info(fmt.Sprintf("balance: mission %d from server/missions/%s%s", id, name, suffix))
	}
	return changed
}

// acceptFile reads and checks a file: nil with why when it must not be served, nil
// without why when it disappeared before opening.
func (a *MissionArchiver) acceptFile(path string, stemID MissionID, key *fileKey, why *string) (record *packets.MissionRecord) {
	reject := func(p string) *packets.MissionRecord {
		*why = p
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			if e, ok := r.(*util.Exception); ok {
				msg = e.What
			}
			record = reject("check failed: " + msg)
		}
	}()

	text := readOverlayFile(path, key, why)
	if text == nil {
		return nil
	}
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith(text, &rec, packets.Options{
		ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true,
	}); err != nil {
		return reject("does not parse: " + parseError(err, text))
	}
	if p := a.identityProblem(&rec, stemID); p != nil {
		return reject(*p)
	}
	if p := structureProblem(&rec, &a.overlayRefs); p != nil {
		return reject(*p)
	}

	// Checked as MissionStart will serve it: with the capture floor.
	checked := util.DeepCopy(rec)
	a.ApplyCaptureFloor(&checked, a.forge.tuning().CaptureFloorPct)
	if p := firstMonsterProblem(&checked, func(m *packets.BattleMonster) *string { return captureProblem(m, &a.overlayRefs) }); p != nil {
		return reject(*p)
	}
	served := util.DeepCopy(checked)
	a.applyMimicPolicy(&served)
	if p := a.dryRunProblem(&served); p != nil {
		return reject(*p)
	}
	// Kept without the Mimic merge, like the archive: Lookup adds it.
	return &rec
}

// identityProblem checks the file name, reserved ids, mission_mst (and its energy_use) and
// archive script monsters.
func (a *MissionArchiver) identityProblem(record *packets.MissionRecord, stemID MissionID) *string {
	return a.identityProblemIn(record, stemID, a.overlayRefs.missionEnergy)
}

// identityProblemIn is identityProblem against energies (mission_mst id -> energy_use): those
// of the cache in service, or (extension X20, batch AT6) those of the next startup's table.
func (a *MissionArchiver) identityProblemIn(record *packets.MissionRecord, stemID MissionID, energies map[uint32]int32) *string {
	if uint32(record.ID) != stemID {
		return problem("its id is %d but the file is named %d.json", record.ID, stemID)
	}
	if slices.Contains(kReservedIDs, uint32(record.ID)) {
		return problem("missions 1, 2, 10 and 6000000 (tutorial, fallback template, sandbag) cannot be replaced")
	}
	energy, ok := energies[uint32(record.ID)]
	if !ok {
		return problem("the id is not in mission_mst")
	}
	// The quest screen reads energy_use, MissionStart charges energy_cost.
	if int64(record.EnergyCost) != int64(energy) {
		return problem("energy_cost %d but mission_mst energy_use is %d", record.EnergyCost, energy)
	}
	if base, ok := a.missionCache[uint32(record.ID)]; ok && base.ScriptMonsters != nil &&
		!slices.Equal(scriptIDs(&base), scriptIDs(record)) {
		return problem("script_monsters must keep the archive record's scripted monster ids")
	}
	return nil
}

// reportScanError logs a folder error once, as long as it does not change.
func (a *MissionArchiver) reportScanError(msg string) {
	if msg != a.lastScanError {
		a.logger().Error(fmt.Sprintf("balance: %s; still serving the %d hand-built mission(s) loaded before", msg, len(a.snapshot())))
	}
	a.lastScanError = msg
}
