package forge

// Forge wiring: what it reads elsewhere (cache, archives, gme) and the hooks
// it provides to the cache and the archivers.
//
// internal/cache and internal/archive cannot import forge (forge imports them):
// they call forge through cache.ForgeHooks and archive.ForgeHooks, which
// CacheHooks and ArchiveHooks fill. internal/gme (batch G0) is wired the same
// way through GmeHooks, so that forge stays independent of its progress.

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

var logPtr atomic.Pointer[slog.Logger]

// SetLogger sets the forge's logger (slog.Default() otherwise).
func SetLogger(l *slog.Logger) { logPtr.Store(l) }

// CacheData is what forge reads from theServer()->cache(). *cache.ServerCache
// provides it.
type CacheData interface {
	MissionMst() []packets.MissionMst
	DungeonMst() []packets.DungeonMst
	AreaMst() []packets.AreaMst
	UnitMst() []packets.UnitMst
	UnitEvoMst() []packets.UnitEvoMst
	ItemMst() []packets.ItemMst
	MissionsByDungeon() *util.SortedMap[int32, []int32]
}

// sources: where forge reads the cache and the archives from (replaced by tests).
var sources = struct {
	cache        func() CacheData
	unitArchived func(unitID uint32) bool  // UnitArchiver::instance().contains
	gachaKnown   func(gachaID uint32) bool // GachaArchiver::instance().lookup
}{
	cache: func() CacheData {
		if c := cache.Instance(); c != nil {
			return c
		}
		return emptyCache{}
	},
	unitArchived: func(unitID uint32) bool { return archive.UnitArchiverInstance().Contains(archive.UnitID(unitID)) },
	gachaKnown: func(gachaID uint32) bool {
		_, ok := archive.GachaArchiverInstance().Lookup(archive.GachaID(gachaID))
		return ok
	},
}

// emptyCache is an empty cache, before ServerCache::Setup.
type emptyCache struct{}

func (emptyCache) MissionMst() []packets.MissionMst { return nil }
func (emptyCache) DungeonMst() []packets.DungeonMst { return nil }
func (emptyCache) AreaMst() []packets.AreaMst       { return nil }
func (emptyCache) UnitMst() []packets.UnitMst       { return nil }
func (emptyCache) UnitEvoMst() []packets.UnitEvoMst { return nil }
func (emptyCache) ItemMst() []packets.ItemMst       { return nil }
func (emptyCache) MissionsByDungeon() *util.SortedMap[int32, []int32] {
	return &util.SortedMap[int32, []int32]{}
}

// Identity is gme::UserIdentity as forge reads it; same fields, in the same
// order: forge.Identity(identity) converts the one from internal/gme.
type Identity struct {
	GumiUserID string // gumiUserId
	UserID     string // userId
}

// PlayerCard is what forge reads from gme::PlayerCard (loadPlayerCard), the card
// of a real player lent as a helper.
type PlayerCard struct {
	UnitID                            int32
	BaseHp, BaseAtk, BaseDef, BaseRec int32
	ExtHp, ExtAtk, ExtDef, ExtRec     int32
}

// GmeHooks holds the gme/common functions (batch G0) that forge calls. A nil field
// is worth the neutral answer given.
type GmeHooks struct {
	// UnixNow: gme::unixNow(); nil: the system clock.
	UnixNow func() int64
	// ExtraSkillFromParam: gme::extraSkillFromParam(packed); nil: 0.
	ExtraSkillFromParam func(packed string) int32
	// BorrowedHelper: gme::borrowedHelper(reinforceUserId); nil: false.
	BorrowedHelper func(reinforceUserID string) bool
	// IsOwnHelperID: gme::isOwnHelperId(id); nil: false.
	IsOwnHelperID func(id string) bool
	// OwnHelperUnitID: gme::ownHelperUnitId(id); nil: false.
	OwnHelperUnitID func(id string) (int64, bool)
	// IsFriend: gme::isFriend(db, identity, friendId); nil: false.
	IsFriend func(ctx context.Context, database db.Database, identity Identity, friendID string) (bool, error)
	// HelperLeader: gme::helperLeader(db, identity, helperId).unit_id; nil: 0.
	HelperLeader func(ctx context.Context, database db.Database, identity Identity, helperID string) (int32, error)
	// IsRealPlayer: gme::isRealPlayer(db, userId); nil: false.
	IsRealPlayer func(ctx context.Context, database db.Database, userID string) (bool, error)
	// LoadPlayerCard: gme::loadPlayerCard(db, userId); nil: no card.
	LoadPlayerCard func(ctx context.Context, database db.Database, userID string) (PlayerCard, bool, error)
}

var gmeHooks atomic.Pointer[GmeHooks]

