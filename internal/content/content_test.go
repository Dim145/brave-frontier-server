package content

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func setup(t *testing.T) *Store {
	t.Helper()
	root := t.TempDir()
	must := func(p, body string) {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("content/area/a.jpg", "jpg")
	must("content/sam/X/x_64.png", "png-by-name")
	must("mst/Ver1_abc.dat", "mst")
	s, err := New([]string{root}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(s *Store, p string) (int, string, string) {
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
	return rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")
}

func TestResolution(t *testing.T) {
	s := setup(t)
	if code, body, _ := get(s, "/content/area/a.jpg"); code != 200 || body != "jpg" {
		t.Fatalf("exact: %d %q", code, body)
	}
	if code, body, _ := get(s, "/mst/Ver1_abc.dat"); code != 200 || body != "mst" {
		t.Fatalf("mst: %d %q", code, body)
	}
	if code, body, _ := get(s, "/content/_dlcbundle/X/x_64.png"); code != 200 || body != "png-by-name" {
		t.Fatalf("by name: %d %q", code, body)
	}
	if code, _, ct := get(s, "/content/_dlcbundle/unknown.png"); code != 200 || ct != "image/png" {
		t.Fatalf("png override: %d %s", code, ct)
	}
	if code, _, _ := get(s, "/content/x/.DS_Store"); code != 200 {
		t.Fatalf(".DS_Store: %d", code)
	}
	if code, _, _ := get(s, "/content/x/missing.csv"); code != 404 {
		t.Fatalf("missing csv: %d", code)
	}
	if code, _, _ := get(s, "/content/../../etc/passwd"); code != 404 {
		t.Fatalf("directory traversal: %d", code)
	}
	// unknown.png, .DS_Store, missing.csv and /etc/passwd (path cleaned, stayed under the root)
	if len(s.SortedMisses()) != 4 {
		t.Fatalf("misses: %v", s.SortedMisses())
	}
}
