package mcpadmin

import (
	"strings"
	"testing"

	"bfserver/internal/mcpkeys"
)

// TestWorkshopDuplicateTool: workshop_duplicate makes a draft under another id, asks for the
// write scope and refuses an unknown content.
func TestWorkshopDuplicateTool(t *testing.T) {
	e, _ := workshopEnv(t, false)
	_, readSecret := e.key(mcpkeys.ScopeWorkshopRead)
	rs, err := e.client(readSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, msg := callTool(t, rs, "workshop_duplicate", map[string]any{"content": 1}); msg == "" {
		t.Error("workshop_duplicate without the workshop.write scope")
	}
	rs.Close()
	_, secret := e.key(mcpkeys.ScopeWorkshopRead, mcpkeys.ScopeWorkshopWrite)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	out, msg := callTool(t, cs, "workshop_save", map[string]any{"kind": "token", "fields": map[string]any{"name": "AI token"}})
	if msg != "" {
		t.Fatalf("workshop_save: %s", msg)
	}
	id := out["content"].(map[string]any)["content"].(float64)
	out, msg = callTool(t, cs, "workshop_duplicate", map[string]any{"content": id})
	if msg != "" || out["from"] != id || !strings.Contains(toJSON(out), "AI token (copy)") || out["content"].(map[string]any)["content"] == id {
		t.Fatalf("workshop_duplicate: %s %s", msg, toJSON(out))
	}
	if _, msg = callTool(t, cs, "workshop_duplicate", map[string]any{"content": 77}); msg == "" {
		t.Error("unknown content accepted")
	}
}
