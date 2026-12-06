package server

import (
	"net/http"
	"testing"
	"time"

	"bfserver/internal/packets"
)

// TestForgePages checks forgeStatus.php and forgeClears.php served by the forge functions
// (Deps), in JSON, reloaded on each request (Cache-Control: no-store), like
// GmeController::HandleForgeStatus and HandleForgeClears.
func TestForgePages(t *testing.T) {
	calls := 0
	s := New(Deps{
		Log: quiet, Feature: func() *packets.FeatureCheck { return &packets.FeatureCheck{} },
		FpsCap: func() uint32 { return 60 }, SessionTimeout: 20 * time.Minute,
		ForgeStatusJSON: func() string { calls++; return `{"format":1}` },
		ForgeClearsJSON: func() string { return `{"format":1,"missions":{},"runs":0,"samples_per_quest":1000,"since":null}` },
	})
	for _, c := range []struct{ path, body string }{
		{"/bf/gme/forgeStatus.php", `{"format":1}`},
		{"/bf/gme/forgeClears.php", `{"format":1,"missions":{},"runs":0,"samples_per_quest":1000,"since":null}`},
	} {
		r := do(s, http.MethodGet, c.path, "")
		if r.status != 200 || string(r.body) != c.body || r.header.Get("Content-Type") != ctJSON ||
			r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q %v", c.path, r.status, r.body, r.header)
		}
	}
	do(s, http.MethodGet, "/bf/gme/forgeStatus.php", "")
	if calls != 2 {
		t.Errorf("forgeStatus.php read %d times", calls)
	}
	if r := do(s, http.MethodPost, "/bf/gme/forgeClears.php", ""); r.status != 405 {
		t.Errorf("POST: %d", r.status)
	}
}
