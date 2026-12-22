package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/mcpkeys"
)

func TestWorkshopDiagTools(t *testing.T) {
	e, _ := workshopEnv(t, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool    string
		args    map[string]any
		want    string
		refused bool
	}{
		{"workshop_check", nil, "drafts", false},
		{"workshop_check", map[string]any{"content": 999}, "not found", true},
		{"workshop_save", map[string]any{"kind": "token", "fields": map[string]any{"name": "Snow"}}, "Snow", false},
		{"workshop_check", map[string]any{"content": 1}, `"summary":"4 of 6"`, false},
		{"workshop_check", nil, "content.pictures", false},
		{"workshop_preview", map[string]any{"contents": []int{1}}, "Snow", false},
		{"unit_stats_reference", map[string]any{"rarity": 5}, `"rarity":5`, false},
		{"unit_stats_reference", map[string]any{"rarity": 12}, "invalid", true},
	} {
		out, no := callTool(t, cs, c.tool, c.args)
		b, _ := json.Marshal(out)
		if got := string(b) + no; (no != "") != c.refused || !strings.Contains(got, c.want) {
			t.Errorf("%s %v: %s", c.tool, c.args, got)
		}
		if scope := e.h.Names()[c.tool]; c.tool != "workshop_save" && scope != mcpkeys.ScopeWorkshopRead {
			t.Errorf("%s: scope %q", c.tool, scope)
		}
	}
}
