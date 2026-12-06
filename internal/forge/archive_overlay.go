package forge

// Port of forge/ArchiveOverlay.hpp and ArchiveOverlay.cpp: the archive overrides,
// <balance_root>/server/archive/<file>.
//
// Two kinds, applied at startup, with a fallback to the image's file:
//   - per record (gacha.json, event_exchange.json, ai.json): each record is read
//     and checked on its own, a bad one is rejected and listed, the others apply
//     (MergeRecords, ported in internal/archive);
//   - whole file (summon_rotation.json, event_rotation.json,
//     boss_drops.json, login_campaign.json): the loader tries the override
//     strictly, then the base file.

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"

	"bfserver/internal/archive"
)

var archiveState = struct {
	sync.Mutex
	consumed map[string]bool // server/archive files that a loader asked for
}{consumed: map[string]bool{}}

// parseStrictJSONArchive is parseStrictJson from ArchiveOverlay.cpp.
func parseStrictJSONArchive(b []byte) (*jsonValue, error) {
	root, errs, ok, rerr := jsonParse(b, jsonStrictFeatures)
	if rerr != nil {
		return nil, rerr
	}
	if !ok {
		return nil, errors.New("The file is not valid JSON: " + trimJSONErrors(errs))
	}
	return root, nil
}

func recordArchiveError(file, sha256, mode, why string) {
	logger().Error("forge: archive " + file + " REJECTED: " + why)
	SetArchiveStatus(file, ArchiveStatus{Sha256: sha256, Mode: mode, Applied: false, Error: why})
}

// ArchiveOverlayPath is forge::archiveOverlayPath:
// <balance_root>/server/archive/<file> if it is a regular file (it is then
// recorded as asked for), otherwise false.
func ArchiveOverlayPath(file string) (string, bool) {
	root := BalanceRoot()
	if root == "" {
		return "", false
	}
	path := filepath.Join(root, "server", "archive", file)
	if !isRegularFile(path) {
		return "", false
	}
	archiveState.Lock()
	archiveState.consumed[file] = true
	archiveState.Unlock()
	return path, true
}

// FileOverlay is forge::FileOverlay: the bytes and the hash of a whole-file
// override.
type FileOverlay struct {
	Bytes  []byte
	Sha256 string
}

// ReadFileOverlay is forge::readFileOverlay: server/archive/<file> for a
// whole-file loader; false without a file, or (error recorded in the report)
// if it cannot be read.
func ReadFileOverlay(file string) (FileOverlay, bool) {
	path, ok := ArchiveOverlayPath(file)
	if !ok {
		return FileOverlay{}, false
	}
	b, err := readOverlayBytes(path)
	if err != nil {
		recordArchiveError(file, "", "file", err.Error())
		return FileOverlay{}, false
	}
	return FileOverlay{Bytes: b, Sha256: Sha256Hex(b)}, true
}

// RecordFileOverlay is forge::recordFileOverlay: the whole-file loader's
// verdict on its override.
func RecordFileOverlay(file, sha256 string, applied bool, why string) {
	if !applied {
		recordArchiveError(file, sha256, "file", why)
		return
	}
	logger().Info("forge: archive " + file + " applied: the whole file replaces the image's (sha256 " + sha256 + ")")
	SetArchiveStatus(file, ArchiveStatus{Sha256: sha256, Mode: "file", Applied: true})
}

// MissingTopKey is forge::missingTopKey: the first key of keys missing from
// the top-level JSON object (or why the text is not one); false if they are
// all there.
func MissingTopKey(b []byte, keys []string) (string, bool) {
	root, err := parseStrictJSONArchive(b)
	if err != nil {
		return err.Error(), true
	}
	if !root.isObject() {
		return "The file must be a JSON object.", true
	}
	for _, key := range keys {
		if !root.isMember(key) {
			return "The file has no \"" + key + "\".", true
		}
	}
	return "", false
}

// RecordsFile is forge::RecordsFile: a per-record override whose envelope was
// accepted.
type RecordsFile = archive.RecordsFile

