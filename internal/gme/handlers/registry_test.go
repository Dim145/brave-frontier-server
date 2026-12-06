package handlers

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/protocol"
)

// cppHandlersDir returns gme/handlers of the C++ server (upstream/, outside git); "" if missing.
func cppHandlersDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "upstream", "bf-private-server", "server", "gimuserver", "gme", "handlers")
	if _, err := os.Stat(filepath.Join(dir, "GmeControllerHandlers.cpp")); err != nil {
		return ""
	}
	return dir
}

// The table copies the C++ REGISTERs, in order, with the same keys.
func TestRegistryMatchesCpp(t *testing.T) {
	dir := cppHandlersDir(t)
	if dir == "" {
		t.Skip("upstream/bf-private-server absent")
	}
	src, err := os.ReadFile(filepath.Join(dir, "GmeControllerHandlers.cpp"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*REGISTER\("([^"]*)",\s*(\w+),\s*"([^"]*)"\);`)
	var cpp []Entry
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		cpp = append(cpp, Entry{ID: m[1], Name: m[2], Key: m[3]})
	}
	if len(cpp) != len(registry) {
		t.Fatalf("C++: %d REGISTER, Go: %d", len(cpp), len(registry))
	}
	for i := range cpp {
		if cpp[i] != registry[i] {
			t.Errorf("line %d: C++ %+v, Go %+v", i, cpp[i], registry[i])
		}
	}

	// Handlers.hpp declares exactly the names of the table.
	hpp, err := os.ReadFile(filepath.Join(dir, "Handlers.hpp"))
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, m := range regexp.MustCompile(`(?m)^\s*HANDLE\((\w+)\);`).FindAllStringSubmatch(string(hpp), -1) {
		declared = append(declared, m[1])
	}
	var names []string
	for n := range byName {
		names = append(names, n)
	}
	slices.Sort(declared)
	slices.Sort(names)
	if !slices.Equal(declared, names) {
		t.Errorf("Handlers.hpp: %v\ntable: %v", declared, names)
	}
}

// handlerInfos: each handler is defined (HANDLEF) in the given C++ file, and its
// sub-package exists.
func TestHandlerInfosMatchCpp(t *testing.T) {
	seen := map[string]bool{}
	for _, info := range handlerInfos {
		if seen[info.Name] {
			t.Errorf("%s twice", info.Name)
		}
		seen[info.Name] = true
		if _, err := os.Stat(filepath.Join(info.Domain, "doc.go")); err != nil {
			t.Errorf("%s: subpackage %s missing", info.Name, info.Domain)
		}
	}
	for name := range byName {
		if !seen[name] {
			t.Errorf("%s: no handlerInfo", name)
		}
	}
	dir := cppHandlersDir(t)
	if dir == "" {
		t.Skip("upstream/bf-private-server absent")
	}
	re := regexp.MustCompile(`HANDLEF\((\w+)\)`)
	defined := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(dir, "*.cpp"))
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			defined[m[1]] = filepath.Base(f)
		}
	}
	for _, info := range handlerInfos {
		if defined[info.Name] != info.File {
			t.Errorf("%s: HANDLEF in %q, table %q", info.Name, defined[info.Name], info.File)
		}
	}
}

// TestHandlerDomainsMatchRegister checks that each handler is registered, only once and by
// its name, in the sub-package that handlerInfos gives (reading the sources: this package
// cannot import its sub-packages).
func TestHandlerDomainsMatchRegister(t *testing.T) {
	// A handler registered request by request (loop over Entries, deviation E26) declares it
	// with the line "// handlers.RegisterByID: <Name>".
	re := regexp.MustCompile(`handlers\.Register\("(\w+)"|// handlers\.RegisterByID: (\w+)`)
	where := map[string][]string{}
	files, _ := filepath.Glob(filepath.Join("*", "*.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || filepath.Base(f) == "doc.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			name := m[1] + m[2]
			where[name] = append(where[name], filepath.Dir(f))
		}
	}
	for _, info := range handlerInfos {
		if dirs := where[info.Name]; len(dirs) != 1 || dirs[0] != info.Domain {
			t.Errorf("%s: registered in %v, table %q", info.Name, dirs, info.Domain)
		}
	}
}

// Each (id, key) pair is the one of internal/protocol (analysis/global_requests.tsv).
func TestRegistryKeysMatchProtocol(t *testing.T) {
	for _, e := range registry {
		info, ok := protocol.Lookup(e.ID)
		if !ok {
			t.Errorf("%s (%s) absent from internal/protocol", e.ID, e.Name)
			continue
		}
		if info.Key != e.Key {
			t.Errorf("%s (%s): key %q, protocol %q", e.ID, e.Name, e.Key, info.Key)
		}
	}
}

func TestLookupByHash(t *testing.T) {
	cases := []struct {
		id   string
		name string
	}{
		{"MfZyu1q9", "Initialize"},
		{"dsRW32K", "GuildUnimplemented"}, // 7-character id
		{"I9DyF2aU", "Transfer"},
		// Faithful to the C++: the switch is on the hash; a leading null byte does not change it.
		{"\x00MfZyu1q9", "Initialize"},
		{"\x00\x00nhjvB52R", "PresentList"},
	}
	for _, c := range cases {
		e, ok := Lookup(c.id)
		if !ok || e.Name != c.name {
			t.Errorf("Lookup(%q) = %+v, %v; want %s", c.id, e, ok, c.name)
		}
	}
	for _, id := range []string{"", "XXXXXXXX", "mfzyu1q9", "MfZyu1q9 ", "9o3q7SjN"} {
		if e, ok := Lookup(id); ok {
			t.Errorf("Lookup(%q) = %+v, want missing", id, e)
		}
	}
}

// saveRegistrations isolates a test that registers handlers.
func saveRegistrations(t *testing.T) {
	t.Helper()
	regMu.Lock()
	names, ids := nameFuncs, idFuncs
	nameFuncs, idFuncs = map[string]Func{}, map[string]Func{}
	regMu.Unlock()
	t.Cleanup(func() {
		regMu.Lock()
		nameFuncs, idFuncs = names, ids
		regMu.Unlock()
	})
}

func mustPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", what)
		}
	}()
	f()
}

