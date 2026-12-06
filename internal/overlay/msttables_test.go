package overlay

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestMstTablesMatchCache checks that the list of tables read at startup and their typed
// read are those of the cache code (internal/cache/setup*.go).
func TestMstTablesMatchCache(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "cache", "*.go"))
	src := ""
	for _, f := range files {
		if regexp.MustCompile(`_test\.go$`).MatchString(f) {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src += string(b)
	}
	consts := map[string]string{}
	for _, m := range regexp.MustCompile(`\b(key\w+)\s*=\s*"([^"]+)"`).FindAllStringSubmatch(src, -1) {
		consts[m[1]] = m[2]
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`loadMst(Cache)?\[packets\.(\w+)\]\(s,\s*"([^"]+)"(?:,\s*(\w+))?\)`).FindAllStringSubmatch(src, -1) {
		file, typ := m[3], m[2]
		seen[file] = true
		got, ok := mstTables[file]
		if !ok {
			t.Errorf("%s: read by the cache, missing from mstTables", file)
			continue
		}
		if got.Type != typ {
			t.Errorf("%s: %s, the cache reads %s", file, got.Type, typ)
		}
		want := ""
		if m[1] != "" {
			want = consts[m[4]]
		}
		if got.Wrapper != want {
			t.Errorf("%s: wrapper %q, the cache reads %q", file, got.Wrapper, want)
		}
	}
	if len(seen) < 100 {
		t.Fatalf("%d tables found in the cache: reading the code failed", len(seen))
	}
	for file := range mstTables {
		if !seen[file] {
			t.Errorf("%s: in mstTables, the cache does not read it", file)
		}
	}
}
