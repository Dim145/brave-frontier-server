package overlayui

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/gme"
)

var scheduleRe = regexp.MustCompile(`/overlay/schedule/([0-9a-f]{32})`)

// TestScheduleFlow (extension X31): the preview of a change that can be written links to the
// page that schedules it; the change waits in the list and in "Coming up", is written at its
// date, then put back; a viewer sees the list without acting; a change waiting can be cancelled
// once; a dry run no longer kept is gone.
func TestScheduleFlow(t *testing.T) {
	e := newEnv(t, false, map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`})
	b := e.owner()
	local := func(d time.Duration) string { return e.clock.now().Add(d).In(gme.LocalZone()).Format(localLayout) }
	check := func(b *browser, pct string) string {
		t.Helper()
		page := b.get("/overlay/edit/server/tuning.json")
		base := baseRe.FindStringSubmatch(page.body)
		r := b.post("/overlay/edit/server/tuning.json", "/overlay/edit", url.Values{"op": {"check"}, "path": {"server/tuning.json"},
			"base": {base[1]}, "content": {`{"fusion_sp_chance_pct": ` + pct + `}`}})
		m := scheduleRe.FindStringSubmatch(r.body)
		if r.code != http.StatusOK || m == nil || !strings.Contains(r.body, "Schedule this change for later") {
			t.Fatalf("check %s: %d, no schedule link", pct, r.code)
		}
		return m[1]
	}
	// A rejected change offers no scheduling.
	page := b.get("/overlay/edit/server/tuning.json")
	base := baseRe.FindStringSubmatch(page.body)
	if r := b.post("/overlay/edit/server/tuning.json", "/overlay/edit", url.Values{"op": {"check"}, "path": {"server/tuning.json"},
		"base": {base[1]}, "content": {`{"fusion_sp_chance_pct": 450}`}}); scheduleRe.MatchString(r.body) {
		t.Error("schedule link on a rejected change")
	}

	token := check(b, "45")
	from := "/overlay/schedule/" + token
	if r := b.get(from); r.code != http.StatusOK || !strings.Contains(r.body, "Write it on") || !strings.Contains(r.body, "server/tuning.json") ||
		strings.Contains(r.body, `name="restart"`) {
		t.Fatalf("schedule page: %d", r.code)
	}
	viewer := e.as(b, "watcher", adminauth.RoleViewer)
	if r := viewer.get(from); r.code != http.StatusForbidden {
		t.Errorf("viewer on the schedule page: %d", r.code)
	}
	if r := b.post(from, from, url.Values{"at": {local(30 * time.Second)}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "at least one minute") {
		t.Errorf("date too close: %d", r.code)
	}
	if r := b.post(from, from, url.Values{"at": {"tomorrow"}}); r.code != http.StatusUnprocessableEntity {
		t.Errorf("unreadable date: %d", r.code)
	}
	r := b.post(from, from, url.Values{"at": {local(2 * time.Minute)}, "until": {local(4 * time.Minute)}, "label": {"Christmas"}})
	if r.code != http.StatusSeeOther || r.loc != "/overlay/scheduled?done=scheduled" {
		t.Fatalf("schedule: %d %s", r.code, r.loc)
	}
	if r := b.get(r.loc); !strings.Contains(r.body, "Change scheduled") || !strings.Contains(r.body, "Christmas") ||
		!strings.Contains(r.body, "return to the content before #1") || !strings.Contains(r.body, "/overlay/scheduled/1/cancel") {
		t.Fatalf("list: %d", r.code)
	}
	if r := viewer.get("/overlay/scheduled"); r.code != http.StatusOK || !strings.Contains(r.body, "Christmas") ||
		strings.Contains(r.body, "/cancel") {
		t.Errorf("viewer list: %d", r.code)
	}
	if r := b.get("/"); !strings.Contains(r.body, "Scheduled change &#34;Christmas&#34;") {
		t.Errorf("no Coming up line on the dashboard")
	}
	if b.get(from).code != http.StatusGone {
		t.Error("a scheduled dry run is still offered")
	}

	// At the date: written on behalf of the owner, then put back (minutes apart: the admin
	// session must not expire).
	e.clock.add(2 * time.Minute)
	if n, err := e.svc.RunDueScheduled(ctx); err != nil || n != 1 || e.read("server/tuning.json") != `{"fusion_sp_chance_pct": 45}` {
		t.Fatalf("run: %d %v %s", n, err, e.read("server/tuning.json"))
	}
	e.clock.add(2 * time.Minute)
	if n, err := e.svc.RunDueScheduled(ctx); err != nil || n != 1 || e.read("server/tuning.json") != `{"fusion_sp_chance_pct": 30}` {
		t.Fatalf("return: %d %v %s", n, err, e.read("server/tuning.json"))
	}
	if r := b.get("/overlay/scheduled"); !strings.Contains(r.body, "No change waiting") || strings.Count(r.body, ">written<") != 2 {
		t.Errorf("list after the run: %d", r.code)
	}
	if r := b.get("/overlay/versions"); !strings.Contains(r.body, "scheduled change") {
		t.Error("origin of the version")
	}

	// An editor schedules and cancels; a second cancel is refused.
	editor := e.as(b, "writer", adminauth.RoleEditor)
	token = check(editor, "60")
	from = "/overlay/schedule/" + token
	if r := editor.post(from, from, url.Values{"at": {local(time.Hour)}}); r.code != http.StatusSeeOther {
		t.Fatalf("editor schedule: %d", r.code)
	}
	pending, _, _ := e.svc.ScheduledChanges(ctx)
	if len(pending) != 1 || pending[0].CreatedLogin != "writer" {
		t.Fatalf("pending: %+v", pending)
	}
	cancel := "/overlay/scheduled/" + itoa(pending[0].ID) + "/cancel"
	if r := viewer.post("/overlay/scheduled", cancel, url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("viewer cancel: %d", r.code)
	}
	if r := editor.post("/overlay/scheduled", cancel, url.Values{}); r.code != http.StatusSeeOther || r.loc != "/overlay/scheduled?done=cancelled" {
		t.Fatalf("cancel: %d %s", r.code, r.loc)
	}
	if r := editor.post("/overlay/scheduled", cancel, url.Values{}); r.code != http.StatusConflict || !strings.Contains(r.body, "no longer waiting") {
		t.Errorf("second cancel: %d", r.code)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.schedule.cancel';"); n != 1 {
		t.Errorf("%d cancel(s) audited", n)
	}
	if r := b.get("/overlay/schedule/0123456789abcdef0123456789abcdef"); r.code != http.StatusGone || !strings.Contains(r.body, "no longer kept") {
		t.Errorf("unknown dry run: %d", r.code)
	}
}
