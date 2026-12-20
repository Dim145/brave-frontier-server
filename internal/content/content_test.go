package content

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

// TestMissStats: the figures of the metrics bf_content_missing_paths and
// bf_content_missing_requests_total.
func TestMissStats(t *testing.T) {
	s := setup(t)
	if paths, requests := s.MissStats(); paths != 0 || requests != 0 {
		t.Fatalf("fresh store: %d paths, %d requests", paths, requests)
	}
	get(s, "/content/x/missing.csv")
	get(s, "/content/x/missing.csv")
	get(s, "/content/_dlcbundle/unknown.png")
	get(s, "/content/area/a.jpg")                                // served: not counted
	get(s, "/content/"+strings.Repeat("a", kMaxMissPath)+".csv") // not a game file: not counted
	if paths, requests := s.MissStats(); paths != 2 || requests != 3 {
		t.Fatalf("after the requests: %d paths, %d requests, want 2 and 3", paths, requests)
	}
}

// Intended deviation E60: a generated file is served under /content after the roots, before
// the placeholder; ReadName reads by name; Reindex moves the generation on.
func TestGeneratedE60(t *testing.T) {
	s := setup(t)
	if b, err := s.ReadName("X_64.PNG"); err != nil || string(b) != "png-by-name" {
		t.Fatalf("ReadName: %q %v", b, err)
	}
	if _, err := s.ReadName("missing.png"); err == nil {
		t.Fatal("ReadName of a missing file: no error")
	}
	s.SetGenerated(func(name string) ([]byte, bool) {
		if name == "bftop84_x_64.png" || name == "x_64.png" {
			return []byte("generated"), true
		}
		return nil, false
	})
	if code, body, _ := get(s, "/content/gacha/bftop84_x_64.png"); code != 200 || body != "generated" {
		t.Fatalf("generated: %d %q", code, body)
	}
	if code, body, _ := get(s, "/content/sam/X/x_64.png"); code != 200 || body != "png-by-name" {
		t.Fatalf("a real file wins: %d %q", code, body)
	}
	if code, _, ct := get(s, "/content/gacha/other.png"); code != 200 || ct != "image/png" {
		t.Fatalf("placeholder: %d %s", code, ct)
	}
	if code, body, _ := get(s, "/mst/bftop84_x_64.png"); code == 200 && body == "generated" {
		t.Fatal("generated file served under /mst")
	}
	if misses := s.SortedMisses(); len(misses) != 2 {
		t.Fatalf("misses: %v", misses)
	}
	s.SetGenerated(nil)
	if code, body, _ := get(s, "/content/gacha/bftop84_x_64.png"); code != 200 || body == "generated" {
		t.Fatalf("generated files removed: %d %q", code, body)
	}
	g := s.Generation()
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	if s.Generation() != g+1 {
		t.Fatalf("generation %d after a reindex, expected %d", s.Generation(), g+1)
	}
}
