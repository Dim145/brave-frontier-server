// Package forge ports gimuserver/forge of the C++ server: the balance overrides
// that an external tool places under <balance_root>/server/ (MST tables,
// archives, rules.json, starter.json, tuning.json, capture.json), the
// difficulty log (forge-clears.jsonl) and the pages forgeStatus.php and
// forgeClears.php. One Go file per C++ file, same names in CamelCase; see
// README.md.
package forge

// Port of forge/ForgeStatus.hpp, ForgeStatus.cpp and BuildInfo.cpp: what the
// server did with the override files, for GET /bf/gme/forgeStatus.php.
// File names, counts, digests and reasons only: the page is public.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"

	"bfserver/internal/storage"
)

// MstStatus is an MST override, server/mst/<file>.
type MstStatus struct {
	Sha256         string // of the override's bytes, lowercase hexadecimal
	BaseSha256     string // of the image's deploy/mst/<file>; empty if it was not read
	Mode           string // "rows", "groups", "object", or empty if the envelope is rejected
	RowsReplaced   int32
	RowsAdded      int32
	RowsDeleted    int32
	GroupsReplaced int32
	GroupsAdded    int32
	GroupsDeleted  int32
	Applied        bool
	Error          string // simple sentence; empty if applied
}

// RejectedRecord is a record that an archive override could not take.
type RejectedRecord struct {
	ID     string
	Reason string
}

// ArchiveStatus is an archive override, server/archive/<file>.
type ArchiveStatus struct {
	Sha256          string
	Mode            string // "records" or "file"
	RecordsReplaced int32
	RecordsAdded    int32
	RecordsDeleted  int32
	Applied         bool
	Rejected        []RejectedRecord
	Error           string
}

// RuleError is a rule that rules.json could not take.
type RuleError struct {
	Rule    string
	Message string
}

// RulesStatus is server/rules.json, filled by the rules engine (Rules).
type RulesStatus struct {
	Engine    bool   // false: this version does not read rules.json
	Sha256    string // of the active snapshot's file; empty without an active rule
	LoadedAt  int64  // build of the active snapshot; 0 = never
	Squads    int32
	Unlocks   int32
	Schedules int32
	Errors    []RuleError
	Error     string // why the most recent file was not taken
}

// starterStatusItem is the (item id, count) pair of the pack in force.
type starterStatusItem struct {
	ID    int32
	Count int32
}

// StarterStatus is server/starter.json, the end-of-tutorial gifts
// (StarterPack). The pack is the one in force: the file's if it was taken,
// otherwise the server's defaults.
type StarterStatus struct {
	Engine   bool   // false: this version does not read starter.json
	Present  bool   // the file was there at the last check
	Sha256   string // of the last file read; empty without a file
	Applied  bool   // the file's pack is the one in force
	LoadedAt int64  // the last check that found a change; 0 = never
	Error    string // why the file was not taken
	Gems     int32
	Zel      int32
	Karma    int32
	Items    []starterStatusItem
	Units    []int32
}

type statusRegistry struct {
	mu          sync.Mutex
	mst         map[string]MstStatus
	archive     map[string]ArchiveStatus
	rules       RulesStatus
	starter     StarterStatus
	balanceRoot string
	bootedAt    int64
}

var registry = &statusRegistry{mst: map[string]MstStatus{}, archive: map[string]ArchiveStatus{}}

// SetMstStatus is forge::setMstStatus.
func SetMstStatus(file string, status MstStatus) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.mst[file] = status
}

// GetMstStatus is forge::mstStatus: false if there is none.
func GetMstStatus(file string) (MstStatus, bool) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	s, ok := registry.mst[file]
	return s, ok
}

// SetArchiveStatus is forge::setArchiveStatus.
func SetArchiveStatus(file string, status ArchiveStatus) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	status.Rejected = append([]RejectedRecord(nil), status.Rejected...)
	registry.archive[file] = status
}

// ClearArchiveStatus forgets the status of file (Go extension X23: server/archive/ai.json removed
// while the server runs, as a restart without it would report nothing).
func ClearArchiveStatus(file string) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	delete(registry.archive, file)
}

// GetArchiveStatus is forge::archiveStatus: false if there is none.
func GetArchiveStatus(file string) (ArchiveStatus, bool) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	s, ok := registry.archive[file]
	s.Rejected = append([]RejectedRecord(nil), s.Rejected...)
	return s, ok
}

// SetRulesStatus is forge::setRulesStatus.
func SetRulesStatus(status RulesStatus) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	status.Errors = append([]RuleError(nil), status.Errors...)
	registry.rules = status
}

// SetStarterStatus is forge::setStarterStatus.
func SetStarterStatus(status StarterStatus) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.starter = status
}

// SetBootInfo is forge::setBootInfo, called once at the end of startup; an
// empty root: the feature is disabled.
func SetBootInfo(balanceRoot string, bootedAt int64) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.balanceRoot = balanceRoot
	registry.bootedAt = bootedAt
}

// BuildCommit is forge::buildCommit(): the commit set at build time
// (-ldflags "-X bfserver/internal/forge.BuildCommit=…"). Identical to the C++: the
// oracle's image was configured without a git repository, hence "unknown".
var BuildCommit = "unknown"

// ServerCommit is forge::serverCommit(): BF_SERVER_COMMIT, otherwise the build
// commit, otherwise "unknown".
func ServerCommit() string {
	if env := os.Getenv("BF_SERVER_COMMIT"); env != "" {
		return env
	}
	if BuildCommit == "" {
		return "unknown"
	}
	return BuildCommit
}