func TestRegister(t *testing.T) {
	saveRegistrations(t)
	ok := func(context.Context, *Session, string) (HandleResult, error) { return Success("{}"), nil }

	if s := Stubs(); len(s) != len(byName) || len(Ported()) != 0 {
		t.Fatalf("at start: %d stubs, %d ported", len(s), len(Ported()))
	}
	Register("BadgeInfo", ok)
	mustPanic(t, "duplicate name", func() { Register("BadgeInfo", ok) })
	mustPanic(t, "unknown", func() { Register("Unknown", ok) })
	mustPanic(t, "nil function", func() { Register("HomeInfo", nil) })
	mustPanic(t, "id of a registered name", func() { Register("nJ3A7qFp", ok) })

	// GuildUnimplemented: one request per id, then the name is rejected.
	Register("W1Dgsfnz", ok)
	mustPanic(t, "duplicate id", func() { Register("W1Dgsfnz", ok) })
	mustPanic(t, "name of a registered id", func() { Register("GuildUnimplemented", ok) })

	if _, fn, _ := getHandler("W1Dgsfnz"); fn == nil {
		t.Fatal("W1Dgsfnz without a handler")
	}
	if p := Ported(); !slices.Equal(p, []string{"BadgeInfo"}) {
		t.Errorf("Ported = %v", p)
	}
	if s := Stubs(); !slices.Contains(s, "GuildUnimplemented") || slices.Contains(s, "BadgeInfo") {
		t.Errorf("Stubs = %v", s)
	}
	if !strings.HasPrefix(registry[0].ID, "MfZyu1q9") {
		t.Error("order of the table")
	}
}
