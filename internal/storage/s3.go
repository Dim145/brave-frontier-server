package storage

// The S3 engine: paths under the mounted root (Mount, BF_BASE_DIR) designate bucket keys
// (Prefix + relative path); the others stay on the local disk.
//
//   - Reading: the bucket is listed at startup (index of all objects: sizes, dates, ETag).
//     Stat, ReadDir and WalkDir read only this index, with no network call. The "live"
//     directories (Live: the balance overlay) are relisted every Poll, as the disk is reread
//     by the forge and the announcements; the rest of the bucket by RefreshAll (Go
//     extension: BF_FILES_RELOAD and the admin's "Reload the game files", so that files
//     uploaded to the bucket are served without a restart).
//   - Open returns a file that streams the object (GET, Range from the position), with no
//     call until something is read: an io.ReadSeeker for http.ServeContent. ReadFile keeps
//     small files in memory, by ETag.
//   - Writing: S3 has neither append nor rename. The written content is kept in memory and
//     sent whole (PutObject) every Flush, then at Close; Rename is a server-side copy
//     followed by a deletion.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Defaults of the S3 engine.
const (
	DefaultS3Region = "us-east-1"
	DefaultS3Poll   = 2 * time.Second
	DefaultS3Flush  = 5 * time.Second
	// s3CacheMaxFile: a file read by ReadFile of at most this size is kept in memory (the
	// manifests of the MST tables reread at each Initialize).
	s3CacheMaxFile = 1 << 20
	// s3CacheBudget: the total memory of this cache.
	s3CacheBudget = 32 << 20
	// s3CacheIdle: a file not reread for this long leaves the cache.
	s3CacheIdle = 2 * time.Minute
	// s3OpTimeout: timeout of a short operation (listing of a live directory, upload, copy,
	// deletion).
	s3OpTimeout = 2 * time.Minute
)

// S3Options holds the settings of the S3 engine (BF_S3_* variables, see docs/s3.md).
type S3Options struct {
	// Endpoint: host[:port] of the S3 service; a scheme (http://, https://) is accepted
	// and takes precedence over Secure.
	Endpoint string
	Bucket   string
	// AccessKey, SecretKey: both empty, anonymous requests.
	AccessKey string
	SecretKey string
	// Region: DefaultS3Region if empty (no GetBucketLocation request).
	Region string
	// Secure: TLS.
	Secure bool
	// BucketLookup: "auto" (default), "path" or "dns" (bucket in the host name).
	BucketLookup string
	// Prefix: prefix of the keys in the bucket ("": root of the bucket).
	Prefix string
	// Mount: the local directory that designates the root of the bucket (+ Prefix).
	Mount string
	// Live: directories under Mount relisted every Poll (files hot-reloaded: the balance
	// overlay).
	Live []string
	// Poll: delay between two listings of the live directories (DefaultS3Poll if zero;
	// negative: never relisted).
	Poll time.Duration
	// Flush: delay before writes are sent (DefaultS3Flush if zero or negative).
	Flush time.Duration
	// Log: logger (slog.Default() if nil).
	Log *slog.Logger
	// Transport: HTTP transport (tests); nil: the one of minio-go.
	Transport http.RoundTripper
}

// S3 is the S3 engine.
type S3 struct {
	opts   S3Options
	client *minio.Client
	core   minio.Core
	log    *slog.Logger
	mount  string // cleaned absolute path
	prefix string // "" or ending with "/"
	cwd    string

	mu      sync.RWMutex
	static  *tree
	live    []*liveTree
	pending map[string]*pendingObject
	// recent: the synchronous writes and deletions (WriteFileAtomic, Remove, Rename, the end
	// of an upload) that a listing started before them may not see yet: those of the live
	// directories always, the others while a full relisting runs (fullSince).
	recent map[string]recentWrite
	// fullSince: start of the full relisting in progress (RefreshAll); zero: none.
	fullSince time.Time
	// fullMu: one full relisting at a time.
	fullMu sync.Mutex

	cacheMu    sync.Mutex
	cache      map[string]*cachedFile
	cacheBytes int64

	flushMu  sync.Mutex // one upload (or one rename) at a time
	stop     context.CancelFunc
	wg       sync.WaitGroup
	once     sync.Once
	pollErr  string
	flushErr map[string]string
	// listHook: called at the start of each listing of a live directory (tests).
	listHook func()
	// fullListHook: called by RefreshAll once the bucket is listed, before the index is
	// replaced (tests).
	fullListHook func()
}

var _ Engine = (*S3)(nil)

// liveTree is a live directory and its latest listing.
type liveTree struct {
	rel  string
	tree *tree
}

// pendingObject is the written content of an object, not yet (or no longer) sent.
type pendingObject struct {
	data    []byte
	dirty   bool
	gen     uint64 // changes at each write
	writers int
	keep    bool // opened for append: kept in memory for the following appends
}

type cachedFile struct {
	etag string
	data []byte
	used time.Time
}

// recentWrite is an object written (node) or deleted (node nil) at instant at.
type recentWrite struct {
	node *objectNode
	at   time.Time
}

