package mcpadmin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/packets"
)

func TestDiagRulesTools(t *testing.T) {
	e := newEnv(t, func(cfg *Config) {
		snap := catalog.Build(catalog.Sources{Dungeons: []packets.DungeonMst{{DungeonID: 10, Name: "Cave"}},
			Missions: []packets.MissionMst{{ID: 1, NameKey: "First", DungeonID: 10}, {ID: 2, NameKey: "Second", DungeonID: 10}}})
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Catalog: func() *catalog.Snapshot { return snap },
			Mission: func() catalog.MissionLive { return catalog.MissionLive{} }, Log: quiet})
	}, false)
	exec(t, e.d, "INSERT INTO user_campaign_missions (user_id, mission_id, state, clear_count, last_cleared_at) VALUES ('P1', '1', 2, 4, 1000);")
	if err := os.MkdirAll(filepath.Join(e.ovRoot, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.ovRoot, "server", "rules.json"), []byte(`{"format":1,"schedules":[{"id":"ghost","dungeons":[424242]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
		want []string
	}{
		{"rules_check", nil, []string{`"problems":1`, `"state":"fix"`, `"code":"rules.target_missing"`, `"dungeon-424242"`}},
		{"openings_explain", map[string]any{"kind": "mission", "ids": []int{2, 1}}, []string{`"name":"First"`, `"name":"Second"`, `"open":true`}},
		{"mission_clears", map[string]any{"mission": 1}, []string{`"players":1`, `"clears":4`, `"name":"Alice"`}},
	} {
		out, refused := callTool(t, cs, c.tool, c.args)
		b, _ := json.Marshal(out)
		for _, w := range c.want {
			if refused != "" || !strings.Contains(string(b), w) {
				t.Errorf("%s: no %s in %s %s", c.tool, w, b, refused)
			}
		}
	}
	for tool, args := range map[string]map[string]any{"rules_check": {"at": "soon"}, "openings_explain": {"kind": "mission", "ids": []int{99}}, "mission_clears": {"mission": 99}} {
		if _, refused := callTool(t, cs, tool, args); refused == "" {
			t.Errorf("%s %v accepted", tool, args)
		}
	}
}
