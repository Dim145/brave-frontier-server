package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BF_IMAGEGEN: off by default, and then no module (the factory returns the zero Module that
// webadmin.New drops); BF_IMAGEGEN_FAL_KEY_FILE must be a readable file when it is on.
func TestSettingsImageGen(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.Web.ImageGen || c.Web.ImageGenKey != "" {
		t.Fatalf("default: %v %+v", err, c.Web)
	}
	if m := imageGenModule(WebModuleDeps{Cfg: c}); m.ID != "" || m.Mount != nil {
		t.Errorf("module registered with BF_IMAGEGEN off: %+v", m)
	}

	missing := filepath.Join(t.TempDir(), "fal_key")
	t.Setenv("BF_IMAGEGEN_FAL_KEY_FILE", missing)
	if c, err = loadSettings(); err != nil || c.Web.ImageGenKey != missing {
		t.Errorf("key file with BF_IMAGEGEN off: %v %q", err, c.Web.ImageGenKey)
	}
	t.Setenv("BF_IMAGEGEN", "true")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_IMAGEGEN_FAL_KEY_FILE") {
		t.Errorf("missing key file accepted: %v", err)
	}
	if err := os.WriteFile(missing, []byte("id:secret-0123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err = loadSettings(); err != nil || !c.Web.ImageGen || c.Web.ImageGenKey != missing {
		t.Errorf("key file: %v %+v", err, c.Web)
	}
	if m := imageGenModule(WebModuleDeps{Cfg: c}); m.ID != "imagegen" || m.Path != "/imagegen" || m.Mount == nil {
		t.Errorf("module with BF_IMAGEGEN on: %+v", m)
	}
	var shown bool
	for _, s := range webSettingsView(c) {
		if s.Name == "BF_IMAGEGEN_FAL_KEY_FILE" && s.Value == missing {
			shown = true
		}
	}
	if !shown {
		t.Error("BF_IMAGEGEN_FAL_KEY_FILE not on the Configuration page")
	}
	t.Setenv("BF_IMAGEGEN", "maybe")
	if _, err := loadSettings(); err == nil {
		t.Error("BF_IMAGEGEN=maybe accepted")
	}
}
