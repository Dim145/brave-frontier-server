// Package archive ports gimuserver/archive: the server's chosen archives
// (archive_root, joppe2001's data repository) and what they serve.
//   - UnitArchiver (unit.json): units given to the player;
//   - MissionArchiver (mission.json, ai.json, mimic.json, mission_variants.json,
//     boss_drops.json) and MissionOverlay (<balance_root>/server/missions):
//     fights and MissionStart blocks;
//   - GachaArchiver (gacha.json): summon gates.
//
// The archive types (archive/archive.hpp) are generated in internal/packets
// (UnitRecord, MissionRecord, AiRecord, GachaRecord…). Each archiver is a
// singleton (instance()) prepared by Setup at startup (GimuServer, batch F),
// then read without a lock by the handlers.
package archive

import (
	"fmt"
	"log/slog"

	"bfserver/internal/config"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Options is what the archivers find outside serverObj.
type Options struct {
	// BaseDir is the directory of config.json (the C++ chdir); relative paths
	// start from it. Empty: the current directory.
	BaseDir string
	// Forge: hooks into forge/ (batch G).
	Forge ForgeHooks
	// Log: logger (slog.Default() if nil).
	Log *slog.Logger
}

func (o *Options) logger() *slog.Logger {
	if o.Log == nil {
		return slog.Default()
	}
	return o.Log
}

func (o *Options) resolve(p string) string {
	return (&config.File{Dir: o.BaseDir}).Resolve(p)
}

// UnitID and UnitType: UnitArchiver::UnitId and UnitType.
type (
	UnitID   = uint32
	UnitType = uint32
)

// kMinUnitType and kMaxUnitType: types drawn by GetRandomType (Lord to Oracle).
const (
	kMinUnitType UnitType = 1
	kMaxUnitType UnitType = 5
)

// UnitArchiver serves the archived units (unit.json), by id.
type UnitArchiver struct {
	log   *slog.Logger
	cache map[UnitID]packets.UnitRecord
	// Go extension (X10): the records added by server/client_units.json, and the archive
	// without them (the All view). Empty without the file.
	added map[UnitID]bool
	base  map[UnitID]packets.UnitRecord
}

var unitArchiver = &UnitArchiver{}

// UnitArchiverInstance returns UnitArchiver::instance().
func UnitArchiverInstance() *UnitArchiver { return unitArchiver }

func (a *UnitArchiver) logger() *slog.Logger {
	if a.log == nil {
		return slog.Default()
	}
	return a.log
}

// Setup loads archive_root/unit.json: UnitArchiver::setup. Errors are
// logged (the cache stays as it is), as in C++.
func (a *UnitArchiver) Setup(serverObj config.Value, opts Options) {
	a.log = opts.logger()
	a.log.Info("Setting up unit archiver cache. If you see this after initialization, it is a bug.")

	archiveRoot, err := config.IndexString(serverObj, "archive_root")
	if err != nil {
		a.log.Error("Unable to set up unit archiver cache: " + err.Error())
		return
	}
	if archiveRoot == "" {
		a.log.Error("Unable to set up unit archiver cache: archive_root is empty")
		return
	}

	units, err := util.LoadJSONSlice[packets.UnitRecord](util.JoinRoot(opts.resolve(archiveRoot), "unit.json"))
	if err != nil {
		a.log.Error("Unable to set up unit archiver cache: " + err.Error())
		return
	}

	// insert_or_assign: the last record of an id wins.
	a.cache = make(map[UnitID]packets.UnitRecord, len(units))
	for _, unit := range units {
		a.cache[UnitID(unit.ID)] = unit
	}
	a.log.Info(fmt.Sprintf("Loaded %d unit archive records from %s/unit.json", len(a.cache), archiveRoot))

	// Go extension (X10, docs/intended-deviations.md): the records of server/client_units.json.
	// Without the file, the hook returns nothing: the archive is the C++ one, nothing is logged.
	a.added, a.base = nil, nil
	if opts.Forge.ExtraUnitRecords != nil {
		a.AddRecords(opts.Forge.ExtraUnitRecords())
	}
}

// AddRecords (extension X10) adds records to the archive: units that the tables
// carry and that the image's archive lacks. A record whose unit is already in the
// archive is ignored, with a warning: this path adds, it does not replace.
// At startup only, before any read. Returns the number of records added.
func (a *UnitArchiver) AddRecords(records []packets.UnitRecord) int {
	n := 0
	for _, rec := range records {
		id := UnitID(rec.ID)
		if _, ok := a.cache[id]; ok {
			a.logger().Warn(fmt.Sprintf("client_units.json: unit %d already has an archive record; the image's record is kept", id))
			continue
		}
		if len(rec.Stats) == 0 {
			a.logger().Warn(fmt.Sprintf("client_units.json: archive record %d has no stats; ignored", id))
			continue
		}
		if a.cache == nil {
			a.cache = map[UnitID]packets.UnitRecord{}
		}
		if a.added == nil {
			a.added = map[UnitID]bool{}
		}
		a.cache[id], a.added[id] = rec, true
		n++
	}
	if n > 0 {
		a.rebuildBase()
		a.logger().Info(fmt.Sprintf("Added %d unit archive record(s) from server/client_units.json: %d unit(s) can be given", n, len(a.cache)))
	}
	return n
}

// rebuildBase rebuilds the All view: the archive without the added records.
func (a *UnitArchiver) rebuildBase() {
	if len(a.added) == 0 {
		a.base = nil
		return
	}
	a.base = make(map[UnitID]packets.UnitRecord, len(a.cache)-len(a.added))
	for id, rec := range a.cache {
		if !a.added[id] {
			a.base[id] = rec
		}
	}
}

// Added (extension X10): does this unit come from a record added by
// server/client_units.json?
func (a *UnitArchiver) Added(unitID UnitID) bool { return a.added[unitID] }

// AddedCount (extension X10): the number of added records.
func (a *UnitArchiver) AddedCount() int { return len(a.added) }

// Givable (extension X10): all the units that can be given, added records
// included (id -> record). Without an added record, it is All(). Do not modify.
func (a *UnitArchiver) Givable() map[UnitID]packets.UnitRecord { return a.cache }

// ApplyBalanceStats is applyBalanceStats: the level 1 stats (and, when the
// record has them, the max level stats) of the archived units follow the
// rows of the balance overlay. In memory only.
func (a *UnitArchiver) ApplyBalanceStats(rows []packets.UnitMst) {
	// Archive stats are unsigned: a negative MST value is clamped
	// to zero.
	clamp := func(v int32) packets.U32Int { return packets.U32Int(uint32(max(v, 0))) }
	toStats := func(hp, atk, def, rec int32) packets.UnitRecordStats {
		return packets.UnitRecordStats{Hp: clamp(hp), Atk: clamp(atk), Def: clamp(def), Rec: clamp(rec)}
	}

	patched, missing := 0, 0
	for i := range rows {
		row := &rows[i]
		rec, ok := a.cache[UnitID(uint32(row.ID))]
		if !ok || len(rec.Stats) == 0 {
			// MST ids without an archive record: nothing gives them.
			missing++
			continue
		}
		stats := append([]packets.UnitRecordStats(nil), rec.Stats...)
		stats[0] = toStats(int32(row.MinHp), int32(row.MinAtk), int32(row.MinDef), int32(row.MinRec))
		if len(stats) > 1 {
			stats[1] = toStats(int32(row.MaxHp), int32(row.MaxAtk), int32(row.MaxDef), int32(row.MaxRec))
		}
		rec.Stats = stats
		a.cache[UnitID(uint32(row.ID))] = rec
		patched++
	}

	if len(rows) > 0 {
		a.logger().Info(fmt.Sprintf("balance: patched archive stats for %d unit(s), %d override(s) without an archive record", patched, missing))
	}
	a.rebuildBase() // extension X10: the All view follows the adjusted stats
}

// Lookup returns a copy of the record (UnitArchiver::lookup); false,
// with an error in the log, if it is missing.
func (a *UnitArchiver) Lookup(unitID UnitID) (packets.UnitRecord, bool) {
	rec, ok := a.cache[unitID]
	if !ok {
		a.logger().Error(fmt.Sprintf("Unable to find unit archive record %d", unitID))
		return packets.UnitRecord{}, false
	}
	return util.DeepCopy(rec), true
}

// find returns the record without a copy or a log (internal reads).
func (a *UnitArchiver) find(unitID UnitID) (*packets.UnitRecord, bool) {
	rec, ok := a.cache[unitID]
	if !ok {
		return nil, false
	}
	return &rec, true
}

// Contains says whether the archive has the unit, without Lookup's error.
func (a *UnitArchiver) Contains(unitID UnitID) bool {
	_, ok := a.cache[unitID]
	return ok
}

// All returns the whole archive (id -> record), empty before Setup.
// Faithful to the C++: a std::unordered_map, whose iteration order is not
// reproducible; callers sort (Friends, SelectorRotation, UnitPick).
// Do not modify.
//
// Go extension (X10): the records added by server/client_units.json are not in it.
// All feeds the pools that the game builds on its own (friends' evolution lines, the
// week's selector, unit pick): letting a unit into them is a game decision, which goes
// through a gate or an overlay offer. Lookup, Contains and Givable see them.
func (a *UnitArchiver) All() map[UnitID]packets.UnitRecord {
	if a.base != nil {
		return a.base
	}
	return a.cache
}

// PopulatePacket is UnitArchiver::populatePacket (static): fills the
// subset of UserUnitInfo that the archive provides, at level 1. The ownership
// fields (user_id, user_unit_id) are not touched.
func (*UnitArchiver) PopulatePacket(unitRecord *packets.UnitRecord, unitTypeID UnitType, unit *packets.UserUnitInfo) bool {
	// The base stats of the unit type. Faithful to the C++: stats[0] without a check
	// (undefined behaviour on a record without stats; here, a panic).
	stats := &unitRecord.Stats[0]

	unit.UnitID = packets.U32Str(unitRecord.ID)
	unit.UnitLvl = 1
	unit.UnitTypeID = packets.U32Str(unitTypeID)

	// Brave Burst: bb_id is the skill_id of unit_mst; a unit without a BB
	// (materials, enhancers) has an empty string. The Super Brave Burst of a
	// new unit starts LOCKED, at level 0, even with an id: UnitMix
	// unlocks it when the BB reaches 10.
	unit.BbID = unitRecord.BbID
	if unitRecord.BbID == "" {
		unit.BbLvl = 0
	} else {
		unit.BbLvl = 1
	}
	unit.SbbID = unitRecord.SbbID
	unit.SbbLvl = 0
	unit.BaseHp = packets.U32Str(stats.Hp)
	unit.BaseAtk = packets.U32Str(stats.Atk)
	unit.BaseDef = packets.U32Str(stats.Def)
	unit.BaseRec = packets.U32Str(stats.Rec)
	unit.ExtHp = 0
	unit.ExtAtk = 0
	unit.ExtDef = 0
	unit.ExtRec = 0
	return true
}

// GetRandomType is UnitArchiver::getRandomType(): RandomUInt(1, 5).
func (*UnitArchiver) GetRandomType() UnitType {
	return util.RandomUInt(kMinUnitType, kMaxUnitType)
}

// FromArchivedUnit is gme::fromArchivedUnit (gme/common/Common.hpp): a
// level 1 UserUnitInfo taken from the archive, false if the unit is missing.
// gme.FromArchivedUnit (batch G0) can simply call it.
func FromArchivedUnit(unitID, unitTypeID uint32) (packets.UserUnitInfo, bool) {
	a := UnitArchiverInstance()
	rec, ok := a.Lookup(unitID)
	if !ok {
		return packets.UserUnitInfo{}, false
	}
	var unit packets.UserUnitInfo
	if !a.PopulatePacket(&rec, unitTypeID, &unit) {
		return packets.UserUnitInfo{}, false
	}
	return unit, true
}