// NewS3 opens the bucket and lists it. An error (service unreachable, bucket missing,
// access denied) stops the startup.
func NewS3(ctx context.Context, opts S3Options) (*S3, error) {
	if opts.Bucket == "" {
		return nil, errors.New("S3 storage: bucket not specified")
	}
	host, secure, err := endpointHost(opts.Endpoint, opts.Secure)
	if err != nil {
		return nil, err
	}
	if opts.Region == "" {
		opts.Region = DefaultS3Region
	}
	if opts.Poll == 0 {
		opts.Poll = DefaultS3Poll
	}
	if opts.Flush <= 0 {
		opts.Flush = DefaultS3Flush
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	lookup := minio.BucketLookupAuto
	switch strings.ToLower(opts.BucketLookup) {
	case "", "auto":
	case "path":
		lookup = minio.BucketLookupPath
	case "dns":
		lookup = minio.BucketLookupDNS
	default:
		return nil, fmt.Errorf("S3 storage: BucketLookup auto, path or dns, not %q", opts.BucketLookup)
	}
	client, err := minio.New(host, &minio.Options{
		Creds:        credentials.NewStaticV4(opts.AccessKey, opts.SecretKey, ""),
		Secure:       secure,
		Region:       opts.Region,
		BucketLookup: lookup,
		Transport:    opts.Transport,
	})
	if err != nil {
		return nil, fmt.Errorf("S3 storage: %w", err)
	}
	mount := opts.Mount
	if mount == "" {
		mount = "/"
	}
	if mount, err = filepath.Abs(mount); err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "/"
	}
	prefix := strings.Trim(opts.Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	s := &S3{opts: opts, client: client, core: minio.Core{Client: client}, log: log,
		mount: filepath.Clean(mount), prefix: prefix, cwd: cwd,
		static: newTree(), pending: map[string]*pendingObject{}, cache: map[string]*cachedFile{},
		flushErr: map[string]string{}, recent: map[string]recentWrite{}}

	// The live directories: under the mounted root, with no duplicate or nesting.
	for _, l := range opts.Live {
		rel, ok := s.rel(l)
		if !ok {
			continue // outside the bucket: on the local disk
		}
		if rel == "" {
			log.Warn("S3 storage: the balance overlay is the bucket root; it is not relisted")
			continue
		}
		s.addLive(rel)
	}

	start := time.Now()
	log.Info("S3 storage: listing the bucket", "service", host, "bucket", opts.Bucket, "prefix", prefix)
	checkCtx, cancel := context.WithTimeout(ctx, s3OpTimeout)
	exists, err := client.BucketExists(checkCtx, opts.Bucket)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("S3 storage: bucket %s on %s: %w", opts.Bucket, host, err)
	}
	if !exists {
		return nil, fmt.Errorf("S3 storage: the bucket %s does not exist on %s", opts.Bucket, host)
	}
	lives := make(map[string]*tree, len(s.live))
	for _, l := range s.live {
		lives[l.rel] = newTree()
	}
	err = s.listAll(ctx, func(rel string, n *objectNode) {
		t := s.static
		if l := s.liveFor(rel); l != nil {
			t = lives[l.rel]
		}
		if n == nil {
			t.addDir(rel)
			return
		}
		t.addFile(rel, n)
	})
	if err != nil {
		return nil, fmt.Errorf("S3 storage: listing of bucket %s: %w", opts.Bucket, err)
	}
	files := len(s.static.files)
	for _, l := range s.live {
		l.tree = lives[l.rel]
		files += len(l.tree.files)
	}
	log.Info("S3 storage: bucket listed", "service", host, "bucket", opts.Bucket, "prefix", prefix,
		"root", s.mount, "objects", files, "duration", time.Since(start).Round(time.Millisecond))

	loopCtx, stop := context.WithCancel(context.Background())
	s.stop = stop
	if s.opts.Poll > 0 && len(s.live) > 0 {
		s.wg.Add(1)
		go s.pollLoop(loopCtx)
	}
	s.wg.Add(1)
	go s.flushLoop(loopCtx)
	return s, nil
}

// endpointHost returns the host[:port] for minio-go, and TLS (a scheme overrides secure).
func endpointHost(endpoint string, secure bool) (string, bool, error) {
	if endpoint == "" {
		return "", false, errors.New("S3 storage: endpoint not specified")
	}
	if !strings.Contains(endpoint, "://") {
		return strings.TrimSuffix(endpoint, "/"), secure, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return "", false, fmt.Errorf("S3 storage: endpoint %q: host[:port] or http(s)://host[:port] expected", endpoint)
	}
	switch u.Scheme {
	case "http":
		return u.Host, false, nil
	case "https":
		return u.Host, true, nil
	}
	return "", false, fmt.Errorf("S3 storage: scheme %q not supported (http or https)", u.Scheme)
}

func (s *S3) addLive(rel string) {
	for _, l := range s.live {
		if rel == l.rel || strings.HasPrefix(rel, l.rel+"/") {
			return // already covered
		}
	}
	var kept []*liveTree
	for _, l := range s.live {
		if !strings.HasPrefix(l.rel, rel+"/") { // the widest wins
			kept = append(kept, l)
		}
	}
	s.live = append(kept, &liveTree{rel: rel, tree: newTree()})
}

// Name returns "s3".
func (s *S3) Name() string { return "s3" }

// rel returns the path relative to the mounted root, and true if name is in the bucket.
func (s *S3) rel(name string) (string, bool) {
	p := name
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.cwd, p)
	}
	p = filepath.ToSlash(filepath.Clean(p))
	mount := filepath.ToSlash(s.mount)
	switch {
	case p == mount:
		return "", true
	case mount == "/":
		return p[1:], true
	case strings.HasPrefix(p, mount+"/"):
		return p[len(mount)+1:], true
	}
	return "", false
}

func (s *S3) key(rel string) string { return s.prefix + rel }

// liveFor returns the live directory that contains rel, nil if there is none.
func (s *S3) liveFor(rel string) *liveTree {
	for _, l := range s.live {
		if rel == l.rel || strings.HasPrefix(rel, l.rel+"/") {
			return l
		}
	}
	return nil
}

// treeFor returns the tree that is authoritative for rel (lock held).
func (s *S3) treeFor(rel string) *tree {
	if l := s.liveFor(rel); l != nil {
		return l.tree
	}
	return s.static
}

func (s *S3) baseName(rel string) string {
	if rel == "" {
		return filepath.Base(s.mount)
	}
	_, name := splitRel(rel)
	return name
}

func (s *S3) dirInfo(rel string) *ObjectInfo {
	return &ObjectInfo{name: s.baseName(rel), dir: true}
}

func (s *S3) fileInfo(rel string, n *objectNode) *ObjectInfo {
	return &ObjectInfo{Key: s.key(rel), ETag: n.etag, name: s.baseName(rel), size: n.size, mtime: n.mtime}
}

