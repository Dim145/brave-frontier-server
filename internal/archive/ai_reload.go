package archive

// Go extension X23 (docs/intended-deviations.md): server/archive/ai.json reloaded while the
// server runs. The C++ merges it once, at startup, before the hand-built battles are checked
// against the AIs: a battle uploaded with new AIs stayed rejected ("dry run: ais") until a
// restart. CheckAIs, called every 2 s (cmd/bfserver), merges again when the file changes, then
// checks every hand-built battle again against the new AIs.

import (
	"fmt"
	"strconv"

	"bfserver/internal/packets"
)

func aiID(r *packets.AiRecord) string { return strconv.FormatUint(uint64(r.ID), 10) }

func (a *MissionArchiver) parseAi(text string, out *packets.AiRecord) *string {
	return readStrict(&a.forge, text, out)
}

// setAIs puts the AIs in service.
func (a *MissionArchiver) setAIs(ais []packets.AiRecord) {
	m := make(map[uint32]packets.AiRecord, len(ais))
	for _, ai := range ais {
		m[uint32(ai.ID)] = ai
	}
	a.ais.Store(&m)
}

// aiMap returns the AIs in service (nil before Setup); do not modify.
func (a *MissionArchiver) aiMap() map[uint32]packets.AiRecord {
	if p := a.ais.Load(); p != nil {
		return *p
	}
	return nil
}

// AIReload says what CheckAIs did.
type AIReload struct {
	// Changed: the AIs in service were replaced (the hand-built battles were checked again).
	Changed bool
	// Present: the overlay's file exists; Rejected: its envelope is rejected, the previous AIs
	// stay in service.
	Present, Rejected bool
	AIs               int // AIs in service
	// Battles: what the check of the hand-built battles did (when Changed).
	Accepted, Refused int
}

// CheckAIs merges server/archive/ai.json again if it changed since the last merge (identity:
// inode, size, dates; on S3 the ETag), and puts the result in service: the archive's AIs with
// the overlay's records, those rejected set aside, as at startup. A removed file leaves the
// archive's AIs alone. A file whose envelope is rejected leaves the AIs in service as they are
// (forgeStatus.php says why). Then every hand-built battle is checked again against the new AIs:
// one that passes now is served; one that no longer passes leaves the overlay. Without
// balance_root, or before Setup: nothing.
func (a *MissionArchiver) CheckAIs() AIReload {
	a.aiMu.Lock()
	defer a.aiMu.Unlock()
	var r AIReload
	if a.aiFile == "" || a.ais.Load() == nil {
		return r
	}
	key := statKey(a.aiFile)
	r.Present = key != nil
	r.AIs = len(a.aiMap())
	if sameKey(key, a.aiKey) {
		return r
	}
	a.aiKey = key
	merged := a.baseAIs
	switch {
	case key == nil:
		if a.forge.ClearArchiveStatus != nil {
			a.forge.ClearArchiveStatus("ai.json")
		}
		a.logger().Info("forge: archive ai.json removed: the archive's AIs are in service")
	case a.forge.ReadRecordsOverlay == nil:
		return r
	default:
		overlay, ok := a.forge.ReadRecordsOverlay("ai.json", false)
		if !ok {
			// Rejected envelope (logged and reported by the forge), or gone meanwhile.
			r.Rejected = statKey(a.aiFile) != nil
			if r.Rejected {
				a.logger().Warn("forge: archive ai.json changed but rejected: the AIs in service stay")
				return r
			}
			r.Present = false
			if a.forge.ClearArchiveStatus != nil {
				a.forge.ClearArchiveStatus("ai.json")
			}
		} else {
			merged = mergeRecordsFrom(&a.forge, a.logger(), "ai.json", a.baseAIs, overlay, aiID, a.parseAi, forgeAiProblem)
		}
	}
	a.setAIs(merged)
	r.Changed, r.AIs = true, len(merged)
	r.Accepted, r.Refused = a.recheckBattles()
	a.logger().Info(fmt.Sprintf("forge: %d AI(s) in service; hand-built battles checked again: %d served, %d rejected",
		r.AIs, r.Accepted, r.Refused))
	return r
}

// sameKey compares two identities (nil: absent).
func sameKey(x, y *fileKey) bool {
	if x == nil || y == nil {
		return x == y
	}
	return *x == *y
}

// recheckBattles rereads every hand-built battle (as setupOverlay does at startup) with the AIs
// in service; returns the battles accepted and rejected by its own passes (the 2-s pass may
// take a share of them).
func (a *MissionArchiver) recheckBattles() (accepted, refused int) {
	a.scanMu.Lock()
	if a.overlayDir == "" {
		a.scanMu.Unlock()
		return 0, 0
	}
	// Every file is read again; a zeroed identity (rather than forgetting them) keeps a file
	// removed meanwhile seen as removed.
	for name := range a.seen {
		a.seen[name] = fileKey{}
	}
	a.recheck = true
	a.scanMu.Unlock()
	defer func() {
		a.scanMu.Lock()
		a.recheck = false
		a.scanMu.Unlock()
	}()
	var result scanResult
	for pass := 0; pass < 100; pass++ {
		done := a.refreshOverlay()
		result.add(done)
		if done.accepted+done.rejected < kMaxParsesPerPass {
			break
		}
	}
	return result.accepted, result.rejected
}
