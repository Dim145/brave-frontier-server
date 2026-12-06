package main

// BF_HTTP_IDLE_TIMEOUT, the wait for a next request on a kept-alive connection (intended
// deviation E45).

import (
	"testing"
	"time"
)

func TestSettingsHTTPIdleTimeout(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.HTTPIdleTimeout != 300*time.Second {
		t.Fatalf("default: %v, %v; want 300 s", c.HTTPIdleTimeout, err)
	}
	for v, want := range map[string]time.Duration{"120": 120 * time.Second, "2m": 2 * time.Minute, "1h": time.Hour, "1s": time.Second} {
		t.Setenv("BF_HTTP_IDLE_TIMEOUT", v)
		c, err := loadSettings()
		if err != nil || c.HTTPIdleTimeout != want {
			t.Errorf("BF_HTTP_IDLE_TIMEOUT=%s: %v, %v; want %v", v, c.HTTPIdleTimeout, err, want)
		}
	}
	for _, v := range []string{"0", "500ms", "2h", "-5s", "soon"} {
		t.Setenv("BF_HTTP_IDLE_TIMEOUT", v)
		if _, err := loadSettings(); err == nil {
			t.Errorf("BF_HTTP_IDLE_TIMEOUT=%s accepted", v)
		}
	}
}
