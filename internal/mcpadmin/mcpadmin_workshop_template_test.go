package mcpadmin

import (
	"encoding/base64"
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/mcpkeys"
)

// TestWorkshopCopyModelTool (batch AT5) checks workshop_copy_template, the "Copy the N missing
// files from the template" button: rejected for an workshop.read key; a new token receives
// the five files of its template (8112), a file already uploaded stays its own; a second
// time, nothing to copy; an unknown content; audited in the key's name.
func TestWorkshopCopyModelTool(t *testing.T) {
	e, _ := workshopEnv(t, false)
	_, readSecret := e.key(mcpkeys.ScopeWorkshopRead)
	rs, err := e.client(readSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, msg := callTool(t, rs, "workshop_copy_template", map[string]any{"content": 1}); msg == "" {
		t.Error("workshop_copy_template without the workshop.write scope")
	}
	rs.Close()

	k, secret := e.key(mcpkeys.ScopeWorkshopRead, mcpkeys.ScopeWorkshopWrite)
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
	if _, msg = callTool(t, cs, "workshop_upload", map[string]any{"content": id, "slot": "item_icon",
		"png_base64": base64.StdEncoding.EncodeToString(pngBytes(t, 98, 98, 5))}); msg != "" {
		t.Fatalf("upload: %s", msg)
	}
	out, msg = callTool(t, cs, "workshop_copy_template", map[string]any{"content": id})
	if msg != "" || out["copies"] != float64(4) || !strings.Contains(toJSON(out), `"verdict":"ready"`) {
		t.Fatalf("workshop_copy_template: %s %s", msg, toJSON(out))
	}
	if _, msg = callTool(t, cs, "workshop_copy_template", map[string]any{"content": id}); !strings.Contains(msg, "No file to copy") {
		t.Errorf("second copy: %q", msg)
	}
	if _, msg = callTool(t, cs, "workshop_copy_template", map[string]any{"content": 77}); msg == "" {
		t.Error("unknown content accepted")
	}
	recs, _ := audit.List(ctx, e.d, audit.Filter{Action: "workshop.file.upload", Limit: 10})
	if len(recs) != 5 || recs[0].ActorKind != audit.ActorMCP || recs[0].ActorName != k.ActorName() {
		t.Fatalf("audit: %d %+v", len(recs), recs)
	}
}
