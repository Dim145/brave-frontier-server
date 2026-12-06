package main

import (
	"strings"
	"testing"
	"time"
)

// The configuration shown by the admin never shows a secret.
func TestWebSettingsViewMasksSecrets(t *testing.T) {
	clearEnv(t)
	t.Setenv("BF_ADMIN_TOKEN", strings.Repeat("s", 40))
	t.Setenv("BF_WEB_ADMIN_PASSWORD", "an initial password")
	t.Setenv("BF_DB_DRIVER", "postgres")
	t.Setenv("DATABASE_URL", "postgres://bf:dbsecret@db:5432/bf?sslmode=disable")
	cfg, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	rows := webSettingsView(cfg)
	if len(rows) < 30 {
		t.Fatalf("%d variables shown", len(rows))
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Name] = true
		for _, secret := range []string{strings.Repeat("s", 40), "an initial password", "dbsecret"} {
			if strings.Contains(r.Value, secret) {
				t.Fatalf("%s shows a secret: %q", r.Name, r.Value)
			}
		}
	}
	for _, name := range []string{"BF_WEB_ADMIN_LISTEN", "BF_WEB_GAME_PAGES", "BF_WEB_PUBLIC", "BF_ADMIN_TOKEN", "DATABASE_URL"} {
		if !seen[name] {
			t.Errorf("%s missing", name)
		}
	}
}

// Next resets: daily at 08:00 UTC, weekly on Monday at 08:00 UTC.
func TestNextResets(t *testing.T) {
	useCppZone(t) // C++ server days: 08:00 UTC
	for _, c := range []struct{ now, daily, weekly string }{
		{"2026-11-09T07:59:59Z", "2026-11-09T08:00:00Z", "2026-11-09T08:00:00Z"}, // Monday before the reset
		{"2026-11-09T08:00:00Z", "2026-11-10T08:00:00Z", "2026-11-16T08:00:00Z"}, // Monday, reset passed
		{"2026-11-12T23:00:00Z", "2026-11-13T08:00:00Z", "2026-11-16T08:00:00Z"}, // Thursday evening
	} {
		now, _ := time.Parse(time.RFC3339, c.now)
		daily, weekly := nextResets(now.Unix())
		if got := time.Unix(daily, 0).UTC().Format(time.RFC3339); got != c.daily {
			t.Errorf("%s: daily %s, want %s", c.now, got, c.daily)
		}
		if got := time.Unix(weekly, 0).UTC().Format(time.RFC3339); got != c.weekly {
			t.Errorf("%s: weekly %s, want %s", c.now, got, c.weekly)
		}
	}
}
