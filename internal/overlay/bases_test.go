package overlay

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestBaseCacheEmptiesWhenIdle checks that an image file is read once while it is in use, that
// the cache empties baseIdle after its last use, and that the file is then read again.
func TestBaseCacheEmptiesWhenIdle(t *testing.T) {
	idle := baseIdle
	baseIdle = 40 * time.Millisecond
	t.Cleanup(func() { baseIdle = idle })
	var c baseCache
	loads := 0
	load := func() (any, error) { loads++; return "v", nil }
	path := filepath.Join(t.TempDir(), "absent")
	for range 3 {
		if v, err := c.get("k", path, load); v != "v" || err != nil {
			t.Fatalf("%v %v", v, err)
		}
	}
	if loads != 1 {
		t.Fatalf("%d reads while in use", loads)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		empty := c.m == nil
		c.mu.Unlock()
		if empty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cache did not empty")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v, _ := c.get("k", path, load); v != "v" || loads != 2 {
		t.Fatalf("after the cache emptied: %v, %d reads", v, loads)
	}
}

// TestStampFollowsTheOverlay checks that the stamp stays the same as long as no overlay file
// changes, and changes with a file written, resized or removed outside the service.
func TestStampFollowsTheOverlay(t *testing.T) {
	f := newFixture(t, map[string]string{"a.json": "{}"})
	one, err := f.s.Stamp()
	if again, _ := f.s.Stamp(); err != nil || one == "" || again != one {
		t.Fatalf("unchanged overlay: %q %q %v", one, again, err)
	}
	b := filepath.Join(f.root, "b.json")
	write(t, b, "{}")
	if two, _ := f.s.Stamp(); two == one {
		t.Fatal("a new file did not change the stamp")
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	if back, _ := f.s.Stamp(); back != one {
		t.Fatal("the stamp did not come back with the overlay")
	}
	write(t, filepath.Join(f.root, "a.json"), `{"x":1}`)
	if three, _ := f.s.Stamp(); three == one {
		t.Fatal("a resized file did not change the stamp")
	}
	var off *Service
	if s, err := off.Stamp(); s != "" || err != nil {
		t.Fatalf("no overlay: %q %v", s, err)
	}
}