// statLocked returns the object or directory rel, nil if it does not exist (lock held).
func (s *S3) statLocked(rel string) *ObjectInfo {
	if l := s.liveFor(rel); l != nil {
		if n := l.tree.files[rel]; n != nil {
			return s.fileInfo(rel, n)
		}
		if _, ok := l.tree.dirs[rel]; ok {
			return s.dirInfo(rel)
		}
		return nil
	}
	if n := s.static.files[rel]; n != nil {
		return s.fileInfo(rel, n)
	}
	if _, ok := s.static.dirs[rel]; ok || rel == "" {
		return s.dirInfo(rel)
	}
	// A parent of a non-empty live directory.
	for _, l := range s.live {
		if _, ok := l.tree.dirs[rel]; ok {
			return s.dirInfo(rel)
		}
	}
	return nil
}

// childrenLocked returns the children of directory rel (lock held; do not modify).
func (s *S3) childrenLocked(rel string) map[string]bool {
	if l := s.liveFor(rel); l != nil {
		return l.tree.dirs[rel]
	}
	children := s.static.dirs[rel]
	merged := false
	for _, l := range s.live {
		lc, ok := l.tree.dirs[rel]
		if !ok {
			continue
		}
		if !merged {
			out := make(map[string]bool, len(children)+len(lc))
			for k, v := range children {
				out[k] = v
			}
			children, merged = out, true
		}
		for k, v := range lc {
			children[k] = children[k] || v
		}
	}
	return children
}

func notExist(op, name string) error {
	return &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
}

// s3Err returns an S3 error as a file error (NoSuchKey: fs.ErrNotExist).
func s3Err(op, name string, err error) error {
	if err == nil {
		return nil
	}
	resp := minio.ToErrorResponse(err)
	if resp.Code == "NoSuchKey" || resp.Code == "NotFound" || resp.StatusCode == http.StatusNotFound {
		return notExist(op, name)
	}
	if resp.Code == "AccessDenied" || resp.StatusCode == http.StatusForbidden {
		return &fs.PathError{Op: op, Path: name, Err: fmt.Errorf("%w (S3: %v)", fs.ErrPermission, err)}
	}
	return &fs.PathError{Op: op, Path: name, Err: err}
}

// Stat reads the index (no network call).
func (s *S3) Stat(name string) (fs.FileInfo, error) {
	rel, ok := s.rel(name)
	if !ok {
		return os.Stat(name)
	}
	s.mu.RLock()
	info := s.statLocked(rel)
	s.mu.RUnlock()
	if info == nil {
		return nil, notExist("stat", name)
	}
	return info, nil
}

