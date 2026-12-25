package overlay

// The List cache (batch 129, docs/web/overlay.md § "Reading the state"): the dashboard
// and the Overlay page show the state of each file, which List drew from a full read of
// the overlay on each display (content, SHA-256 digest, dry-run verdict; client_units.json
// and client_texts.json revalidated every 30 s). Now:
//
//   - a single walk of the directory (or of the bucket index, with no network call) gives
//     the size, the date and the ETag (S3) of each file: its stamp;
//   - the digest, the size and the verdict of a file are kept with its stamp and that of
//     each overlay file its verdict read (absent ones included); they are reused as long
//     as none of these stamps changes. The verdicts that read the overlay outside env
//     (client_units.json, client_texts.json and client_texts/) depend on all its files;
//   - each write of the service (save, import, rollback to a version, deletion) clears the
//     cache.
//
// The result is that of a full read: a file changed outside the service (size, date or
// ETag) is reread and revalidated on the next walk. What is not in the overlay (tables and
// archives of the image, client content, data loaded at startup) does not change in
// service: the cache does not watch it (bases.go already assumes so).

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"bfserver/internal/storage"
)

// stamp is what the walk says about a file, without reading it.
type stamp struct {
	size  int64
	mtime time.Time
	etag  string // S3; "" on disk
}

func (a stamp) same(b stamp) bool {
	return a.size == b.size && a.mtime.Equal(b.mtime) && a.etag == b.etag
}

// listing is a walk of the overlay (present files, excluding hidden files and
// directories).
type listing struct {
	paths  []string // relative paths, in walk order (lexical)
	stamps map[string]stamp
	// key: the digest of all the stamps (verdicts that read the whole overlay).
	key string
}

// fileFacts is what the content of a file gives, outside the server state: present,
// digest, size, date, dry-run verdict; or the read error.
type fileFacts struct {
	present bool
	sha     string
	size    int64
	modTime time.Time
	verdict Verdict
	readErr error
}

// depStamp is the stamp of a file read by a verdict (present false: absent then).
type depStamp struct {
	present bool
	st      stamp
}

// listEntry is the digest and the verdict of a file, kept.
type listEntry struct {
	facts fileFacts
	// deps: each overlay file read for the verdict, the file itself included.
	deps map[string]depStamp
	// all: non-empty, the verdict reads the whole overlay: the key of the walk at that time.
	all string
	// until: non-zero, the verdict comes from a 30 s memo (clientUnitsMemo,
	// clientTextsMemo) that could date from another state: to revalidate after.
	until time.Time
}

// valid reports whether the entry holds for the walk ls at the instant now.
func (e listEntry) valid(ls *listing, now time.Time) bool {
	if !e.until.IsZero() && !now.Before(e.until) {
		return false
	}
	if e.all != "" && e.all != ls.key {
		return false
	}
	for p, want := range e.deps {
		st, ok := ls.stamps[p]
		if ok != want.present || ok && !st.same(want.st) {
			return false
		}
	}
	return true
}

// listCache is the entries kept by path.
type listCache struct {
	mu sync.Mutex
	// gen: advanced on each reset; a computation started before does not store its entries.
	gen     uint64
	entries map[string]listEntry
	// compute: one List computation at a time; the next one benefits from the filled cache.
	compute sync.Mutex
	// reads: the overlay files read by List (tests).
	reads int64
}

// reset clears the cache (service write).
func (c *listCache) reset() {
	c.mu.Lock()
	c.gen++
	c.entries = nil
	c.mu.Unlock()
}

// Stamp returns a digest of the overlay as a walk sees it (path, size, date and ETag of each
// file), without reading any: it changes when a file is written, replaced or removed, through
// the service or not. What was computed from the overlay can be kept as long as it does not
// change. "": the overlay is disabled.
func (s *Service) Stamp() (string, error) {
	if !s.Enabled() {
		return "", nil
	}
	ls, err := s.scan()
	if err != nil {
		return "", err
	}
	return ls.key, nil
}

// scan walks the overlay, with the stamp of each file.
func (s *Service) scan() (*listing, error) {
	ls := &listing{stamps: map[string]stamp{}}
	if !s.Enabled() {
		return ls, nil
	}
	root := s.cfg.Root
	if _, err := storage.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return ls, nil
	}
	err := storage.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if p != root && len(d.Name()) > 0 && d.Name()[0] == '.' {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// The directory of the creation workshop (pending files, published files: batches
		// AT1 and AT2) is not the overlay: neither listed, nor validated, nor exported.
		if d.IsDir() && filepath.Dir(p) == filepath.Clean(root) && (d.Name() == WorkshopDir || d.Name() == WorkshopDirLegacy) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		// A link is followed, as storage.Stat and the read follow it.
		var fi fs.FileInfo
		var ierr error
		if d.Type()&fs.ModeSymlink != 0 {
			fi, ierr = storage.Stat(p)
		} else {
			fi, ierr = d.Info()
		}
		var st stamp
		if ierr == nil {
			st = stamp{size: fi.Size(), mtime: fi.ModTime(), etag: storage.ETag(fi)}
		}
		ls.paths = append(ls.paths, rel)
		ls.stamps[rel] = st
		return nil
	})
	// A file under its old name (legacyPaths) is listed under its new one, unless the new one
	// is there too (then it is the one read).
	for i, p := range ls.paths {
		cur := canonicalPath(p)
		if cur == p {
			continue
		}
		if _, both := ls.stamps[cur]; !both {
			ls.stamps[cur] = ls.stamps[p]
			ls.paths[i] = cur
		} else {
			ls.paths[i] = ""
		}
		delete(ls.stamps, p)
	}
	ls.paths = slices.DeleteFunc(ls.paths, func(p string) bool { return p == "" })
	sort.Strings(ls.paths)
	h := sha256.New()
	for _, p := range ls.paths {
		st := ls.stamps[p]
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00%s\n", p, st.size, st.mtime.UnixNano(), st.etag)
	}
	ls.key = hex.EncodeToString(h.Sum(nil))
	return ls, err
}

