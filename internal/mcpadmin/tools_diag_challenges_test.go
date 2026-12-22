package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/overlay"
)

func TestDiagChallengeTools(t *testing.T) {
	content := &guildraid.Content{}
	content.Raid.Maps = []guildraid.Map{{ID: 801, Name: "Guild Raid Map"}}
	guildraid.SetContent(content)
	guildraid.SetEnabled(true)
	t.Cleanup(func() { guildraid.SetContent(nil); guildraid.SetEnabled(false) })
	e := newEnv(t, func(cfg *Config) {
		snap := catalog.Build(catalog.Sources{})
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: func() *overlay.Service { return nil }, Catalog: func() *catalog.Snapshot { return snap }, Log: quiet})
	}, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, args map[string]any) (string, string) {
		out, refused := callTool(t, cs, name, args)
		b, _ := json.Marshal(out)
		return string(b), refused
	}
	if got, refused := call("challenges_check", nil); refused != "" || strings.Count(got, `"mode":`) != 7 || !strings.Contains(got, `"No guild raid season is scheduled."`) {
		t.Errorf("challenges_check: %s %s", got, refused)
	}
	start := time.Now().Add(72 * time.Hour).UTC().Format("2006-01-02 15:04")
	if got, refused := call("guild_raids_season_review", map[string]any{"season": 4, "start": start, "rounds": 2}); refused != "" || strings.Count(got, `"round":`) != 2 || !strings.Contains(got, "Guild Raid Map") {
		t.Errorf("guild_raids_season_review: %s %s", got, refused)
	}
	if got, _ := call("guild_raids_season_review", map[string]any{"season": 4, "map": 802, "start": start}); !strings.Contains(got, "guildraid.map_unknown") {
		t.Errorf("unknown map: %s", got)
	}
	if _, refused := call("guild_raids_season_review", map[string]any{"season": 4, "start": "Monday"}); refused == "" {
		t.Error("bad date accepted")
	}
	if got, refused := call("hunter_rewards_check", map[string]any{"event": 97, "place": 1}); refused != "" || !strings.Contains(got, "hunter.no_rewards") {
		t.Errorf("hunter_rewards_check: %s %s", got, refused)
	}
	// Without the overlay, no event can be chosen.
	if _, refused := call("hunter_review", map[string]any{"event": 97}); !strings.Contains(refused, "overlay is disabled") {
		t.Errorf("hunter_review without the overlay: %q", refused)
	}
}