// ReadDir reads the index, entries sorted by name.
func (s *S3) ReadDir(name string) ([]fs.DirEntry, error) {
	rel, ok := s.rel(name)
	if !ok {
		return os.ReadDir(name)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	info := s.statLocked(rel)
	if info == nil {
		return nil, notExist("open", name)
	}
	if !info.dir {
		return nil, &fs.PathError{Op: "readdirent", Path: name, Err: syscall.ENOTDIR}
	}
	children := s.childrenLocked(rel)
	out := make([]fs.DirEntry, 0, len(children))
	for _, child := range sortedNames(children) {
		childRel := joinRel(rel, child)
		var ci *ObjectInfo
		if children[child] {
			ci = s.dirInfo(childRel)
		} else if ci = s.statLocked(childRel); ci == nil {
			continue
		}
		out = append(out, fs.FileInfoToDirEntry(ci))
	}
	return out, nil
}

// WalkDir is filepath.WalkDir over the index.
func (s *S3) WalkDir(root string, fn fs.WalkDirFunc) error {
	if _, ok := s.rel(root); !ok {
		return filepath.WalkDir(root, fn)
	}
	return walkDir(s, root, fn)
}

// EvalSymlinks: no link in a bucket, the cleaned path if it exists.
func (s *S3) EvalSymlinks(name string) (string, error) {
	if _, ok := s.rel(name); !ok {
		return filepath.EvalSymlinks(name)
	}
	if _, err := s.Stat(name); err != nil {
		return "", err
	}
	return filepath.Clean(name), nil
}

// Open returns a file that streams the object (no call before the first read).
func (s *S3) Open(name string) (File, error) {
	rel, ok := s.rel(name)
	if !ok {
		return Local{}.Open(name)
	}
	s.mu.RLock()
	info := s.statLocked(rel)
	var data []byte
	p := s.pending[rel]
	if p != nil {
		data = bytes.Clone(p.data)
	}
	s.mu.RUnlock()
	if info == nil {
		return nil, notExist("open", name)
	}
	if info.dir {
		return &dirFile{name: name, info: info}, nil
	}
	if p != nil {
		return &memFile{name: name, info: info, r: bytes.NewReader(data)}, nil
	}
	return &s3File{s: s, name: name, key: s.key(rel), info: info}, nil
}

// ReadFile returns the whole object; a small file reread with the same ETag comes from the
// cache.
func (s *S3) ReadFile(name string) ([]byte, error) {
	rel, ok := s.rel(name)
	if !ok {
		return os.ReadFile(name)
	}
	s.mu.RLock()
	info := s.statLocked(rel)
	var data []byte
	pending := false
	if p := s.pending[rel]; p != nil {
		data, pending = bytes.Clone(p.data), true
	}
	s.mu.RUnlock()
	if info == nil {
		return nil, notExist("open", name)
	}
	if info.dir {
		return nil, &fs.PathError{Op: "read", Path: name, Err: syscall.EISDIR}
	}
	if pending {
		return data, nil
	}
	if b, ok := s.cached(rel, info.ETag); ok {
		return b, nil
	}
	body, _, _, err := s.core.GetObject(context.Background(), s.opts.Bucket, info.Key, minio.GetObjectOptions{})
	if err != nil {
		return nil, s3Err("open", name, err)
	}
	defer body.Close()
	data, err = io.ReadAll(body)
	if err != nil {
		return nil, s3Err("read", name, err)
	}
	s.remember(rel, info.ETag, data)
	return data, nil
}

func (s *S3) cached(rel, etag string) ([]byte, bool) {
	if etag == "" {
		return nil, false
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	c := s.cache[rel]
	if c == nil || c.etag != etag {
		return nil, false
	}
	c.used = time.Now()
	return bytes.Clone(c.data), true
}

func (s *S3) remember(rel, etag string, data []byte) {
	if etag == "" || len(data) > s3CacheMaxFile {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if old := s.cache[rel]; old != nil {
		s.cacheBytes -= int64(len(old.data))
		delete(s.cache, rel)
	}
	if s.cacheBytes+int64(len(data)) > s3CacheBudget {
		return
	}
	s.cache[rel] = &cachedFile{etag: etag, data: bytes.Clone(data), used: time.Now()}
	s.cacheBytes += int64(len(data))
}

func (s *S3) evictCache(now time.Time) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	for rel, c := range s.cache {
		if now.Sub(c.used) > s3CacheIdle {
			s.cacheBytes -= int64(len(c.data))
			delete(s.cache, rel)
		}
	}
}

// OpenFile: for reading, Open; for writing, O_TRUNC (or a new file) or O_APPEND.
func (s *S3) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	rel, ok := s.rel(name)
	if !ok {
		return Local{}.OpenFile(name, flag, perm)
	}
	if flag&(os.O_WRONLY|os.O_RDWR) == 0 {
		return s.Open(name)
	}
	appendMode := flag&os.O_APPEND != 0
	for attempt := 0; ; attempt++ {
		s.mu.RLock()
		info := s.statLocked(rel)
		loaded := s.pending[rel] != nil
		s.mu.RUnlock()
		switch {
		case info != nil && info.dir:
			return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.EISDIR}
		case info == nil && flag&os.O_CREATE == 0:
			return nil, notExist("open", name)
		case info != nil && flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0:
			return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrExist}
		case info != nil && !appendMode && flag&os.O_TRUNC == 0:
			// Rewriting the middle of an object: nothing in the server does it.
			return nil, &fs.PathError{Op: "open", Path: name, Err: errors.ErrUnsupported}
		}
		// Append to an object already sent: its content is reread once.
		var existing []byte
		needLoad := appendMode && info != nil && !loaded
		if needLoad {
			body, _, _, err := s.core.GetObject(context.Background(), s.opts.Bucket, info.Key, minio.GetObjectOptions{})
			if err != nil {
				return nil, s3Err("open", name, err)
			}
			existing, err = io.ReadAll(body)
			body.Close()
			if err != nil {
				return nil, s3Err("read", name, err)
			}
		}
		s.mu.Lock()
		p := s.pending[rel]
		if p == nil && appendMode && info != nil && !needLoad && attempt < 3 {
			// Sent and forgotten in the meantime: reread its content.
			s.mu.Unlock()
			continue
		}
		if p == nil {
			p = &pendingObject{data: existing}
			s.pending[rel] = p
			if !appendMode || info == nil {
				p.dirty = true // new object, or truncated
				p.gen++
			}
		}
		if !appendMode {
			p.data, p.dirty = nil, true
			p.gen++
		}
		p.keep = p.keep || appendMode
		p.writers++
		if p.dirty {
			s.touchLocked(rel, p)
		}
		s.mu.Unlock()
		return &s3Writer{s: s, name: name, rel: rel}, nil
	}
}

// touchLocked updates the index after a write (lock held).
func (s *S3) touchLocked(rel string, p *pendingObject) {
	t := s.treeFor(rel)
	n := t.files[rel]
	if n == nil {
		n = &objectNode{}
		t.addFile(rel, n)
	}
	n.size, n.mtime = int64(len(p.data)), time.Now()
	if p.dirty {
		n.etag = ""
	}
}

func (s *S3) write(rel string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[rel]
	if p == nil { // renamed or deleted while it was open
		p = &pendingObject{}
		s.pending[rel] = p
	}
	p.data = append(p.data, b...)
	p.dirty = true
	p.gen++
	s.touchLocked(rel, p)
}

func (s *S3) closeWriter(rel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pending[rel]; p != nil && p.writers > 0 {
		p.writers--
	}
}

// Flush sends the pending writes right away.
func (s *S3) Flush() error {
	ctx, cancel := context.WithTimeout(context.Background(), s3OpTimeout)
	defer cancel()
	return s.flush(ctx)
}

func (s *S3) flush(ctx context.Context) error {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	type job struct {
		rel  string
		data []byte
		gen  uint64
	}
	var jobs []job
	s.mu.Lock()
	for rel, p := range s.pending {
		if p.dirty {
			jobs = append(jobs, job{rel: rel, data: bytes.Clone(p.data), gen: p.gen})
			p.dirty = false
		}
	}
	s.mu.Unlock()
	var firstErr error
	for _, j := range jobs {
		info, err := s.client.PutObject(ctx, s.opts.Bucket, s.key(j.rel), bytes.NewReader(j.data),
			int64(len(j.data)), minio.PutObjectOptions{DisableContentSha256: true})
		s.mu.Lock()
		p := s.pending[j.rel]
		if err != nil {
			if p != nil {
				p.dirty = true
			}
			if firstErr == nil {
				firstErr = s3Err("write", j.rel, err)
			}
		} else if p != nil && p.gen == j.gen {
			if n := s.treeFor(j.rel).files[j.rel]; n != nil {
				n.etag = info.ETag
				if !info.LastModified.IsZero() {
					n.mtime = info.LastModified
				}
			}
			if p.writers == 0 && !p.keep {
				delete(s.pending, j.rel) // read back from the bucket from now on
				if n := s.treeFor(j.rel).files[j.rel]; n != nil {
					s.noteLocked(j.rel, n) // a listing started before the upload lacks it
				}
			}
		}
		s.mu.Unlock()
		s.reportFlush(j.rel, err)
	}
	return firstErr
}

