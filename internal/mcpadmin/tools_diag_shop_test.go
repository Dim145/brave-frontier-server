package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/shop"
)

// TestShopDiagTools checks the review of the offers, a proposal included, and the moves.
func TestShopDiagTools(t *testing.T) {
	e := newEnv(t, func(cfg *Config) {
		withDiag(cfg)
		cfg.Shop = shop.New(shop.Options{DB: cfg.DB, Log: quiet})
	}, false)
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
	offer := func(title string, gems, zel int) map[string]any {
		return map[string]any{"title_en": title, "rewards": []any{map[string]any{"type": "gems", "count": gems}},
			"cost": []any{map[string]any{"type": "zel", "count": zel}}, "always_open": true, "player_limit": 1}
	}
	text("shop_offer_save", offer("One", 5, 1000))
	text("shop_offer_save", offer("Two", 5, 1000))
	if got := text("shop_review", nil); !strings.Contains(got, `"One"`) || !strings.Contains(got, `"Two"`) {
		t.Errorf("all: %s", got)
	}
	if got := text("shop_review", map[string]any{"proposal": offer("Three", 15, 1000)}); !strings.Contains(got, "offer.generous") || !strings.Contains(got, `"factor":3`) {
		t.Errorf("proposal: %s", got)
	}
	if got := text("shop_offers", nil); strings.Contains(got, "Three") {
		t.Error("the proposal was written")
	}
	if got := text("shop_review", map[string]any{"offer": 1}); !strings.Contains(got, `"id":1`) {
		t.Errorf("one: %s", got)
	}
	if got := text("shop_move", map[string]any{"kind": "offer", "id": 2, "direction": "up"}); !strings.Contains(got, `"moved":true`) {
		t.Errorf("move: %s", got)
	}
	if got := text("shop_move", map[string]any{"kind": "offer", "id": 2, "direction": "up"}); !strings.Contains(got, `"moved":false`) {
		t.Errorf("move at the end: %s", got)
	}
	for name, args := range map[string]map[string]any{"both": {"offer": 1, "proposal": offer("x", 1, 1)}, "unknown": {"offer": 99}} {
		if _, refused := callTool(t, cs, "shop_review", args); refused == "" {
			t.Errorf("%s: not refused", name)
		}
	}
	if _, refused := callTool(t, cs, "shop_move", map[string]any{"kind": "offer", "id": 1, "direction": "left"}); refused == "" {
		t.Error("direction: not refused")
	}
}
