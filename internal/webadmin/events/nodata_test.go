package events

import (
	"strings"
	"testing"
)

// TestNoGameData renders every page of the two sections on a new install, without a file of the game:
// the page names the missing file and the setting of its folder, never an internal error.
func TestNoGameData(t *testing.T) {
	e := newEnvFrom(t, nil, false)
	b, reader := e.owner(), e.viewer()
	for path, file := range map[string]string{"/events": "event_rotation.json", "/events?rotation=1": "event_rotation.json",
		"/events/swap?a=2027-01-11&b=2027-01-18": "event_rotation.json", "/events/swap": "event_rotation.json", "/events/event/new": "event_rotation.json", "/events/event/1": "event_rotation.json",
		"/events/bazaar": "event_exchange.json", "/login-calendar": "login_campaign.json", "/login-calendar?expand=1": "login_campaign.json",
		"/login-calendar/campaign": "login_campaign_mst.json", "/events/player": "", "/events/players/P1": "",
		"/login-calendar/player": "", "/login-calendar/players/P1": ""} {
		if file == "" {
			checkPage(t, path, b.get(path), 200)
			continue
		}
		checkPage(t, path, b.get(path), 200, "A file of the game is missing", file, `href="/system#BF_`)
		if v := reader.get(path); v.code != 403 && (v.code != 200 || !strings.Contains(v.body, "A file of the game is missing")) {
			t.Errorf("%s for a viewer: %d", path, v.code)
		}
	}
}
