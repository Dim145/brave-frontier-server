package challenges

// The guided choice of the next Frontier Hunter event: the steps, what they notice, the write
// at once and the scheduled one, the roles; the readable rewards; the models of the bots.

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/overlay"
)

func planForm(event, from, weeks string) url.Values {
	return url.Values{"event": {event}, "from": {from}, "weeks": {weeks}}
}

func TestHunterPlan(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()

	r := b.get(hunterPlanPath)
	checkPage(t, "events", r, 200, "Choose the next Frontier Hunter", `name="event" value="96"`, `name="event" value="97" checked`, "Nothing is written before the last step.")
	absent(t, "events", r, `value="93"`, `value="94"`, `value="95"`) // the server would refuse them
	checkPage(t, "search", b.get(hunterPlanPath+"?q=zzz"), 200, "No event by that name")
	r = b.get(hunterPlanPath + "?q=96")
	checkPage(t, "search by number", r, 200, `value="96" checked`)
	absent(t, "search by number", r, `value="97"`)

	// Without a date, the next Monday is offered.
	r = b.get(hunterPlanPath + "/when?event=96")
	checkPage(t, "when", r, 200, `value="2027-01-18T00:00" checked`, `value="2027-02-08T00:00"`, `value="now"`, "Until I choose another",
		"becomes the Frontier Hunter of the week", "It then comes back every week")
	r = b.get(hunterPlanPath + "/check?" + planForm("96", "2027-01-18T00:00", "2").Encode())
	checkPage(t, "check", r, 200, "It stays until", "What each place wins", "Schedule this event", "Somebody will have to restart the server", "After a server restart")
	checkPage(t, "event in service", b.get(hunterPlanPath+"/check?"+planForm("97", "2027-01-18T00:00", "0").Encode()), 200, "It is already in service")
	refused := b.get(hunterPlanPath + "/check?" + planForm("95", "2027-01-18T00:00", "0").Encode())
	checkPage(t, "refused event", refused, 200, "The server would refuse this event")
	absent(t, "refused event", refused, "Schedule this event")
	// A date of the past, a day that is not a Monday, an unknown event: back to the start.
	for _, q := range []url.Values{planForm("96", "2027-01-11T00:00", "0"), planForm("96", "2027-01-20T00:00", "0"), planForm("59", "", "0"), planForm("96", "junk", "0")} {
		if r := b.get(hunterPlanPath + "/check?" + q.Encode()); r.code != http.StatusSeeOther || r.loc != hunterPlanPath {
			t.Errorf("%s: %d to %q", q.Encode(), r.code, r.loc)
		}
	}

	// The last page only confirms a change that exists.
	if r := b.get(hunterPlanPath + "/done?" + planForm("96", "2027-01-18T00:00", "0").Encode()); r.code != http.StatusSeeOther {
		t.Errorf("nothing written yet: %d", r.code)
	}

	// The write at a date is a scheduled change: the file waits.
	f := planForm("96", "2027-01-18T00:00", "2")
	r = b.post(hunterPlanPath+"/check?"+f.Encode(), hunterPlanPath, f)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, hunterPlanPath+"/done?") {
		t.Fatalf("schedule: %d to %q\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "and now", b.get(r.loc), 200, "It is scheduled.", "And now?", `href="/overlay/scheduled"`, `href="/news/announce?`, "text=A&#43;new&#43;Frontier", `href="/notifications?`)
	if _, err := os.Stat(filepath.Join(e.root, "server", "frontier_hunter.json")); !os.IsNotExist(err) {
		t.Errorf("written before its date: %v", err)
	}
	changes, _, err := e.svc.ScheduledChanges(t.Context())
	if err != nil || len(changes) != 2 {
		t.Fatalf("scheduled changes: %d, %v", len(changes), err)
	}
	// The next plan sees it.
	checkPage(t, "conflict", b.get(hunterPlanPath+"/when?"+planForm("96", "2027-01-25T00:00", "0").Encode()), 200, "Another change waits for")

	v := e.viewer()
	if r := v.get(hunterPlanPath); r.code != http.StatusForbidden {
		t.Errorf("viewer: %d", r.code)
	}
	home := v.get("/challenges")
	checkPage(t, "home (viewer)", home, 200, "What you schedule", "What runs by itself")
	absent(t, "home (viewer)", home, "Choose the next event", "btn-gold")
}

// TestHunterPlanRestart: when the server can restart by itself, the date brings the restart with
// it; that asks for the password, and nothing is written without it.
func TestHunterPlanRestart(t *testing.T) {
	restartHook = func() error { return nil }
	t.Cleanup(func() { restartHook = nil })
	e := newHunterEventEnv(t, true)
	b := e.owner()
	f := planForm("96", "2027-01-18T00:00", "2")
	check := hunterPlanPath + "/check?" + f.Encode()
	r := b.get(check)
	checkPage(t, "check", r, 200, "The server restarts by itself on that date", "Schedule this event")
	absent(t, "check", r, "Somebody will have to restart the server")

	e.clock.add(20 * time.Minute)
	if r = b.post(check, hunterPlanPath, f); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("without the password: %d to %q", r.code, r.loc)
	}
	if changes, _, err := e.svc.ScheduledChanges(t.Context()); err != nil || len(changes) != 0 {
		t.Fatalf("written without the password: %d, %v", len(changes), err)
	}
	b = e.login("admin", ownerPassword, ownerPassword)
	if r = b.post(check, hunterPlanPath, f); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, hunterPlanPath+"/done?") {
		t.Fatalf("schedule: %d to %q\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "and now", b.get(r.loc), 200, "It is scheduled.", "The server restarts by itself on that date")
	changes, _, err := e.svc.ScheduledChanges(t.Context())
	if err != nil || len(changes) != 2 || !changes[0].Restart || !changes[1].Restart {
		t.Fatalf("scheduled changes: %+v, %v", changes, err)
	}
}

func TestHunterPlanNow(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()
	f := planForm("96", "now", "2")
	r := b.get(hunterPlanPath + "/check?" + f.Encode())
	checkPage(t, "check", r, 200, "next restart of the server", "Save this event")
	absent(t, "check", r, "It stays until") // no way back from an unknown date
	r = b.post(hunterPlanPath+"/check?"+f.Encode(), hunterPlanPath, f)
	if r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	checkPage(t, "and now", b.get(r.loc), 200, "It is saved.", `href="/restart"`)
	e.restart()
	checkPage(t, "in service", b.get(eventPage), 200, `no. <span class="mono">96</span>`)
}

// TestHunterPlanConflict: an event put in service while the last page was open is not replaced,
// at once nor at a date, before the page is read again.
func TestHunterPlanConflict(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()
	table := func() overlay.HunterEventTable {
		x, err := e.svc.HunterEvents()
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	change, err := e.svc.HunterEventChange(97, table().SHA)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(t.Context(), overlay.Actor{Login: "other"}, overlay.OriginAdmin, "other", []overlay.Change{change}); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"now", "2027-01-18T00:00"} {
		f := planForm("96", from, "0")
		check := hunterPlanPath + "/check?" + f.Encode()
		f.Set("base", "") // the page was opened when there was no file
		r := b.post(check, hunterPlanPath, f)
		checkPage(t, from+": conflict", r, http.StatusConflict, "Nothing was written", `name="base" value="`+table().SHA+`"`)
	}
	if changes, _, err := e.svc.ScheduledChanges(t.Context()); err != nil || len(changes) != 0 || table().File != 97 {
		t.Fatalf("written in spite of the conflict: %d changes, event %d, %v", len(changes), table().File, err)
	}
	f := planForm("96", "now", "0")
	f.Set("base", table().SHA)
	if r := b.post(hunterPlanPath+"/check?"+f.Encode(), hunterPlanPath, f); r.code != http.StatusSeeOther || table().File != 96 {
		t.Errorf("read again: %d, event %d", r.code, table().File)
	}
}

func TestHunterPlanWithoutOverlay(t *testing.T) {
	e := newHunterEventEnv(t, false)
	checkPage(t, "no folder", e.owner().get(hunterPlanPath), http.StatusConflict, "The event cannot be changed here", "BF_BALANCE_ROOT")
}

func TestReadableRewards(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const page = "/challenges/frontier-hunter/rewards"
	r := b.get(page)
	checkPage(t, "places", r, 200, "What each place wins", "The first hunter of the week receives", "2 Hunter Ranks", `class="prizes"`, `class="lots"`)
	absent(t, "places", r, "Place 1 receives")
	checkPage(t, "a place", b.get(page+"?place=1"), 200, "Place 1 receives", `value="1"`)
	checkPage(t, "a place without a lot", b.get(page+"?place=5000"), 200, "Place 5000 wins nothing.")
}

func TestArenaBotModels(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	r := b.get(arenaPath)
	checkPage(t, "models", r, 200, "Start from a model", `href="/challenges/arena?bots=soft#bots"`, "At the next search for an opponent")
	absent(t, "models", r, `#bots" aria-current="true"`)
	checkPage(t, "demanding", b.get(arenaPath+"?bots=hard"), 200, `href="/challenges/arena?bots=hard#bots" aria-current="true"`, `<option value="counter" selected>`, `value="125"`)
	for _, m := range botModels { // each model is a file the server takes
		rep, err := e.svc.Validate(t.Context(), []overlay.Change{e.svc.ArenaBotsChange(m.Bots, false, "")})
		if err != nil || rep.Blocked {
			t.Errorf("model %s: %v, %+v", m.Code, err, rep)
		}
	}
}
