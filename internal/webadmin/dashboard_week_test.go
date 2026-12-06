package webadmin

import (
	"context"
	"strings"
	"testing"

	"bfserver/internal/catalog"
)

// Batch W2: the dashboard shows the catalog's "This week" (featured gates, event, Vortex,
// selector) and the players active over 24 h.
func TestDashboardWeek(t *testing.T) {
	week := &catalog.Week{
		Featured: []catalog.GateRef{{ID: 16920, Title: "Trial Grounds", Gems: 5, Units: 78, Art: "gacha/top.png"},
			{ID: 11300, Title: "No <image>", Honor: 200, Units: 10}},
		Next:     []catalog.GateRef{{ID: 1, Title: "Brave 1903"}},
		Event:    &catalog.EventRef{Event: catalog.Event{Name: "Realm of the Gods", TokenName: "God Token", Payouts: []catalog.Payout{{Mission: 1}}, Offers: 12}},
		Vortex:   catalog.VortexDay{Dungeons: []catalog.DungeonRef{{Name: "Metal Parade"}}, Always: []catalog.DungeonRef{{Name: "Temple"}}, Zone: "UTC", Next: 1_800_050_000},
		Selector: catalog.Selector{Units: make([]catalog.UnitRef, 10), Next: 1_800_100_000},
	}
	e := newEnv(t, func(c *Config) {
		c.Dashboard = func(context.Context) Dashboard {
			return Dashboard{Players: 312, Active24h: 41, GameSessions: 7, Week: week}
		}
	})
	b := e.ownerBrowser()
	r := b.get("/")
	if r.code != 200 {
		t.Fatalf("dashboard: %d", r.code)
	}
	for _, want := range []string{"Active over 24 h", ">41<", "Featured gates", `src="/content/gacha/top.png"`, "Trial Grounds",
		"5 gems · 78 units", "No &lt;image&gt;", "200 honor", "Next week: Brave 1903.", "Realm of the Gods",
		"token God Token", "1 paying mission(s)", "Bazaar with 12 offer(s)", "Metal Parade", "every day: Temple",
		"time zone UTC:", "10 unit(s)"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("dashboard without %q", want)
		}
	}
	// A missing image is not requested: the tile keeps its CSS decoration.
	if strings.Count(r.body, `class="week-gate-art"`) != 1 {
		t.Error("tile decoration without an image")
	}

	// Without a catalog, no activity figure either.
	e = newEnv(t, func(c *Config) {
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Players: 1, Active24h: -1} }
	})
	r = e.ownerBrowser().get("/")
	if !strings.Contains(r.body, "Catalog unavailable") || strings.Contains(r.body, "Featured gates") {
		t.Error("dashboard without a catalog")
	}
}
