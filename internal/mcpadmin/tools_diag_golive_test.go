package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
)

func TestGoingLiveTools(t *testing.T) {
	var ov *overlay.Service
	e := newEnv(t, func(cfg *Config) {
		ov = cfg.Overlay()
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Log: quiet})
	}, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, args map[string]any) (string, string) {
		t.Helper()
		out, refused := callTool(t, cs, name, args)
		b, _ := json.Marshal(out)
		return string(b), refused
	}
	if got, no := call("going_live", nil); no != "" || !strings.Contains(got, "golive.nothing") {
		t.Fatalf("going_live: %s %s", got, no)
	}
	if got, no := call("backups_check", nil); no != "" || !strings.Contains(got, `"verdict"`) {
		t.Fatalf("backups_check: %s %s", got, no)
	}
	if _, no := call("restart_request", nil); !strings.Contains(no, "Nothing waits") {
		t.Fatalf("nothing to ask for: %q", no)
	}
	if _, _, err := ov.Write(ctx, overlay.Actor{ID: 1, Login: "admin"}, overlay.OriginAdmin, "days", []overlay.Change{{Path: overlay.PathVortex, AnyBase: true,
		Content: []byte(`{"format":1,"days":{}}`)}}); err != nil {
		t.Fatal(err)
	}
	if _, no := call("restart_request", map[string]any{"note": "please"}); no != "" {
		t.Fatal(no)
	}
	if _, no := call("restart_request", nil); !strings.Contains(no, "already asked") {
		t.Fatalf("second request: %q", no)
	}
	got, _ := call("going_live", nil)
	if !strings.Contains(got, `"note":"please"`) || !strings.Contains(got, "server/vortex.json") {
		t.Fatalf("going_live: %s", got)
	}
	if !strings.Contains(got, `"by":"admin"`) || !strings.Contains(got, `"why":"days"`) {
		t.Fatalf("going_live with overlay.read: %s", got)
	}
	// A key without overlay.read gets the files and the counts, not who wrote them, why, or their records.
	_, narrow := e.key(mcpkeys.ScopeServerRead)
	ns, err := e.client(narrow)
	if err != nil {
		t.Fatal(err)
	}
	out, no := callTool(t, ns, "going_live", nil)
	b, _ := json.Marshal(out)
	var live struct {
		Changes []map[string]any `json:"changes"`
	}
	if err := json.Unmarshal(b, &live); err != nil || no != "" || len(live.Changes) != 1 || live.Changes[0]["path"] != "server/vortex.json" {
		t.Fatalf("going_live without overlay.read: %s %s %v", b, no, err)
	}
	for _, k := range []string{"by", "why", "records"} {
		if v, given := live.Changes[0][k]; given {
			t.Errorf("going_live without overlay.read gives %s: %v", k, v)
		}
	}
	if _, no := call("restart_request_decline", map[string]any{"id": 1, "reason": "later"}); no != "" {
		t.Fatal(no)
	}
	if _, no := call("restart_request_decline", map[string]any{"id": 1}); !strings.Contains(no, "no longer waiting") {
		t.Fatalf("declined twice: %q", no)
	}
	for tool, scope := range map[string]string{"going_live": mcpkeys.ScopeServerRead, "backups_check": mcpkeys.ScopeServerRead,
		"restart_request": mcpkeys.ScopeOverlayWrite, "restart_request_decline": mcpkeys.ScopeRestart} {
		if got := e.h.Names()[tool]; got != scope {
			t.Errorf("%s: scope %q", tool, got)
		}
	}
}
