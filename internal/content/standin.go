package content

// Stand-ins (Go extension X42, docs/intended-deviations.md): a file put under the name of a game
// file nobody has, so that the game does not stop on a failed download. The server serves it as
// any other file, but it is not the original: its path stays among the files still wanted
// (inventory.go, the admin's "Missing files" page, the bounties of the public site).
//
// The server tells a stand-in from a game file by itself, when it indexes the names (at startup
// and at each Reindex), in two ways:
//
//   - by its content: the known filler files (standInPrints: an empty scene of a few lines, an
//     empty image), whatever their name. Only a file whose size is the one of a filler is read
//     (once: its SHA-256 is kept as long as its size, date and ETag do not change), so the walk
//     costs a size per file and no read: in an S3 bucket the size comes from the listing;
//   - by a declaration: the file stand-ins.json at the top of a root (next to content/ and mst/)
//     names the files of that root that the content does not give away (a copy of another file
//     under a missing name, a scene assembled from the lines of others), each with the SHA-256
//     of the stand-in. A declaration only holds while the root serves that very content at that
//     path: the day the original takes its place, the path leaves the list by itself.
//
// A stand-in is known by the path the game gets it at ("/content/<path under content/>"); it
// counts for the path it is stored at, in the first root that has that path (the one served).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/storage"
)

// Kinds of stand-ins.
const (
	// KindEmptyScene: a mission script of a few lines that plays nothing (no story).
	KindEmptyScene = "empty-scene"
	// KindFillerImage: an empty image of a few pixels.
	KindFillerImage = "filler-image"
	// KindCopy: another file of the game, copied under the missing name.
	KindCopy = "copy"
	// KindAssembled: a scene put together from the lines of other scripts.
	KindAssembled = "assembled"
	// KindOther: a stand-in of no named kind.
	KindOther = "other"
)

// StandInManifest is the name of the declaration file, at the top of a root.
const StandInManifest = "stand-ins.json"

// Bounds of a declaration file.
const (
	kManifestMaxBytes = 1 << 20
	kManifestMaxFiles = 5000
	kStandInNoteMax   = 300
)

// StandIn is a served file that stands in for a game file nobody has.
type StandIn struct {
	// Path is the path the game gets it at: "/content/<path under content/>".
	Path string
	// Kind is one of the Kind constants.
	Kind string
	// Declared: named by a stand-ins.json; false: known by its content.
	Declared bool
	// Note is the note of its declaration.
	Note string
	Size int64
	// Sum is the SHA-256 of the file, in hexadecimal: the record tells one stand-in from the
	// next one at the same path with it.
	Sum string
}

// ValidStandInKind reports whether kind is one of the Kind constants.
func ValidStandInKind(kind string) bool {
	switch kind {
	case KindEmptyScene, KindFillerImage, KindCopy, KindAssembled, KindOther:
		return true
	}
	return false
}

// fingerprint is a filler file known by its content.
type fingerprint struct {
	size int64
	sum  string // SHA-256, lowercase hexadecimal
	kind string
}

// standInPrints are the filler files a public file server of the community answers under the
// names it does not have: four empty scenes (some settings, a stop, a wait of half a second)
// and two empty images.
var standInPrints = []fingerprint{
	{166, "b1b6fd3ad8d5f9461b62bfd30caf11a2946b1768dc6533582efc5786a0df370f", KindEmptyScene},
	{166, "0cc8617b1a43393e6d74034b0324b1816ad48f553adc13bf06dde38a89c5a1dd", KindEmptyScene},
	{167, "561bfd963a0052446ab4611880783d18b0ecabfc4bb4c3404b724a3cedf0fcb5", KindEmptyScene},
	{136, "4b44fe8504900a179f67f361123274bc7942aa76677313bd9ac7a927bd432e08", KindEmptyScene},
	{69, "6fa466e21df6bf014ed03517399a711777f572b1f0be6a561b947790cda9f634", KindFillerImage},  // PNG, 4 × 4
	{631, "e27bc98ecddd0c64528e174b8eb19e0b0488fc32e550cdc08dc612ebdac51044", KindFillerImage}, // JPEG, 16 × 16
}

// declaration is an entry of a stand-ins.json.
type declaration struct {
	sum  string
	kind string
	note string
}

// manifestJSON is the file stand-ins.json.
type manifestJSON struct {
	Files []struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Kind   string `json:"kind"`
		Note   string `json:"note"`
	} `json:"files"`
}

