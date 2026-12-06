package forge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vortexKinds: 100 and 200 are Vortex dungeons, 300 opens with a key.
func vortexKinds(id int32) (vortex, keyed bool) {
	return id == 100 || id == 200 || id == 300, id == 300
}

// TestParseVortex checks the strict reading of server/vortex.json (extension X6).
func TestParseVortex(t *testing.T) {
	p := ParseVortex([]byte(`{"format": 1, "weekend_opens_all": false,
		"days": {"100": ["mon", "wed", "sun"]}, "always_open": [200]}`), vortexKinds)
	if p.Days == nil || p.Error != "" {
		t.Fatalf("valid file rejected: %q", p.Error)
	}
	if got := p.Days.Days[100]; got != 1<<0|1<<2|1<<6 || len(p.Days.Days) != 1 {
		t.Errorf("days of dungeon 100: %07b", got)
	}
	if len(p.Days.AlwaysOpen) != 1 || p.Days.AlwaysOpen[0] != 200 || p.Days.WeekendOpensAll == nil || *p.Days.WeekendOpensAll {
		t.Errorf("always_open %v, week-end %v", p.Days.AlwaysOpen, p.Days.WeekendOpensAll)
	}
	// A file that asks for nothing is accepted and changes nothing.
	if p := ParseVortex([]byte(`{"format": 1}`), vortexKinds); p.Days == nil || len(p.Days.Days) != 0 ||
		len(p.Days.AlwaysOpen) != 0 || p.Days.WeekendOpensAll != nil {
		t.Errorf("empty file: %+v %q", p.Days, p.Error)
	}
	// Without dungeon checking (kind nil), only the shape matters.
	if p := ParseVortex([]byte(`{"format": 1, "days": {"999": ["fri"]}}`), nil); p.Days == nil {
		t.Errorf("kind nil: %q", p.Error)
	}
	for _, c := range []struct{ text, want string }{
		{`[]`, "does not read"},
		{`{"format": 1} {}`, "must be a single JSON object"},
		{`{"format": 2}`, "format must be 1."},
		{`{}`, "format must be 1."},
		{`{"format": 1, "nope": 1}`, "unknown field"},
		{`{"format": 1, "days": []}`, "days must be an object"},
		{`{"format": 1, "days": {"100": "mon"}}`, "days must be an object"},
		{`{"format": 1, "days": {"abc": ["mon"]}}`, `days: "abc" is not a dungeon id.`},
		{`{"format": 1, "days": {"0100": ["mon"]}}`, `days: "0100" is not a dungeon id.`},
		{`{"format": 1, "days": {"100": []}}`, "Dungeon 100 has no day"},
		{`{"format": 1, "days": {"100": ["monday"]}}`, `Dungeon 100: "monday" is not a day`},
		{`{"format": 1, "days": {"100": ["mon", "mon"]}}`, `Dungeon 100 names "mon" twice.`},
		{`{"format": 1, "days": {"100": ["mon"], "100": ["tue"]}}`, "Dungeon 100 is listed twice in days."},
		{`{"format": 1, "days": {"999": ["mon"]}}`, "Dungeon 999 is not a Vortex dungeon the server offers."},
		{`{"format": 1, "days": {"300": ["mon"]}}`, "Dungeon 300 opens with a dungeon key; its days cannot be set."},
		{`{"format": 1, "always_open": [1.5]}`, "always_open must be a list of dungeon ids."},
		{`{"format": 1, "always_open": [200, 200]}`, "Dungeon 200 is listed twice in always_open."},
		{`{"format": 1, "days": {"100": ["mon"]}, "always_open": [100]}`, "Dungeon 100 is in both days and always_open."},
		{`{"format": 1, "always_open": [300]}`, "Dungeon 300 opens with a dungeon key"},
		{`{"format": 1, "always_open": [999]}`, "Dungeon 999 is not a Vortex dungeon"},
		{`{"format": 1, "weekend_opens_all": "yes"}`, "does not read"},
	} {
		p := ParseVortex([]byte(c.text), vortexKinds)
		if p.Days != nil || !strings.Contains(p.Error, c.want) {
			t.Errorf("%s: %q, want %q (taken: %v)", c.text, p.Error, c.want, p.Days != nil)
		}
	}
	big := `{"format": 1, "always_open": [` + strings.Repeat("100, ", 20000) + `100]}`
	if p := ValidateVortex([]byte(big), vortexKinds); p.Days != nil || !strings.Contains(p.Error, "at most 64 KiB") {
		t.Errorf("file too large: %q", p.Error)
	}
}

// TestLoadVortexAtBoot checks that without a root or without a file, nothing happens (no
// outcome, no override); a rejected file applies nothing and says why; an accepted file is
// handed to the cache.
func TestLoadVortexAtBoot(t *testing.T) {
	prev := BalanceRoot()
	t.Cleanup(func() { SetBalanceRoot(prev) })

	SetBalanceRoot("")
	if got := LoadVortexAtBoot(vortexKinds); got != nil || GetVortexStatus() != (VortexStatus{}) || VortexApplied() != nil {
		t.Fatalf("no root: %v %+v", got, GetVortexStatus())
	}
	if CacheHooks().VortexOverride(vortexKinds) != nil {
		t.Fatal("without root: the cache hook returns an override")
	}
	root := t.TempDir()
	SetBalanceRoot(root)
	if got := LoadVortexAtBoot(vortexKinds); got != nil || GetVortexStatus() != (VortexStatus{}) {
		t.Fatalf("no file: %v %+v", got, GetVortexStatus())
	}
	path := filepath.Join(root, "server", "vortex.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"format": 1, "days": {"999": ["mon"]}}`)
	if got := LoadVortexAtBoot(vortexKinds); got != nil {
		t.Fatal("a rejected file was taken")
	}
	if st := GetVortexStatus(); !st.Present || st.Applied || st.Sha256 == "" ||
		st.Error != "Dungeon 999 is not a Vortex dungeon the server offers." || VortexApplied() != nil {
		t.Fatalf("rejection summary: %+v", st)
	}
	write(`{"format": 1, "weekend_opens_all": true, "days": {"100": ["tue", "sat"]}, "always_open": [200]}`)
	o := CacheHooks().VortexOverride(vortexKinds)
	if o == nil || o.Days[100] != 1<<1|1<<5 || len(o.AlwaysOpen) != 1 || o.AlwaysOpen[0] != 200 ||
		o.WeekendOpensAll == nil || !*o.WeekendOpensAll {
		t.Fatalf("override returned to the cache: %+v", o)
	}
	if st := GetVortexStatus(); !st.Present || !st.Applied || st.Error != "" || st.Dungeons != 1 || st.AlwaysOpen != 1 ||
		st.Weekend == nil || !*st.Weekend || VortexApplied() == nil {
		t.Fatalf("status: %+v", st)
	}
	// File removed: the next startup applies nothing anymore.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := LoadVortexAtBoot(vortexKinds); got != nil || GetVortexStatus() != (VortexStatus{}) || VortexApplied() != nil {
		t.Fatalf("file removed: %v %+v", got, GetVortexStatus())
	}
}
