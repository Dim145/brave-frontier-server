package overlay

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/storage"
)

// countEngine is the disk, counting the content reads under root.
type countEngine struct {
	storage.Local
	root  string
	reads atomic.Int64
}

func (c *countEngine) count(name string) {
	if strings.HasPrefix(name, c.root+string(filepath.Separator)) {
		c.reads.Add(1)
	}
}

func (c *countEngine) ReadFile(name string) ([]byte, error) {
	c.count(name)
	return c.Local.ReadFile(name)
}

func (c *countEngine) Open(name string) (storage.File, error) {
	c.count(name)
	return c.Local.Open(name)
}

func useCounter(t *testing.T, root string) *countEngine {
	t.Helper()
	c := &countEngine{root: root}
	prev := storage.Use(c)
	t.Cleanup(func() { storage.Use(prev) })
	return c
}

// fullList is List as before batch 129: each file reread and revalidated (state).
func fullList(t *testing.T, s *Service) []FileState {
	t.Helper()
	paths, err := s.files()
	if err != nil {
		t.Fatal(err)
	}
	latest, err := s.LatestVersions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
	}
	for p := range s.boot {
		if !seen[p] {
			paths, seen[p] = append(paths, p), true
		}
	}
	for _, p := range FixedPaths() {
		if !seen[p] {
			paths, seen[p] = append(paths, p), true
		}
	}
	out := make([]FileState, 0, len(paths))
	for _, p := range paths {
		out = append(out, s.state(p, latest))
	}
	slices.SortFunc(out, func(a, b FileState) int { return strings.Compare(a.Spec.Path, b.Spec.Path) })
	return out
}

// sameList checks that the two lists are identical, field by field.
func sameList(t *testing.T, what string, got, want []FileState) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d files, %d expected", what, len(got), len(want))
	}
	for i := range got {
		g, w := got[i], want[i]
		if !g.ModTime.Equal(w.ModTime) {
			t.Fatalf("%s: %s dated %v, %v expected", what, g.Spec.Path, g.ModTime, w.ModTime)
		}
		g.ModTime, w.ModTime = time.Time{}, time.Time{}
		if !reflect.DeepEqual(g, w) {
			t.Fatalf("%s: %s\n  got %+v\n  want %+v", what, g.Spec.Path, g, w)
		}
	}
}

var cacheFiles = map[string]string{
	"server/archive/boss_drops.json":     `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`,
	"server/archive/notes.json":          `{}`,
	"server/archive/event_rotation.json": `{"weeks": []}`,
	"server/archive/event_exchange.json": `{"records": []}`,
	"server/raids.json":                  `{"quests": []}`,
	"server/tuning.json":                 `{}`,
}

// TestListCacheSameAsFullRead checks that the list drawn from the cache is that of a full
// read, on the first call as on the second.
func TestListCacheSameAsFullRead(t *testing.T) {
	f := newFixture(t, cacheFiles)
	first, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := fullList(t, f.s)
	sameList(t, "first call", first, want)
	sameList(t, "second appel (cache)", second, want)
	if len(f.s.list.entries) == 0 {
		t.Fatal("nothing is kept")
	}
}

// TestListCacheNoReads checks that on the second call without change, no file is reread.
func TestListCacheNoReads(t *testing.T) {
	f := newFixture(t, cacheFiles)
	c := useCounter(t, f.root)
	if _, err := f.s.List(ctx); err != nil {
		t.Fatal(err)
	}
	first := c.reads.Load()
	if first == 0 || f.s.listReads() == 0 {
		t.Fatalf("first call: %d storage read(s), %d file(s) read", first, f.s.listReads())
	}
	// Each file is read only once per computation, even when read by several verdicts.
	if n := f.s.listReads(); n != int64(len(cacheFiles)) {
		t.Fatalf("first call: %d file(s) read, %d present", n, len(cacheFiles))
	}
	before := f.s.listReads()
	if _, err := f.s.List(ctx); err != nil {
		t.Fatal(err)
	}
	if n := c.reads.Load() - first; n != 0 {
		t.Fatalf("second call: %d storage read(s), 0 expected", n)
	}
	if n := f.s.listReads() - before; n != 0 {
		t.Fatalf("second call: %d file(s) read", n)
	}
}