// ReadRecordsOverlay is forge::readRecordsOverlay: server/archive/<file> read
// as {"format": 1, "file": <file>, "records": [...], "delete": [...]};
// false without a file, or (error recorded in the report) if the envelope is rejected.
func ReadRecordsOverlay(file string, allowDelete bool) (RecordsFile, bool) {
	path, ok := ArchiveOverlayPath(file)
	if !ok {
		return RecordsFile{}, false
	}
	var out RecordsFile
	err := func() error {
		b, err := readOverlayBytes(path)
		if err != nil {
			return err
		}
		out.Sha256 = Sha256Hex(b)
		root, err := parseStrictJSONArchive(b)
		if err != nil {
			return err
		}
		if !root.isObject() {
			return errors.New("The file must be a JSON object: {\"format\": 1, \"file\": ..., \"records\": [...]}.")
		}
		for _, name := range root.memberNames() {
			if name != "format" && name != "file" && name != "records" && name != "delete" {
				return errors.New("Unknown top-level key \"" + name + "\".")
			}
		}
		if !root.isMember("format") || !root.get("format").isInt() || root.get("format").asInt() != 1 {
			return errors.New("format must be 1.")
		}
		if !root.isMember("file") || !root.get("file").isString() || root.get("file").s != file {
			return errors.New("file must be \"" + file + "\", the file's own name.")
		}
		if !root.isMember("records") || !root.get("records").isArray() {
			return errors.New("records must be a list of records.")
		}
		if root.isMember("delete") {
			if !allowDelete {
				return errors.New(file + " takes no delete list.")
			}
			if !root.get("delete").isArray() {
				return errors.New("delete must be a list of ids.")
			}
			for _, id := range root.get("delete").arr {
				if !id.isString() && !id.isIntegral() {
					return errors.New("delete must be a list of ids.")
				}
				out.Deletes = append(out.Deletes, valueText(id))
			}
		}
		for n, record := range root.get("records").arr {
			out.Records = append(out.Records, compactJSON(record))
			if record.isObject() && record.isMember("id") && (record.get("id").isString() || record.get("id").isIntegral()) {
				out.RecordIDs = append(out.RecordIDs, valueText(record.get("id")))
			} else {
				out.RecordIDs = append(out.RecordIDs, "#"+strconv.Itoa(n+1))
			}
		}
		return nil
	}()
	if err != nil {
		recordArchiveError(file, out.Sha256, "records", err.Error())
		return RecordsFile{}, false
	}
	return out, true
}

// ReportUnusedArchiveOverlays is forge::reportUnusedArchiveOverlays: at the end
// of startup, the server/archive/*.json files that no loader asked for get an
// error in the report.
func ReportUnusedArchiveOverlays() {
	root := BalanceRoot()
	if root == "" {
		return
	}
	dir := filepath.Join(root, "server", "archive")
	names := overlayCandidates(dir, func(name string) bool {
		archiveState.Lock()
		defer archiveState.Unlock()
		return archiveState.consumed[name]
	})
	for _, name := range names {
		sha := ""
		if b, err := readOverlayBytes(filepath.Join(dir, name)); err == nil {
			sha = Sha256Hex(b)
		}
		recordArchiveError(name, sha, "", "The game server does not take an overlay of "+name+"; nothing was applied.")
	}
}

// MergeRecords is forge::mergeRecords<Record>: an override record that reuses
// the id of a base record replaces it (in its place), a new id is appended at
// the end, "delete" removes. Never throws: the report lists each rejection.
// Same code as for the archivers (archive.MergeRecords), with this forge's
// hooks.
func MergeRecords[R any](file string, base []R, idOf func(*R) string,
	parse func(text string, out *R) *string, validate func(*R) *string, allowDelete bool) []R {
	h := ArchiveHooks()
	return archive.MergeRecords(&h, logger(), file, base, idOf, parse, validate, allowDelete)
}

// fromArchiveStatus converts the report filled by archive.MergeRecords.
func fromArchiveStatus(s archive.ArchiveStatus) ArchiveStatus {
	out := ArchiveStatus{Sha256: s.Sha256, Mode: s.Mode, Applied: s.Applied,
		RecordsReplaced: int32(s.RecordsReplaced), RecordsAdded: int32(s.RecordsAdded),
		RecordsDeleted: int32(s.RecordsDeleted)}
	for _, r := range s.Rejected {
		out.Rejected = append(out.Rejected, RejectedRecord{ID: r.ID, Reason: r.Reason})
	}
	return out
}

// logger is the forge's log (trantor LOG_* in the C++ server).
func logger() *slog.Logger {
	if l := logPtr.Load(); l != nil {
		return l
	}
	return slog.Default()
}
