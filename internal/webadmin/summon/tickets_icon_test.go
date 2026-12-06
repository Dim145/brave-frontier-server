package summon

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// TestTicketIcon (batch AT3) checks that the new or changed icon of a ticket must exist under
// content/summon_ticket_v2/ (like the gates' visuals); an unchanged value stays accepted, even
// when missing from the content.
func TestTicketIcon(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	baseRe := regexp.MustCompile(`name="base" value="([^"]*)"`)
	post := func(id, image string, isNew bool) resp {
		f := url.Values{"op": {"save"}, "id": {id}, "target_id": {"3000"}, "name": {"T"}, "image": {image}}
		if m := baseRe.FindStringSubmatch(b.get("/gates/tickets?id=1").body); m != nil {
			f.Set("base", m[1])
		}
		if isNew {
			f.Set("new", "1")
		}
		return b.post("/gates/tickets?id="+id, "/gates/tickets", f)
	}
	for _, c := range []struct {
		id, image string
		isNew     bool
	}{{"1", "nope.png", false}, {"5", "nope.png", true}, {"5", "../gacha/t1.png", true}} {
		r := post(c.id, c.image, c.isNew)
		if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "is not an image of content/summon_ticket_v2/") {
			t.Errorf("%+v: %d", c, r.code)
		}
	}
	if got := e.read(overlay.PathSummonTickets); got != "" {
		t.Fatalf("a rejection wrote:\n%s", got)
	}
	// Unchanged (spring.png, missing from the content): accepted; an icon from the content too.
	if r := post("1", "spring.png", false); r.code != http.StatusSeeOther {
		t.Fatalf("icon unchanged: %d\n%s", r.code, r.body)
	}
	if r := post("5", "ok.png", true); r.code != http.StatusSeeOther {
		t.Fatalf("icon of the content: %d\n%s", r.code, r.body)
	}
	if got := e.read(overlay.PathSummonTickets); !strings.Contains(got, `"b38adb8i": "ok.png"`) {
		t.Errorf("tickets:\n%s", got)
	}
}
