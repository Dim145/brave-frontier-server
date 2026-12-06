package summon

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// TestGateLinks: a ticket, a rail tile or the rotation may name a gate that the gate list does
// not hold (the game's own tables do it for past events). The page then shows it without a link,
// instead of a link to a page that answers "not found"; every gate link of these pages opens.
func TestGateLinks(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const missing = "987654"
	if r := b.get("/gates/" + missing); r.code != http.StatusNotFound {
		t.Fatalf("gate %s exists in the test data (%d): choose another id", missing, r.code)
	}
	page := b.get("/gates/tickets?id=1").body
	f := url.Values{"op": {"save"}, "id": {"6"}, "new": {"1"}, "target_id": {missing}, "name": {"Past event"}, "image": {"ok.png"}}
	if m := regexp.MustCompile(`name="base" value="([^"]*)"`).FindStringSubmatch(page); m != nil {
		f.Set("base", m[1])
	}
	if r := b.post("/gates/tickets?id=6", "/gates/tickets", f); r.code != http.StatusSeeOther {
		t.Fatalf("ticket saved: %d\n%s", r.code, r.body)
	}
	r := b.get("/gates/tickets")
	if r.code != http.StatusOK {
		t.Fatalf("tickets page: %d", r.code)
	}
	if strings.Contains(r.body, `/gates/`+missing+`"`) {
		t.Errorf("the page links gate %s, which the gate list does not hold", missing)
	}
	if !strings.Contains(r.body, "#"+missing) || !strings.Contains(r.body, "missing from gacha.json") {
		t.Errorf("the page does not show gate %s as missing from the gate list", missing)
	}
	linkRe := regexp.MustCompile(`href="(/gates/[0-9]+)"`)
	for _, page := range []string{"/gates/tickets", "/gates", "/rotation"} {
		r := b.get(page)
		if r.code != http.StatusOK {
			t.Errorf("%s: %d", page, r.code)
			continue
		}
		for _, l := range linkRe.FindAllStringSubmatch(r.body, -1) {
			if g := b.get(l[1]); g.code != http.StatusOK {
				t.Errorf("%s, linked from %s: %d", l[1], page, g.code)
			}
		}
	}
}