// readManifest reads the declarations of a root: path under content/ (slashes) -> declaration.
// A root without the file declares nothing; an entry the server cannot use is left out and said
// in problems, the others count.
func readManifest(root string) (decls map[string]declaration, problems []string) {
	file := filepath.Join(root, StandInManifest)
	where := filepath.Base(root) + "/" + StandInManifest
	st, err := storage.Stat(file)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, where+": "+err.Error())
		}
		return nil, problems
	}
	if st.IsDir() || st.Size() > kManifestMaxBytes {
		return nil, []string{fmt.Sprintf("%s: not a file of at most %d bytes", where, kManifestMaxBytes)}
	}
	raw, err := storage.ReadFile(file)
	if err != nil {
		return nil, []string{where + ": " + err.Error()}
	}
	var m manifestJSON
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, []string{where + ": not read: " + err.Error()}
	}
	if len(m.Files) > kManifestMaxFiles {
		problems = append(problems, fmt.Sprintf("%s: %d files declared, only the first %d count", where, len(m.Files), kManifestMaxFiles))
		m.Files = m.Files[:kManifestMaxFiles]
	}
	decls = make(map[string]declaration, len(m.Files))
	for i, f := range m.Files {
		bad := func(why string) {
			problems = append(problems, fmt.Sprintf("%s: file %d (%q): %s", where, i+1, f.Path, why))
		}
		rel := strings.TrimLeft(f.Path, "/")
		if rel != path.Clean(rel) || strings.Contains(rel, "\\") || !strings.HasPrefix(rel, "content/") || len(rel) > kMaxMissPath {
			bad("the path must be the one of a file under content/, like content/event/name.txt")
			continue
		}
		rel = strings.TrimPrefix(rel, "content/")
		sum := strings.ToLower(strings.TrimSpace(f.SHA256))
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != sha256.Size {
			bad("sha256 must be the SHA-256 of the stand-in, 64 hexadecimal digits")
			continue
		}
		kind := strings.TrimSpace(f.Kind)
		if kind == "" {
			kind = KindOther
		}
		if !ValidStandInKind(kind) {
			bad("kind must be " + strings.Join([]string{KindCopy, KindAssembled, KindEmptyScene, KindFillerImage, KindOther}, ", "))
			continue
		}
		if _, twice := decls[rel]; twice {
			bad("declared twice, the first one counts")
			continue
		}
		decls[rel] = declaration{sum: sum, kind: kind, note: cutNote(f.Note)}
	}
	return decls, problems
}

// cutNote returns a note on one line, of at most kStandInNoteMax bytes.
func cutNote(note string) string {
	note = strings.Join(strings.Fields(note), " ")
	if len(note) <= kStandInNoteMax {
		return note
	}
	note = note[:kStandInNoteMax]
	for !utf8.ValidString(note) {
		note = note[:len(note)-1]
	}
	return note
}

// hashed is the SHA-256 of a file as it was when the server read it.
type hashed struct {
	size  int64
	mtime time.Time
	etag  string
	sum   string
}

// hashCache keeps the SHA-256 of the files read to tell the stand-ins, so that a file is read
// once and again only when its size, date or ETag changes. Used by one index build at a time.
type hashCache struct {
	sums map[string]hashed // absolute path -> what was read
	seen map[string]bool   // paths asked for by the build in progress
}

// begin starts a build; end forgets the files the build did not ask for.
func (h *hashCache) begin() { h.seen = map[string]bool{} }

func (h *hashCache) end() {
	for p := range h.sums {
		if !h.seen[p] {
			delete(h.sums, p)
		}
	}
	h.seen = nil
}

// sum returns the SHA-256 of the file p, described by fi.
func (h *hashCache) sum(p string, fi fs.FileInfo) (string, error) {
	if h.sums == nil {
		h.sums = map[string]hashed{}
	}
	if h.seen != nil {
		h.seen[p] = true
	}
	etag := storage.ETag(fi)
	if c, ok := h.sums[p]; ok && c.size == fi.Size() && c.mtime.Equal(fi.ModTime()) && c.etag == etag {
		return c.sum, nil
	}
	f, err := storage.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	h.sums[p] = hashed{size: fi.Size(), mtime: fi.ModTime(), etag: etag, sum: sum}
	return sum, nil
}

// candidate is a file that may be a stand-in: it has the size of a filler, or its root declares it.
type candidate struct {
	root     string
	abs      string
	rel      string // under content/, slashes
	info     fs.FileInfo
	decl     declaration
	declared bool
}

// standInScan gathers, during the walk of the roots, the files that may be stand-ins.
type standInScan struct {
	sizes    map[int64]bool                    // the sizes of the fillers
	decls    map[string]map[string]declaration // root -> path under content/ -> declaration
	matched  map[string]bool                   // root + "\x00" + path: declaration seen in the walk
	cands    []candidate
	problems []string
}

