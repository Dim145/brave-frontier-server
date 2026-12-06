package themes

import (
	"os"
	"path/filepath"
	"testing"
)

// TestUploadDirs: a theme file uploaded before 2026-12-06 stays in themes/depot and is served
// from there; one in themes/uploads (the directory written now) is preferred; nothing is moved.
func TestUploadDirs(t *testing.T) {
	root := t.TempDir()
	s := &Service{cfg: Config{BalanceRoot: root}}
	put := func(dir, sha string) string {
		p := filepath.Join(root, filepath.FromSlash(dir), sha)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(sha), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got := s.uploadPath("aa"); got != filepath.Join(root, "themes", "uploads", "aa") {
		t.Fatalf("written to %s", got)
	}
	old := put(UploadDirLegacy, "bb")
	if p, ok := s.path(File{Source: SourceUpload, Ref: "bb"}); !ok || p != old {
		t.Fatalf("old upload: %s %v", p, ok)
	}
	cur := put(UploadDir, "bb")
	if p, _ := s.path(File{Source: SourceUpload, Ref: "bb"}); p != cur {
		t.Fatalf("both: %s", p)
	}
	if p, _ := s.path(File{Source: SourceUpload, Ref: "cc"}); p != s.uploadPath("cc") {
		t.Fatalf("missing: %s", p)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("old upload moved")
	}
}
