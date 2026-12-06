package overlay

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestWorkshopUnitsFileOldName: server/client_units_atelier.json, the name of the workshop's
// units file before 2026-12-06, is read, listed and versioned as server/client_units_workshop.json;
// nothing is moved; a deletion removes the file where it is.
func TestWorkshopUnitsFileOldName(t *testing.T) {
	const old, cur = PathClientUnitsWorkshopLegacy, PathClientUnitsWorkshop
	f := newFixture(t, map[string]string{old: `{"old":1}`, "server/tuning.json": `{}`})

	// Listed and read under the new name; the old path given by a caller is the new one.
	paths, err := f.s.files()
	if err != nil || !slices.Contains(paths, cur) || slices.Contains(paths, old) {
		t.Fatalf("list: %v %v", paths, err)
	}
	for _, p := range []string{cur, old} {
		if b, ok, err := f.s.ReadFile(p); err != nil || !ok || string(b) != `{"old":1}` {
			t.Fatalf("read %s: %q %v %v", p, b, ok, err)
		}
		if c, err := CleanPath(p); err != nil || c != cur {
			t.Fatalf("CleanPath(%s) = %q %v", p, c, err)
		}
		if spec, ok := Lookup(p); !ok || spec.Path != cur || spec.Kind.ID != KindClientUnitsWorkshop {
			t.Fatalf("Lookup(%s) = %+v", p, spec)
		}
	}

	// Both names present: the new one is read, listed once.
	write(t, filepath.Join(f.root, cur), `{"new":1}`)
	f.s.list.reset()
	paths, _ = f.s.files()
	if n := len(slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return p != cur })); n != 1 || slices.Contains(paths, old) {
		t.Fatalf("list with both: %v", paths)
	}
	if b, _, _ := f.s.ReadFile(cur); string(b) != `{"new":1}` {
		t.Fatalf("read with both: %s", b)
	}

	// Versions recorded under the old name are versions of the new one, restored to it.
	oldID, err := insertVersion(ctx, f.db, old, []byte(`{"old":1}`), false, OriginAdmin, 0, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	newID, err := insertVersion(ctx, f.db, cur, []byte(`{"new":1}`), false, OriginAdmin, 0, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := f.s.Versions(ctx, cur, 10)
	if err != nil || len(vs) != 2 || vs[0].ID != newID || vs[1].ID != oldID || vs[1].Path != cur {
		t.Fatalf("versions: %+v %v", vs, err)
	}
	if v, err := f.s.Version(ctx, oldID); err != nil || v == nil || v.Path != cur || string(v.Content) != `{"old":1}` {
		t.Fatalf("version %d: %+v %v", oldID, v, err)
	}
	latest, err := f.s.LatestVersions(ctx)
	if _, has := latest[old]; err != nil || latest[cur].ID != newID || has {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	if v, err := latestVersion(ctx, f.db, cur); err != nil || v.ID != newID {
		t.Fatalf("latestVersion: %+v %v", v, err)
	}
	if v, err := f.s.previousVersion(ctx, cur, newID); err != nil || v == nil || v.ID != oldID {
		t.Fatalf("previousVersion: %+v %v", v, err)
	}
	// The rows are not rewritten.
	if res, err := f.db.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = $1;", old); err != nil || res.Front().Int64("n") != 1 {
		t.Fatalf("old row rewritten: %v", err)
	}

	// Deletion: both names, then the old one alone, then nothing.
	if err := f.s.removeFile(cur); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{cur, old} {
		if _, err := os.Stat(filepath.Join(f.root, p)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s still there: %v", p, err)
		}
	}
	write(t, filepath.Join(f.root, old), `{"old":2}`)
	if err := f.s.removeFile(cur); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.root, old)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old name still there: %v", err)
	}
	if err := f.s.removeFile(cur); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("nothing to delete: %v", err)
	}
	// Other files: unchanged rule.
	if err := f.s.removeFile("server/tuning.json"); err != nil {
		t.Fatal(err)
	}
}