// reportFlush logs an upload failure once as long as it does not change.
func (s *S3) reportFlush(rel string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if prev := s.flushErr[rel]; prev != msg {
		if msg != "" {
			s.log.Warn("S3 storage: upload failed, retrying later", "key", s.key(rel), "error", msg)
			s.flushErr[rel] = msg
		} else {
			s.log.Info("S3 storage: upload restored", "key", s.key(rel))
			delete(s.flushErr, rel)
		}
	}
}

func (s *S3) flushLoop(ctx context.Context) {
	defer s.wg.Done()
	t := time.NewTicker(s.opts.Flush)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			opCtx, cancel := context.WithTimeout(ctx, s3OpTimeout)
			_ = s.flush(opCtx)
			cancel()
			s.evictCache(now)
		}
	}
}

func (s *S3) pollLoop(ctx context.Context) {
	defer s.wg.Done()
	t := time.NewTicker(s.opts.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.RefreshLive(ctx)
		}
	}
}

// RefreshLive relists the live directories (called every Poll).
func (s *S3) RefreshLive(ctx context.Context) {
	s.mu.RLock()
	lives := append([]*liveTree(nil), s.live...)
	s.mu.RUnlock()
	var failure error
	started := time.Now()
	for _, l := range lives {
		t := newTree()
		if s.listHook != nil {
			s.listHook()
		}
		opCtx, cancel := context.WithTimeout(ctx, s3OpTimeout)
		err := s.list(opCtx, l.rel, func(rel string, n *objectNode) {
			if n == nil {
				t.addDir(rel)
			} else {
				t.addFile(rel, n)
			}
		})
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failure = fmt.Errorf("%s: %w", s.key(l.rel), err)
			continue
		}
		s.mu.Lock()
		// The server's writes not yet sent stay visible.
		for rel, p := range s.pending {
			if rel == l.rel || strings.HasPrefix(rel, l.rel+"/") {
				n := &objectNode{size: int64(len(p.data)), mtime: time.Now()}
				if old := l.tree.files[rel]; old != nil {
					n = old
				}
				t.addFile(rel, n)
			}
		}
		// A synchronous write or deletion finished after the start of this listing takes
		// precedence over it: the listing may not see it yet.
		for rel, w := range s.recent {
			if (rel != l.rel && !strings.HasPrefix(rel, l.rel+"/")) || w.at.Before(started) {
				continue
			}
			if w.node == nil {
				t.removeFile(rel)
			} else {
				t.addFile(rel, w.node)
			}
		}
		l.tree = t
		s.mu.Unlock()
	}
	if failure == nil {
		s.mu.Lock()
		for rel, w := range s.recent {
			// A listing started afterwards has seen it; outside the live directories, the full
			// relisting in progress (RefreshAll) still needs it.
			if w.at.Before(started) && s.liveFor(rel) != nil {
				delete(s.recent, rel)
			}
		}
		s.mu.Unlock()
	}
	msg := ""
	if failure != nil {
		msg = failure.Error()
	}
	if msg != s.pollErr {
		if msg != "" {
			s.log.Warn("S3 storage: overlay listing failed, the previous one stays in use", "error", msg)
		} else {
			s.log.Info("S3 storage: overlay listing restored")
		}
		s.pollErr = msg
	}
}

// noteLocked records a synchronous change of the index (node nil: deletion) for the listings
// started before it: always in a live directory, elsewhere while a full relisting runs (lock
// held).
func (s *S3) noteLocked(rel string, node *objectNode) {
	if s.liveFor(rel) != nil || !s.fullSince.IsZero() {
		s.recent[rel] = recentWrite{node: node, at: time.Now()}
	}
}

// RefreshStats says what a full relisting (RefreshAll) found compared to the index it replaces,
// outside the live directories.
type RefreshStats struct {
	Objects  int // objects of the new index
	Added    int // keys new since the previous index
	Removed  int // keys gone
	Changed  int // same key, other content (ETag or size)
	Duration time.Duration
}

// RefreshAll relists the whole bucket and replaces the index of everything outside the live
// directories (those have RefreshLive). What the server wrote meanwhile stays visible: the
// writes not sent yet, and the writes, deletions and renames done after the start of the
// listing, which it may not see. The directories of the previous index stay, as on a disk. A
// failed listing leaves the index as it was. One relisting at a time.
func (s *S3) RefreshAll(ctx context.Context) (RefreshStats, error) {
	s.fullMu.Lock()
	defer s.fullMu.Unlock()
	started := time.Now()
	s.mu.Lock()
	s.fullSince = started
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.fullSince = time.Time{}
		for rel := range s.recent {
			if s.liveFor(rel) == nil {
				delete(s.recent, rel) // only a full relisting needed it
			}
		}
		s.mu.Unlock()
	}()

	// s.live is set by NewS3 and never changes: liveFor needs no lock.
	t := newTree()
	err := s.listAll(ctx, func(rel string, n *objectNode) {
		if s.liveFor(rel) != nil {
			return
		}
		if n == nil {
			t.addDir(rel)
			return
		}
		t.addFile(rel, n)
	})
	if err != nil {
		return RefreshStats{}, fmt.Errorf("S3 storage: relisting of bucket %s: %w", s.opts.Bucket, err)
	}
	if s.fullListHook != nil {
		s.fullListHook()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.static
	for dir := range old.dirs {
		if dir != "" && s.liveFor(dir) == nil {
			t.addDir(dir)
		}
	}
	// The server's writes not yet sent: their in-memory size and date.
	for rel, p := range s.pending {
		if s.liveFor(rel) != nil {
			continue
		}
		n := old.files[rel]
		if n == nil {
			n = &objectNode{size: int64(len(p.data)), mtime: time.Now()}
		}
		t.addFile(rel, n)
	}
	for rel, w := range s.recent {
		if s.liveFor(rel) != nil || w.at.Before(started) {
			continue
		}
		if w.node == nil {
			t.removeFile(rel)
		} else {
			t.addFile(rel, w.node)
		}
	}
	st := RefreshStats{Objects: len(t.files), Duration: time.Since(started)}
	for rel, n := range t.files {
		o := old.files[rel]
		switch {
		case o == nil:
			st.Added++
		case o.size != n.size || (o.etag != "" && n.etag != "" && o.etag != n.etag):
			st.Changed++
		}
	}
	for rel := range old.files {
		if t.files[rel] == nil {
			st.Removed++
		}
	}
	s.static = t
	return st, nil
}