func mstJSON(s MstStatus) *jsonValue {
	out := newJSONObject()
	out.set("sha256", jsonTextOrNull(s.Sha256))
	out.set("base_sha256", jsonTextOrNull(s.BaseSha256))
	out.set("mode", jsonTextOrNull(s.Mode))
	out.set("rows_replaced", jsonInt64(int64(s.RowsReplaced)))
	out.set("rows_added", jsonInt64(int64(s.RowsAdded)))
	out.set("rows_deleted", jsonInt64(int64(s.RowsDeleted)))
	out.set("groups_replaced", jsonInt64(int64(s.GroupsReplaced)))
	out.set("groups_added", jsonInt64(int64(s.GroupsAdded)))
	out.set("groups_deleted", jsonInt64(int64(s.GroupsDeleted)))
	out.set("applied", jsonBoolean(s.Applied))
	out.set("error", jsonTextOrNull(s.Error))
	return out
}

func archiveJSON(s ArchiveStatus) *jsonValue {
	out := newJSONObject()
	out.set("sha256", jsonTextOrNull(s.Sha256))
	out.set("mode", jsonTextOrNull(s.Mode))
	out.set("records_replaced", jsonInt64(int64(s.RecordsReplaced)))
	out.set("records_added", jsonInt64(int64(s.RecordsAdded)))
	out.set("records_deleted", jsonInt64(int64(s.RecordsDeleted)))
	out.set("applied", jsonBoolean(s.Applied))
	rejected := newJSONArray()
	for _, r := range s.Rejected {
		row := newJSONObject()
		row.set("id", jsonStr(r.ID))
		row.set("reason", jsonStr(r.Reason))
		rejected.append(row)
	}
	out.set("rejected", rejected)
	out.set("error", jsonTextOrNull(s.Error))
	return out
}

func rulesJSON(s RulesStatus, balanceRoot string) *jsonValue {
	// Present = the file is there now (one stat per request), whatever the engine
	// did with it: a tool compares it with what it wrote.
	present := false
	if balanceRoot != "" {
		present = isRegularFile(filepath.Join(balanceRoot, "server", "rules.json"))
	}
	out := newJSONObject()
	out.set("present", jsonBoolean(present))
	out.set("sha256", jsonTextOrNull(s.Sha256))
	out.set("loaded_at", int64OrNull(s.LoadedAt))
	counts := newJSONObject()
	counts.set("squads", jsonInt64(int64(s.Squads)))
	counts.set("unlocks", jsonInt64(int64(s.Unlocks)))
	counts.set("schedules", jsonInt64(int64(s.Schedules)))
	out.set("counts", counts)
	errs := newJSONArray()
	for _, e := range s.Errors {
		row := newJSONObject()
		row.set("rule", jsonStr(e.Rule))
		row.set("message", jsonStr(e.Message))
		errs.append(row)
	}
	out.set("errors", errs)
	errText := s.Error
	if !s.Engine && present {
		errText = "This game server does not read rules.json yet; nothing in it is enforced."
	}
	out.set("error", jsonTextOrNull(errText))
	return out
}

func starterJSON(s StarterStatus) *jsonValue {
	out := newJSONObject()
	out.set("engine", jsonBoolean(s.Engine))
	out.set("present", jsonBoolean(s.Present))
	out.set("sha256", jsonTextOrNull(s.Sha256))
	out.set("applied", jsonBoolean(s.Applied))
	out.set("loaded_at", int64OrNull(s.LoadedAt))
	out.set("error", jsonTextOrNull(s.Error))
	pack := newJSONObject()
	pack.set("gems", jsonInt64(int64(s.Gems)))
	pack.set("zel", jsonInt64(int64(s.Zel)))
	pack.set("karma", jsonInt64(int64(s.Karma)))
	items := newJSONArray()
	for _, it := range s.Items {
		row := newJSONObject()
		row.set("id", jsonInt64(int64(it.ID)))
		row.set("count", jsonInt64(int64(it.Count)))
		items.append(row)
	}
	pack.set("items", items)
	units := newJSONArray()
	for _, id := range s.Units {
		row := newJSONObject()
		row.set("id", jsonInt64(int64(id)))
		units.append(row)
	}
	pack.set("units", units)
	out.set("pack", pack)
	return out
}

func int64OrNull(v int64) *jsonValue {
	if v > 0 {
		return jsonInt64(v)
	}
	return jsonNullValue
}

// StatusJSON is forge::statusJson(): the body of forgeStatus.php (format 1).
func StatusJSON() string {
	out := newJSONObject()
	registry.mu.Lock()
	out.set("format", jsonInt64(1))
	out.set("server_commit", jsonStr(ServerCommit()))
	out.set("booted_at", int64OrNull(registry.bootedAt))
	out.set("balance_root", jsonBoolean(registry.balanceRoot != ""))
	mst := newJSONObject()
	for file, status := range registry.mst {
		mst.set(file, mstJSON(status))
	}
	out.set("mst", mst)
	archive := newJSONObject()
	for file, status := range registry.archive {
		archive.set(file, archiveJSON(status))
	}
	out.set("archive", archive)
	out.set("rules", rulesJSON(registry.rules, registry.balanceRoot))
	out.set("starter", starterJSON(registry.starter))
	registry.mu.Unlock()
	return compactJSON(out)
}

// Sha256Hex is forge::sha256Hex: SHA-256 in lowercase hexadecimal.
func Sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// isRegularFile is std::filesystem::is_regular_file(path, ec) && !ec (follows
// symbolic links).
func isRegularFile(path string) bool {
	fi, err := storage.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}
