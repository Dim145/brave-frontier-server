package mcpadmin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/webadmin"
)

func TestAdminSearch(t *testing.T) {
	asked := ""
	e := newEnv(t, func(cfg *Config) {
		cfg.Find = func(q string) []webadmin.Found {
			asked = q
			return []webadmin.Found{{Kind: webadmin.FoundDo, Path: "/gifts/new", Tool: "campaign_save"}, {Kind: webadmin.FoundPage, Path: "/x", Tool: "no_such_tool"}}
		}
	}, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	out, no := callTool(t, cs, "admin_search", map[string]any{"query": " give gems "})
	b, _ := json.Marshal(out)
	if got := string(b); no != "" || asked != "give gems" || !strings.Contains(got, `"admin_path":"/gifts/new"`) || !strings.Contains(got, `"tool":"campaign_save"`) || strings.Contains(got, "no_such_tool") {
		t.Errorf("admin_search: %q %s %s", asked, got, no)
	}
	if out, _ := callTool(t, cs, "admin_search", map[string]any{"query": "gems", "limit": 1}); strings.Contains(func() string { b, _ := json.Marshal(out); return string(b) }(), `"/x"`) {
		t.Error("limit ignored")
	}
	if _, no := callTool(t, cs, "admin_search", map[string]any{"query": " "}); !strings.Contains(no, "empty") {
		t.Errorf("empty query: %q", no)
	}
}

// Every tool the search by task names exists: some are absent from a server without their service,
// so the declarations are read.
func TestAdminSearchToolNames(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	for _, tool := range webadmin.SearchTools() {
		if !strings.Contains(src.String(), `Name: "`+tool+`"`) {
			t.Errorf("no tool is named %q", tool)
		}
	}
}