// SetGme wires the gme/common functions (cmd/bfserver, at startup).
func SetGme(h GmeHooks) { gmeHooks.Store(&h) }

func gmeFns() *GmeHooks {
	if h := gmeHooks.Load(); h != nil {
		return h
	}
	return &GmeHooks{}
}

// unixNow is gme::unixNow().
func unixNow() int64 {
	if f := gmeFns().UnixNow; f != nil {
		return f()
	}
	return time.Now().Unix()
}

func borrowedHelper(id string) bool {
	if f := gmeFns().BorrowedHelper; f != nil {
		return f(id)
	}
	return false
}

func isOwnHelperID(id string) bool {
	if f := gmeFns().IsOwnHelperID; f != nil {
		return f(id)
	}
	return false
}

func ownHelperUnitID(id string) (int64, bool) {
	if f := gmeFns().OwnHelperUnitID; f != nil {
		return f(id)
	}
	return 0, false
}

func extraSkillFromParam(packed string) int32 {
	if f := gmeFns().ExtraSkillFromParam; f != nil {
		return f(packed)
	}
	return 0
}

// CacheHooks returns the hooks from ServerCache to the forge (MstOverlay.hpp,
// RepeatClear.hpp): cache.Options{Forge: forge.CacheHooks()}.
func CacheHooks() cache.ForgeHooks {
	return cache.ForgeHooks{
		SetBalanceRoot: SetBalanceRoot,
		// Go extension (X9): the rows of server/client_units.json, after the override
		// server/mst/<file>. Without a taken file: the previous text and boolean. Extension X20:
		// server/client_places.json is read at the first load of dungeon_mst or of mission_mst
		// (the text does not change).
		MergedMstText: func(mstRoot, file string) ([]byte, bool) {
			t, ok := MergedMstText(mstRoot, file)
			t, ok = clientUnitsMergedText(mstRoot, file, t, ok)
			clientPlacesNote(mstRoot, file)
			clientRaidsNote(mstRoot, file)                 // extension X21: at the first load of a raid table
			clientTradesNote(mstRoot, file, []byte(t), ok) // extension X37: the Merit Shop
			return []byte(t), ok
		},
		MarkMstApplied:    MarkMstApplied,
		RecordMstRejected: RecordMstRejected,
		PlainReadError:    PlainReadError,
		NoteRepeatRewards: NoteRepeatRewards,
		VortexOverride:    vortexOverrideHook,
		ScheduledAreas:    scheduledAreasHook, // extension E59, rules_areas.go
		HunterEvent:       hunterEventHook,
		HunterRotation:    hunterRotationHook, // extension X30, frontier_hunter_rotation.go
	}
}

// ArchiveHooks returns the hooks from the archivers to the forge
// (ArchiveOverlay.hpp, Tuning.hpp): archive.Options{Forge: forge.ArchiveHooks()}.
func ArchiveHooks() archive.ForgeHooks {
	return archive.ForgeHooks{
		ReadRecordsOverlay: ReadRecordsOverlay,
		ExtraUnitRecords:   ClientUnitsArchiveRecords, // Go extension (X10)
		SetArchiveStatus: func(file string, status archive.ArchiveStatus) {
			SetArchiveStatus(file, fromArchiveStatus(status))
		},
		ClearArchiveStatus: ClearArchiveStatus,
		ReadFileOverlay: func(file string) (archive.FileOverlay, bool) {
			o, ok := ReadFileOverlay(file)
			return archive.FileOverlay{Bytes: o.Bytes, Sha256: o.Sha256}, ok
		},
		RecordFileOverlay: RecordFileOverlay,
		MissingTopKey:     MissingTopKey,
		PlainReadError:    archivePlainReadError,
		Tuning: func() archive.Tuning {
			t := GetTuning()
			return archive.Tuning{CaptureFloorPct: t.CaptureFloorPct, BossDropPct: t.BossDropPct,
				BossDropMeritPct: t.BossDropMeritPct}
		},
	}
}

// archivePlainReadError is plainReadError for the strict reads of the
// archivers (gacha.json, ai.json), which do not state their type: the name of a
// missing member is looked up in both.
func archivePlainReadError(err error, text []byte) string {
	var pe *packets.Error
	if errors.As(err, &pe) && pe.Code == "missing_key" {
		for _, t := range []func() error{
			func() error { return withMissingKey[packets.GachaRecord](err, text) },
			func() error { return withMissingKey[packets.AiRecord](err, text) },
		} {
			var ge *GlzError
			if e := t(); errors.As(e, &ge) && ge.Detail != "" {
				return PlainReadError(ge, text)
			}
		}
	}
	return PlainReadError(err, text)
}
