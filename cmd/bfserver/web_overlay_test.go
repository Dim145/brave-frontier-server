package main

import (
	"context"
	"strings"
	"testing"
)

// TestRestartSetting checks BF_WEB_RESTART (batch W3): disabled by default, invalid value
// rejected.
func TestRestartSetting(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.Web.Restart {
		t.Fatalf("default: %v %v", c.Web.Restart, err)
	}
	t.Setenv("BF_WEB_RESTART", "true")
	if c, err = loadSettings(); err != nil || !c.Web.Restart {
		t.Fatalf("enabled: %v %v", c.Web.Restart, err)
	}
	t.Setenv("BF_WEB_RESTART", "often")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_WEB_RESTART") {
		t.Fatalf("invalid value accepted: %v", err)
	}
	found := false
	for _, s := range webSettingsView(c) {
		found = found || s.Name == "BF_WEB_RESTART"
	}
	if !found {
		t.Fatal("BF_WEB_RESTART missing from the Configuration page")
	}
	// Without module (admin disabled): nothing on the dashboard.
	if d, late := overlayDashboard(context.Background()); d != nil || late {
		t.Fatalf("dashboard without overlay: %+v %v", d, late)
	}
	if restartExitCode != 3 || restartRequested.Load() {
		t.Fatal("restart")
	}
}
