package imagegen

// The candidates: the images a job brought back, kept under the overlay, under their SHA-256,
// with their record and their thumbnail (always through internal/storage: disk or bucket).
//
//	<balance_root>/workshop/generated/<sha256>.png        the image
//	<balance_root>/workshop/generated/<sha256>.thumb.png  its thumbnail (ThumbSide pixels)
//	<balance_root>/workshop/generated/<sha256>.json       its record (Record)
//
// The overlay neither lists nor publishes the workshop directory (overlay.IsWorkshopPath), and
// the game serves only its content/ subdirectories: a candidate is never served to the game.
// It goes with the overlay into the backups and the data exports.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"

	"bfserver/internal/storage"
)

// GeneratedDir is the directory of the candidates under the overlay root (the workshop's
// directory, overlay.WorkshopDir, checked by a test).
const GeneratedDir = "workshop/generated"

// Record is the record of a candidate, next to it.
type Record struct {
	SHA256   string `json:"sha256"`
	Job      int64  `json:"job"`
	Provider string `json:"provider"`
	// Server is the local server that drew it (batch IG5; "": fal).
	Server     string `json:"server,omitempty"`
	Model      string `json:"model"`
	Endpoint   string `json:"endpoint"`
	Family     string `json:"family"`
	Prompt     string `json:"prompt"`
	References []Ref  `json:"references"`
	Params     Params `json:"params"`
	// CostMicros is the estimated cost of this image (the job's estimate divided by its images).
	CostMicros int64 `json:"estimated_cost_micro_usd"`
	CreatedAt  int64 `json:"created_at"`
	Width      int   `json:"width"`
	Height     int   `json:"height"`
	// Op is the job's operation; Source: for a background removal, the candidate it started
	// from (Op cutout).
	Op     string `json:"op,omitempty"`
	Source string `json:"source,omitempty"`
	// Transparent: the image has a transparent background (no background removal needed).
	Transparent bool `json:"transparent"`
	// DraftID, Slot: the workshop draft and slot of the job (batches IG3 and IG6).
	DraftID int64  `json:"draft_id,omitempty"`
	Slot    string `json:"slot,omitempty"`
}

// Kinds of a candidate's files.
const (
	FileImage = ".png"
	FileThumb = ".thumb.png"
	FileJSON  = ".json"
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidSHA reports whether s is a SHA-256 in lower-case hex.
func ValidSHA(s string) bool { return shaRe.MatchString(s) }

// candidatePath returns the path of a candidate's file under root.
func candidatePath(root, sha, suffix string) string {
	return filepath.Join(root, filepath.FromSlash(GeneratedDir), sha+suffix)
}

// writeCandidate writes a candidate, its thumbnail and its record (atomically, each). The same
// image written twice keeps one copy.
func writeCandidate(root, sha string, c Candidate, rec Record) error {
	if err := storage.MkdirAll(filepath.Join(root, filepath.FromSlash(GeneratedDir)), 0o755); err != nil {
		return err
	}
	meta, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	for _, f := range []struct {
		suffix string
		data   []byte
	}{{FileImage, c.PNG}, {FileThumb, c.Thumb}, {FileJSON, append(meta, '\n')}} {
		if err := storage.WriteFileAtomic(candidatePath(root, sha, f.suffix), f.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// readRecord returns the record of a candidate (ErrNotFound if it is missing).
func readRecord(root, sha string) (Record, error) {
	data, err := readCandidate(root, sha, FileJSON)
	if err != nil {
		return Record{}, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// readCandidate returns a file of a candidate (ErrNotFound if it is missing).
func readCandidate(root, sha, suffix string) ([]byte, error) {
	if root == "" || !ValidSHA(sha) {
		return nil, ErrNotFound
	}
	data, err := storage.ReadFile(candidatePath(root, sha, suffix))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return data, err
}

// removeCandidate deletes the three files of a candidate (a missing one is no error).
func removeCandidate(root, sha string) error {
	if root == "" || !ValidSHA(sha) {
		return nil
	}
	for _, suffix := range []string{FileImage, FileThumb, FileJSON} {
		if err := storage.Remove(candidatePath(root, sha, suffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
