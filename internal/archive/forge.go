package archive

// The calls of the archivers to forge/ (batch G): ArchiveOverlay.hpp (mergeRecords,
// readFileOverlay…) and Tuning.hpp (tuning()). forge depends on gme and on the archive:
// these calls go through hooks. The zero value of ForgeHooks behaves like the C++ without
// <balance_root>/server/archive or tuning.json: no overlay, default settings.

import (
	"fmt"
	"log/slog"

	"bfserver/internal/packets"
)

// RecordsFile is forge::RecordsFile: an overlay by records (server/archive/<file>) whose
// envelope has been accepted.
type RecordsFile struct {
	Sha256    string
	Records   []string // each record as compact JSON
	RecordIDs []string // its "id" as text ("#n" without id)
	Deletes   []string
}

// RejectedRecord is a rejected record (ForgeStatus).
type RejectedRecord struct {
	ID, Reason string
}

// ArchiveStatus is the outcome of a merge by records (ForgeStatus).
type ArchiveStatus struct {
	Sha256          string
	Mode            string
	Applied         bool
	RecordsReplaced int
	RecordsAdded    int
	RecordsDeleted  int
	Rejected        []RejectedRecord
}

// FileOverlay is forge::FileOverlay: a whole-file overlay.
type FileOverlay struct {
	Bytes  []byte
	Sha256 string
}

// Tuning is the part of forge::Tuning (tuning.json) that the archivers read.
type Tuning struct {
	// CaptureFloorPct is capture_floor_pct (40), the capture floor applied at MissionStart.
	CaptureFloorPct uint32
	// BossDropPct is boss_drop_pct_r1 … _r8 (index 0 unused); nil: the value from
	// boss_drops.json.
	BossDropPct [9]*uint32
	// BossDropMeritPct is boss_drop_merit_pct; nil: the one from boss_drops.json.
	BossDropMeritPct *uint32
}

// DefaultTuning is forge::Tuning{} (without tuning.json).
func DefaultTuning() Tuning { return Tuning{CaptureFloorPct: 40} }

// ForgeHooks holds hooks to forge/. Each nil field means "no overlay".
type ForgeHooks struct {
	// ReadRecordsOverlay is forge::readRecordsOverlay(file, allowDelete).
	ReadRecordsOverlay func(file string, allowDelete bool) (RecordsFile, bool)
	// SetArchiveStatus is forge::setArchiveStatus(file, status).
	SetArchiveStatus func(file string, status ArchiveStatus)
	// ClearArchiveStatus forgets the status of file (Go extension X23: an overlay file removed
	// while the server runs, as if it had never been read).
	ClearArchiveStatus func(file string)
	// ReadFileOverlay is forge::readFileOverlay(file).
	ReadFileOverlay func(file string) (FileOverlay, bool)
	// RecordFileOverlay is forge::recordFileOverlay(file, sha256, applied, error).
	RecordFileOverlay func(file, sha256 string, applied bool, why string)
	// MissingTopKey is forge::missingTopKey(bytes, keys).
	MissingTopKey func(bytes []byte, keys []string) (string, bool)
	// PlainReadError is forge::plainReadError(ec, text); err.Error() otherwise.
	PlainReadError func(err error, text []byte) string
	// Tuning is forge::tuning(); DefaultTuning() otherwise.
	Tuning func() Tuning
	// ExtraUnitRecords is a Go extension (X10, docs/intended-deviations.md): the unit records that
	// <balance_root>/server/client_units.json adds to the unit archive, already validated.
	// nil, or an empty list: the image archive, like the C++.
	ExtraUnitRecords func() []packets.UnitRecord
}

func (h *ForgeHooks) tuning() Tuning {
	if h == nil || h.Tuning == nil {
		return DefaultTuning()
	}
	return h.Tuning()
}

func (h *ForgeHooks) plainReadError(err error, text []byte) string {
	if h.PlainReadError != nil {
		return h.PlainReadError(err, text)
	}
	return err.Error()
}

