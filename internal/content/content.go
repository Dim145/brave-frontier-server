// Package content serves the game files (/content/... and /mst/...) from one or more
// mounted directories (Docker volume) or an S3 bucket (internal/storage: the server then
// relays the object by streaming, under the same domain). Resolution order:
//
//  1. exact path, in each root (the first one wins: overlays can be stacked);
//  2. by file name: the client asks for example for /content/_dlcbundle/X/x.png while
//     the archive stores the file under content/sam/...;
//  3. generated placeholder image for .png/.jpg (a 404 can crash a scene);
//  4. empty 200 for .DS_Store and Thumbs.db (otherwise the "Full Download" gets stuck);
//  5. 404, logged and counted for the inventory of missing files.
package content

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/storage"
)

// Store serves the files of one or more roots containing content/ and mst/.
type Store struct {
	roots  []string
	byName map[string]string // file name (lowercase) -> absolute path (under content/)
	// byDir: directory relative to content/ ("": content/ itself) -> names of its files,
	// sorted, each once (all roots; batch 135, image picker of the admin).
	byDir map[string][]string
	log   *slog.Logger

	mu         sync.Mutex
	misses     map[string]int
	missesFull bool // kMaxMisses reached (logged once)
	pngPH      []byte
	jpgPH      []byte

	// override: Go extension X19 (internal/themes, set by SetOverride); nil: nothing.
	override atomic.Pointer[Override]
}

// Override: for a requested path ("/content/…", cleaned), a file to serve in its place (file,
// "": none) and whether long caching must be forbidden (noCache). Go extension X19: a
// seasonal theme serves its files under the client's fixed names, whose content therefore
// changes under the same address (docs/web/themes.md).
type Override func(rel string) (file string, noCache bool)

// SetOverride sets (or removes, nil) the file replacement.
func (s *Store) SetOverride(f Override) {
	if f == nil {
		s.override.Store(nil)
		return
	}
	s.override.Store(&f)
}

// Cache-Control of the served files: long for versioned paths (Ver<n>_ for the MST tables,
// ?v= for the rest), to revalidate for those a theme changes under the same name.
const (
	cacheLong       = "public, max-age=86400, no-transform"
	cacheRevalidate = "no-cache, no-transform"
)

// New indexes the roots. Each root must contain content/ (and usually mst/).
func New(roots []string, log *slog.Logger) (*Store, error) {
	s := &Store{roots: roots, byName: map[string]string{}, byDir: map[string][]string{}, misses: map[string]int{}, log: log}
	start := time.Now()
	listed := map[string]bool{} // paths relative to content/ already stored in byDir
	for _, root := range roots {
		dir := filepath.Join(root, "content")
		err := storage.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			name := strings.ToLower(d.Name())
			if _, seen := s.byName[name]; !seen { // the first root wins
				s.byName[name] = p
			}
			if rel, err := filepath.Rel(dir, p); err == nil && !listed[filepath.ToSlash(rel)] {
				listed[filepath.ToSlash(rel)] = true
				sub := filepath.ToSlash(filepath.Dir(rel))
				if sub == "." {
					sub = ""
				}
				s.byDir[sub] = append(s.byDir[sub], d.Name())
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, names := range s.byDir {
		sort.Strings(names)
	}
	s.pngPH, s.jpgPH = placeholders()
	log.Info("content indexed", "roots", roots, "files", len(s.byName), "duration", time.Since(start).Round(time.Millisecond))
	return s, nil
}

// ServeHTTP serves /content/... and /mst/... (the path is already cleaned by the caller).
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rel := path.Clean("/" + strings.TrimLeft(r.URL.Path, "/"))
	if strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}
	// 0. Go extension X19: the file of a seasonal theme, instead of the game's one.
	cache := cacheLong
	if f := s.override.Load(); f != nil {
		file, noCache := (*f)(rel)
		if noCache {
			cache = cacheRevalidate
		}
		if file != "" && s.serveFileWith(w, r, file, cache) {
			return
		}
	}
	// 1. exact path
	for _, root := range s.roots {
		if s.serveFileWith(w, r, filepath.Join(root, filepath.FromSlash(rel)), cache) {
			return
		}
	}
	base := path.Base(rel)
	// 2. by name (only under /content)
	if strings.HasPrefix(rel, "/content/") {
		if p, ok := s.byName[strings.ToLower(base)]; ok && s.serveFile(w, r, p) {
			return
		}
	}
	s.miss(rel)
	// 3. and 4. replacements
	switch strings.ToLower(path.Ext(base)) {
	case ".png":
		s.servePlaceholder(w, "image/png", s.pngPH)
		return
	case ".jpg", ".jpeg":
		s.servePlaceholder(w, "image/jpeg", s.jpgPH)
		return
	}
	if base == ".DS_Store" || base == "Thumbs.db" {
		w.WriteHeader(http.StatusOK)
		return
	}
	http.NotFound(w, r)
}

