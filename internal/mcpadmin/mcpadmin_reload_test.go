package mcpadmin

import (
	"context"
	"testing"
	"time"

	"bfserver/internal/content"
	"bfserver/internal/mcpkeys"
)

// TestReloadFilesTool checks server_reload_files (extension X23): the overlay.write scope, the
// reload asked in the key's name, its report; without a reloader, a refusal.
func TestReloadFilesTool(t *testing.T) {
	var asked []string
	e := newEnv(t, func(c *Config) {
		c.ReloadFiles = func(_ context.Context, by string) content.ReloadReport {
			asked = append(asked, by)
			return content.ReloadReport{At: time.Unix(1_800_000_000, 0), Duration: 1500 * time.Millisecond, By: by, Listed: true,
				Objects: 10, Added: 2, Files: 8, Names: 7, NamesAdded: 1, Found: []string{"/content/a.png"}, Raids: true,
				StandInFiles: 23, StandIns: []string{"/content/event/2019_Winter_M02.txt"}}
		}
	}, false)
	_, readOnly := e.key(mcpkeys.ScopeOverlayRead)
	cs, err := e.client(readOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, msg := callTool(t, cs, "server_reload_files", nil); msg == "" || len(asked) != 0 {
		t.Fatal("server_reload_files called without overlay.write")
	}
	cs.Close()
	k, secret := e.key(mcpkeys.ScopeOverlayRead, mcpkeys.ScopeOverlayWrite)
	if cs, err = e.client(secret); err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	out, msg := callTool(t, cs, "server_reload_files", nil)
	if msg != "" {
		t.Fatal(msg)
	}
	if len(asked) != 1 || asked[0] != k.ActorName() {
		t.Errorf("asked by %q", asked)
	}
	bucket, _ := out["bucket"].(map[string]any)
	if out["status"] != "done" || out["found_again"] != float64(1) || out["raids_reloaded"] != true || out["ai_reloaded"] != false ||
		out["duration_ms"] != float64(1500) || bucket["objects"] != float64(10) || out["at"] != "2027-01-15T08:00:00Z" {
		t.Errorf("output: %+v", out)
	}
	// Extension X42: the files a stand-in serves are not found again; the report counts them.
	if paths, _ := out["stand_ins_new_paths"].([]any); out["stand_in_files"] != float64(23) || out["stand_ins_new"] != float64(1) ||
		len(paths) != 1 || paths[0] != "/content/event/2019_Winter_M02.txt" {
		t.Errorf("stand-ins: %+v", out)
	}

	// Without a reloader: a refusal.
	e2 := newEnv(t, nil, false)
	_, secret2 := e2.key(mcpkeys.ScopeOverlayWrite)
	cs2, err := e2.client(secret2)
	if err != nil {
		t.Fatal(err)
	}
	defer cs2.Close()
	if _, msg := callTool(t, cs2, "server_reload_files", nil); msg == "" {
		t.Error("no reloader: accepted")
	}
}
