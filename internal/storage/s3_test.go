package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/storage/storagetest"
)

// newTestS3 returns a fake bucket filled with files (under prefix) and the engine mounted on
// a directory that does not exist on the disk.
func newTestS3(t *testing.T, files map[string]string, prefix string, live ...string) (*storagetest.FakeS3, *S3, string) {
	t.Helper()
	f := storagetest.NewFakeS3(t, "bf-test")
	for rel, data := range files {
		f.Put(prefix+rel, []byte(data))
	}
	mount := filepath.Join(t.TempDir(), "bucket")
	var lives []string
	for _, l := range live {
		lives = append(lives, filepath.Join(mount, l))
	}
	e, err := NewS3(context.Background(), S3Options{Endpoint: f.Endpoint(), Bucket: "bf-test",
		AccessKey: "cle", SecretKey: "secret", Prefix: prefix, Mount: mount, Live: lives,
		Poll: -1, Flush: time.Hour, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return f, e, mount
}

// TestS3MirrorsLocal checks that the same tree, on the disk and in the bucket, reads
// identically (walk, directories, sizes, contents, reads after Seek).
func TestS3MirrorsLocal(t *testing.T) {
	disk := t.TempDir()
	writeTree(t, disk, treeFiles)
	fake, e, mount := newTestS3(t, treeFiles, "pfx/")
	fake.SetPage(3) // paginated listing

	if got, want := walkSteps(t, e, mount), walkSteps(t, Local{}, disk); !slices.Equal(got, want) {
		t.Fatalf("walk:\n s3    %v\n local %v", got, want)
	}
	for _, dir := range []string{"", "content", "content/a", "content/b", "balance/server"} {
		got, err := e.ReadDir(filepath.Join(mount, dir))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadDir(filepath.Join(disk, dir))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("ReadDir(%q): %d entries, %d expected", dir, len(got), len(want))
		}
		for i := range got {
			if got[i].Name() != want[i].Name() || got[i].IsDir() != want[i].IsDir() {
				t.Fatalf("ReadDir(%q)[%d]: %s/%v, expected %s/%v", dir, i, got[i].Name(), got[i].IsDir(),
					want[i].Name(), want[i].IsDir())
			}
		}
	}
	for rel, data := range treeFiles {
		p := filepath.Join(mount, rel)
		st, err := e.Stat(p)
		if err != nil || st.IsDir() || st.Size() != int64(len(data)) || st.Name() != filepath.Base(rel) {
			t.Fatalf("Stat(%s): %v, %v", rel, st, err)
		}
		if ETag(st) == "" {
			t.Fatalf("Stat(%s): no ETag", rel)
		}
		b, err := e.ReadFile(p)
		if err != nil || string(b) != data {
			t.Fatalf("ReadFile(%s): %q, %v", rel, b, err)
		}
	}
	if st, err := e.Stat(filepath.Join(mount, "content", "a")); err != nil || !st.IsDir() {
		t.Fatalf("Stat(directory): %v, %v", st, err)
	}
	if st, err := e.Stat(mount); err != nil || !st.IsDir() {
		t.Fatalf("Stat(root): %v, %v", st, err)
	}
	for _, missing := range []string{"absent", "content/missing.png", "content/b.txt/x"} {
		if _, err := e.Stat(filepath.Join(mount, missing)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Stat(%s): %v", missing, err)
		}
		if _, err := e.Open(filepath.Join(mount, missing)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open(%s): %v", missing, err)
		}
		if _, err := e.ReadFile(filepath.Join(mount, missing)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("ReadFile(%s): %v", missing, err)
		}
	}
	if _, err := e.ReadDir(filepath.Join(mount, "content", "b.txt")); err == nil {
		t.Fatal("ReadDir of a file")
	}
	if p, err := e.EvalSymlinks(filepath.Join(mount, "content", "..", "mst")); err != nil || p != filepath.Join(mount, "mst") {
		t.Fatalf("EvalSymlinks: %q, %v", p, err)
	}
	if _, err := e.EvalSymlinks(filepath.Join(mount, "nowhere")); err == nil {
		t.Fatal("EvalSymlinks of a missing path")
	}

	// Reading in chunks after Seek: one request per resume, Range from the position.
	f, err := e.Open(filepath.Join(mount, "content", "a", "x.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if end, _ := f.Seek(0, io.SeekEnd); end != int64(len(treeFiles["content/a/x.png"])) {
		t.Fatalf("Seek end: %d", end)
	}
	_, _ = f.Seek(4, io.SeekStart)
	rest, err := io.ReadAll(f)
	if err != nil || string(rest) != treeFiles["content/a/x.png"][4:] {
		t.Fatalf("read after Seek: %q, %v", rest, err)
	}
	if r := fake.Ranges(); len(r) == 0 || r[len(r)-1] != "bytes=4-" {
		t.Fatalf("Range sent: %v", r)
	}
}

// TestS3NoRequestOnHotPaths checks that Stat, ReadDir and WalkDir read only the index; a
// small file reread with the same ETag comes from the cache.
func TestS3NoRequestOnHotPaths(t *testing.T) {
	fake, e, mount := newTestS3(t, treeFiles, "")
	before := fake.Total()
	for i := 0; i < 3; i++ {
		_, _ = e.Stat(filepath.Join(mount, "content", "b.txt"))
		_, _ = e.Stat(filepath.Join(mount, "absent"))
		_, _ = e.ReadDir(filepath.Join(mount, "content"))
		walkSteps(t, e, mount)
	}
	if n := fake.Total() - before; n != 0 {
		t.Fatalf("%d S3 requests for Stat/ReadDir/WalkDir", n)
	}
	for i := 0; i < 3; i++ {
		if b, err := e.ReadFile(filepath.Join(mount, "mst", "Ver1_31BhsATV.dat")); err != nil || string(b) != "mst" {
			t.Fatalf("ReadFile: %q, %v", b, err)
		}
	}
	if n := fake.Count("GET"); n != 1 {
		t.Fatalf("%d GET for three ReadFile of the same small file", n)
	}
}

// TestS3ServeContent checks http.ServeContent on an open file: a single GET, identical
// bytes, size and date from the index.
func TestS3ServeContent(t *testing.T) {
	big := strings.Repeat("0123456789", 50_000)
	fake, e, mount := newTestS3(t, map[string]string{"content/big.dat": big}, "")
	f, err := e.Open(filepath.Join(mount, "content", "big.dat"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/content/big.dat", nil)
	rec.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(rec, req, st.Name(), st.ModTime(), f)
	if rec.Code != http.StatusOK || rec.Body.String() != big || rec.Header().Get("Content-Length") != "500000" {
		t.Fatalf("ServeContent: %d, %d bytes, %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}
	if n := fake.Count("GET"); n != 1 {
		t.Fatalf("%d GET for a served file", n)
	}
	if fake.Count("HEAD") != 1 { // the HEAD of the bucket at startup only
		t.Fatalf("HEAD: %d", fake.Count("HEAD"))
	}
}

// TestS3LiveRefresh checks that a live directory is relisted (file added, rewritten at the
// same size, removed); the rest of the bucket keeps the startup listing.
func TestS3LiveRefresh(t *testing.T) {
	fake, e, mount := newTestS3(t, treeFiles, "", "balance")
	rules := filepath.Join(mount, "balance", "server", "rules.json")
	tuning := filepath.Join(mount, "balance", "server", "tuning.json")
	st1, err := e.Stat(rules)
	if err != nil {
		t.Fatal(err)
	}
	fake.Put("balance/server/tuning.json", []byte(`{"a":1}`))
	fake.Put("balance/server/rules.json", []byte(`[]`)) // same size, different content
	fake.Put("content/new.png", []byte("x"))
	if _, err := e.Stat(tuning); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("before the reload: %v", err)
	}
	e.RefreshLive(context.Background())
	if _, err := e.Stat(tuning); err != nil {
		t.Fatalf("after the reload: %v", err)
	}
	st2, err := e.Stat(rules)
	if err != nil || st2.Size() != st1.Size() || ETag(st2) == ETag(st1) {
		t.Fatalf("rewrite at equal size: %v %v, ETag %q -> %q", st2, err, ETag(st1), ETag(st2))
	}
	if b, err := e.ReadFile(rules); err != nil || string(b) != "[]" {
		t.Fatalf("reread content: %q, %v", b, err)
	}
	if _, err := e.Stat(filepath.Join(mount, "content", "new.png")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("outside the overlay, the startup listing stays: %v", err)
	}
	// The root sees the overlay as a directory, as long as it is not empty.
	names := func() []string {
		entries, _ := e.ReadDir(mount)
		var out []string
		for _, d := range entries {
			out = append(out, d.Name())
		}
		return out
	}
	if !slices.Contains(names(), "balance") {
		t.Fatalf("root: %v", names())
	}
	fake.Delete("balance/server/rules.json")
	fake.Delete("balance/server/tuning.json")
	e.RefreshLive(context.Background())
	if _, err := e.Stat(filepath.Join(mount, "balance")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("overlay emptied: %v", err)
	}
	if slices.Contains(names(), "balance") {
		t.Fatalf("root after emptying: %v", names())
	}
}

// TestS3Writes checks append (forge-clears.jsonl), rotation by Rename, truncated file (HTTP
// dumps), deferred upload then at Close.
func TestS3Writes(t *testing.T) {
	fake, e, mount := newTestS3(t, map[string]string{"clears.jsonl": "old\n"}, "pfx/")
	log := filepath.Join(mount, "clears.jsonl")
	appendLine := func(line string) {
		t.Helper()
		f, err := e.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, line); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	appendLine("one\n")
	appendLine("two\n")
	if st, err := e.Stat(log); err != nil || st.Size() != int64(len("old\none\ntwo\n")) {
		t.Fatalf("Stat before upload: %v, %v", st, err)
	}
	if b, _ := e.ReadFile(log); string(b) != "old\none\ntwo\n" {
		t.Fatalf("read before upload: %q", b)
	}
	if b, _ := fake.Get("pfx/clears.jsonl"); string(b) != "old\n" {
		t.Fatalf("uploaded too early: %q", b)
	}
	if err := e.Flush(); err != nil {
		t.Fatal(err)
	}
	if b, _ := fake.Get("pfx/clears.jsonl"); string(b) != "old\none\ntwo\n" {
		t.Fatalf("after upload: %q", b)
	}
	puts := fake.Count("PUT")
	if err := e.Flush(); err != nil || fake.Count("PUT") != puts {
		t.Fatalf("nothing to upload: %v, %d PUT", err, fake.Count("PUT")-puts)
	}

	// Rotation: the content moves to .1, the log starts again empty.
	if err := e.Rename(log, log+".1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Stat(log); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("after Rename: %v", err)
	}
	appendLine("three\n")
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if b, _ := fake.Get("pfx/clears.jsonl.1"); string(b) != "old\none\ntwo\n" {
		t.Fatalf(".1: %q", b)
	}
	if b, _ := fake.Get("pfx/clears.jsonl"); string(b) != "three\n" {
		t.Fatalf("new log: %q", b)
	}

	// An object only in the bucket: Rename is a server-side copy.
	fake2, e2, mount2 := newTestS3(t, map[string]string{"a.log": "content"}, "")
	if err := e2.Rename(filepath.Join(mount2, "a.log"), filepath.Join(mount2, "b.log")); err != nil {
		t.Fatal(err)
	}
	if _, ok := fake2.Get("a.log"); ok || fake2.Count("COPY") != 1 {
		t.Fatalf("copy: %d COPY, old one present %v", fake2.Count("COPY"), ok)
	}
	if b, err := e2.ReadFile(filepath.Join(mount2, "b.log")); err != nil || string(b) != "content" {
		t.Fatalf("after copy: %q, %v", b, err)
	}

	// A dump: truncated, written, closed; sent then read back from the bucket.
	dir := filepath.Join(mount2, "log")
	if _, err := e2.Stat(dir); err == nil {
		t.Fatal("directory already there")
	}
	if err := e2.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if st, err := e2.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("Mkdir: %v, %v", st, err)
	}
	dump := filepath.Join(dir, "http_log_x.log")
	f, err := e2.OpenFile(dump, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(f, "request dump")
	_ = f.Close()
	if err := e2.Flush(); err != nil {
		t.Fatal(err)
	}
	if b, _ := fake2.Get("log/http_log_x.log"); string(b) != "request dump" {
		t.Fatalf("flush uploaded: %q", b)
	}
	e2.mu.RLock()
	kept := e2.pending["log/http_log_x.log"] != nil
	e2.mu.RUnlock()
	if kept {
		t.Fatal("a flush closed and uploaded stays in memory")
	}
	gets := fake2.Count("GET")
	if b, err := e2.ReadFile(dump); err != nil || string(b) != "request dump" || fake2.Count("GET") != gets+1 {
		t.Fatalf("reread from the bucket: %q, %v", b, err)
	}
}

// TestS3OutsideMount checks that outside the mounted root, the local disk is used.
func TestS3OutsideMount(t *testing.T) {
	fake, e, _ := newTestS3(t, treeFiles, "")
	disk := t.TempDir()
	p := filepath.Join(disk, "local.txt")
	f, err := e.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.(*os.File); !ok {
		t.Fatalf("outside the bucket: %T", f)
	}
	_, _ = io.WriteString(f, "local")
	_ = f.Close()
	if b, err := e.ReadFile(p); err != nil || string(b) != "local" {
		t.Fatalf("ReadFile local: %q, %v", b, err)
	}
	if fake.Count("PUT") != 0 || fake.Count("GET") != 0 {
		t.Fatal("a local path went to the bucket")
	}
	if err := e.Rename(p, filepath.Join(t.TempDir(), "x")); err != nil {
		t.Fatalf("Rename local: %v", err)
	}
}

func TestEndpointHost(t *testing.T) {
	cases := []struct {
		in     string
		secure bool
		host   string
		tls    bool
		bad    bool
	}{
		{in: "rustfs:9000", host: "rustfs:9000"},
		{in: "s3.example.com", secure: true, host: "s3.example.com", tls: true},
		{in: "http://rustfs:9000", secure: true, host: "rustfs:9000"},
		{in: "https://s3.example.com/", host: "s3.example.com", tls: true},
		{in: "ftp://x", bad: true},
		{in: "http://x/chemin", bad: true},
		{in: "", bad: true},
	}
	for _, c := range cases {
		host, tls, err := endpointHost(c.in, c.secure)
		if (err != nil) != c.bad || (!c.bad && (host != c.host || tls != c.tls)) {
			t.Errorf("endpointHost(%q, %v) = %q, %v, %v", c.in, c.secure, host, tls, err)
		}
	}
}

func TestS3MissingBucket(t *testing.T) {
	f := storagetest.NewFakeS3(t, "autre")
	_, err := NewS3(context.Background(), S3Options{Endpoint: f.Endpoint(), Bucket: "bf-test", Mount: "/data",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing bucket: %v", err)
	}
}

// TestS3UseAsEngine checks that, once installed, the engine serves the package functions.
func TestS3UseAsEngine(t *testing.T) {
	_, e, mount := newTestS3(t, treeFiles, "")
	prev := Use(e)
	t.Cleanup(func() { Use(prev) })
	if IsLocal() || Current().Name() != "s3" {
		t.Fatal("S3 engine not installed")
	}
	b, err := ReadFile(filepath.Join(mount, "system", "brave_slots.json"))
	if err != nil || !bytes.Equal(b, []byte(`{"a":1}`)) {
		t.Fatalf("ReadFile: %q, %v", b, err)
	}
}

// TestS3ParallelListing checks that the startup listing (directory by directory, then
// recursive in depth, short pages) finds exactly the tree.
func TestS3ParallelListing(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 150; i++ { // a directory with many subdirectories
		d := fmt.Sprintf("game_content/content/sam/d%03d", i)
		files[d+"/a.png"] = "a"
		files[d+"/b/c.png"] = "c"
		files[fmt.Sprintf("game_content/content/sam/d%03d.png", i)] = "neighbouring file"
		files[fmt.Sprintf("game_content/content/sam/d%03d-x/y.png", i)] = "neighbour sorted first"
	}
	for i := 0; i < 30; i++ { // beyond s3ListMaxDepth: recursive listing
		files[fmt.Sprintf("game_content/content/unit/img/x/y/z/u%02d.png", i)] = "u"
	}
	files["game_content/.ok"] = ""
	files["mst/Ver1_31BhsATV.dat"] = "mst"
	files["root.txt"] = "r"
	disk := t.TempDir()
	writeTree(t, disk, files)
	fake, e, mount := newTestS3(t, files, "pfx/")
	_ = fake
	if got, want := walkSteps(t, e, mount), walkSteps(t, Local{}, disk); !slices.Equal(got, want) {
		t.Fatalf("walk: %d steps, %d expected", len(got), len(want))
	}
	e.mu.RLock()
	n := len(e.static.files)
	e.mu.RUnlock()
	if n != len(files) {
		t.Fatalf("%d objects indexed, %d expected", n, len(files))
	}

	// Pages of 7 keys: same result.
	f2 := storagetest.NewFakeS3(t, "bf-test")
	f2.SetPage(7)
	for rel, data := range files {
		f2.Put(rel, []byte(data))
	}
	e2, err := NewS3(context.Background(), S3Options{Endpoint: f2.Endpoint(), Bucket: "bf-test",
		Mount: "/srv/bf", Poll: -1, Flush: time.Hour, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e2.Close() })
	if got, want := walkSteps(t, e2, "/srv/bf"), walkSteps(t, Local{}, disk); !slices.Equal(got, want) {
		t.Fatalf("walk (pages of 7): %d steps, %d expected", len(got), len(want))
	}
	if f2.Count("LIST") < 20 {
		t.Fatalf("listing in %d requests: no parallelism per directory?", f2.Count("LIST"))
	}
}

// TestS3ListingStalls checks the listing requests that get no answer (S3 startup that hung on
// the bench of 2026-12-13, docs/s3.md): a prefix whose listing stalls, before or after the
// headers of the response, is listed again and the index is complete; a long listing logs its
// progress; a prefix that keeps stalling stops the startup with an error that names it,
// instead of hanging; the full relisting is watched the same way.
func TestS3ListingStalls(t *testing.T) {
	defer func(stall time.Duration, attempts int, progress time.Duration) {
		s3ListStall, s3ListAttempts, s3ListProgress = stall, attempts, progress
	}(s3ListStall, s3ListAttempts, s3ListProgress)
	s3ListStall, s3ListAttempts, s3ListProgress = 300*time.Millisecond, 3, 100*time.Millisecond

	files := map[string]string{"root.txt": "r", "mst/Ver1.dat": "mst"}
	for i := 0; i < 40; i++ {
		files[fmt.Sprintf("game_content/content/sam/d%02d/a.png", i)] = "a"
		files[fmt.Sprintf("game_content/content/unit/u%02d.png", i)] = "u"
	}
	disk := t.TempDir()
	writeTree(t, disk, files)
	newFake := func() *storagetest.FakeS3 {
		f := storagetest.NewFakeS3(t, "bf-test")
		f.SetPage(7)
		for rel, data := range files {
			f.Put(rel, []byte(data))
		}
		return f
	}
	open := func(f *storagetest.FakeS3, log io.Writer) (*S3, error) {
		e, err := NewS3(context.Background(), S3Options{Endpoint: f.Endpoint(), Bucket: "bf-test",
			Mount: "/srv/bf", Poll: -1, Flush: time.Hour, Log: slog.New(slog.NewTextHandler(log, nil))})
		if err == nil {
			t.Cleanup(func() { _ = e.Close() })
		}
		return e, err
	}

	// No answer at all at depth 1 (listing with a delimiter); headers then nothing, twice, at
	// depth 3 (recursive listing): each prefix is listed again.
	f := newFake()
	f.StallList("game_content/", 1, false)
	f.StallList("game_content/content/sam/", 2, true)
	var log bytes.Buffer
	e, err := open(f, &log)
	if err != nil {
		t.Fatalf("startup with stalled listings: %v", err)
	}
	if got, want := walkSteps(t, e, "/srv/bf"), walkSteps(t, Local{}, disk); !slices.Equal(got, want) {
		t.Fatalf("walk after stalled listings: %d steps, %d expected", len(got), len(want))
	}
	if n := f.Count("STALL"); n != 3 {
		t.Fatalf("%d stalled requests, 3 expected", n)
	}
	if n := strings.Count(log.String(), "listing the prefix again"); n != 3 {
		t.Fatalf("%d warnings for 3 stalled requests:\n%s", n, log.String())
	}
	if !strings.Contains(log.String(), `msg="S3 storage: listing the bucket"`) {
		t.Fatalf("no progress line in a listing of over %s:\n%s", s3ListProgress, log.String())
	}

	// The full relisting.
	f.StallList("mst/", 1, true)
	f.Put("mst/new.dat", []byte("n"))
	st, err := e.RefreshAll(context.Background())
	if err != nil || st.Added != 1 {
		t.Fatalf("RefreshAll with a stalled listing: %+v, %v", st, err)
	}

	// A prefix that never answers: the startup fails, in s3ListAttempts × s3ListStall.
	f2 := newFake()
	f2.StallList("mst/", 100, false)
	start := time.Now()
	_, err = open(f2, io.Discard)
	if err == nil || !strings.Contains(err.Error(), `prefix "mst/": no answer`) {
		t.Fatalf("startup with a listing that never answers: %v", err)
	}
	if n := f2.Count("STALL"); n != s3ListAttempts {
		t.Fatalf("%d attempts, %d expected", n, s3ListAttempts)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("failure after %s", d)
	}
}

// TestS3RefreshAll checks the full relisting (Go extension, BF_FILES_RELOAD): objects added,
// changed and removed in the bucket by someone else are seen; what the server wrote and did
// not send yet stays; a write, a deletion and a rename done during the listing, which it may
// not see, win over it; the directories of the previous index stay; the live directories are
// left to RefreshLive; a failed listing leaves the index as it was.
func TestS3RefreshAll(t *testing.T) {
	fake, e, mount := newTestS3(t, treeFiles, "pfx/", "balance")
	at := func(rel string) string { return filepath.Join(mount, filepath.FromSlash(rel)) }
	exists := func(rel string) bool {
		_, err := e.Stat(at(rel))
		return err == nil
	}
	// The server writes a log it has not sent yet, and an object it sent.
	f, err := e.OpenFile(at("logs/clears.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "line\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := e.MkdirAll(at("content/empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Someone else changes the bucket.
	fake.Put("pfx/content/new/portrait.png", []byte("new png"))
	fake.Put("pfx/content/b.txt", []byte("text b, longer now"))
	fake.Delete("pfx/content/empty.dat")
	fake.Put("pfx/balance/server/tuning.json", []byte(`{"a":1}`))
	if exists("content/new/portrait.png") {
		t.Fatal("seen before the relisting")
	}
	// During the listing: a synchronous write, a deletion and a rename by the server.
	e.fullListHook = func() {
		e.fullListHook = nil
		if err := e.WriteFileAtomic(at("content/during.png"), []byte("during"), 0o644); err != nil {
			t.Error(err)
		}
		if err := e.Remove(at("content/a/x.png")); err != nil {
			t.Error(err)
		}
		if err := e.Rename(at("system/brave_slots.json"), at("system/brave_slots.old")); err != nil {
			t.Error(err)
		}
	}
	st, err := e.RefreshAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"content/new/portrait.png", "content/during.png", "logs/clears.jsonl",
		"system/brave_slots.old", "content/b/x.png"} {
		if !exists(rel) {
			t.Errorf("%s missing after the relisting", rel)
		}
	}
	for _, rel := range []string{"content/empty.dat", "content/a/x.png", "system/brave_slots.json"} {
		if exists(rel) {
			t.Errorf("%s still there after the relisting", rel)
		}
	}
	if info, err := e.Stat(at("content/empty-dir")); err != nil || !info.IsDir() {
		t.Errorf("directory of the previous index: %v, %v", info, err)
	}
	if b, err := e.ReadFile(at("content/b.txt")); err != nil || string(b) != "text b, longer now" {
		t.Errorf("changed object: %q, %v", b, err)
	}
	if b, err := e.ReadFile(at("logs/clears.jsonl")); err != nil || string(b) != "line\n" {
		t.Errorf("write not sent: %q, %v", b, err)
	}
	if exists("balance/server/tuning.json") {
		t.Error("the live directory is RefreshLive's")
	}
	if st.Added < 1 || st.Changed != 1 || st.Removed < 1 || st.Objects == 0 {
		t.Errorf("stats %+v", st)
	}
	e.mu.RLock()
	left := len(e.recent)
	e.mu.RUnlock()
	if left != 0 {
		t.Errorf("%d recent writes kept outside the live directories", left)
	}

	// Outside a relisting, a write outside the live directories is not recorded.
	if err := e.WriteFileAtomic(at("content/after.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.mu.RLock()
	left = len(e.recent)
	e.mu.RUnlock()
	if left != 0 {
		t.Errorf("write outside a relisting recorded: %d", left)
	}

	// A failed listing leaves the index as it was.
	fake.Put("pfx/content/never.png", []byte("x"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.RefreshAll(ctx); err == nil {
		t.Fatal("cancelled relisting: no error")
	}
	if !exists("content/new/portrait.png") || exists("content/never.png") {
		t.Fatal("index changed by a failed relisting")
	}

	// Through the package: the engine in service.
	prev := Use(e)
	defer Use(prev)
	if _, indexed, err := Refresh(context.Background()); !indexed || err != nil {
		t.Fatalf("Refresh: %v, %v", indexed, err)
	}
	if !exists("content/never.png") {
		t.Fatal("Refresh did not relist")
	}
	Use(Local{})
	if _, indexed, err := Refresh(context.Background()); indexed || err != nil {
		t.Fatalf("Refresh on the disk: %v, %v", indexed, err)
	}
}

// TestS3ListingCollectsGarbage checks that a full listing runs the garbage collector as it
// goes (s3ListCollect; production memory of 2026-12-23, docs/s3.md "Memory of a listing"):
// with a collector that never starts by itself, as on a server whose heap goal is far above
// its live heap, the relisting of 12,000 keys runs it every 2,000 keys, and the heap never
// grows by half of what the listing allocates; it grew by all of it.
func TestS3ListingCollectsGarbage(t *testing.T) {
	old := s3ListCollect
	s3ListCollect = 2000
	t.Cleanup(func() { s3ListCollect = old })
	files := map[string]string{}
	for i := 0; i < 12000; i++ {
		files[fmt.Sprintf("game_content/content/unit/img/unit_ills_thum_%06d.png", i)] = "x"
	}
	_, e, _ := newTestS3(t, files, "")

	heap := func() uint64 {
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		metrics.Read(s)
		return s[0].Value.Uint64()
	}
	defer debug.SetGCPercent(debug.SetGCPercent(-1)) // only the collections the listing asks for
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	base, peak := heap(), uint64(0)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				peak = max(peak, heap())
			}
		}
	}()
	st, err := e.RefreshAll(context.Background())
	close(stop)
	<-stopped
	peak = max(peak, heap())
	runtime.ReadMemStats(&after)
	if err != nil || st.Objects != len(files) {
		t.Fatalf("relisting: %d objects, %v", st.Objects, err)
	}
	if n := after.NumGC - before.NumGC; n < 5 {
		t.Fatalf("%d collection(s) during the listing of %d keys, one every %d keys expected", n, len(files), s3ListCollect)
	}
	allocated, grown := after.TotalAlloc-before.TotalAlloc, peak-min(peak, base)
	if grown > allocated/2 {
		t.Fatalf("the heap grew by %d KiB during a listing that allocated %d KiB: its garbage piled up",
			grown>>10, allocated>>10)
	}
	t.Logf("listing of %d keys: %d KiB allocated, heap up by %d KiB at most, %d collections",
		len(files), allocated>>10, grown>>10, after.NumGC-before.NumGC)
}
