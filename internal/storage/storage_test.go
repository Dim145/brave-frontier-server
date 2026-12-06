package storage

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// treeFiles is a tree with tricky names for the walk order ("b" before "b.txt" in a
// directory, but "b.txt" < "b/…" when comparing whole paths).
var treeFiles = map[string]string{
	"content/b/x.png":           "png b/x",
	"content/b.txt":             "texte b",
	"content/b-c/x.png":         "png b-c/x",
	"content/B/y.png":           "png B/y",
	"content/a/deep/er/z.dat":   "zzz",
	"content/a/x.png":           "png a/x (same name as elsewhere)",
	"content/empty.dat":         "",
	"mst/Ver1_31BhsATV.dat":     "mst",
	"system/brave_slots.json":   `{"a":1}`,
	"archive/mission.json":      `[{"id":1}]`,
	"balance/server/rules.json": `{}`,
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, data := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

type walkStep struct {
	rel string
	dir bool
}

func walkSteps(t *testing.T, e Engine, root string) []walkStep {
	t.Helper()
	var out []walkStep
	err := e.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, walkStep{rel: filepath.ToSlash(rel), dir: d.IsDir()})
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", root, err)
	}
	return out
}

// TestGenericWalkLikeFilepath checks that the walkDir algorithm (used for S3) gives, on the
// disk, the same sequence as filepath.WalkDir.
func TestGenericWalkLikeFilepath(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, treeFiles)
	want := walkSteps(t, Local{}, root)
	var got []walkStep
	err := walkDir(Local{}, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		got = append(got, walkStep{rel: filepath.ToSlash(rel), dir: d.IsDir()})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("walk order:\n got %v\nwant %v", got, want)
	}
	// SkipDir skips the directory, not its siblings.
	var skipped []string
	_ = walkDir(Local{}, root, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() && filepath.Base(p) == "b" {
			return filepath.SkipDir
		}
		skipped = append(skipped, filepath.ToSlash(rel))
		return nil
	})
	if slices.Contains(skipped, "content/b/x.png") || !slices.Contains(skipped, "content/b.txt") {
		t.Fatalf("SkipDir: %v", skipped)
	}
	// Missing root: fn receives the error.
	err = walkDir(Local{}, filepath.Join(root, "absent"), func(p string, d fs.DirEntry, err error) error { return err })
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing root: %v", err)
	}
}

// TestPackageUsesCurrentEngine checks that the package functions go through the installed
// engine.
func TestPackageUsesCurrentEngine(t *testing.T) {
	if !IsLocal() || Current().Name() != "local" {
		t.Fatalf("default engine: %s", Current().Name())
	}
	root := t.TempDir()
	p := filepath.Join(root, "a.log")
	f, err := OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.(*os.File); !ok {
		t.Fatalf("the local engine returns an *os.File, not %T", f)
	}
	_, _ = io.WriteString(f, "one\n")
	_ = f.Close()
	if err := Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	b, err := ReadFile(p + ".1")
	if err != nil || !bytes.Equal(b, []byte("one\n")) {
		t.Fatalf("ReadFile: %q, %v", b, err)
	}
	if _, err := Stat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat after Rename: %v", err)
	}
	if err := Mkdir(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadDir(root)
	if err != nil || len(entries) != 2 || entries[0].Name() != "a.log.1" || entries[1].Name() != "d" {
		t.Fatalf("ReadDir: %v, %v", entries, err)
	}
	if info, err := entries[0].Info(); err != nil || ETag(info) != "" {
		t.Fatalf("ETag of a local file: %v", err)
	}
}