// TestListCacheSeesExternalChange checks that a file changed on the storage outside the
// service (size, or date alone), added or deleted, is seen at the next call; a file that a
// verdict reads makes it revalidate.
func TestListCacheSeesExternalChange(t *testing.T) {
	f := newFixture(t, cacheFiles)
	c := useCounter(t, f.root)
	if _, err := f.s.List(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(what string) []FileState {
		t.Helper()
		got, err := f.s.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sameList(t, what, got, fullList(t, f.s))
		return got
	}
	byPath := func(list []FileState, p string) FileState {
		for _, st := range list {
			if st.Spec.Path == p {
				return st
			}
		}
		t.Fatalf("%s missing from the list", p)
		return FileState{}
	}
	path := filepath.Join(f.root, "server", "archive", "boss_drops.json")

	// Size changed.
	text := `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 12}  `
	write(t, path, text)
	if st := byPath(check("size changed"), "server/archive/boss_drops.json"); st.SHA != sha([]byte(text)) {
		t.Fatalf("size changed: hash %s", st.SHA)
	}

	// Same size, date alone changed.
	same := strings.Replace(text, "12", "13", 1)
	write(t, path, same)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if st := byPath(check("date changed"), "server/archive/boss_drops.json"); st.SHA != sha([]byte(same)) {
		t.Fatalf("date changed: hash %s", st.SHA)
	}

	// The event rotation is validated with the Bazaar: its verdict depends on it.
	const rot, bazaar = "server/archive/event_rotation.json", "server/archive/event_exchange.json"
	if _, ok := f.s.list.entries[rot].deps[bazaar]; !ok {
		t.Fatalf("dependencies of %s: %v", rot, f.s.list.entries[rot].deps)
	}
	// The Bazaar changes: the event rotation, validated with it, is revalidated.
	before := c.reads.Load()
	write(t, filepath.Join(f.root, "server", "archive", "event_exchange.json"), `{"records": [{"id": 1}]}`)
	check("dependency changed")
	if fi, err := os.Stat(filepath.Join(f.root, "server", "archive", "event_exchange.json")); err != nil ||
		f.s.list.entries[rot].deps[bazaar].st.size != fi.Size() {
		t.Fatalf("%s is not judged again: %+v", rot, f.s.list.entries[rot].deps[bazaar])
	}
	if n := c.reads.Load() - before; n == 0 {
		t.Fatal("dependency changed: nothing is read again")
	}

	// Added, then deleted.
	write(t, filepath.Join(f.root, "server", "capture.json"), `{}`)
	if st := byPath(check("added"), "server/capture.json"); !st.Present {
		t.Fatalf("added: %+v", st)
	}
	if err := os.Remove(filepath.Join(f.root, "server", "capture.json")); err != nil {
		t.Fatal(err)
	}
	if st := byPath(check("deleted"), "server/capture.json"); st.Present {
		t.Fatalf("deleted: %+v", st)
	}
}

// TestListCacheResetOnWrite checks that a service write clears the cache; the next list
// gives the new content.
func TestListCacheResetOnWrite(t *testing.T) {
	f := newFixture(t, cacheFiles)
	if _, err := f.s.List(ctx); err != nil {
		t.Fatal(err)
	}
	base := sha([]byte(cacheFiles["server/archive/boss_drops.json"]))
	next := `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,9], "drop_merit_percent": 10}`
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: "server/archive/boss_drops.json",
		Content: []byte(next), BaseSHA: base}}); err != nil {
		t.Fatal(err)
	}
	if f.s.list.entries != nil {
		t.Fatalf("cache kept after the write: %d entry(ies)", len(f.s.list.entries))
	}
	got, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sameList(t, "after the write", got, fullList(t, f.s))
	for _, st := range got {
		if st.Spec.Path == "server/archive/boss_drops.json" && (st.SHA != sha([]byte(next)) || !st.Pending) {
			t.Fatalf("after the write: %+v", st)
		}
	}
}

// TestListCacheMemoExpiry checks that a verdict drawn from a 30 s memo is reused only
// until it ends.
func TestListCacheMemoExpiry(t *testing.T) {
	now := time.Now()
	ls := &listing{stamps: map[string]stamp{"a": {size: 1}}, key: "k"}
	e := listEntry{deps: map[string]depStamp{"a": {present: true, st: stamp{size: 1}}}, all: "k", until: now.Add(time.Second)}
	if !e.valid(ls, now) || e.valid(ls, now.Add(2*time.Second)) {
		t.Fatal("end of the memo")
	}
	e.until = time.Time{}
	if !e.valid(ls, now.Add(time.Hour)) {
		t.Fatal("without memo: valid as long as nothing changes")
	}
	ls.key = "autre"
	if e.valid(ls, now) {
		t.Fatal("the whole overlay: another walk judges it again")
	}
	e.all = ""
	ls.stamps["a"] = stamp{size: 2}
	if e.valid(ls, now) {
		t.Fatal("dependency changed")
	}
	delete(ls.stamps, "a")
	if e.valid(ls, now) {
		t.Fatal("dependency deleted")
	}
}
