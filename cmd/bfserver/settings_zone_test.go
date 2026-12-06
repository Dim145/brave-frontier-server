package main

// TZ, the server time zone (intended deviation E44).

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/gme"
)

// useCppZone sets the server time zone of the tests taken from the C++, gme.CppZone
// (TZ=Etc/GMT+8): game day at 08:00 UTC, week on Monday 08:00 UTC (intended deviation E44).
func useCppZone(t *testing.T) {
	t.Helper()
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return gme.CppZone }
	t.Cleanup(func() { gme.LocalZone = prev })
}

func TestServerZone(t *testing.T) {
	for _, c := range []struct{ tz, want string }{
		{"", "UTC"}, {":", "UTC"}, {"UTC", "UTC"}, {"Europe/Paris", "Europe/Paris"},
		{":Europe/Paris", "Europe/Paris"}, {"Etc/GMT+8", "Etc/GMT+8"}, {"America/Santiago", "America/Santiago"},
	} {
		loc, err := serverZone(c.tz)
		if err != nil || loc.String() != c.want {
			t.Errorf("TZ=%q: %v, %v; want %s", c.tz, loc, err, c.want)
		}
	}
	for _, tz := range []string{"Europe/Pari", "CET-1CEST,M3.5.0,M10.5.0/3", "/etc/localtime", "<-08>8", "../etc/passwd"} {
		if _, err := serverZone(tz); err == nil || !strings.Contains(err.Error(), "TZ") {
			t.Errorf("TZ=%q accepted (%v)", tz, err)
		}
	}
	t.Setenv("TZ", "Mars/Olympus")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "Mars/Olympus") {
		t.Errorf("loadSettings with an unknown time zone: %v", err)
	}
	t.Setenv("TZ", "Europe/Paris")
	if cfg, err := loadSettings(); err != nil || cfg.Zone.String() != "Europe/Paris" {
		t.Errorf("loadSettings: %v, %v", cfg.Zone, err)
	}
}
