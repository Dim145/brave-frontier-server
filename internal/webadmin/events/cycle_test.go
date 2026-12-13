package events

import (
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// TestLoginCalendarCycleX26: the calendar's cycle (extension X26) is chosen on the
// calendar page, previewed, written with the days, and refused when unknown.
func TestLoginCalendarCycleX26(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "cycle choice", b.get("/login-calendar"), 200, "Calendar cycle (extension X26)",
		`name="repeat" value="stop" checked`, `name="repeat" value="monthly">`, "Cycle served", "stops at the last day")

	form := func(repeat, op string) url.Values {
		return url.Values{"days": {"2"}, "pd": {"1", "2"}, "pk": {"gem", "zel"}, "pi": {"0", "0"},
			"pc": {"1", "100"}, "pn": {"Gem", "Zel"}, "repeat": {repeat}, "op": {op}}
	}
	checkPage(t, "cycle draft", b.post("/login-calendar", "/login-calendar", form("monthly", "day-remove")), 200,
		`name="repeat" value="monthly" checked`, "unwritten draft")
	checkPage(t, "cycle dry run", b.post("/login-calendar", "/login-calendar", form("monthly", "check")), 200,
		"The server would take this change",
		"Calendar cycle: stops at the last day → starts again at day 1 on the 1st of each month (extension X26).")
	if r := b.post("/login-calendar", "/login-calendar", form("monthly", "save")); r.code != 303 {
		t.Fatalf("write of the cycle: %d\n%s", r.code, r.body)
	}
	got := e.read(overlay.PathLoginCampaign)
	if !strings.Contains(got, `"format": 1`) || !strings.Contains(got, `"repeat": "monthly"`) || !strings.Contains(got, `"name": "Zel"`) {
		t.Errorf("calendar written:\n%s", got)
	}
	checkPage(t, "cycle written", b.get("/login-calendar"), 200, `name="repeat" value="monthly" checked`)

	checkPage(t, "unknown cycle", b.post("/login-calendar", "/login-calendar", form("daily", "save")), 422,
		"Choose a calendar cycle.", `href="#repeat"`)

	// Back to "stop": the image's form, an array of days.
	if r := b.post("/login-calendar", "/login-calendar", form("stop", "save")); r.code != 303 {
		t.Fatalf("write of stop: %d\n%s", r.code, r.body)
	}
	if got := strings.TrimSpace(e.read(overlay.PathLoginCampaign)); !strings.HasPrefix(got, "[") {
		t.Errorf("stop must write an array:\n%s", got)
	}
}
