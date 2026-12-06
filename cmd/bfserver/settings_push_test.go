package main

import "testing"

// BF_PUSH: disabled by default; when active, it requires the ntfy address and a VAPID
// subject (otherwise BF_WEB_BASE_URL in https).
func TestSettingsPush(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.Push != nil {
		t.Fatalf("default: %+v %v", c.Push, err)
	}
	t.Setenv("BF_PUSH", "true")
	if _, err := loadSettings(); err == nil {
		t.Fatal("BF_PUSH without BF_PUSH_NTFY_URL accepted")
	}
	t.Setenv("BF_PUSH_NTFY_URL", "https://ntfy.example.org")
	if _, err := loadSettings(); err == nil {
		t.Fatal("without a VAPID subject or an https BF_WEB_BASE_URL: accepted")
	}
	t.Setenv("BF_WEB_BASE_URL", "https://bf.example.org")
	c, err = loadSettings()
	if err != nil || c.Push == nil || c.Push.Subject != "https://bf.example.org" || c.Push.PlayerHourly != 6 {
		t.Fatalf("default subject: %+v %v", c.Push, err)
	}
	t.Setenv("BF_PUSH_VAPID_SUBJECT", "mailto:admin@example.org")
	t.Setenv("BF_PUSH_PLAYER_HOURLY", "3")
	c, err = loadSettings()
	if err != nil || c.Push.Subject != "mailto:admin@example.org" || c.Push.PlayerHourly != 3 {
		t.Fatalf("settings: %+v %v", c.Push, err)
	}
	t.Setenv("BF_PUSH_PLAYER_HOURLY", "0")
	if _, err := loadSettings(); err == nil {
		t.Fatal("BF_PUSH_PLAYER_HOURLY=0 accepted")
	}
	t.Setenv("BF_PUSH", "false")
	if c, err := loadSettings(); err != nil || c.Push != nil {
		t.Fatalf("BF_PUSH=false: %+v %v", c.Push, err)
	}
}