// factsOf returns p read in e (a single read), its digest and its verdict in the state of
// e. ls: the walk that gives its date (nil: storage.Stat).
func (s *Service) factsOf(e *env, p string, ls *listing) fileFacts {
	spec, _ := Lookup(p)
	data, present, err := e.read(p)
	if err != nil {
		return fileFacts{readErr: err}
	}
	ff := fileFacts{present: present}
	if present {
		ff.sha, ff.size = sha(data), int64(len(data))
		if st, ok := ls.stampOf(p); ok {
			ff.modTime = st.mtime
		} else if fi, err := storage.Stat(s.abs(p)); err == nil {
			ff.modTime = fi.ModTime()
		} else if old, ok := legacyPath(p); ok {
			if fi, err := storage.Stat(s.abs(old)); err == nil {
				ff.modTime = fi.ModTime()
			}
		}
	}
	ff.verdict = e.verdict(spec)
	return ff
}

// stampOf returns the stamp of p in the walk (false: absent, or no walk).
func (ls *listing) stampOf(p string) (stamp, bool) {
	if ls == nil {
		return stamp{}, false
	}
	st, ok := ls.stamps[p]
	return st, ok
}

// listFacts returns the facts of each path of paths: those of the cache when neither the
// file nor those its verdict read have changed (stamps of the walk ls), otherwise read and
// validated (one read per file for the whole computation), then kept.
func (s *Service) listFacts(ls *listing, paths []string) map[string]fileFacts {
	c := &s.list
	now := time.Now()
	c.mu.Lock()
	gen := c.gen
	cached := make(map[string]listEntry, len(paths))
	for _, p := range paths {
		if e, ok := c.entries[p]; ok {
			cached[p] = e
		}
	}
	c.mu.Unlock()

	out := make(map[string]fileFacts, len(paths))
	fresh := map[string]listEntry{}
	shared := map[string]fileRead{}
	sharedMemo := map[string]any{}
	var reads int64
	for _, p := range paths {
		if e, ok := cached[p]; ok && e.valid(ls, now) {
			out[p] = e.facts
			continue
		}
		e := s.newEnv(nil)
		e.shared, e.sharedReads, e.sharedMemo = shared, &reads, sharedMemo
		ff := s.factsOf(e, p, ls)
		out[p] = ff
		if ff.readErr != nil {
			continue // a read error is not kept: reread next time
		}
		ent := listEntry{facts: ff, deps: make(map[string]depStamp, len(e.reads)), until: e.until}
		keep := true
		for d, r := range e.reads {
			if r.err != nil {
				keep = false // verdict drawn from a failed read: revalidated next time
				break
			}
			st, ok := ls.stamps[d]
			ent.deps[d] = depStamp{present: ok, st: st}
		}
		if e.all {
			ent.all = ls.key
		}
		if keep {
			fresh[p] = ent
		}
	}

	c.mu.Lock()
	c.reads += reads
	if c.gen == gen && len(fresh) > 0 {
		if c.entries == nil {
			c.entries = map[string]listEntry{}
		}
		for p, e := range fresh {
			c.entries[p] = e
		}
	}
	c.mu.Unlock()
	return out
}

// listReads returns the files read by List since the service was created (tests).
func (s *Service) listReads() int64 {
	s.list.mu.Lock()
	defer s.list.mu.Unlock()
	return s.list.reads
}

// Warm fills the List cache (digests and verdicts), without reading the database or
// reloading the forge: called in the background at startup, so that the first display of the
// dashboard does not validate the whole overlay.
func (s *Service) Warm() error {
	if !s.Enabled() {
		return nil
	}
	s.list.compute.Lock()
	defer s.list.compute.Unlock()
	ls, err := s.scan()
	if err != nil {
		return err
	}
	_ = s.listFacts(ls, s.listPaths(ls))
	return nil
}

// listPaths returns the paths of List: the present files, those read at startup and
// deleted since, then the fixed files of the registry.
func (s *Service) listPaths(ls *listing) []string {
	paths := append([]string(nil), ls.paths...)
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		seen[p] = true
	}
	// A file read at startup and deleted since: pending too.
	s.bootMu.Lock()
	for p := range s.boot {
		if !seen[p] {
			paths = append(paths, p)
			seen[p] = true
		}
	}
	s.bootMu.Unlock()
	for _, p := range FixedPaths() {
		if !seen[p] {
			paths = append(paths, p)
			seen[p] = true
		}
	}
	return paths
}
