package events

import (
	"context"
	"strings"
	"testing"

	"bfserver/internal/gme/events"
	"bfserver/internal/overlay"
)

// TestUpcomingLogin: the dashboard names the players at the last day of a calendar that does not
// start again, and nothing once it starts again.
func TestUpcomingLogin(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const line = "reached the last day of the login calendar"
	if r := b.get("/"); r.code != 200 || !strings.Contains(r.body, "Coming up") || strings.Contains(r.body, line) {
		t.Fatalf("dashboard without a player at the end: %d", r.code)
	}
	ctx := context.Background()
	for _, q := range []string{
		"INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ('u1', 2, '');",
		"INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ('u2', 1, '');",
	} {
		if _, err := e.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if r := b.get("/"); !strings.Contains(r.body, "1 player(s) "+line) || !strings.Contains(r.body, `href="/login-calendar"`) {
		t.Fatal("dashboard without the player at the last day")
	}
	st, err := e.svc.LoginCalendar()
	if err != nil {
		t.Fatal(err)
	}
	ch, err := e.svc.LoginCalendarChange(st.Days, events.RepeatLoop, st.SHA)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{ID: 1, Login: "admin"}, overlay.OriginAdmin, "events", []overlay.Change{ch}); err != nil {
		t.Fatal(err)
	}
	if r := b.get("/"); strings.Contains(r.body, line) {
		t.Error("calendar that starts again: still on the dashboard")
	}
}
