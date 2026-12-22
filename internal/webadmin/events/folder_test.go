package events

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// TestFolder: the event of a week with its checklist, the choice of the week, and what a viewer
// is not offered.
func TestFolder(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	// The week of 2 November 2026 has Summer or Gods; the next one, the other.
	r := b.get("/events")
	checkPage(t, "folder of this week", r, 200, "<h1", "Event of the week", "Is it ready?", "This week", `aria-current="true"`, "The token buys something",
		"A gift goes with it", "Swap two weeks", `action="/events/swap"`, "The whole rotation")
	if n := strings.Count(r.body, "<h1"); n != 1 {
		t.Errorf("%d titles of level 1", n)
	}
	if strings.Contains(r.body, `id="rotation" open`) {
		t.Error("the rotation is unfolded from the start")
	}
	checkPage(t, "folder of a week to come", b.get("/events?week=2026-11-09"), 200, `<option value="2026-11-02">`, "Scheduled")
	checkPage(t, "week that is over", b.get("/events?week=2026-10-26"), 200, "Ended", "This week is over")
	checkPage(t, "unreadable week", b.get("/events?week=tomorrow"), 200, "This week")
	checkPage(t, "rotation asked for", b.get("/events?rotation=1"), 200, `id="rotation" open`)
	reader := e.viewer()
	v := reader.get("/events")
	if v.code != 200 || strings.Contains(v.body, `action="/events/swap"`) || strings.Contains(v.body, `href="/gifts/new"`) {
		t.Errorf("a viewer is offered a write: %d", v.code)
	}
	checkPage(t, "an event, for a viewer", reader.get("/events/event/0"), 200, "Read-only", `<fieldset class="gt-plain" disabled>`)
}

// TestSwapPage: read back, written, undone; refused when the rotation changed or the weeks do
// not lend themselves to it.
func TestSwapPage(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	order := func() string {
		st, err := e.svc.EventRotation()
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := overlay.EventWeeks(st.Rotation, mustWeek(t, "2026-11-09"), 2)
		return rows[0].Name + "," + rows[1].Name
	}
	before := order()
	const page = "/events/swap?a=2026-11-09&b=2026-11-16"
	r := b.get(page)
	checkPage(t, "exchange read back", r, 200, "moves to the week of", "The weeks that change", "Swap the two weeks", "After a server restart")
	if order() != before {
		t.Fatal("reading wrote")
	}
	checkPage(t, "same week twice", b.get("/events/swap?a=2026-11-09&b=2026-11-09"), 422, "cannot be exchanged")
	checkPage(t, "no week", b.get("/events/swap"), 200, "Choose two weeks", `id="swap-a"`, "See the exchange")
	f := url.Values{"a": {"2026-11-09"}, "b": {"2026-11-16"}, "base": {"old"}}
	checkPage(t, "rotation changed meanwhile", b.post(page, "/events/swap", f), http.StatusConflict, "The rotation changed since")
	f.Set("base", "")
	if r = b.post(page, "/events/swap", f); r.code != 303 || r.loc != "/events?week=2026-11-09&swapped=2026-11-16" {
		t.Fatalf("written: %d %s\n%s", r.code, r.loc, r.body)
	}
	after := order()
	if after == before {
		t.Fatalf("nothing moved: %s", after)
	}
	st, err := e.svc.EventRotation()
	if err != nil || st.SHA == "" {
		t.Fatalf("rotation written: %q, %v", st.SHA, err)
	}
	checkPage(t, "receipt", b.get(r.loc), 200, "Done:", "And now?", "Undo", "Pending restart", `name="base" value="`+st.SHA+`"`)
	// The undo of a receipt somebody else's write has overtaken: read again, nothing written.
	for name, base := range map[string][]string{"older receipt": {"old"}, "no digest": nil} {
		f["base"] = base
		checkPage(t, name, b.post(page, "/events/swap", f), http.StatusConflict, "The rotation changed since")
	}
	if order() != after {
		t.Fatal("written in spite of the conflict")
	}
	f.Set("base", st.SHA)
	if r = b.post(page, "/events/swap", f); r.code != 303 || order() != before {
		t.Fatalf("undone: %d, %s instead of %s", r.code, order(), before)
	}
	if r = e.viewer().get(page); r.code != http.StatusForbidden {
		t.Errorf("exchange by the viewer: %d", r.code)
	}
}

// TestLoginStuck: the players at the last day of a calendar that stops are named, with the week
// that would give them something again.
func TestLoginStuck(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if r := b.get("/login-calendar"); strings.Contains(r.body, `class="ev-stuck"`) || !strings.Contains(r.body, "receives in total") {
		t.Fatalf("nobody at the last day: %d", r.code)
	}
	if _, err := e.db.Exec(context.Background(), "INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ('u1', 2, '');"); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "one at the last day", b.get("/login-calendar"), 200, `class="ev-stuck"`, "1 player has finished the calendar", `value="extend"`)
	if r := e.viewer().get("/login-calendar"); !strings.Contains(r.body, `class="ev-stuck"`) || strings.Contains(r.body, `value="extend"`) {
		t.Errorf("viewer: %d", r.code)
	}
}

func mustWeek(t *testing.T, day string) int64 {
	t.Helper()
	w, ok := weekOf(day)
	if !ok {
		t.Fatal(day)
	}
	return w
}
