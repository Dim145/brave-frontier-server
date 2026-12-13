package mcpadmin

// Tests of the batch 131b tools: players (level, energy, counters, login cell, units,
// challenges), calendar, templates and gift settings, shop (offers, categories, two-step
// refund), bounties (writing, moving, two-step deletion and import, export), overlay
// (export, two-step import).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/playeraccount"
	"bfserver/internal/shop"
)

// twoStep runs the preview, then the application with its token; returns the final response.
func twoStep(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	pv, msg := callTool(t, cs, name, args)
	if msg != "" || pv["status"] != "preview" {
		t.Fatalf("%s (preview): %v %s", name, pv, msg)
	}
	tok := pv["confirmation"].(string)
	// The token with other arguments: another operation, rejected (and the token consumed).
	if _, ok := args["reason"]; ok {
		other := map[string]any{"confirmation": tok}
		for k, v := range args {
			other[k] = v
		}
		other["reason"] = "other reason"
		if _, msg := callTool(t, cs, name, other); !strings.Contains(msg, "another operation") {
			t.Fatalf("%s: token of another operation: %q", name, msg)
		}
		pv, _ = callTool(t, cs, name, args)
		tok = pv["confirmation"].(string)
	}
	with := map[string]any{"confirmation": tok}
	for k, v := range args {
		with[k] = v
	}
	out, msg := callTool(t, cs, name, with)
	if msg != "" || out["status"] != "done" {
		t.Fatalf("%s (apply): %v %s", name, out, msg)
	}
	if _, msg := callTool(t, cs, name, with); msg == "" {
		t.Fatalf("%s: reused token accepted", name)
	}
	return out
}

