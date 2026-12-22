package workshop

import (
	"errors"
	"strings"
	"testing"
)

// TestDuplicate: a copy takes the values and the files under another id and leaves the original
// alone, waiting files as well as published ones; the name keeps to its length; an alternate
// artwork is refused, an unknown content too.
func TestDuplicate(t *testing.T) {
	f := newFixture(t)
	d := f.token("9100", "Moon", true)
	copied, err := f.s.Duplicate(ctx, f.actor, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if copied.ID == d.ID || copied.Ident == d.Ident || copied.Name() != "Moon (copy)" || len(copied.Files) != len(d.Files) || copied.IsPublished() {
		t.Fatalf("copy: %+v", copied)
	}
	for _, file := range d.Files {
		if c, ok := copied.File(file.Slot); !ok || c.SHA != file.SHA || c.Path == file.Path {
			t.Errorf("%s: %+v of %+v", file.Slot, c, file)
		}
	}
	again, err := f.s.Get(ctx, d.ID)
	if err != nil || again.Revision != d.Revision || again.Name() != "Moon" {
		t.Fatalf("the original changed: %+v %v", again, err)
	}
	if _, err := f.s.Duplicate(ctx, f.actor, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown content: %v", err)
	}
	k, _ := f.s.Kind("token")
	if n := copyName(k, strings.Repeat("é", 200)); !strings.HasSuffix(n, copyMark) || len([]rune(n)) > 64 {
		t.Errorf("long name: %q", n)
	}
	if CanDuplicate(altArtKindID) || !CanDuplicate("unit") {
		t.Error("kinds that can be duplicated")
	}
}
