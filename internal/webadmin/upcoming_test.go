package webadmin

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
)

// TestDashboardUpcoming: the "Coming up" block gathers the modules' lines the account may see,
// within 14 days, the ones already the case first, at most ten; the gates of the next week
// without an image when the content is served.
func TestDashboardUpcoming(t *testing.T) {
	week := &catalog.Week{Ends: 1_900_000_000,
		Next: []catalog.GateRef{{ID: 1, Title: "Brave 1903"}, {ID: 2, Title: "Shown gate", Art: "gacha/x.png"}}}
	var asked time.Time
	lines := func(ctx context.Context, now time.Time) []Upcoming {
		asked = now
		if _, ok := ctx.Deadline(); !ok {
			t.Error("module asked without a deadline")
		}
		day := int64(24 * 3600)
		return []Upcoming{
			{At: now.Unix() + 3*day, Icon: "gift", Text: tr.N("Line in three days"), Href: "/x/3"},
			{At: now.Unix() + 20*day, Icon: "gift", Text: tr.N("Line in twenty days")},
			{Warn: true, Text: tr.N("Line to look at now"), Href: "/x/now"},
			{At: now.Unix() + day, Icon: "gift", Text: tr.N("Line tomorrow")},
		}
	}
	mount := func(*Mux) {}
	e := newEnv(t, func(c *Config) {
		c.Content = http.NotFoundHandler()
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Players: 1, Active24h: -1, Week: week} }
		c.Modules = []Module{
			{ID: "x", Group: GroupGame, Label: tr.N("X"), Icon: "gift", Path: "/x", Mount: mount, Upcoming: lines},
			{ID: "y", Group: GroupGame, Label: tr.N("Y"), Icon: "gift", Path: "/y", Perm: adminauth.PermAccounts, Mount: mount,
				Upcoming: func(context.Context, time.Time) []Upcoming {
					return []Upcoming{{At: 1, Text: tr.N("Line for the accounts")}}
				}},
			{ID: "z", Group: GroupGame, Label: tr.N("Z"), Icon: "gift", Path: "/z", // "coming soon": not asked
				Upcoming: func(context.Context, time.Time) []Upcoming {
					return []Upcoming{{Text: tr.N("Line of a module not delivered")}}
				}},
		}
	})
	owner := e.ownerBrowser()
	r := owner.get("/")
	if r.code != 200 || asked.IsZero() {
		t.Fatalf("dashboard: %d, module asked: %v", r.code, !asked.IsZero())
	}
	body := r.body
	order := []string{"Coming up", "Line to look at now", "Line for the accounts", "Line tomorrow", "Line in three days",
		"Next week&#39;s featured gate &#34;Brave 1903&#34; has no image"}
	at := 0
	for _, want := range order {
		i := strings.Index(body[at:], want)
		if i < 0 {
			t.Fatalf("block without %q after position %d", want, at)
		}
		at += i
	}
	for _, not := range []string{"Line in twenty days", "Line of a module not delivered", "Shown gate&#34; has no image", "Nothing stops"} {
		if strings.Contains(body, not) {
			t.Errorf("block with %q", not)
		}
	}
	if !strings.Contains(body, `href="/x/now"`) || !strings.Contains(body, ">now<") {
		t.Error("line already the case: no link or no \"now\"")
	}

	// A viewer: not the line of a module it cannot open.
	r = owner.post("/accounts/new", "/accounts/new", url.Values{"login": {"reader"}, "role": {"viewer"}})
	temp := regexp.MustCompile(`id="temporary-password">([A-Za-z0-9]{20})<`).FindStringSubmatch(r.body)[1]
	v := e.browser()
	v.login("reader", temp)
	v.post("/password", "/password", url.Values{"new": {"viewer passphrase four"}, "confirm": {"viewer passphrase four"}})
	if r := v.get("/"); r.code != 200 || strings.Contains(r.body, "Line for the accounts") || !strings.Contains(r.body, "Line tomorrow") {
		t.Errorf("viewer: %d, lines of the accounts module shown or others hidden", r.code)
	}

	// Past ten lines: the count of the others; no content served: no image check.
	many := func(_ context.Context, now time.Time) (out []Upcoming) {
		for i := range 13 {
			out = append(out, Upcoming{At: now.Unix() + int64(i), Text: tr.N("Many")})
		}
		return out
	}
	e = newEnv(t, func(c *Config) {
		c.Content = nil
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Players: 1, Active24h: -1, Week: week} }
		c.Modules = []Module{{ID: "x", Group: GroupGame, Label: tr.N("X"), Icon: "gift", Path: "/x", Mount: mount, Upcoming: many}}
	})
	r = e.ownerBrowser().get("/")
	if n := strings.Count(r.body, ">Many<"); n != 10 || !strings.Contains(r.body, "And 3 more line(s)") || strings.Contains(r.body, "Brave 1903&#34; has no image") {
		i := strings.Index(r.body, "</table>")
		t.Errorf("bounded block: %d line(s), after the table %q", n, r.body[i:min(len(r.body), i+300)])
	}

	// Nothing to show.
	e = newEnv(t, func(c *Config) {
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Players: 1, Active24h: -1} }
	})
	if r := e.ownerBrowser().get("/"); !strings.Contains(r.body, "Nothing stops, starts or needs a look in the next 14 days.") {
		t.Error("empty block without its sentence")
	}
}
