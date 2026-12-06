package server

// getServerTimeZone.php (Go extension, intended deviation E44; a private study § 2).

import (
	"net/http"
	"regexp"
	"testing"
	"time"
	_ "time/tzdata"

	"bfserver/internal/gme"
)

func TestServerTimeZone(t *testing.T) {
	prevZone := gme.LocalZone
	t.Cleanup(func() { gme.LocalZone = prevZone })
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	pst, err := time.LoadLocation("Etc/GMT+8")
	if err != nil {
		t.Fatal(err)
	}
	winter := time.Date(2026, 11, 21, 16, 12, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		zone *time.Location
		at   time.Time
		body string
	}{
		{time.UTC, winter, "0 UTC"},
		{paris, winter, "3600 CET"},
		{paris, summer, "7200 CEST"},
		{pst, winter, "-28800 -08"},
		{time.FixedZone("India time", 19800), winter, "19800 UTC+0530"},
	} {
		gme.LocalZone = func() *time.Location { return c.zone }
		s, _ := testServer(t, nil)
		s.now = func() time.Time { return c.at }
		// In clear text, without session or parameter.
		r := do(s, http.MethodGet, "/bf/gme/action/getServerTimeZone.php", "")
		if r.status != http.StatusOK || string(r.body) != c.body || r.header.Get("Content-Type") != ctPlain {
			t.Errorf("%s: %d %q %q, %q expected", c.zone, r.status, r.body, r.header.Get("Content-Type"), c.body)
		}
		if !regexp.MustCompile(`^-?\d{1,5} [A-Za-z0-9+-]{1,15}$`).Match(r.body) {
			t.Errorf("%s: %q outside the contract", c.zone, r.body)
		}
		// getServerTime.php does not change: digits only (the game rejects the rest).
		r = do(s, http.MethodGet, "/bf/gme/action/getServerTime.php", "")
		if !regexp.MustCompile(`^\d{10}$`).Match(r.body) {
			t.Errorf("%s: getServerTime %q", c.zone, r.body)
		}
	}
	s, _ := testServer(t, nil)
	if r := do(s, http.MethodPost, "/bf/gme/action/getServerTimeZone.php", ""); r.status == http.StatusOK {
		t.Errorf("POST: %d, only GET is served", r.status)
	}
}

// E45: getServerTimeZone.php announces the wait of a kept-alive connection (X-BF-Keep-Alive),
// without touching the body; without a setting, no header.
func TestServerTimeZoneKeepAlive(t *testing.T) {
	s, _ := testServer(t, nil)
	r := do(s, http.MethodGet, "/bf/gme/action/getServerTimeZone.php", "")
	if v := r.header.Get("X-BF-Keep-Alive"); v != "" {
		t.Errorf("no setting: X-BF-Keep-Alive %q", v)
	}
	s.d.KeepAlive = 300 * time.Second
	r = do(s, http.MethodGet, "/bf/gme/action/getServerTimeZone.php", "")
	if v := r.header.Get("X-BF-Keep-Alive"); v != "300" {
		t.Errorf("X-BF-Keep-Alive %q, 300 expected", v)
	}
	if !regexp.MustCompile(`^-?\d{1,5} [A-Za-z0-9+-]{1,15}$`).Match(r.body) {
		t.Errorf("body %q outside the contract", r.body)
	}
	// getServerTime.php announces nothing: its response stays that of the C++ server.
	r = do(s, http.MethodGet, "/bf/gme/action/getServerTime.php", "")
	if v := r.header.Get("X-BF-Keep-Alive"); v != "" {
		t.Errorf("getServerTime.php: X-BF-Keep-Alive %q", v)
	}
}

// useParisZone sets the server time zone to Europe/Paris for the duration of a test.
func useParisZone(t *testing.T) {
	t.Helper()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return paris }
	t.Cleanup(func() { gme.LocalZone = prev })
}