// Find returns the real path of the file content/<rel> (exact path in each root, the first
// one wins), false if it is missing. No lookup by name and no placeholder image: the web
// interface uses a game image only if it really exists (Go extension, docs/web.md).
func (s *Store) Find(rel string) (string, bool) {
	clean := path.Clean("/" + strings.TrimLeft(rel, "/"))
	if strings.Contains(clean, "..") {
		return "", false
	}
	for _, root := range s.roots {
		p := filepath.Join(root, "content", filepath.FromSlash(clean))
		if st, err := storage.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

// HasName reports whether a file of this name exists anywhere under content/. The answer comes
// from the index built at startup: no read, but a file added since is not in it (automatic
// section of the bounties on the public site).
func (s *Store) HasName(name string) bool {
	_, ok := s.byName[strings.ToLower(name)]
	return ok
}

// Dir returns the names of the files of the directory content/<dir> (not those of its
// subdirectories), sorted, as the game serves them: all the content roots, each path once (the
// served file is the one of the first root that has it; the root published by the workshop
// included when it existed at startup). The list comes from the index built at startup,
// without reading the disk or the bucket: a file added since is not in it.
// A copy; nil for an unknown or invalid directory (batch 135, image picker).
func (s *Store) Dir(dir string) []string {
	dir = strings.Trim(dir, "/")
	if dir != "" {
		clean := path.Clean(dir)
		if clean != dir || strings.Contains(dir, "..") || strings.Contains(dir, "\\") {
			return nil
		}
	}
	return slices.Clone(s.byDir[dir])
}

// Has reports whether the file content/<rel> exists (Find).
func (s *Store) Has(rel string) bool {
	_, ok := s.Find(rel)
	return ok
}

func (s *Store) serveFile(w http.ResponseWriter, r *http.Request, p string) bool {
	return s.serveFileWith(w, r, p, cacheLong)
}

func (s *Store) serveFileWith(w http.ResponseWriter, r *http.Request, p, cache string) bool {
	f, err := storage.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	// Versioned paths (Ver<n>_ for the MST tables, ?v= for the rest): long cache, except those
	// a theme changes (cacheRevalidate); no-transform avoids recompression by operators over
	// HTTP.
	w.Header().Set("Cache-Control", cache)
	http.ServeContent(w, r, st.Name(), st.ModTime(), f) // Range, If-Modified-Since, sendfile
	return true
}

func (s *Store) servePlaceholder(w http.ResponseWriter, ctype string, body []byte) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=300, no-transform")
	_, _ = w.Write(body)
}

// kMaxMissPath, kMaxMisses: the inventory of missing files only keeps paths of at most
// kMaxMissPath bytes (the game's are under 200), and kMaxMisses paths.
// Review 127 (1-03): each invented path (up to 1 MiB) stayed in memory until the restart,
// and went whole to the log.
const (
	kMaxMissPath = 256
	kMaxMisses   = 10_000
)

func (s *Store) miss(rel string) {
	if len(rel) > kMaxMissPath {
		return // not a game file; the "http" line of the request is enough
	}
	s.mu.Lock()
	n, known := s.misses[rel]
	full := !known && len(s.misses) >= kMaxMisses
	if !full {
		s.misses[rel] = n + 1
	}
	warnFull := full && !s.missesFull
	s.missesFull = s.missesFull || full
	s.mu.Unlock()
	switch {
	case !known && !full:
		s.log.Warn("missing file", "path", rel)
	case warnFull:
		s.log.Warn("missing-files inventory full: the following paths are no longer recorded", "paths", kMaxMisses)
	}
}

// Misses returns the paths not found and their number of requests (inventory).
func (s *Store) Misses() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.misses))
	for k, v := range s.misses {
		out[k] = v
	}
	return out
}

// SortedMisses returns the missing paths sorted (for /admin and the logs).
func (s *Store) SortedMisses() []string {
	m := s.Misses()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// placeholders generates a 2x2 transparent (PNG) and grey (JPEG) image.
func placeholders() (pngData, jpgData []byte) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	pngData = append([]byte(nil), b.Bytes()...)
	b.Reset()
	gray := image.NewGray(image.Rect(0, 0, 2, 2))
	for i := range gray.Pix {
		gray.Pix[i] = color.Gray{Y: 32}.Y
	}
	_ = jpeg.Encode(&b, gray, nil)
	jpgData = append([]byte(nil), b.Bytes()...)
	return
}
