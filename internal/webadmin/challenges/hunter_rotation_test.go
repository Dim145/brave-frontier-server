package challenges

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// TestHunterRotationForm: the "Events in turn" form of the event page (extension X30): its
// rejections, the dry run, the write of format 2 and the form read back; a viewer cannot write.
func TestHunterRotationForm(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()
	checkPage(t, "page", b.get(eventPage), 200, "Events in turn", `name="rotation"`, `name="weeks"`, `value="rotation"`)
	post := func(br *browser, op, rotation, weeks string) resp {
		return br.post(eventPage, eventPage, url.Values{"mode": {"rotation"}, "op": {op}, "rotation": {rotation}, "weeks": {weeks}})
	}
	checkPage(t, "not ids", post(b, "check", "96, abc", "1"), http.StatusUnprocessableEntity, "whole numbers separated by commas")
	checkPage(t, "weeks", post(b, "check", "96, 97", "9"), http.StatusUnprocessableEntity, "Weeks per event: from 1 to 4.")
	checkPage(t, "a single event", post(b, "check", "96", "1"), http.StatusUnprocessableEntity, "for a single one, use format 1")
	checkPage(t, "event refused", post(b, "check", "96, 93", "1"), http.StatusUnprocessableEntity, "Event 93 has no dungeon.")
	checkPage(t, "dry run", post(b, "check", "97 96", "2"), 200, "rotation of 2 events put in service, 2 week(s) each", `value="97, 96"`)
	if e.read(overlay.PathHunterEvent) != "" {
		t.Fatal("the dry run wrote")
	}
	r := post(b, "save", "97, 96", "2")
	if r.code != 303 || r.loc != eventPage+"?done=rotation" {
		t.Fatalf("write: %d %s", r.code, r.loc)
	}
	file := e.read(overlay.PathHunterEvent)
	for _, want := range []string{`"format": 2`, `"weeks": 2`, `"first_week": `, "97", "96"} {
		if !strings.Contains(file, want) {
			t.Errorf("file without %q:\n%s", want, file)
		}
	}
	checkPage(t, "read back", b.get(eventPage+"?done=rotation"), 200, "the server changes event on Monday by itself", `value="97, 96"`, `<option value="2" selected>`)
	if r := post(e.viewer(), "save", "96, 97", "1"); r.code != http.StatusForbidden {
		t.Errorf("write by a viewer: %d", r.code)
	}
}