func TestMoreTools(t *testing.T) {
	sh := (*shop.Service)(nil)
	e := newEnv(t, func(c *Config) {
		snap := catalog.Build(catalog.Sources{})
		c.Catalog = func() *catalog.Snapshot { return snap }
		c.Schedules = func() []forge.ScheduleRule { return nil }
		sh = shop.New(shop.Options{DB: c.DB, Log: quiet})
		c.Shop = sh
	}, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, _ := cs.ListTools(ctx, nil)
	listed := map[string]bool{}
	for _, tl := range tools.Tools {
		listed[tl.Name] = true
	}
	for _, name := range []string{"player_level", "player_energy", "player_counters", "player_login", "player_login_set",
		"player_unit", "player_unit_edit", "player_unit_delete", "player_alt_arts", "player_alt_art_give", "player_alt_art_remove", "player_challenges", "player_raid", "player_frontier_gate_reset",
		"raid_room_close", "calendar", "campaign_templates", "campaign_from_template", "gifts_settings", "gifts_setting_write",
		"shop_offer_save", "shop_offer_duplicate", "shop_category_save", "shop_category_set_state",
		"shop_purchase_refund", "bounty_write", "bounty_move", "bounty_delete", "bounties_export", "bounties_import",
		"overlay_domains", "overlay_export", "overlay_import"} {
		if !listed[name] {
			t.Errorf("tool %s missing", name)
		}
	}

	// Player: level, energy, counters, login cell, challenges.
	if _, msg := callTool(t, cs, "player_level", map[string]any{"player": "P1", "level": 20, "add_exp": 5, "reason": "x"}); msg == "" {
		t.Error("level and add_exp together accepted")
	}
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"player_counters", map[string]any{"player": "P1", "honor": map[string]any{"add": 10}, "reason": "test"}},
		{"player_login", map[string]any{"player": "P1"}},
		{"player_challenges", map[string]any{"player": "P1"}},
	} {
		if _, msg := callTool(t, cs, c.name, c.args); msg != "" {
			t.Errorf("%s: %s", c.name, msg)
		}
	}
	// Level and energy: the game's level table is missing here; the admin's rejection
	// passes through as is (the test stack, with the game data, does them).
	for _, c := range []map[string]any{{"player": "P1", "level": 20, "reason": "test"}, {"player": "P1", "add_exp": 10, "reason": "test"}} {
		if _, msg := callTool(t, cs, "player_level", c); msg != "" && !strings.Contains(msg, "no_level_table") {
			t.Errorf("player_level: %s", msg)
		}
	}
	if _, msg := callTool(t, cs, "player_energy", map[string]any{"player": "P1", "reason": "test"}); msg != "" && !strings.Contains(msg, "no_level_table") {
		t.Errorf("player_energy: %s", msg)
	}
	if _, msg := callTool(t, cs, "player_counters", map[string]any{"player": "P1", "honor": map[string]any{"set": -5}, "reason": "x"}); msg == "" {
		t.Error("negative honor accepted")
	}
	if _, msg := callTool(t, cs, "player_unit", map[string]any{"player": "P1", "unit": 999}); msg == "" {
		t.Error("unknown unit read")
	}
	if _, msg := callTool(t, cs, "player_unit_delete", map[string]any{"player": "P1", "unit": 999, "reason": "x"}); msg == "" {
		t.Error("preview of the deletion of an unknown unit")
	}
	for _, action := range []string{"players.counters.update"} {
		recs, _ := audit.List(ctx, e.d, audit.Filter{Action: action, Limit: 10})
		if len(recs) == 0 || recs[0].ActorKind != audit.ActorMCP {
			t.Errorf("%s in the log: %+v", action, recs)
		}
	}

	// Calendar and the game at a date.
	out, msg := callTool(t, cs, "calendar", map[string]any{"to": "2026-11-20", "weeks_after": 2})
	if msg != "" || !strings.Contains(toJSON(out), `"Simulated":true`) {
		t.Fatalf("calendar: %v %s", out, msg)
	}
	if _, msg := callTool(t, cs, "calendar", map[string]any{"to": "yesterday"}); msg == "" {
		t.Error("unreadable date accepted")
	}

	// Campaign templates.
	out, msg = callTool(t, cs, "campaign_templates", nil)
	if msg != "" || !strings.Contains(toJSON(out), `"outage"`) {
		t.Fatalf("campaign_templates: %v %s", out, msg)
	}
	// The former id ("panne", now "outage") is still accepted.
	if out, msg = callTool(t, cs, "campaign_from_template", map[string]any{"template": "panne"}); msg != "" || out["status"] != "done" {
		t.Fatalf("campaign_from_template: %v %s", out, msg)
	}

	// Gift settings: read, two-step write.
	if _, msg := callTool(t, cs, "gifts_settings", nil); msg != "" {
		t.Fatalf("gifts_settings: %s", msg)
	}
	if _, msg := callTool(t, cs, "gifts_setting_write", map[string]any{"file": "tuning", "content": `[1, 2]`}); msg == "" {
		t.Error("setting that is not an object accepted")
	}
	twoStep(t, cs, "gifts_setting_write", map[string]any{"file": "tuning", "content": `{"fusion_sp_chance_pct": 40}`})
	if b, err := os.ReadFile(filepath.Join(e.ovRoot, "server/tuning.json")); err != nil || !strings.Contains(string(b), "40") {
		t.Errorf("tuning.json: %q %v", b, err)
	}

	// Shop: category, offer, duplication, a player's purchase, two-step refund.
	out, msg = callTool(t, cs, "shop_category_save", map[string]any{"title_en": "Bags"})
	if msg != "" {
		t.Fatalf("shop_category_save: %s", msg)
	}
	catID := out["category"].(map[string]any)["ID"]
	if _, msg := callTool(t, cs, "shop_category_set_state", map[string]any{"id": catID, "state": "active"}); msg != "" {
		t.Errorf("shop_category_set_state: %s", msg)
	}
	offerArgs := map[string]any{"title_en": "Zel bag", "rewards": []any{map[string]any{"type": "zel", "count": 500}},
		"cost": []any{map[string]any{"type": "gems", "count": 1}}, "always_open": true}
	out, msg = callTool(t, cs, "shop_offer_save", offerArgs)
	if msg != "" {
		t.Fatalf("shop_offer_save: %s", msg)
	}
	offer := out["offer"].(map[string]any)
	offerArgs["id"], offerArgs["title_en"] = offer["ID"], "Zel bag 2"
	if _, msg := callTool(t, cs, "shop_offer_save", offerArgs); !strings.Contains(msg, "version") {
		t.Errorf("edit without a version: %q", msg)
	}
	offerArgs["version"] = offer["Version"]
	if _, msg := callTool(t, cs, "shop_offer_save", offerArgs); msg != "" {
		t.Errorf("edit: %s", msg)
	}
	if _, msg := callTool(t, cs, "shop_offer_duplicate", map[string]any{"id": offer["ID"]}); msg != "" {
		t.Errorf("shop_offer_duplicate: %s", msg)
	}
	if _, msg := callTool(t, cs, "shop_offer_set_state", map[string]any{"id": offer["ID"], "state": "active"}); msg != "" {
		t.Fatalf("activation: %s", msg)
	}
	id := int64(offer["ID"].(float64))
	cur, _ := sh.Offer(ctx, id)
	p, err := sh.Buy(ctx, shop.BuyRequest{UserID: "P1", OfferID: id, Version: cur.Version, Quantity: 1, Channel: shop.ChannelPage, RequestKey: "test-131b"})
	if err != nil {
		t.Fatalf("purchase: %v", err)
	}
	twoStep(t, cs, "shop_purchase_refund", map[string]any{"purchase": p.ID, "reason": "test"})
	if got, _ := sh.Purchase(ctx, p.ID); got.State != shop.PurchaseRefunded {
		t.Errorf("purchase after refund: %s", got.State)
	}

	// Bounties: write, move, export, two-step delete and import.
	notice := map[string]any{"code": "TEST-1", "category": "battles", "state": "wanted", "priority": "high",
		"en": map[string]any{"title": "Battle data"}}
	out, msg = callTool(t, cs, "bounty_write", notice)
	if msg != "" {
		t.Fatalf("bounty_write: %s", msg)
	}
	nid := out["id"]
	if _, msg := callTool(t, cs, "bounty_write", map[string]any{"code": "TEST-1", "category": "battles", "state": "wanted", "priority": "high",
		"en": map[string]any{"title": "Duplicate"}}); msg == "" {
		t.Error("duplicate code accepted")
	}
	notice2 := map[string]any{"code": "TEST-2", "category": "battles", "state": "partial", "priority": "low", "en": map[string]any{"title": "Other"}}
	if _, msg := callTool(t, cs, "bounty_write", notice2); msg != "" {
		t.Fatalf("second notice: %s", msg)
	}
	if _, msg = callTool(t, cs, "bounty_move", map[string]any{"id": nid, "up": false}); msg != "" {
		t.Errorf("bounty_move: %s", msg)
	}
	out, msg = callTool(t, cs, "bounties_export", nil)
	if msg != "" || !strings.Contains(out["document"].(string), "TEST-2") {
		t.Fatalf("bounties_export: %v %s", out, msg)
	}
	doc := out["document"].(string)
	twoStep(t, cs, "bounty_delete", map[string]any{"id": nid})
	twoStep(t, cs, "bounties_import", map[string]any{"document": doc, "replace": true})
	if list, _ := e.h.cfg.Bounties.List(ctx); len(list) != 2 {
		t.Errorf("bounties after import: %d", len(list))
	}

	// Overlay: export of a file, two-step import.
	out, msg = callTool(t, cs, "overlay_export", map[string]any{"path": "server/tuning.json"})
	if msg != "" || !strings.Contains(out["document"].(string), "fusion_sp_chance_pct") {
		t.Fatalf("overlay_export: %v %s", out, msg)
	}
	if _, msg := callTool(t, cs, "overlay_export", map[string]any{"path": "server/tuning.json", "all": true}); msg == "" {
		t.Error("two selections accepted")
	}
	twoStep(t, cs, "overlay_import", map[string]any{"document": `{"fusion_sp_chance_pct": 30}`, "path": "server/tuning.json"})
	if b, _ := os.ReadFile(filepath.Join(e.ovRoot, "server/tuning.json")); !strings.Contains(string(b), "30") {
		t.Errorf("tuning.json after import: %q", b)
	}
	imports, _ := audit.List(ctx, e.d, audit.Filter{Action: "overlay.import", Limit: 5})
	for _, r := range imports {
		if r.ActorKind != audit.ActorMCP {
			t.Errorf("import on behalf of %s", r.ActorKind)
		}
	}

	// Raid and Frontier Gate: rejection with nothing to do, never a write without the second
	// step.
	if _, msg := callTool(t, cs, "raid_room_close", map[string]any{"room": 999, "reason": "x"}); msg == "" {
		t.Error("unknown room: preview returned")
	}
	pv, msg := callTool(t, cs, "player_frontier_gate_reset", map[string]any{"player": "P1", "scope": "all", "reason": "test"})
	if msg != "" || pv["status"] != "preview" {
		t.Fatalf("frontier gate (preview): %v %s", pv, msg)
	}
	if _, msg := callTool(t, cs, "player_frontier_gate_reset", map[string]any{"player": "P1", "scope": "all", "reason": "test",
		"confirmation": pv["confirmation"]}); msg == "" {
		t.Error("reset with nothing to reset accepted")
	}
	// MCP-2: the username moves to another player between the preview and the confirmation.
	hash, _ := playeraccount.HashPassword("password1", 1000)
	if err := playeraccount.Create(ctx, e.d, "P1", "Hero", "hero", hash, 1000); err != nil {
		t.Fatal(err)
	}
	gate := map[string]any{"player": "hero", "scope": "all", "reason": "test"}
	if pv, msg = callTool(t, cs, "player_frontier_gate_reset", gate); msg != "" || pv["status"] != "preview" {
		t.Fatalf("frontier gate (preview by username): %v %s", pv, msg)
	}
	exec(t, e.d, "UPDATE player_accounts SET user_id = 'P2' WHERE user_id = 'P1';")
	gate["confirmation"] = pv["confirmation"]
	if _, msg := callTool(t, cs, "player_frontier_gate_reset", gate); !strings.Contains(msg, "another player since the preview") {
		t.Errorf("confirmation after the username moved: %q", msg)
	}
}

// Importing a batch also requires the "import" right of the key's creator, like the admin
// Import page.
func TestImportNeedsImportRight(t *testing.T) {
	e := newEnv(t, nil, false)
	_, secret := e.key(mcpkeys.ScopeOverlayRead, mcpkeys.ScopeOverlayWrite)
	// A role without "import" but with "contenus.ecrire" does not exist: the creator becomes
	// viewer then gets their role back, to check that the control follows the creator.
	exec(t, e.d, "UPDATE admin_accounts SET role = $1 WHERE id = $2;", string(adminauth.RoleViewer), e.ops.ID)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if _, msg := callTool(t, cs, "overlay_import", map[string]any{"document": "{}", "path": "server/tuning.json"}); msg == "" {
		t.Error("import by a key whose creator is a viewer")
	}
}
