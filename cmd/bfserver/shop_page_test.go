package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/db"
)

// Batch B3: BF_SHOP, active by default, shown by the Configuration page; when disabled, the
// player page has no service (no route, no link on the Account page).
func TestSettingsShop(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || !c.Shop {
		t.Fatalf("default: %v %v", c.Shop, err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_SHOP", v)
		if c, err = loadSettings(); err != nil || c.Shop != want {
			t.Errorf("%q: %v %v", v, c.Shop, err)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || (s.Name == "BF_SHOP" && s.Value == strconv.FormatBool(want))
		}
		if !shown {
			t.Errorf("%q: BF_SHOP missing from the Configuration page", v)
		}
		if got := shopPageService(c, d, quiet); (got != nil) != want || (want && got != shopService(d, quiet)) {
			t.Errorf("%q: page service %v", v, got)
		}
	}
	t.Setenv("BF_SHOP", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_SHOP") {
		t.Errorf("invalid value: %v", err)
	}
}