func newStandInScan(roots []string) *standInScan {
	sc := &standInScan{sizes: map[int64]bool{}, decls: map[string]map[string]declaration{}, matched: map[string]bool{}}
	for _, fp := range standInPrints {
		sc.sizes[fp.size] = true
	}
	for _, root := range roots {
		decls, problems := readManifest(root)
		sc.problems = append(sc.problems, problems...)
		if len(decls) > 0 {
			sc.decls[root] = decls
		}
	}
	return sc
}

// file looks at the file served for the path rel (the first root that has it).
func (sc *standInScan) file(root, abs, rel string, d fs.DirEntry) {
	decl, declared := sc.decls[root][rel]
	info, err := d.Info()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	if declared {
		sc.matched[root+"\x00"+rel] = true
	}
	if declared || sc.sizes[info.Size()] {
		sc.cands = append(sc.cands, candidate{root: root, abs: abs, rel: rel, info: info, decl: decl, declared: declared})
	}
}

// finish reads the candidates and stores the stand-ins in idx.
func (sc *standInScan) finish(idx *index, hashes *hashCache) {
	idx.standIns, idx.standNames = map[string]StandIn{}, map[string]string{}
	stale := func(root, rel, why string) {
		idx.standStale = append(idx.standStale, filepath.Base(root)+"/content/"+rel+": "+why)
	}
	for root, decls := range sc.decls {
		for rel := range decls {
			if !sc.matched[root+"\x00"+rel] {
				stale(root, rel, "this root does not serve that path")
			}
		}
	}
	for _, c := range sc.cands {
		sum, err := hashes.sum(c.abs, c.info)
		if err != nil {
			sc.problems = append(sc.problems, "stand-ins: /content/"+c.rel+" not read: "+err.Error())
			continue
		}
		si := StandIn{Path: "/content/" + c.rel, Size: c.info.Size(), Sum: sum}
		switch {
		case c.declared && c.decl.sum == sum:
			si.Kind, si.Declared, si.Note = c.decl.kind, true, c.decl.note
		default:
			if c.declared {
				stale(c.root, c.rel, "the file served has another content")
			}
			for _, fp := range standInPrints {
				if fp.size == si.Size && fp.sum == sum {
					si.Kind = fp.kind
					break
				}
			}
		}
		if si.Kind == "" {
			continue
		}
		idx.standIns[si.Path] = si
		// A request for this name under another directory gets the file the index of the
		// names holds: this one, or another file of the same name.
		if name := strings.ToLower(path.Base(c.rel)); idx.byName[name] == c.abs {
			idx.standNames[name] = si.Path
		}
	}
	sort.Strings(idx.standStale)
	sort.Strings(sc.problems)
	idx.standProblems = sc.problems
}

// has reports whether the roots hold a file at this path under content/ (when they were walked).
func (idx *index) has(rel string) bool {
	dir, name := path.Split(rel)
	names := idx.byDir[strings.TrimSuffix(dir, "/")]
	i := sort.SearchStrings(names, name)
	return i < len(names) && names[i] == name
}

// StandIns returns the stand-ins the server serves, by path. The answer comes from the index:
// a file added since the last Reindex is not in it.
func (s *Store) StandIns() []StandIn {
	idx := s.idx.Load()
	out := make([]StandIn, 0, len(idx.standIns))
	for _, si := range idx.standIns {
		out = append(out, si)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// StandInCount returns the number of stand-ins the server serves.
func (s *Store) StandInCount() int { return len(s.idx.Load().standIns) }

// StandInFor returns the stand-in the server answers a requested path with ("/content/…",
// cleaned): the one stored at that path or, when no root has that path, the one the index of the
// names gives. False: the path is missing, or served by a file that is not a stand-in.
func (s *Store) StandInFor(rel string) (StandIn, bool) {
	rel = path.Clean("/" + strings.TrimLeft(rel, "/"))
	idx := s.idx.Load()
	if si, ok := idx.standIns[rel]; ok {
		return si, true
	}
	if !strings.HasPrefix(rel, "/content/") {
		return StandIn{}, false
	}
	key, ok := idx.standNames[strings.ToLower(path.Base(rel))]
	if !ok || idx.has(strings.TrimPrefix(rel, "/content/")) {
		return StandIn{}, false
	}
	return idx.standIns[key], true
}

// StandInIssues returns what the declarations of stand-ins leave to look at: stale, the declared
// files a root no longer serves with the declared content (the original took the place, or the
// file left: the entry can go); problems, the files and entries the server could not use.
func (s *Store) StandInIssues() (stale, problems []string) {
	idx := s.idx.Load()
	return append([]string(nil), idx.standStale...), append([]string(nil), idx.standProblems...)
}
