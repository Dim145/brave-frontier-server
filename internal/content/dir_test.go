package content

// Batch 135: the list of the files of a content directory (image picker of the admin), built
// at startup with the index: all roots, each path once (the first root wins for the served
// file), without the subdirectories; the same from an S3 bucket, with no network call after
// startup.

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

// dirFiles: two roots; gacha/b.png in both (the first one wins), a subdirectory.
var dirFiles = []map[string]string{
	{
		"content/gacha/b.png":        "b-first",
		"content/gacha/a.png":        "a",
		"content/gacha/sub/c.png":    "c",
		"content/item/item_thum.png": "i",
		"content/root.png":           "r",
	},
	{
		"content/gacha/b.png":     "b-second",
		"content/gacha/z.png":     "z",
		"content/gacha/notes.txt": "t",
	},
}

func checkDir(t *testing.T, s *Store) {
	t.Helper()
	for _, c := range []struct {
		dir  string
		want []string
	}{
		{"gacha", []string{"a.png", "b.png", "notes.txt", "z.png"}},
		{"/gacha/", []string{"a.png", "b.png", "notes.txt", "z.png"}},
		{"gacha/sub", []string{"c.png"}},
		{"item", []string{"item_thum.png"}},
		{"", []string{"root.png"}},
		{"unknown", nil},
		{"gacha/../item", nil},
		{"../gacha", nil},
		{"gacha//sub", nil},
	} {
		if got := s.Dir(c.dir); !slices.Equal(got, c.want) {
			t.Errorf("Dir(%q) = %v, want %v", c.dir, got, c.want)
		}
	}
	// A copy: modifying it does not touch the index.
	got := s.Dir("gacha")
	got[0] = "x"
	if s.Dir("gacha")[0] != "a.png" {
		t.Error("Dir returns the index itself")
	}
	// The first root wins: the file served for gacha/b.png is its own.
	if code, body, _ := get(s, "/content/gacha/b.png"); code != 200 || body != "b-first" {
		t.Errorf("gacha/b.png: %d %q", code, body)
	}
}

func TestDirSeveralRoots(t *testing.T) {
	var roots []string
	for _, files := range dirFiles {
		root := t.TempDir()
		for rel, body := range files {
			full := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		roots = append(roots, root)
	}
	s, err := New(roots, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	checkDir(t, s)
	// A file added after startup does not enter the list (no read).
	if err := os.WriteFile(filepath.Join(roots[0], "content", "gacha", "new.png"), []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Dir("gacha"), "new.png") {
		t.Error("the list rereads the disk")
	}
}

func TestDirFromS3(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	fake := storagetest.NewFakeS3(t, "bf-game")
	for i, files := range dirFiles {
		for rel, body := range files {
			fake.Put("root"+string(rune('1'+i))+"/"+rel, []byte(body))
		}
	}
	mount := filepath.Join(t.TempDir(), "data")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-game",
		Mount: mount, Poll: -1, Flush: time.Hour, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })
	s, err := New([]string{filepath.Join(mount, "root1"), filepath.Join(mount, "root2")}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	total := fake.Total()
	checkDir(t, s)
	// Only the read of gacha/b.png (checkDir) talked to the bucket.
	if n := fake.Total() - total; n != 1 {
		t.Errorf("%d request(s) to the bucket after startup, want 1 (the served file)", n)
	}
}