// list calls add for each object under the relative directory (n nil: directory marker,
// key ending with "/").
func (s *S3) list(ctx context.Context, relDir string, add func(rel string, n *objectNode)) error {
	prefix := s.prefix
	if relDir != "" {
		prefix += relDir + "/"
	}
	for obj := range s.client.ListObjects(ctx, s.opts.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return obj.Err
		}
		s.addListed(obj, add)
	}
	// minio-go ends the channel with no error when the context ends between two pages.
	return ctx.Err()
}

// addListed passes a listed object to add (n nil: directory marker).
func (s *S3) addListed(obj minio.ObjectInfo, add func(rel string, n *objectNode)) {
	rel := strings.TrimPrefix(obj.Key, s.prefix)
	marker := strings.HasSuffix(rel, "/")
	rel, ok := cleanRel(strings.TrimSuffix(rel, "/"))
	if !ok {
		return
	}
	if marker {
		add(rel, nil)
		return
	}
	add(rel, &objectNode{size: obj.Size, mtime: obj.LastModified, etag: obj.ETag})
}

// The startup listing, in parallel: an S3 listing returns at most 1,000 keys per request,
// and the game content has 76,000 (26 s in a row on RustFS, 8 s this way).
const (
	s3ListWorkers  = 16 // simultaneous listings
	s3ListMaxDepth = 3  // at this depth, a prefix is listed recursively
)

// A listing request that gets no answer would hold the startup with no end: minio-go waits one
// minute for the headers of a response, then sends it again up to 10 times, and waits for its
// body with no limit (docs/s3.md "Slow startup listing"). So each prefix is watched: no key for
// s3ListStall, its listing is abandoned and started again; after s3ListAttempts the listing
// fails, and the startup with it. A slow service is not a stalled one: on a loaded machine,
// RustFS took up to 23 s for a page of 1,000 keys (2026-12-13). Variables, not constants: the
// tests shorten them.
var (
	s3ListStall    = s3OpTimeout
	s3ListAttempts = 3
	// s3ListProgress: delay between two progress lines of a full listing.
	s3ListProgress = 30 * time.Second
)

// errListStalled: a listing request brought no key for s3ListStall.
var errListStalled = errors.New("no answer")

// s3ListCollect: a full listing runs the garbage collector every this many keys. minio-go
// decodes each page of an answer into structures of about 4 KiB a key, dead once the key is
// indexed: 290 MiB for the 76,000 files of the game. The collector only starts when the heap
// reaches its goal, twice the live heap by default, so a server with that much room let them
// pile up, and its resident memory rose by 300 MiB for three minutes at every relisting
// (BF_FILES_RELOAD; production, 2026-12-23, docs/s3.md "Memory of a listing"). Collected as
// the listing goes, they never amount to more than about 40 MiB. A variable for the tests.
var s3ListCollect int64 = 10_000

// listAll lists the whole bucket (under the prefix): the first levels directory by
// directory (delimiter "/"), then each prefix of depth s3ListMaxDepth
// (game_content/content/<dossier>/) with a single recursive listing, in parallel. A
// directory is listed with the delimiter only at low depth: on RustFS, such a listing costs
// as much as a recursive listing. A prefix whose listing stalls is listed again (s3ListStall,
// s3ListAttempts); a listing that lasts logs its progress every s3ListProgress.
func (s *S3) listAll(ctx context.Context, add func(rel string, n *objectNode)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		sem     = make(chan struct{}, s3ListWorkers)
		errOnce sync.Once
		failure error
		listed  atomic.Int64 // keys received
		pending atomic.Int64 // prefixes not listed yet
	)
	fail := func(err error) {
		errOnce.Do(func() {
			failure = err
			cancel()
		})
	}
	var walk func(prefix string, depth int)
	walk = func(prefix string, depth int) {
		defer wg.Done()
		defer pending.Add(-1)
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		recursive := depth >= s3ListMaxDepth
		var subs []string
		for attempt := 1; ; attempt++ {
			subs = subs[:0]
			err := s.listPrefix(ctx, prefix, recursive, func(obj minio.ObjectInfo) {
				if listed.Add(1)%s3ListCollect == 0 {
					runtime.GC() // the other prefixes go on meanwhile
				}
				// A common prefix (subdirectory) has neither ETag nor date.
				if !recursive && obj.Key != prefix && strings.HasSuffix(obj.Key, "/") && obj.ETag == "" &&
					obj.LastModified.IsZero() {
					subs = append(subs, obj.Key)
					return
				}
				// The keys of an abandoned attempt come again: adding twice changes nothing.
				mu.Lock()
				s.addListed(obj, add)
				mu.Unlock()
			})
			if err == nil || ctx.Err() != nil {
				break
			}
			if !errors.Is(err, errListStalled) {
				fail(err)
				break
			}
			if attempt >= s3ListAttempts {
				fail(fmt.Errorf("prefix %q: %w for %s, %d times", prefix, err, s3ListStall, attempt))
				break
			}
			s.log.Warn("S3 storage: a listing request got no answer; listing the prefix again",
				"prefix", prefix, "waited", s3ListStall, "attempt", attempt+1, "of", s3ListAttempts)
		}
		<-sem
		if ctx.Err() != nil {
			return
		}
		pending.Add(int64(len(subs)))
		for _, sub := range subs {
			wg.Add(1)
			go walk(sub, depth+1)
		}
	}
	// Progress: a long listing is not silent.
	start := time.Now()
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(s3ListProgress)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				s.log.Info("S3 storage: listing the bucket", "bucket", s.opts.Bucket, "keys", listed.Load(),
					"prefixes_left", pending.Load(), "elapsed", time.Since(start).Round(time.Second))
			}
		}
	}()
	pending.Add(1)
	wg.Add(1)
	go walk(s.prefix, 0)
	wg.Wait()
	close(done)
	<-stopped
	if failure == nil && ctx.Err() != nil {
		failure = ctx.Err()
	}
	return failure
}

