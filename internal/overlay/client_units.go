package overlay

// server/client_units.json as seen by the admin (extension X9: docs/intended-deviations.md,
// docs/web/units.md): the units the server knows and the client does not, with the rows
// they are missing. The server reads the file at startup (forge.LoadClientUnitsAtBoot); the
// dry-run verdict is that of its reader (forge.ValidateClientUnits), on the image's tables
// (mst_root) and the client's tables (the content's .dat files): it does not depend on what
// is in service.

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/forge"
)

// PathClientUnits: the file of the units published to the client; KindClientUnits: its kind.
// PathClientUnitsWorkshop, KindClientUnitsWorkshop (extension X17): the second file, of the
// same shape, that the creation workshop writes; validated with the first as a single one.
const (
	PathClientUnits         = forge.PathClientUnits
	KindClientUnits         = "client_units"
	PathClientUnitsWorkshop = forge.PathClientUnitsWorkshop
	// PathClientUnitsWorkshopLegacy: its name before 2026-12-06 (legacyPaths).
	PathClientUnitsWorkshopLegacy = forge.PathClientUnitsWorkshopLegacy
	KindClientUnitsWorkshop       = "client_units_workshop"
)

// WorkshopDir is the directory of the creation workshop under the overlay (pending files and
// published files, docs/web/workshop.md); the overlay neither lists nor validates it.
// WorkshopDirLegacy is the directory the code before 2026-12-06 created: nothing is moved, the
// workshop still reads it (and the overlay still leaves it alone), for good.
const (
	WorkshopDir       = "workshop"
	WorkshopDirLegacy = "atelier"
)

// IsWorkshopPath reports whether the overlay path p (relative, clean) is under one of the
// workshop directories.
func IsWorkshopPath(p string) bool {
	return strings.HasPrefix(p, WorkshopDir+"/") || strings.HasPrefix(p, WorkshopDirLegacy+"/")
}

// clientUnitsMemo holds the latest dry-run verdicts. Validating rereads eleven server tables
// and decrypts the client's (more than a second on the game data): the same bytes, validated
// against the same roots, keep their verdict for thirty seconds, the time of a sequence of
// pages (preview, record, list). Several verdicts (batch AT4b): a preview validates the
// current state then the proposed state, and a write re-validates both; with a single kept
// verdict, each evicted the other and everything was re-validated.
var clientUnitsMemo struct {
	sync.Mutex
	entries map[string]clientUnitsMemoEntry
}

type clientUnitsMemoEntry struct {
	at time.Time
	v  forge.ClientUnitsVerdict
}

const (
	clientUnitsMemoFor = 30 * time.Second
	// clientUnitsMemoMax is the maximum number of kept verdicts (the oldest goes).
	clientUnitsMemoMax = 8
)

// clientUnitsMemoGet returns the verdict kept for key, if it is less than thirty seconds old.
func clientUnitsMemoGet(key string) (forge.ClientUnitsVerdict, time.Time, bool) {
	clientUnitsMemo.Lock()
	defer clientUnitsMemo.Unlock()
	e, ok := clientUnitsMemo.entries[key]
	if !ok || time.Since(e.at) >= clientUnitsMemoFor {
		return forge.ClientUnitsVerdict{}, time.Time{}, false
	}
	return e.v, e.at, true
}

// clientUnitsMemoPut keeps the verdict of key (expired verdicts go, then the oldest beyond
// clientUnitsMemoMax).
func clientUnitsMemoPut(key string, v forge.ClientUnitsVerdict) {
	clientUnitsMemo.Lock()
	defer clientUnitsMemo.Unlock()
	if clientUnitsMemo.entries == nil {
		clientUnitsMemo.entries = map[string]clientUnitsMemoEntry{}
	}
	now := time.Now()
	for k, e := range clientUnitsMemo.entries {
		if now.Sub(e.at) >= clientUnitsMemoFor {
			delete(clientUnitsMemo.entries, k)
		}
	}
	for len(clientUnitsMemo.entries) >= clientUnitsMemoMax {
		oldest := ""
		for k, e := range clientUnitsMemo.entries {
			if oldest == "" || e.at.Before(clientUnitsMemo.entries[oldest].at) {
				oldest = k
			}
		}
		delete(clientUnitsMemo.entries, oldest)
	}
	clientUnitsMemo.entries[key] = clientUnitsMemoEntry{at: now, v: v}
}

// clientUnitsJudged counts the X9 validations done (outside the memo), for tests.
var clientUnitsJudged atomic.Int64

// judgeClientUnitsFiles is forge.ValidateClientUnitsFiles, counted.
func judgeClientUnitsFiles(main []byte, hasMain bool, workshop []byte, hasWorkshop bool, src forge.ClientUnitsSource) forge.ClientUnitsVerdict {
	clientUnitsJudged.Add(1)
	return forge.ValidateClientUnitsFiles(main, hasMain, workshop, hasWorkshop, src)
}

// clientUnitsSource returns the roots of the X9 validation.
func (s *Service) clientUnitsSource() forge.ClientUnitsSource {
	return forge.ClientUnitsSource{MstRoot: s.cfg.MstRoot, AssetRoots: forge.ClientAssetRoots(), BalanceRoot: s.cfg.Root,
		ArchiveRoot: s.cfg.ArchiveRoot}
}

// clientUnitsKey returns the memo key for these bytes and these roots.
func clientUnitsKey(src forge.ClientUnitsSource, main []byte, hasMain bool, workshop []byte, hasWorkshop bool) string {
	key := forge.Sha256Hex(main) + "\x00" + src.MstRoot + "\x00" + src.BalanceRoot + "\x00" + src.ArchiveRoot + "\x00" +
		strings.Join(src.AssetRoots, "\x00")
	if hasWorkshop {
		// Without the workshop file, the previous key.
		key += "\x00X17\x00" + strconv.FormatBool(hasMain) + "\x00" + forge.Sha256Hex(workshop)
	}
	return key
}

