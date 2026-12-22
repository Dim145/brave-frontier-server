package webadmin

import (
	"context"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
)

// Batch W2: the home page shows the week of the catalog (featured gates, event, Vortex) in "Now in
// the game", the rest of it (next week, selector) in the server details.
func TestDashboardWeek(t *testing.T) {
	week := &catalog.Week{Ends: 1_800_144_000,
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
	for _, want := range []string{"Active over 24 h", ">41<", "Now in the game", `src="/content/gacha/top.png"`, "Trial Grounds",
		"No &lt;image&gt;", "Featured next week", "<dd>Brave 1903</dd>", "Realm of the Gods",
		"token God Token", "Next switch: ", "1 paying mission(s)", "Bazaar with 12 offer(s)", "Metal Parade", "every day: Temple",
		"time zone UTC:", "10 unit(s)"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("dashboard without %q", want)
		}
	}
	// A missing image is not requested: the tile keeps an icon.
	if strings.Count(r.body, `<span class="scene-tile"><img`) != 1 || strings.Count(r.body, `<span class="scene-tile"><svg`) != 1 {
		t.Error("tile decoration without an image")
	}

	// A tile the checks report as missing: the best picture there is, and the hole said in words, now
	// and in the four weeks; without any picture, the icon.
	e = newEnv(t, func(c *Config) {
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Players: 1, Week: week} }
		c.Home = func(context.Context, time.Time) Home {
			return Home{Weeks: []HomeWeek{{Gates: week.Featured}}, GatePicture: func(id int32) string {
				return map[int32]string{16920: "/content/gacha/banner.png"}[id]
			}}
		}
		c.Todo = func(context.Context, diag.TodoOptions) diag.Todo {
			return diag.Todo{Items: []diag.Finding{{Code: "gate.no_tile_image", Severity: diag.Soon, Facts: diag.Facts{ID: "16920"}}}}
		}
	})
	r = e.ownerBrowser().get("/")
	if strings.Contains(r.body, "/content/gacha/top.png") || strings.Count(r.body, `src="/content/gacha/banner.png"`) != 2 ||
		strings.Count(r.body, "tile image missing") != 2 || strings.Count(r.body, `<span class="scene-tile"><svg`) != 1 {
		t.Error("gate without a tile: not its best picture")
	}

	// Without a catalog, no activity figure either.
	e = newEnv(t, func(c *Config) {
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Players: 1, Active24h: -1} }
	})
	r = e.ownerBrowser().get("/")
	if !strings.Contains(r.body, "Catalog unavailable") || !strings.Contains(r.body, "The game data is not loaded") || strings.Contains(r.body, "Next switch") {
		t.Error("dashboard without a catalog")
	}
}
