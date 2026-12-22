package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/packets"
)

func withDiag(cfg *Config) {
	snap := catalog.Build(catalog.Sources{
		Dungeons: []packets.DungeonMst{{DungeonID: 1002, Name: "Prairie"}},
		Missions: []packets.MissionMst{{ID: 2, NameKey: "Lost", DungeonID: 1002}},
		Units:    []packets.UnitMst{{ID: 10, Rarity: 5, UnitName: "A"}},
		Gates: []catalog.GateSource{{Info: packets.GachaInfoMst{ID: 1000, Name: "Rare", Gems: 5},
			Record: packets.GachaRecord{ID: 1000, Pool: []packets.GachaPull{{UnitID: 10, Weight: 1, Name: "A"}}}}},
		Tiles: []packets.GachaCategory{{ID: 1, DispOrder: 1, Img: "t1.png", GachaIDList: "1000"}},
	})
	cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Catalog: func() *catalog.Snapshot { return snap }, Log: quiet})
}

func TestDiagTools(t *testing.T) {
	e := newEnv(t, withDiag, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	text := func(name string, args map[string]any) string {
		t.Helper()
		out, refused := callTool(t, cs, name, args)
		if refused != "" {
			t.Fatalf("%s: %s", name, refused)
		}
		b, _ := json.Marshal(out)
		return string(b)
	}

	// The administrator accounts stay out of reach, even with the default account in place.
	exec(t, e.d, "UPDATE admin_accounts SET must_change_password = 1 WHERE login_key = 'admin';")
	core := admincore.New(admincore.Options{DB: e.d, Now: e.clk.now, Log: quiet})
	if _, err := core.SaveCampaign(ctx, admincore.SystemActor(), 0, admincore.CampaignInput{Title: "Xmas", Target: admincore.CampaignTarget{All: true},
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 5}}, ScheduledAt: e.clk.now().Add(24 * time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	got := text("todo", nil)
	if !strings.Contains(got, "gift.draft_not_scheduled") || !strings.Contains(got, "Xmas") || strings.Contains(got, "default_account") || strings.Contains(got, `"accounts"`) {
		t.Errorf("todo: %s", got)
	}
	// A key without game.read gets the code, the counts and the page of the item, not the title of
	// the campaign.
	_, narrow := e.key(mcpkeys.ScopeServerRead)
	ns, err := e.client(narrow)
	if err != nil {
		t.Fatal(err)
	}
	less, no := callTool(t, ns, "todo", nil)
	lb, _ := json.Marshal(less)
	if no != "" || !strings.Contains(string(lb), "gift.draft_not_scheduled") || !strings.Contains(string(lb), "game.read") || strings.Contains(string(lb), "Xmas") {
		t.Errorf("todo without game.read: %s %s", lb, no)
	}
	if got = text("campaign_review", map[string]any{"id": 1}); !strings.Contains(got, "gift.draft_not_scheduled") || !strings.Contains(got, `"total":10`) {
		t.Errorf("campaign_review: %s", got)
	}
	if got = text("player_diagnose", map[string]any{"player": "P1", "complaint": "stuck"}); !strings.Contains(got, "fight.none") {
		t.Errorf("player_diagnose: %s", got)
	}
	if got = text("opening_explain", map[string]any{"kind": "dungeon", "id": 1002, "proposal": map[string]any{"open": "2020-01-01 10:00"}}); !strings.Contains(got, `"open":true`) ||
		!strings.Contains(got, "window.starts_in_past") {
		t.Errorf("opening_explain: %s", got)
	}
	if got = text("opening_explain", map[string]any{"kind": "dungeon", "id": 1002, "at": "2027-01-15 10:00"}); !strings.Contains(got, "2027-01-15T10:00:00") {
		t.Errorf("instant: %s", got)
	}
	if got = text("gate_check", map[string]any{"id": 1000}); !strings.Contains(got, ` of 6"`) {
		t.Errorf("gate_check: %s", got)
	}
	if got = text("change_effect", map[string]any{"path": "server/rules.json"}); !strings.Contains(got, "at_once") {
		t.Errorf("change_effect: %s", got)
	}
	if got = text("change_effect", map[string]any{"domain": "gates"}); !strings.Contains(got, "after_restart") {
		t.Errorf("change_effect of a domain: %s", got)
	}

	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"player_diagnose", map[string]any{"player": "nobody"}, ""},
		{"player_diagnose", map[string]any{"player": "P1", "complaint": "sad"}, "sad"},
		{"opening_explain", map[string]any{"kind": "planet", "id": 1}, "planet"},
		{"opening_explain", map[string]any{"kind": "mission", "id": 99}, "99"},
		{"opening_explain", map[string]any{"kind": "mission", "id": 2, "at": "tomorrow"}, "server time"},
		{"opening_explain", map[string]any{"kind": "mission", "id": 2, "proposal": map[string]any{}}, "dates"},
		{"gate_check", map[string]any{"id": 99}, "99"},
		{"gate_check", map[string]any{"id": -1}, "id"},
		{"campaign_review", map[string]any{"id": 99}, "99"},
		{"change_effect", map[string]any{}, "either"},
		{"change_effect", map[string]any{"path": "../x"}, "../x"},
	} {
		if out, refused := callTool(t, cs, c.tool, c.args); out != nil || !strings.Contains(refused, c.want) || strings.Contains(refused, "internal error") {
			t.Errorf("%s %v: %v %q", c.tool, c.args, out, refused)
		}
	}
}

// Each diagnostic asks for its own scope, and the server without diagnostics keeps change_effect.
func TestDiagScopes(t *testing.T) {
	e := newEnv(t, withDiag, false)
	names := func(e *env, scopes ...string) map[string]bool {
		_, secret := e.key(scopes...)
		cs, err := e.client(secret)
		if err != nil {
			t.Fatal(err)
		}
		res, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, tool := range res.Tools {
			out[tool.Name] = true
			if tool.Name == "todo" && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
				t.Error("todo is not marked read-only")
			}
		}
		return out
	}
	server := names(e, mcpkeys.ScopeServerRead)
	if !server["todo"] || server["player_diagnose"] || server["gate_check"] || server["change_effect"] {
		t.Errorf("server.read: %v", server)
	}
	game := names(e, mcpkeys.ScopeGameRead, mcpkeys.ScopePlayersRead)
	for _, n := range []string{"player_diagnose", "opening_explain", "gate_check", "campaign_review"} {
		if !game[n] {
			t.Errorf("%s missing", n)
		}
	}
	if bare := names(newEnv(t, nil, false), allScopes()...); bare["todo"] || !bare["change_effect"] {
		t.Error("without diagnostics")
	}
}