// ClientUnitsVerdict (batch AT4b) returns the verdict server/client_units.json and
// server/client_units_atelier.json would get at startup on these bytes (has false: absent),
// through the dry-run verdict memo: the workshop reads in it the client tables that a
// publication changes, right after the overlay preview that validated them.
func (s *Service) ClientUnitsVerdict(main []byte, hasMain bool, workshop []byte, hasWorkshop bool) forge.ClientUnitsVerdict {
	src := s.clientUnitsSource()
	if !hasMain && !hasWorkshop {
		return judgeClientUnitsFiles(main, hasMain, workshop, hasWorkshop, src) // no file: nothing to keep
	}
	key := clientUnitsKey(src, main, hasMain, workshop, hasWorkshop)
	if v, _, ok := clientUnitsMemoGet(key); ok {
		return v
	}
	v := judgeClientUnitsFiles(main, hasMain, workshop, hasWorkshop, src)
	clientUnitsMemoPut(key, v)
	return v
}

// clientUnitsVerdict returns the startup's verdict on these bytes (p: the validated file,
// client_units.json or client_units_atelier.json; the other is read in the proposed state and
// validated with it, extension X17).
func (e *env) clientUnitsVerdict(p string, data []byte) Verdict {
	src := e.s.clientUnitsSource()
	main, hasMain := data, true
	other := PathClientUnitsWorkshop
	if p == PathClientUnitsWorkshop {
		other = PathClientUnits
	}
	otherData, otherPresent, err := e.read(other)
	if err != nil {
		return refused(other + " could not be read: " + err.Error())
	}
	workshop, hasWorkshop := otherData, otherPresent
	if p == PathClientUnitsWorkshop {
		main, hasMain, workshop, hasWorkshop = otherData, otherPresent, data, true
	}
	key := clientUnitsKey(src, main, hasMain, workshop, hasWorkshop)
	// Validating reads the overlay outside env (published tables, server/mst): the List cache
	// re-validates it when one of its files changes; a verdict from the memo, possibly taken in
	// another state, is only valid until its end (listcache.go).
	e.all = true
	v, at, fresh := clientUnitsMemoGet(key)
	if fresh {
		e.boundedBy(at.Add(clientUnitsMemoFor))
	} else {
		v = judgeClientUnitsFiles(main, hasMain, workshop, hasWorkshop, src)
		clientUnitsMemoPut(key, v)
	}
	if v.Error != "" {
		return refused(v.Error)
	}
	added, replaced := 0, 0
	for _, t := range v.Tables {
		added += t.Added
		replaced += t.Replaced
	}
	// Extension X38: the rows republished with their alternate frames are counted apart, below.
	replaced = max(replaced-len(v.AltFrames), 0)
	nu, nt := len(v.Units), len(v.Tables)
	rows := tr.M("(%d more row(s)", added)
	if replaced > 0 {
		// The texts of rows the client already has (skill names and descriptions).
		rows = tr.M("(%d more row(s), %d with replaced texts", added, replaced)
	}
	text := tr.M("%s to the client, %s in the server's tables, %s of the client %s)",
		pluralMsg(nu, tr.M("%d unit published", nu), tr.M("%d units published", nu)),
		pluralMsg(v.Rows, tr.M("%d row", v.Rows), tr.M("%d rows", v.Rows)),
		pluralMsg(nt, tr.M("%d table", nt), tr.M("%d tables", nt)), rows)
	if v.Added > 0 {
		// Units absent from the server's unit_mst, which the file adds (2026-11-14).
		text = list(text, tr.M("%s to the server's unit_mst",
			pluralMsg(v.Added, tr.M("%d unit added", v.Added), tr.M("%d units added", v.Added))))
	}
	if ni := len(v.Items); ni > 0 {
		// The items the client does not know (items, 2026-11-14), including those the
		// file adds to the server's item_mst.
		items := tr.M("%s to the client",
			pluralMsg(ni, tr.M("%d item published", ni), tr.M("%d items published", ni)))
		if n := v.ItemsAdded; n > 0 {
			items = tr.M("%s (%s to the server's item_mst)", items,
				pluralMsg(n, tr.M("%d added", n), tr.M("%d added##plural", n)))
		}
		text = list(text, items)
	}
	if n := len(v.AltFrames); n > 0 {
		// Extension X38 (lot AA5): game units whose client row gets alternate frames.
		text = list(text, tr.M("%s (their row republished with its alternate frames)",
			pluralMsg(n, tr.M("%d game unit given an alternate artwork", n), tr.M("%d game units given an alternate artwork", n))))
	}
	if v.Archive > 0 {
		// Extension X10: the records that make these units givable.
		text = list(text, tr.M("%s to the unit archive",
			pluralMsg(v.Archive, tr.M("%d record added", v.Archive), tr.M("%d records added", v.Archive))))
	}
	if n := v.EvoLeft; n > 0 {
		// The evolutions the client will not receive: a unit or an item they name is unknown
		// to it (startup log: which ones).
		text = list(text, tr.M("%s (a unit or an item they name is unknown to the client)",
			pluralMsg(n, tr.M("%d evolution left out", n), tr.M("%d evolutions left out", n))))
	}
	return accepted(text)
}

// ResetClientUnitsMemoForTest forgets the kept verdicts (tests: as if thirty seconds later).
func ResetClientUnitsMemoForTest() {
	clientUnitsMemo.Lock()
	defer clientUnitsMemo.Unlock()
	clientUnitsMemo.entries = nil
}
