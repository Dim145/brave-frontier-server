package forge

// Dry-run validators of the overlay files (Go extension, batch W3 of the web interface,
// docs/web/overlay.md): the verdict the server's loader would give on given bytes,
// without reading any file, without touching the status report (forgeStatus.php) or
// the live state. The loaders' pure functions are reused as is (ParseRules,
// parseTuning, parseCapture, ParseStarter, mergeMst); the rest (size, envelope of the
// archive overlays) follows their code step by step. One test per file checks that the
// dry-run validation and the real load agree (validate_test.go).

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
)

// ValidateRules returns the verdict of the rules.json reload (rulesLive.refresh) on
// these bytes. Snapshot nil: the file is rejected (Error), the live rules stay.
// RuleErrors: the rules dropped from a taken file.
func ValidateRules(b []byte) RulesParse {
	if len(b) > kMaxRulesBytes {
		return RulesParse{Error: "rules.json is " + strconv.Itoa(len(b)) + " bytes; at most 1 MiB is read."}
	}
	return ParseRules(string(b))
}

// ValidateTuning returns the verdict on tuning.json (refreshTuning); "" and the values
// taken, or the reason for the rejection (the last good values then stay in force).
func ValidateTuning(b []byte) (Tuning, string) {
	t := DefaultTuning()
	why := parseTuning(string(b), &t)
	return t, why
}

// ValidateCapture returns the verdict on capture.json (refreshCapture).
func ValidateCapture(b []byte) (CaptureRules, string) {
	var c CaptureRules
	why := parseCapture(string(b), &c)
	return c, why
}

// ValidateStarter returns the verdict on starter.json (refreshStarter). unitKnown and
// itemKnown say whether an id is in the game; nil: the live data (unit archive,
// item_mst), like the loader.
func ValidateStarter(b []byte, unitKnown, itemKnown func(int32) bool) StarterParse {
	if len(b) > kMaxStarterBytes {
		return StarterParse{Error: "starter.json is " + strconv.Itoa(len(b)) + " bytes; at most 64 KiB is read."}
	}
	if unitKnown == nil {
		unitKnown = unitInGame
	}
	if itemKnown == nil {
		itemKnown = itemInGame
	}
	return ParseStarter(string(b), unitKnown, itemKnown)
}

// ReadMstBase returns the image's table (mst_root/<file>), read as MergedMstText reads
// it; the error is the status report's sentence.
func ReadMstBase(mstRoot, file string) ([]byte, error) {
	return readOverlayBytes(filepath.Join(mstRoot, file))
}

// ValidateMstOverlay returns the status report server/mst/<file> would get at startup
// (MergedMstText, then the cache's typed read: decode, nil to skip it), from the bytes
// of the image's table (base, or baseErr from ReadMstBase) and of the overlay. Merged:
// the text of the merged table when it is taken.
func ValidateMstOverlay(file string, base []byte, baseErr error, overlay []byte,
	decode func(text []byte) error) (status MstStatus, merged string) {
	err := func() error {
		if len(overlay) > kMaxOverlayBytes {
			return refuse("The file is larger than 32 MiB.")
		}
		status.Sha256 = Sha256Hex(overlay)
		if why, refused := refusedTable(file); refused {
			return refuse(why)
		}
		if baseErr != nil {
			return baseErr
		}
		status.BaseSha256 = Sha256Hex(base)
		text, err := mergeMst(base, overlay, file, &status)
		if err != nil {
			return err
		}
		merged = text
		return nil
	}()
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			status.Error = r.msg
		} else {
			status.Error = "The server could not merge this file: " + err.Error()
		}
		status.Applied = false
		status.RowsReplaced, status.RowsAdded, status.RowsDeleted = 0, 0, 0
		status.GroupsReplaced, status.GroupsAdded, status.GroupsDeleted = 0, 0, 0
		return status, ""
	}
	if decode != nil {
		if err := decode([]byte(merged)); err != nil {
			// RecordMstRejected: the image's table is loaded instead.
			status.Applied = false
			status.Error = "After merging, the table no longer reads: " + PlainReadError(err, []byte(merged))
			status.RowsReplaced, status.RowsAdded, status.RowsDeleted = 0, 0, 0
			status.GroupsReplaced, status.GroupsAdded, status.GroupsDeleted = 0, 0, 0
			return status, ""
		}
	}
	status.Applied = true
	return status, merged
}

// UnusedMstOverlayError returns the status report's sentence for a server/mst/<name>
// that no loader asks for (ReportUnusedMstOverlays).
func UnusedMstOverlayError(name string) string {
	if name == "unit_mst_homebrew.json" {
		return "unit_mst_homebrew.json is not one of the game's tables; nothing was applied."
	}
	return "The game server does not read " + name + "; nothing was applied."
}

// UnusedArchiveOverlayError returns the status report's sentence for a
// server/archive/<name> that no loader asks for (ReportUnusedArchiveOverlays).
func UnusedArchiveOverlayError(name string) string {
	return "The game server does not take an overlay of " + name + "; nothing was applied."
}

// ParseFileOverlay returns a whole-file overlay as ReadFileOverlay hands it to the
// loader; why: why it does not read (the loader then takes the image's file).
func ParseFileOverlay(b []byte) (FileOverlay, string) {
	if len(b) > kMaxOverlayBytes {
		return FileOverlay{}, "The file is larger than 32 MiB."
	}
	return FileOverlay{Bytes: b, Sha256: Sha256Hex(b)}, ""
}

// ParseRecordsOverlay reads the envelope of a per-record overlay
// ({"format": 1, "file": <file>, "records": [...], "delete": [...]}) as
// ReadRecordsOverlay reads it; why not empty: the envelope is rejected (nothing is
// applied). Sha256 is filled as soon as the bytes are read (32 MiB at most).
func ParseRecordsOverlay(file string, b []byte, allowDelete bool) (out RecordsFile, why string) {
	err := func() error {
		if len(b) > kMaxOverlayBytes {
			return refuse("The file is larger than 32 MiB.")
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
		return RecordsFile{Sha256: out.Sha256}, err.Error()
	}
	return out, ""
}

// RulesStatusNow returns the rules.json status report, after the same glance as a game
// request (Rules rereads the file if it changed, at most every 2 s).
func RulesStatusNow() RulesStatus {
	Rules()
	registry.mu.Lock()
	defer registry.mu.Unlock()
	s := registry.rules
	s.Errors = slices.Clone(s.Errors)
	return s
}

// StarterStatusNow returns the starter.json status report, reread if it changed.
func StarterStatusNow() StarterStatus {
	_ = GetStarterPack()
	registry.mu.Lock()
	defer registry.mu.Unlock()
	s := registry.starter
	s.Items = slices.Clone(s.Items)
	s.Units = slices.Clone(s.Units)
	return s
}

// BootedAt returns the end of startup (SetBootInfo), 0 before.
func BootedAt() int64 {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	return registry.bootedAt
}

// MstOverlaysSeenAtBoot returns the server/mst tables that a loader asked for at
// startup (those for which an overlay was there); the other files of the directory got
// "not read" in the status report.
func MstOverlaysSeenAtBoot() []string {
	mstState.Lock()
	defer mstState.Unlock()
	out := make([]string, 0, len(mstState.consumed))
	for name := range mstState.consumed {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
