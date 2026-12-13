package forge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

// Extension X27: the strict reading of arena_bots.json, its defaults, and the written file
// read back as written.
func TestParseArenaBots(t *testing.T) {
	p := ParseArenaBots([]byte(`{"format": 1, "enabled": true}`))
	if p.Bots == nil || p.Bots.Enabled != true || p.Bots.LevelPct != 100 || p.Bots.StatsPct != 100 ||
		p.Bots.RarityMin != 5 || p.Bots.RarityMax != 8 || p.Bots.Style != "balanced" || p.Bots.Elements != "mixed" ||
		p.Bots.SharePct != 0 || p.Bots.Names != nil {
		t.Fatalf("defaults: %+v %q", p.Bots, p.Error)
	}

	full := ArenaBots{Enabled: true, SharePct: 30, LevelPct: 120, StatsPct: 150, RarityMin: 6, RarityMax: 7,
		Style: "defensive", Elements: "counter", Names: []string{"Ignis", "Mère Lune"}}
	p = ParseArenaBots(full.Marshal())
	if p.Bots == nil || !slices.Equal(p.Bots.Names, full.Names) {
		t.Fatalf("round trip: %+v %q\n%s", p.Bots, p.Error, full.Marshal())
	}
	if got := *p.Bots; got.Enabled != true || got.SharePct != 30 || got.LevelPct != 120 || got.StatsPct != 150 ||
		got.RarityMin != 6 || got.RarityMax != 7 || got.Style != "defensive" || got.Elements != "counter" {
		t.Fatalf("round trip: %+v", got)
	}
	if !strings.HasPrefix(string(DefaultArenaBots().Marshal()), "{\n  \"format\": 1,\n  \"enabled\": false,\n  \"bot_share_pct\": 0,") ||
		!strings.HasSuffix(string(DefaultArenaBots().Marshal()), "\"names\": []\n}\n") {
		t.Fatalf("written file:\n%s", DefaultArenaBots().Marshal())
	}

	for _, c := range []struct{ text, why string }{
		{`[]`, "a single JSON object"},
		{`{"format": 1, "enabled": true} {}`, "a single JSON object"},
		{`{"enabled": true}`, "format must be 1"},
		{`{"format": 2, "enabled": true}`, "format must be 1"},
		{`{"format": 1}`, "enabled is missing"},
		{`{"format": 1, "enabled": 1}`, "enabled must be true or false"},
		{`{"format": 1, "enabled": true, "level": 3}`, `unknown field "level"`},
		{`{"format": 1, "enabled": true, "enabled": false}`, "enabled is given twice"},
		{`{"format": 1, "enabled": true, "bot_share_pct": 101}`, "bot_share_pct must be a whole number from 0 to 100"},
		{`{"format": 1, "enabled": true, "level_pct": 9}`, "level_pct must be a whole number from 10 to 200"},
		{`{"format": 1, "enabled": true, "stats_pct": 50.5}`, "stats_pct must be a whole number from 50 to 300"},
		{`{"format": 1, "enabled": true, "rarity_min": 0}`, "rarity_min must be a whole number from 1 to 8"},
		{`{"format": 1, "enabled": true, "rarity_min": 7, "rarity_max": 6}`, "rarity_min must not be above rarity_max"},
		{`{"format": 1, "enabled": true, "style": "wild"}`, "style must be one of balanced, offensive, defensive"},
		{`{"format": 1, "enabled": true, "elements": 2}`, "elements must be one of mixed, mono, counter"},
		{`{"format": 1, "enabled": true, "names": "Ignis"}`, "names must be a list of texts"},
		{`{"format": 1, "enabled": true, "names": [""]}`, "names[0]: a name has 1 to 20 characters"},
		{`{"format": 1, "enabled": true, "names": ["A", " B"]}`, "names[1]: a name does not start or end with a space"},
		{`{"format": 1, "enabled": true, "names": ["A\tB"]}`, "names[0]: a name has no control character"},
		{`{"format": 1, "enabled": true, "names": ["` + strings.Repeat("é", 21) + `"]}`, "a name has 1 to 20 characters"},
		{`{"format": 1, "enabled": true, "names": [` + strings.Repeat(`"A",`, 32) + `"B"]}`, "names holds 33 names; 32 at most"},
		{`{"format": 1, "enabled": true, "names": ["` + strings.Repeat("A", 17<<10) + `"]}`, "larger than 16 KiB"},
	} {
		p := ParseArenaBots([]byte(c.text))
		if p.Bots != nil || !strings.Contains(p.Error, c.why) {
			t.Errorf("%.80s: %+v %q, want %q", c.text, p.Bots, p.Error, c.why)
		}
	}
}

// Extension X27: the file is read again when it changes; without a file, or disabled, the
// npc_mst bots stay; a rejected file keeps the settings taken before.
func TestArenaBotsReload(t *testing.T) {
	prev := BalanceRoot()
	logs := &cachetest.Logs{}
	SetLogger(logs.Logger())
	t.Cleanup(func() {
		SetBalanceRoot(prev)
		SetLogger(quietLog)
		arenaBotsState.Lock()
		arenaBotsState.file, arenaBotsState.bots, arenaBotsState.status = liveFile{}, nil, ArenaBotsStatus{}
		arenaBotsState.Unlock()
	})
	root := t.TempDir()
	SetBalanceRoot(root)
	path := filepath.Join(root, "server", "arena_bots.json")
	write := func(text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, ok := GetArenaBots(); ok || GetArenaBotsStatus() != (ArenaBotsStatus{}) || len(logs.Messages()) != 0 {
		t.Fatalf("no file: %v %+v %q", ok, GetArenaBotsStatus(), logs.Messages())
	}
	write(`{"format": 1, "enabled": false, "level_pct": 150}`)
	if _, ok := GetArenaBots(); ok || !GetArenaBotsStatus().Applied {
		t.Fatalf("disabled: %v %+v", ok, GetArenaBotsStatus())
	}
	write(`{"format": 1, "enabled": true, "level_pct": 150, "style": "offensive"}`)
	if b, ok := GetArenaBots(); !ok || b.LevelPct != 150 || b.Style != "offensive" {
		t.Fatalf("enabled: %v %+v", ok, b)
	}
	write(`{"format": 1, "enabled": true, "level_pct": 1500, "style": "offensive", "x": 0}`)
	st := GetArenaBotsStatus()
	if b, ok := GetArenaBots(); !ok || b.LevelPct != 150 || st.Applied || !st.Kept || !strings.Contains(st.Error, `unknown field "x"`) {
		t.Fatalf("rejected: %v %+v %+v", ok, b, st)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := GetArenaBots(); ok || GetArenaBotsStatus() != (ArenaBotsStatus{}) {
		t.Fatalf("removed: %v %+v", ok, GetArenaBotsStatus())
	}
	text := strings.Join(logs.Messages(), "\n")
	for _, want := range []string{"arena_bots.json taken: enabled false", "arena_bots.json taken: enabled true, bot_share_pct 0, level_pct 150",
		"arena_bots.json REJECTED: unknown field \"x\"", "The settings taken before stay in force.", "arena_bots.json removed"} {
		if !strings.Contains(text, want) {
			t.Errorf("log without %q:\n%s", want, text)
		}
	}
}
