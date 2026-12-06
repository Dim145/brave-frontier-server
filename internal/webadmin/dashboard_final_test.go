package webadmin

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/i18n"
)

// Batch W14: the final dashboard. The state of each overlay file (those that need a look
// first, the bounded list), the token API, the banner of pending files, and the log
// reserved to whoever has the right to read it.
func TestDashboardFinal(t *testing.T) {
	files := []OverlayFile{
		{Path: "news/posts.json", Label: i18n.Msg{ID: "applied"}, Pill: "ok", Detail: i18n.Msg{ID: "Read at each login."}},
		{Path: "server/archive/gacha.json", Label: i18n.Msg{ID: "pending restart"}, Pill: "warn", Detail: i18n.Msg{ID: "Changed since startup."}},
		{Path: "server/frontier_hunter.json", Label: i18n.Msg{ID: "rejected"}, Pill: "err", Detail: i18n.Msg{ID: "Rejected at startup: Event 59 is not in challenge_mst."}},
	}
	for i := 0; i < 14; i++ {
		files = append(files, OverlayFile{Path: fmt.Sprintf("server/missions/%d.json", 9000+i), Label: i18n.Msg{ID: "applied"}, Pill: "ok"})
	}
	dash := Dashboard{Players: 312, Active24h: 41, GameSessions: 7, BalanceRoot: "/data/balance", Database: "SQLite", Storage: "local",
		TokenAPI: true, OpsListen: "127.0.0.1:9100",
		Overlay: &OverlayDashboard{Files: 17, Pending: []string{"server/archive/gacha.json"}, Refused: 1, RestartEnabled: true, List: files}}
	e := newEnv(t, func(c *Config) {
		c.Dashboard = func(context.Context) Dashboard { return dash }
	})
	owner := e.ownerBrowser()
	r := owner.get("/")
	if r.code != 200 {
		t.Fatalf("dashboard: %d", r.code)
	}
	for _, want := range []string{">312<", ">41<", ">7<", "Started", `id="title-overlay"`, "/data/balance", "17 file(s) present",
		"1 pending restart", "1 rejected", `href="/overlay/file/server/frontier_hunter.json"`,
		"Rejected at startup: Event 59 is not in challenge_mst.", `href="/overlay/file/server/archive/gacha.json"`,
		`href="/overlay/file/news/posts.json"`, "And 5 other file(s), without alert", `href="/restart"`,
		"Token API", "active", "127.0.0.1:9100", "actor &#34;token&#34;", `id="title-actions"`, `href="/audit-log"`,
		"1 overlay file(s) pending restart"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("dashboard without %q", want)
		}
	}
	// Rejected, then pending, then the applied files in path order; twelve lines, the rest
	// announced.
	var shown []string
	for _, m := range regexp.MustCompile(`href="/overlay/file/([^"]+)"`).FindAllStringSubmatch(r.body, -1) {
		shown = append(shown, m[1])
	}
	if len(shown) != dashFilesMax || shown[0] != "server/frontier_hunter.json" || shown[1] != "server/archive/gacha.json" ||
		shown[2] != "news/posts.json" || shown[3] != "server/missions/9000.json" {
		t.Errorf("files shown: %v", shown)
	}
	if strings.Contains(r.body, "all applied") {
		t.Error("\"all applied\" despite a pending file")
	}

	// A viewer sees the numbers and the overlay, not the log.
	r = owner.post("/accounts/new", "/accounts/new", url.Values{"login": {"reader"}, "role": {"viewer"}})
	temp := regexp.MustCompile(`id="temporary-password">([A-Za-z0-9]{20})<`).FindStringSubmatch(r.body)
	if temp == nil {
		t.Fatalf("creating the viewer: %d", r.code)
	}
	v := e.browser()
	v.login("reader", temp[1])
	v.post("/password", "/password", url.Values{"new": {"viewer passphrase three"}, "confirm": {"viewer passphrase three"}})
	r = v.get("/")
	if r.code != 200 || !strings.Contains(r.body, ">312<") || !strings.Contains(r.body, `id="title-overlay"`) || !strings.Contains(r.body, "Token API") {
		t.Fatalf("viewer's dashboard: %d", r.code)
	}
	for _, hidden := range []string{`id="title-actions"`, `href="/audit-log"`, "Latest actions", "accounts.create"} {
		if strings.Contains(r.body, hidden) {
			t.Errorf("the viewer's dashboard shows %q", hidden)
		}
	}

	// All applied, fewer files than the bound; API disabled for lack of a token.
	dash.Overlay = &OverlayDashboard{Files: 1, List: files[:1]}
	dash.TokenAPI = false
	r = owner.get("/")
	for _, want := range []string{"all applied", "Read at each login.", "off", "BF_ADMIN_TOKEN is empty"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("dashboard (all applied) without %q", want)
		}
	}
	for _, gone := range []string{"other file(s)", `href="/restart"`, "pending restart"} {
		if strings.Contains(r.body, gone) {
			t.Errorf("dashboard (all applied) with %q", gone)
		}
	}

	// Overlay disabled, operations listener closed.
	dash = Dashboard{Players: 1, Active24h: -1}
	r = owner.get("/")
	for _, want := range []string{"BF_BALANCE_ROOT is empty", "The operations listener is closed"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("dashboard (overlay disabled) without %q", want)
		}
	}
	if strings.Contains(r.body, `class="dash-files"`) {
		t.Error("dashboard (overlay disabled) with a file list")
	}
}

// The bound never cuts a file that needs a look.
func TestDashFiles(t *testing.T) {
	var list []OverlayFile
	for i := 0; i < 20; i++ {
		list = append(list, OverlayFile{Path: fmt.Sprintf("server/missions/%d.json", i), Pill: "warn"})
	}
	list = append(list, OverlayFile{Path: "server/rules.json", Pill: "ok"}, OverlayFile{Path: "server/tuning.json", Pill: "err"})
	shown, more := dashFiles(list)
	if len(shown) != 21 || more != 1 || shown[0].Path != "server/tuning.json" || shown[20].Pill != "warn" {
		t.Fatalf("%d shown, %d more, first %q", len(shown), more, shown[0].Path)
	}
	if shown, more = dashFiles(list[:3]); len(shown) != 3 || more != 0 {
		t.Fatalf("short list: %d shown, %d more", len(shown), more)
	}
	if shown, more = dashFiles(nil); len(shown) != 0 || more != 0 {
		t.Fatalf("empty list: %d shown, %d more", len(shown), more)
	}
}
