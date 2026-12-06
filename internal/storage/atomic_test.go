package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLocalWriteFileAtomic checks directories created, content and permissions, replacement,
// no temporary file left behind, failure without damage.
func TestLocalWriteFileAtomic(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "server", "mst", "gacha_mst.json")
	if err := WriteFileAtomic(name, []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(name); err != nil || string(b) != `{"a":1}` {
		t.Fatalf("content: %q, %v", b, err)
	}
	st, err := os.Stat(name)
	if err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("permissions: %v, %v", st, err)
	}
	if err := WriteFileAtomic(name, []byte(`{"a":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(name); string(b) != `{"a":2}` {
		t.Fatalf("replaced: %q", b)
	}
	// A new file (rename): the forge sees it change even at equal size.
	if st2, _ := os.Stat(name); os.SameFile(st, st2) {
		t.Fatal("same inode after replacement")
	}
	entries, _ := os.ReadDir(filepath.Dir(name))
	if len(entries) != 1 {
		t.Fatalf("files left: %v", entries)
	}
	// A target that is a directory: rejection, nothing left behind.
	dir := filepath.Join(root, "server", "missions")
	if err := os.MkdirAll(filepath.Join(dir, "10.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(filepath.Join(dir, "10.json"), []byte("{}"), 0o644); err == nil {
		t.Fatal("write over a directory accepted")
	}
	entries, _ = os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
}

// TestS3WriteFileAtomic checks that the object is in the bucket on return, the index
// describes it, reading it back costs nothing, and a deferred write of the same key is
// dropped.
func TestS3WriteFileAtomic(t *testing.T) {
	fake, e, mount := newTestS3(t, map[string]string{"balance/server/rules.json": `{"old":1}`}, "pfx/", "balance")
	rules := filepath.Join(mount, "balance", "server", "rules.json")
	// A deferred write of the same key, not yet sent.
	f, err := e.OpenFile(rules, os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("deferred"))
	_ = f.Close()
	puts := fake.Count("PUT")
	if err := e.WriteFileAtomic(rules, []byte(`{"format":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if fake.Count("PUT") != puts+1 {
		t.Fatalf("%d PUT", fake.Count("PUT")-puts)
	}
	if b, _ := fake.Get("pfx/balance/server/rules.json"); string(b) != `{"format":1}` {
		t.Fatalf("bucket: %q", b)
	}
	st, err := e.Stat(rules)
	if err != nil || st.Size() != int64(len(`{"format":1}`)) || ETag(st) == "" {
		t.Fatalf("index: %v, %v, ETag %q", st, err, ETag(st))
	}
	gets := fake.Count("GET")
	if b, err := e.ReadFile(rules); err != nil || string(b) != `{"format":1}` || fake.Count("GET") != gets {
		t.Fatalf("reread: %q, %v, %d GET", b, err, fake.Count("GET")-gets)
	}
	if err := e.Flush(); err != nil {
		t.Fatal(err)
	}
	if b, _ := fake.Get("pfx/balance/server/rules.json"); string(b) != `{"format":1}` {
		t.Fatalf("overwritten by the deferred write: %q", b)
	}
	// A new file in a directory that does not exist yet.
	news := filepath.Join(mount, "balance", "news", "posts.json")
	if err := e.WriteFileAtomic(news, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err := e.Stat(filepath.Dir(news)); err != nil || !st.IsDir() {
		t.Fatalf("directory: %v, %v", st, err)
	}
	// Outside the bucket: the disk.
	local := filepath.Join(t.TempDir(), "x", "y.json")
	if err := e.WriteFileAtomic(local, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(local); string(b) != "1" {
		t.Fatalf("disk: %q", b)
	}
	if err := e.WriteFileAtomic(filepath.Join(mount, "balance"), []byte("1"), 0o644); err == nil {
		t.Fatal("write over a directory accepted")
	}
}

// TestS3WriteDuringLiveList checks that an overlay listing started before a write (or a
// deletion) does not make it disappear; the next listing is authoritative.
func TestS3WriteDuringLiveList(t *testing.T) {
	fake, e, mount := newTestS3(t, map[string]string{"balance/server/tuning.json": `{}`}, "", "balance")
	rules := filepath.Join(mount, "balance", "server", "rules.json")
	tuning := filepath.Join(mount, "balance", "server", "tuning.json")
	e.listHook = func() {
		e.listHook = nil
		if err := e.WriteFileAtomic(rules, []byte(`{"format":1}`), 0o644); err != nil {
			t.Error(err)
		}
		if err := e.Remove(tuning); err != nil {
			t.Error(err)
		}
		// The listing in progress sees neither one nor the other (simulated stale listing).
		fake.Delete("balance/server/rules.json")
		fake.Put("balance/server/tuning.json", []byte(`{}`))
	}
	e.RefreshLive(context.Background())
	if _, err := e.Stat(rules); err != nil {
		t.Fatalf("write lost by a stale listing: %v", err)
	}
	if _, err := e.Stat(tuning); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deletion lost by a stale listing: %v", err)
	}
	// The next listing, started afterwards, is authoritative (here the bucket changed later).
	e.RefreshLive(context.Background())
	if _, err := e.Stat(rules); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("next listing: %v", err)
	}
	if _, err := e.Stat(tuning); err != nil {
		t.Fatalf("next listing: %v", err)
	}
	e.mu.RLock()
	n := len(e.recent)
	e.mu.RUnlock()
	if n != 0 {
		t.Fatalf("%d recent writes kept", n)
	}
}
