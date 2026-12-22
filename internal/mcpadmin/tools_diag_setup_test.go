package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
)

func TestSetupAndHealthTools(t *testing.T) {
	e := newEnv(t, func(cfg *Config) {
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Log: quiet, Address: func() diag.Address { return diag.Address{} }})
	}, false)
	_, secret := e.key(mcpkeys.ScopeServerRead)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"setup_check": {`"setup.address"`, `"done":false`, `"check":"accounts"`}, "server_health": {`"healthy"`, `"database.speed"`, `"problems"`}} {
		out, no := callTool(t, cs, name, nil)
		b, _ := json.Marshal(out)
		for _, w := range want {
			if no != "" || !strings.Contains(string(b), w) {
				t.Errorf("%s without %s: %s %s", name, w, b, no)
			}
		}
		// The administrator accounts stay out of reach of a key.
		if strings.Contains(string(b), "setup.password") || strings.Contains(string(b), "setup.two_factor") {
			t.Errorf("%s speaks of the administrator accounts: %s", name, b)
		}
	}
}