// listPrefix lists a prefix (recursive: whole subtree; otherwise one level, the
// subdirectories as common prefixes) and calls each for each key. A request that brings no key
// for s3ListStall is abandoned: errListStalled.
func (s *S3) listPrefix(ctx context.Context, prefix string, recursive bool, each func(minio.ObjectInfo)) error {
	lctx, cancel := context.WithCancelCause(ctx)
	stall := time.AfterFunc(s3ListStall, func() { cancel(errListStalled) })
	ch := s.client.ListObjects(lctx, s.opts.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: recursive})
	defer func() {
		stall.Stop()
		cancel(nil)
		for range ch { // minio-go's goroutine ends once the channel is drained
		}
	}()
	// minio-go ends the channel with no error when the context is cancelled between two pages:
	// the cause of the cancellation says whether the listing is complete.
	ended := func(err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(context.Cause(lctx), errListStalled):
			return errListStalled
		}
		return err
	}
	for obj := range ch {
		if obj.Err != nil {
			return ended(obj.Err)
		}
		stall.Reset(s3ListStall)
		each(obj)
	}
	return ended(nil)
}

// Rename does a server-side copy then a deletion (or moves the pending content).
func (s *S3) Rename(oldpath, newpath string) error {
	oldRel, oldIn := s.rel(oldpath)
	newRel, newIn := s.rel(newpath)
	if !oldIn && !newIn {
		return os.Rename(oldpath, newpath)
	}
	if oldIn != newIn {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), s3OpTimeout)
	defer cancel()

	s.mu.Lock()
	info := s.statLocked(oldRel)
	if info == nil {
		s.mu.Unlock()
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.ENOENT}
	}
	if info.dir {
		s.mu.Unlock()
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: errors.ErrUnsupported}
	}
	if p := s.pending[oldRel]; p != nil {
		// The in-memory content becomes that of the new key, sent on the next pass; the
		// old key disappears from the bucket.
		delete(s.pending, oldRel)
		p.dirty = true
		p.gen++
		s.pending[newRel] = p
		s.treeFor(oldRel).removeFile(oldRel)
		s.noteLocked(oldRel, nil)
		s.touchLocked(newRel, p)
		s.mu.Unlock()
		err := s.client.RemoveObject(ctx, s.opts.Bucket, s.key(oldRel), minio.RemoveObjectOptions{})
		if err := s3Err("rename", oldpath, err); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
		}
		return nil
	}
	s.mu.Unlock()
	up, err := s.client.CopyObject(ctx, minio.CopyDestOptions{Bucket: s.opts.Bucket, Object: s.key(newRel)},
		minio.CopySrcOptions{Bucket: s.opts.Bucket, Object: s.key(oldRel)})
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: s3Err("rename", oldpath, err)}
	}
	if err := s.client.RemoveObject(ctx, s.opts.Bucket, s.key(oldRel), minio.RemoveObjectOptions{}); err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: s3Err("rename", oldpath, err)}
	}
	s.mu.Lock()
	delete(s.pending, newRel)
	s.treeFor(oldRel).removeFile(oldRel)
	mtime := up.LastModified
	if mtime.IsZero() {
		mtime = time.Now()
	}
	node := &objectNode{size: info.size, mtime: mtime, etag: up.ETag}
	s.treeFor(newRel).addFile(newRel, node)
	s.noteLocked(oldRel, nil)
	s.noteLocked(newRel, node)
	s.mu.Unlock()
	return nil
}

// Mkdir creates an implicit directory (nothing is written to the bucket).
func (s *S3) Mkdir(name string, perm fs.FileMode) error {
	rel, ok := s.rel(name)
	if !ok {
		return os.Mkdir(name, perm)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statLocked(rel) != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrExist}
	}
	s.treeFor(rel).addDir(rel)
	return nil
}

// MkdirAll creates implicit directories.
func (s *S3) MkdirAll(name string, perm fs.FileMode) error {
	rel, ok := s.rel(name)
	if !ok {
		return os.MkdirAll(name, perm)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if info := s.statLocked(rel); info != nil {
		if info.dir {
			return nil
		}
		return &fs.PathError{Op: "mkdir", Path: name, Err: syscall.ENOTDIR}
	}
	s.treeFor(rel).addDir(rel)
	return nil
}

// Remove deletes the object.
func (s *S3) Remove(name string) error {
	rel, ok := s.rel(name)
	if !ok {
		return os.Remove(name)
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	info := s.statLocked(rel)
	if info == nil {
		s.mu.Unlock()
		return notExist("remove", name)
	}
	if info.dir {
		s.mu.Unlock()
		return &fs.PathError{Op: "remove", Path: name, Err: errors.ErrUnsupported}
	}
	delete(s.pending, rel)
	s.treeFor(rel).removeFile(rel)
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), s3OpTimeout)
	defer cancel()
	if err := s.client.RemoveObject(ctx, s.opts.Bucket, s.key(rel), minio.RemoveObjectOptions{}); err != nil {
		if err := s3Err("remove", name, err); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	s.mu.Lock()
	s.noteLocked(rel, nil)
	s.mu.Unlock()
	return nil
}

// WriteFileAtomic does a synchronous PutObject of the whole content; on return the object is
// in the bucket, the index describes it (size, date, ETag) and a pending write of the same key
// is dropped. Outside the bucket: the disk (Local).
func (s *S3) WriteFileAtomic(name string, data []byte, perm fs.FileMode) error {
	rel, ok := s.rel(name)
	if !ok {
		return Local{}.WriteFileAtomic(name, data, perm)
	}
	if rel == "" {
		return &fs.PathError{Op: "write", Path: name, Err: syscall.EISDIR}
	}
	s.mu.RLock()
	info := s.statLocked(rel)
	s.mu.RUnlock()
	if info != nil && info.dir {
		return &fs.PathError{Op: "write", Path: name, Err: syscall.EISDIR}
	}
	// One upload (or one rename) at a time: an older deferred write of the same key
	// cannot go through after this one.
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), s3OpTimeout)
	defer cancel()
	up, err := s.client.PutObject(ctx, s.opts.Bucket, s.key(rel), bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{DisableContentSha256: true})
	if err != nil {
		return s3Err("write", name, err)
	}
	mtime := up.LastModified
	if mtime.IsZero() {
		mtime = time.Now()
	}
	node := &objectNode{size: int64(len(data)), mtime: mtime, etag: up.ETag}
	s.mu.Lock()
	delete(s.pending, rel)
	s.treeFor(rel).addFile(rel, node)
	s.noteLocked(rel, node)
	s.mu.Unlock()
	s.remember(rel, up.ETag, data)
	return nil
}

