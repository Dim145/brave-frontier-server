package forge

// The number each client dictionary was last published under (extension X13,
// docs/intended-deviations.md). The client downloads a dictionary only when it holds no file of
// that number, so a number must never come back with another content. dictVersion alone draws
// the number from the content, among a thousand: a changed dictionary kept its number once in a
// thousand, and the players then kept their old file (seen on the emulator on 2026-12-25).
//
// The server keeps its own record, <balance_root>/server/.client_texts_versions.json: a hidden
// file, which the overlay neither lists, exports nor lets anyone write. It is read before the
// dictionaries are built (the database is not open yet at that point of startup) and written
// after a startup that published them.
//
//   - A dictionary never recorded takes the number of dictVersion (the version of the dump plus
//     1 to 1,000): a server that gets this rule publishes the numbers it published before, and
//     no client downloads anything.
//   - The same content keeps its number.
//   - A changed content takes the next number above the version of the dump plus 1,000, a range
//     no server published before this rule: plus 1,001 to 2,000, in turn. A number comes back
//     only after a thousand changes of that dictionary. The list the client builds before a
//     download (two names per number below the new one) grows to 4,000 names plus twice the
//     version of the dump, at most.
//
// Without a record that can be read or written, the numbers are those of dictVersion, as before.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"bfserver/internal/storage"
)

// PathClientTextsVersions is the record of the published dictionary numbers, under the overlay.
const PathClientTextsVersions = "server/.client_texts_versions.json"

// dictVersionRecord is what the record keeps of a dictionary.
type dictVersionRecord struct {
	Version int32  `json:"version"`
	Sha256  string `json:"sha256"` // of the published text, as dictVersion hashes it
}

// dictVersionsFile is the record's form.
type dictVersionsFile struct {
	Format       int                          `json:"format"`
	Dictionaries map[string]dictVersionRecord `json:"dictionaries"`
}

// dictVersions gives each dictionary of one build its number. A nil value gives those of
// dictVersion.
type dictVersions struct {
	known map[string]dictVersionRecord // the record as it was read
	next  map[string]dictVersionRecord // what this build publishes
	moved int                          // dictionaries whose content changed since the record
}

// readDictVersions reads the record of an overlay. Without a root or without a file: an empty
// record. A file that cannot be read or understood also gives an empty record, with the error.
func readDictVersions(root string) (map[string]dictVersionRecord, error) {
	known := map[string]dictVersionRecord{}
	if root == "" {
		return known, nil
	}
	b, err := storage.ReadFile(filepath.Join(root, filepath.FromSlash(PathClientTextsVersions)))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return known, nil
		}
		return known, err
	}
	var f dictVersionsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return known, err
	}
	if f.Format != 1 {
		return known, errors.New("unknown format")
	}
	for name, r := range f.Dictionaries {
		known[name] = r
	}
	return known, nil
}

// newDictVersions starts the numbering of one build on a record.
func newDictVersions(known map[string]dictVersionRecord) *dictVersions {
	return &dictVersions{known: known, next: map[string]dictVersionRecord{}}
}

// assign returns the number a dictionary is published under: base is the version of the dump,
// content the published text.
func (v *dictVersions) assign(name string, base int32, content []byte) int32 {
	drawn := dictVersion(base, content)
	if v == nil {
		return drawn
	}
	if _, twice := v.next[name]; twice {
		// Two rows of F_RESOURCE_MST under one name: the record holds one number a name.
		return drawn
	}
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	fresh := base + kDictVersionSpan // the numbers above it were never drawn by dictVersion
	n := drawn
	if was, ok := v.known[name]; ok {
		if was.Sha256 == digest && was.Version > base && was.Version <= fresh+kDictVersionSpan {
			n = was.Version
		} else {
			v.moved++
			if n = max(was.Version, fresh) + 1; n > fresh+kDictVersionSpan {
				n = fresh + 1
			}
		}
	}
	v.next[name] = dictVersionRecord{Version: n, Sha256: digest}
	return n
}

// save writes the record when this build changed it: what it publishes, and what the record
// held of the dictionaries it does not publish. changed false: nothing was written.
func (v *dictVersions) save(root string) (changed bool, err error) {
	if v == nil || root == "" {
		return false, nil
	}
	all := make(map[string]dictVersionRecord, len(v.known)+len(v.next))
	for name, r := range v.known {
		all[name] = r
	}
	for name, r := range v.next {
		if all[name] != r {
			changed = true
		}
		all[name] = r
	}
	if !changed {
		return false, nil
	}
	b, err := json.MarshalIndent(dictVersionsFile{Format: 1, Dictionaries: all}, "", " ")
	if err != nil {
		return true, err
	}
	p := filepath.Join(root, filepath.FromSlash(PathClientTextsVersions))
	return true, storage.WriteFileAtomic(p, append(b, '\n'), 0o644)
}
