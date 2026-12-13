package cache

// The calls from ServerCache to forge/ (batch G): MstOverlay.hpp (LoadMst, setBalanceRoot) and
// RepeatClear.hpp (noteRepeatRewards). forge depends on gme, which depends on the cache: these
// calls therefore go through hooks. The zero value of ForgeHooks behaves like the C++ server
// without an override (directory <balance_root>/server/mst absent): LoadMst is then exactly
// LoadJson.

import (
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// ForgeHooks are hooks to forge/. Each nil field means "no override".
type ForgeHooks struct {
	// SetBalanceRoot is forge::setBalanceRoot(root), called before the first LoadMst. The path
	// is already resolved against Options.BaseDir ("": disabled).
	SetBalanceRoot func(root string)

	// MergedMstText is forge::mergedMstText(mstRoot, file), the text of the table merged with
	// <balance_root>/server/mst/<file>; ok false without an override (or with a rejected
	// override). mstRoot is resolved against Options.BaseDir.
	MergedMstText func(mstRoot, file string) (text []byte, ok bool)

	// MarkMstApplied is forge::markMstApplied(file): the merged text was read.
	MarkMstApplied func(file string)

	// RecordMstRejected is forge::recordMstRejected(file, reason): the merged text no longer
	// reads; the base table is loaded instead.
	RecordMstRejected func(file, reason string)

	// PlainReadError is forge::plainReadError(ec, text); err.Error() otherwise.
	PlainReadError func(err error, text []byte) string

	// NoteRepeatRewards is forge::noteRepeatRewards(missionId, raw), once per row of
	// mission_mst (S2ChOKo6).
	NoteRepeatRewards func(missionID int32, raw string)

	// VortexOverride is extension X6 (docs/intended-deviations.md): the Vortex days of
	// <balance_root>/server/vortex.json; nil without a file or for a rejected file.
	// kind says whether a dungeon is in the Vortex and whether it opens with a dungeon key.
	VortexOverride func(kind func(dungeonID int32) (vortex, keyed bool)) *VortexOverride

	// ScheduledAreas is extension E59 (docs/intended-deviations.md): the areas that
	// <balance_root>/server/rules.json names (windows and rotations), read once at startup;
	// nil without a file or for a file that does not read. Such an area is not hidden as a
	// duplicate of another Vortex area: rules.json decides when it opens.
	ScheduledAreas func() map[int32]bool

	// HunterEvent is extension X7 (docs/intended-deviations.md): the Frontier Hunter event that
	// <balance_root>/server/frontier_hunter.json puts in service; false without a file or for a
	// rejected file: the last row of challenge_mst stays in service.
	HunterEvent func(t HunterEventTables) (eventID int32, ok bool)

	// HunterRotation is extension X30: the events that the same file puts in service in turn,
	// asked once HunterEvent has taken it; empty for a single event.
	HunterRotation func() (events []int32, weeks, firstWeek int64)
}

func (h *ForgeHooks) setBalanceRoot(root string) {
	if h.SetBalanceRoot != nil {
		h.SetBalanceRoot(root)
	}
}

func (h *ForgeHooks) noteRepeatRewards(missionID int32, raw string) {
	if h.NoteRepeatRewards != nil {
		h.NoteRepeatRewards(missionID, raw)
	}
}

// mergedText returns the merged text of the table, if there is one.
func (h *ForgeHooks) mergedText(mstRoot, file string) ([]byte, bool) {
	if h.MergedMstText == nil {
		return nil, false
	}
	return h.MergedMstText(mstRoot, file)
}

// readFailed records an unreadable merged text (LoadMst, MstOverlay.hpp).
func (h *ForgeHooks) readFailed(file string, err error, text []byte) {
	if h.RecordMstRejected == nil {
		return
	}
	reason := err.Error()
	if h.PlainReadError != nil {
		reason = h.PlainReadError(err, text)
	}
	h.RecordMstRejected(file, "After merging, the table no longer reads: "+reason)
}

func (h *ForgeHooks) applied(file string) {
	if h.MarkMstApplied != nil {
		h.MarkMstApplied(file)
	}
}

// loadMst is forge::LoadMst<T>(mstRoot, file) for a table of a single object.
func loadMst[T any, P util.PacketPtr[T]](s *setup, file string) (T, error) {
	if text, ok := s.forge.mergedText(s.mstDir, file); ok {
		v, err := util.DecodeJSON[T, P](text)
		if err == nil {
			s.forge.applied(file)
			return v, nil
		}
		s.forge.readFailed(file, err, text)
	}
	return util.LoadJSON[T, P](util.JoinRoot(s.mstDir, file))
}

// loadMstCache is forge::LoadMst<XxxCache>(mstRoot, file).data: a table under its auto_cache
// envelope.
func loadMstCache[T any, P util.PacketPtr[T]](s *setup, file, key string) ([]T, error) {
	if text, ok := s.forge.mergedText(s.mstDir, file); ok {
		v, err := util.DecodeJSONWrapped[T, P](text, key)
		if err == nil {
			s.forge.applied(file)
			return v, nil
		}
		s.forge.readFailed(file, err, text)
	}
	return util.LoadJSONWrapped[T, P](util.JoinRoot(s.mstDir, file), key)
}

// Checks at compile time that single-row packets remain packets (LoadMst<DefineMst>…).
var _ packets.Packet = (*packets.DefineMst)(nil)