// Close stops the background tasks and sends the pending writes.
func (s *S3) Close() error {
	var err error
	s.once.Do(func() {
		s.stop()
		s.wg.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), s3OpTimeout)
		defer cancel()
		err = s.flush(ctx)
	})
	return err
}

// ---------------------------------------------------------------------------
// Open files

// s3File is an object read by streaming; Seek only moves the position, the next read
// (re)requests the object from there (Range).
type s3File struct {
	s      *S3
	name   string
	key    string
	info   *ObjectInfo
	pos    int64
	body   io.ReadCloser
	bodyAt int64
}

func (f *s3File) Read(p []byte) (int, error) {
	if f.pos >= f.info.size {
		return 0, io.EOF
	}
	if f.body == nil || f.bodyAt != f.pos {
		f.closeBody()
		var opts minio.GetObjectOptions
		if f.pos > 0 {
			if err := opts.SetRange(f.pos, 0); err != nil {
				return 0, &fs.PathError{Op: "read", Path: f.name, Err: err}
			}
		}
		body, _, _, err := f.s.core.GetObject(context.Background(), f.s.opts.Bucket, f.key, opts)
		if err != nil {
			return 0, s3Err("read", f.name, err)
		}
		f.body, f.bodyAt = body, f.pos
	}
	if rest := f.info.size - f.pos; int64(len(p)) > rest {
		p = p[:rest]
	}
	n, err := f.body.Read(p)
	f.pos += int64(n)
	f.bodyAt = f.pos
	if err == io.EOF {
		f.closeBody()
		if f.pos < f.info.size {
			// The object has shrunk since the startup listing.
			return n, io.ErrUnexpectedEOF
		}
		if n > 0 {
			err = nil
		}
	}
	return n, err
}

func (f *s3File) Seek(offset int64, whence int) (int64, error) {
	var pos int64
	switch whence {
	case io.SeekStart:
		pos = offset
	case io.SeekCurrent:
		pos = f.pos + offset
	case io.SeekEnd:
		pos = f.info.size + offset
	default:
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: syscall.EINVAL}
	}
	if pos < 0 {
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: syscall.EINVAL}
	}
	f.pos = pos
	return pos, nil
}

func (f *s3File) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: syscall.EBADF}
}

func (f *s3File) Stat() (fs.FileInfo, error) { return f.info, nil }

func (f *s3File) Close() error {
	f.closeBody()
	return nil
}

func (f *s3File) closeBody() {
	if f.body != nil {
		_ = f.body.Close()
		f.body = nil
	}
}

// memFile is an object whose written content is not sent yet.
type memFile struct {
	name string
	info *ObjectInfo
	r    *bytes.Reader
}

func (f *memFile) Read(p []byte) (int, error)                   { return f.r.Read(p) }
func (f *memFile) Seek(offset int64, whence int) (int64, error) { return f.r.Seek(offset, whence) }
func (f *memFile) Stat() (fs.FileInfo, error)                   { return f.info, nil }
func (f *memFile) Close() error                                 { return nil }
func (f *memFile) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: syscall.EBADF}
}

// dirFile is an open directory (Stat only).
type dirFile struct {
	name string
	info *ObjectInfo
}

func (f *dirFile) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: f.name, Err: syscall.EISDIR}
}
func (f *dirFile) Seek(int64, int) (int64, error) { return 0, nil }
func (f *dirFile) Stat() (fs.FileInfo, error)     { return f.info, nil }
func (f *dirFile) Close() error                   { return nil }
func (f *dirFile) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: syscall.EBADF}
}

// s3Writer is an object opened for writing; the content goes out with the next upload.
type s3Writer struct {
	s      *S3
	name   string
	rel    string
	closed bool
}

func (w *s3Writer) Write(b []byte) (int, error) {
	if w.closed {
		return 0, &fs.PathError{Op: "write", Path: w.name, Err: fs.ErrClosed}
	}
	w.s.write(w.rel, b)
	return len(b), nil
}

func (w *s3Writer) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: w.name, Err: syscall.EBADF}
}

func (w *s3Writer) Seek(int64, int) (int64, error) {
	return 0, &fs.PathError{Op: "seek", Path: w.name, Err: errors.ErrUnsupported}
}

func (w *s3Writer) Stat() (fs.FileInfo, error) { return w.s.Stat(w.name) }

func (w *s3Writer) Close() error {
	if w.closed {
		return &fs.PathError{Op: "close", Path: w.name, Err: fs.ErrClosed}
	}
	w.closed = true
	w.s.closeWriter(w.rel)
	return nil
}