// MergeRecords is forge::mergeRecords (ArchiveOverlay.hpp): an overlay record that reuses
// the id of a base record replaces it (in its place), a new id is appended at the end,
// "delete" removes. Never throws: rejections are listed in the outcome and the log.
func MergeRecords[R any](h *ForgeHooks, log *slog.Logger, file string, base []R,
	idOf func(*R) string, parse func(text string, out *R) *string, validate func(*R) *string,
	allowDelete bool) []R {
	if h == nil || h.ReadRecordsOverlay == nil {
		return base
	}
	overlay, ok := h.ReadRecordsOverlay(file, allowDelete)
	if !ok {
		return base
	}
	return mergeRecordsFrom(h, log, file, base, overlay, idOf, parse, validate)
}

// mergeRecordsFrom is MergeRecords on an overlay already read (its envelope accepted).
func mergeRecordsFrom[R any](h *ForgeHooks, log *slog.Logger, file string, base []R, overlay RecordsFile,
	idOf func(*R) string, parse func(text string, out *R) *string, validate func(*R) *string) []R {

	status := ArchiveStatus{Sha256: overlay.Sha256, Mode: "records", Applied: true}

	index := map[string]int{}
	for i := range base {
		if _, dup := index[idOf(&base[i])]; !dup {
			index[idOf(&base[i])] = i
		}
	}

	accepted := map[string]R{}
	var order []string
	seen := map[string]bool{}
	for i, text := range overlay.Records {
		id := overlay.RecordIDs[i]
		if seen[id] {
			status.Rejected = append(status.Rejected, RejectedRecord{id, "This id is listed twice; only the first one was used."})
			continue
		}
		seen[id] = true
		var record R
		if why := parse(text, &record); why != nil {
			status.Rejected = append(status.Rejected, RejectedRecord{id, "The record does not read: " + *why})
			continue
		}
		if why := validate(&record); why != nil {
			status.Rejected = append(status.Rejected, RejectedRecord{id, *why})
			continue
		}
		accepted[id] = record
		order = append(order, id)
	}

	deletes := map[string]bool{}
	for _, id := range overlay.Deletes {
		_, inBase := index[id]
		switch {
		case !inBase:
			status.Rejected = append(status.Rejected, RejectedRecord{id, "There is no record " + id + " to delete."})
		case seen[id]:
			status.Rejected = append(status.Rejected, RejectedRecord{id, "Record " + id + " is both in records and in delete; it was not deleted."})
		case deletes[id]:
			status.Rejected = append(status.Rejected, RejectedRecord{id, "Record " + id + " is deleted twice."})
		default:
			deletes[id] = true
		}
	}

	merged := make([]R, 0, len(base)+len(accepted))
	for i := range base {
		id := idOf(&base[i])
		if deletes[id] {
			status.RecordsDeleted++
			continue
		}
		if r, ok := accepted[id]; ok {
			// Identical to the C++: the accepted record is moved (std::move); a second base
			// record with the same id receives the emptied object.
			merged = append(merged, r)
			var zero R
			accepted[id] = zero
			status.RecordsReplaced++
			continue
		}
		merged = append(merged, base[i])
	}
	for _, id := range order {
		if _, inBase := index[id]; inBase {
			continue
		}
		merged = append(merged, accepted[id])
		status.RecordsAdded++
	}

	for _, r := range status.Rejected {
		log.Error(fmt.Sprintf("forge: archive %s record %s REJECTED: %s", file, r.ID, r.Reason))
	}
	log.Info(fmt.Sprintf("forge: archive %s applied: %d replaced, %d added, %d deleted, %d rejected (sha256 %s)",
		file, status.RecordsReplaced, status.RecordsAdded, status.RecordsDeleted, len(status.Rejected), status.Sha256))
	if h.SetArchiveStatus != nil {
		h.SetArchiveStatus(file, status)
	}
	return merged
}
