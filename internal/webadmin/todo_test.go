package webadmin

import (
	"context"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
)

// todoFindings is a finding of every code of diag/todo.go, with the facts it carries.
func todoFindings() []diag.Finding {
	const at = 1_800_086_400
	act := func(id, path string) *diag.Action { return &diag.Action{ID: id, Label: "English label", Path: path} }
	f := func(code, module string, sev diag.Severity, a *diag.Action, x diag.Facts) diag.Finding {
		return diag.Finding{Code: code, Module: module, Severity: sev, Text: "English text of the service.", Action: a, Facts: x}
	}
	return []diag.Finding{
		f("hunter.none", "challenges", diag.Soon, act("choose_hunter_event", "/challenges/frontier-hunter/plan"), diag.Facts{}),
		f("hunter.no_rewards", "challenges", diag.Soon, act("edit_hunter_rewards", "/challenges/frontier-hunter/rewards"), diag.Facts{ID: "97"}),
		f("hunter.reward_unknown", "challenges", diag.Urgent, act("edit_hunter_rewards", "/challenges/frontier-hunter/rewards"), diag.Facts{ID: "97", Count: 2}),
		f("raids.rooms_abandoned", "challenges", diag.Info, act("close_raid_rooms", "/challenges/raids"), diag.Facts{Count: 1}),
		f("guildraid.mode_off", "guild-raids", diag.Soon, act("open_guild_raids", "/guild-raids"), diag.Facts{Count: 1, ID: "3", At: at}),
		f("guildraid.no_data", "guild-raids", diag.Urgent, act("open_guild_raids", "/guild-raids"), diag.Facts{}),
		f("guildraid.overlap", "guild-raids", diag.Soon, act("open_guild_raids", "/guild-raids"), diag.Facts{ID: "3", Name: "2", At: at, Until: at + 86400}),
		f("overlay.file_refused", "overlay", diag.Urgent, act("open_overlay_file", "/overlay/file/server/x.json"), diag.Facts{ID: "server/x.json"}),
		f("overlay.schedule_late", "overlay", diag.Urgent, act("open_scheduled_changes", "/overlay/scheduled"), diag.Facts{Name: "Yule", At: at}),
		f("overlay.schedule_failed", "overlay", diag.Urgent, act("open_scheduled_changes", "/overlay/scheduled"), diag.Facts{Name: "Yule", At: at, Message: "disk full"}),
		f("gates.no_featured", "gates", diag.Urgent, act("edit_rotation", "/rotation"), diag.Facts{}),
		f("gate.broken", "gates", diag.Urgent, act("edit_gate", "/gates/12"), diag.Facts{ID: "12", Name: "Gate"}),
		f("gate.pool_empty", "gates", diag.Urgent, act("edit_gate", "/gates/12"), diag.Facts{ID: "12", Name: "Gate"}),
		f("gate.pool_broken", "gates", diag.Urgent, act("edit_gate", "/gates/12"), diag.Facts{ID: "12", Name: "Gate", Items: []diag.Ref{{ID: "10011"}}}),
		f("gate.no_tile_image", "gates", diag.Urgent, act("choose_gate_image", "/gates/12"), diag.Facts{ID: "12", Name: "Gate", At: at}),
		f("rules.target_missing", "missions", diag.Urgent, act("fix_rule", "/missions/rules?tab=problem"), diag.Facts{ID: "metal"}),
		f("rules.dropped", "missions", diag.Urgent, act("fix_rule", "/missions/rules?tab=problem"), diag.Facts{ID: "metal"}),
		f("rules.never_opens", "missions", diag.Soon, act("fix_rule", "/missions/rules?tab=problem"), diag.Facts{ID: "metal", Name: "Metal"}),
		f("rules.contradiction", "missions", diag.Soon, act("fix_rule", "/missions/rules?tab=problem"), diag.Facts{ID: "metal", Name: "Metal"}),
		f("gift.send_failed", "gifts", diag.Urgent, act("retry_campaign", "/gifts/campaigns/3"), diag.Facts{ID: "3", Name: "Party", Count: 2, Total: 9, Since: at, Reason: "series_stopped"}),
		f("gift.late", "gifts", diag.Urgent, act("open_campaign", "/gifts/campaigns/3"), diag.Facts{ID: "3", At: at}),
		f("gift.stalled", "gifts", diag.Urgent, act("open_campaign", "/gifts/campaigns/3"), diag.Facts{ID: "3", Name: "Party", Count: 1, Total: 9, Since: at}),
		f("backup.failed", "backups", diag.Urgent, act("open_backups", "/backups"), diag.Facts{At: at, Since: at}),
		f("overlay.restart_requested", "overlay", diag.Soon, act("answer_restart_request", "/restart"), diag.Facts{ID: "2", Name: "marie", Since: at}),
		f("overlay.restart_pending", "overlay", diag.Soon, act("restart_server", "/restart"), diag.Facts{Count: 3}),
		f("events.none_planned", "events", diag.Soon, act("edit_events", "/events"), diag.Facts{At: at, Count: 2, Total: 4}),
		f("shop.offer_invalid", "shop", diag.Urgent, act("edit_offer", "/shop/offers/3/edit"), diag.Facts{ID: "3", Name: "Pack", Count: 1}),
		f("shop.offer_free", "shop", diag.Urgent, act("edit_offer", "/shop/offers/3/edit"), diag.Facts{ID: "3", Name: "Pack"}),
		f("shop.offer_profit", "shop", diag.Urgent, act("edit_offer", "/shop/offers/3/edit"), diag.Facts{ID: "3", Name: "Pack", Reason: "gems", Count: 9, Total: 5}),
		f("shop.offer_hidden", "shop", diag.Soon, act("open_category", "/shop/categories/1"), diag.Facts{ID: "3", Name: "Pack"}),
		f("shop.offer_no_image", "shop", diag.Soon, act("edit_offer", "/shop/offers/3/edit"), diag.Facts{ID: "3", Name: "Pack", Paths: []string{"a.png"}}),
		f("shop.offer_sold_out", "shop", diag.Info, act("open_offer", "/shop/offers/3"), diag.Facts{ID: "3", Name: "Pack", Count: 9, Total: 9}),
		f("workshop.draft_problem", "workshop", diag.Soon, act("fix_draft", "/workshop/3"), diag.Facts{ID: "3", Name: "Sennie", Message: "disk full"}),
		f("workshop.ready", "workshop", diag.Info, act("publish_drafts", "/workshop/publish"), diag.Facts{Count: 2}),
		f("shop.draft_not_on_sale", "shop", diag.Soon, act("open_offer", "/shop/offers/3"), diag.Facts{ID: "3", Name: "Pack", At: at, Until: at}),
		f("gift.draft_not_scheduled", "gifts", diag.Soon, act("schedule_campaign", "/gifts/campaigns/4"), diag.Facts{ID: "4", Name: "Later", At: at, Reason: "date_passed"}),
		f("login.calendar_finished", "login-calendar", diag.Soon, act("extend_login_calendar", "/login-calendar"), diag.Facts{Count: 4, Total: 28}),
		f("backup.late", "backups", diag.Soon, act("open_backups", "/backups"), diag.Facts{}),
		f("backup.agent_silent", "backups", diag.Soon, act("open_backups", "/backups"), diag.Facts{Since: at}),
		f("push.unreachable", "notifications", diag.Soon, act("open_notifications", "/notifications"), diag.Facts{}),
		f("admin.default_account", "accounts", diag.Soon, act("open_accounts", "/accounts"), diag.Facts{Reason: "temporary_password"}),
		f("theme.file_missing", "themes", diag.Soon, act("fix_theme", "/themes/2"), diag.Facts{ID: "2", Name: "Yule", Count: 1, At: at, Paths: []string{"content/a.jpg"}}),
		f("theme.no_picture", "themes", diag.Urgent, act("fix_theme", "/themes/2"), diag.Facts{ID: "2", Name: "Yule", Count: 2}),
		f("files.missing", "operations", diag.Info, act("open_missing_files", "/operations/missing-files"), diag.Facts{Count: 7}),
	}
}

func todoCtx(lang string) *Ctx {
	return &Ctx{Lang: lang, Account: &adminauth.Account{Role: adminauth.RoleOwner}}
}

// Every code of the queue has its texts here, in both languages, each action its button.
func TestTodoCodes(t *testing.T) {
	src, err := os.ReadFile("../diag/todo.go")
	if err != nil {
		t.Fatal(err)
	}
	shop, err := os.ReadFile("../diag/shop.go")
	if err != nil {
		t.Fatal(err)
	}
	create, err := os.ReadFile("../diag/create.go")
	if err != nil {
		t.Fatal(err)
	}
	src = append(append(src, shop...), create...)
	known := map[string]bool{}
	for _, f := range todoFindings() {
		known[f.Code] = true
		en, ok := todoRow(todoCtx("en"), f, 1_800_000_000)
		fr, _ := todoRow(todoCtx("fr"), f, 1_800_000_000)
		if !ok || en.What == "" || en.Why == "" || en.Action == "" || strings.Contains(en.What+en.Why+en.Action, "English") {
			t.Errorf("%s: %+v", f.Code, en)
		}
		if fr.What == en.What || fr.Why == en.Why || fr.Action == en.Action {
			t.Errorf("%s: not translated: %+v", f.Code, fr)
		}
		for _, s := range []string{en.What, en.Why, en.When, en.Action, fr.What, fr.Why, fr.When, fr.Action} {
			if strings.Contains(s, "%!") || strings.Contains(s, "##") || strings.Contains(s, "disk full") {
				t.Errorf("%s: %q", f.Code, s)
			}
		}
	}
	codes := regexp.MustCompile(`"((?:overlay|gates|gate|events|gift|shop|workshop|login|backup|files|push|admin)\.[a-z_]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(codes) == 0 {
		t.Fatal("no code read in diag/todo.go")
	}
	for _, m := range codes {
		if !known[m[1]] {
			t.Errorf("code %s of diag/todo.go is not covered", m[1])
		}
	}
	row, ok := todoRow(todoCtx("fr"), diag.Finding{Code: "new.code", Text: "Something new.", Severity: diag.Soon, Action: &diag.Action{ID: "new", Label: "Do it", Path: "/x"}}, 0)
	if ok || row.What != "Something new." || row.Action != "Do it" || row.Href != "/x" {
		t.Errorf("unknown code: %+v", row)
	}
}

// Dates in a sentence: a period that ends at midnight ends the day before.
func TestHomeDates(t *testing.T) {
	c := todoCtx("en")
	if got := c.lastMoment(1_800_057_600); got != "until Fri 15 Jan at midnight" { // 2027-01-16 00:00 UTC
		t.Error(got)
	}
	if got := c.lastMoment(1_800_000_000); got != "until Fri 15 Jan at 08:00" {
		t.Error(got)
	}
	if got := todoCtx("fr").moment(1_800_000_000); !strings.HasPrefix(got, "ven. 15") || !strings.HasSuffix(got, "à 08:00") {
		t.Error(got)
	}
}

// The numbers of the menu: by entry, neither the merely good to know nor the pending restart.
func TestTodoBadges(t *testing.T) {
	entries := []TaskEntry{{Path: "/gates"}, {Path: "/rotation"}, {Path: "/gifts"}, {Path: "/overlay"}, {Path: "/overlay/scheduled", Under: "/overlay"}}
	for path, want := range map[string]string{"/gates/12": "/gates", "/gifts/campaigns/3": "/gifts", "/overlay/scheduled": "/overlay", "/elsewhere": ""} {
		if got := entryOf(entries, path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	e := newEnv(t, func(c *Config) {
		c.Todo = func(context.Context, diag.TodoOptions) diag.Todo {
			return diag.Todo{Items: []diag.Finding{
				{Code: "admin.default_account", Severity: diag.Soon, Action: &diag.Action{Path: "/accounts"}},
				{Code: "x.info", Severity: diag.Info, Action: &diag.Action{Path: "/accounts"}},
				{Code: "overlay.restart_pending", Severity: diag.Soon, Action: &diag.Action{Path: "/restart"}}}}
		}
	})
	b := e.ownerBrowser()
	b.get("/") // waits for the checks
	m := regexp.MustCompile(`(?s)<a href="/accounts"[^>]*>.*?</a>(<span class="nav-badge"><span aria-hidden="true">(\d+)</span>)?`).
		FindStringSubmatch(b.get("/accounts").body)
	if m == nil || m[2] != "1" {
		t.Errorf("number of the accounts entry: %q", m)
	}
}

// homeSection is a section of the page, by the id of its title.
func homeSection(t *testing.T, body, id string) string {
	t.Helper()
	i := strings.Index(body, `id="`+id+`"`)
	if i < 0 {
		t.Fatalf("no section %s", id)
	}
	j := strings.Index(body[i:], "</section>")
	return body[i : i+j]
}

// The queue on the home page: the first row alone has the filled button, what could not be
// checked is said, an account without the right to the accounts asks for the queue without them
// and gets no button to a page it cannot open.
func TestHomeTodo(t *testing.T) {
	var full, public atomic.Int32
	e := newEnv(t, func(c *Config) {
		c.Todo = func(_ context.Context, o diag.TodoOptions) diag.Todo {
			q := diag.Todo{Unchecked: []diag.Unchecked{{Check: "push", Reason: "timeout"}}}
			for _, f := range todoFindings() {
				switch f.Code {
				case "backup.failed", "files.missing", "overlay.restart_pending":
					q.Items = append(q.Items, f)
				case "admin.default_account":
					if !o.WithoutAccounts {
						q.Items = append(q.Items, f)
					}
				}
			}
			if o.WithoutAccounts {
				public.Add(1)
			} else {
				full.Add(1)
			}
			return q
		}
	})
	owner := e.ownerBrowser()
	r := owner.get("/")
	todo := homeSection(t, r.body, "title-todo")
	for _, want := range []string{"The last backup failed", "Back up now", "keeps its temporary password", "7 game files are missing", "Could not be checked: notifications."} {
		if !strings.Contains(todo, want) {
			t.Errorf("to do without %q", want)
		}
	}
	if n := strings.Count(r.body, "btn-gold"); n != 1 || strings.Index(todo, "btn-gold") > strings.Index(todo, "Back up now") {
		t.Errorf("%d filled button(s)", n)
	}
	if !strings.Contains(r.body, "3 things wait for you, 1 of them urgent.") || !strings.Contains(r.body, "Start here: The last backup failed") {
		t.Error("lead or advice")
	}
	if public.Load() != 0 {
		t.Error("the owner read the queue without the accounts")
	}

	before := full.Load()
	r = owner.post("/accounts/new", "/accounts/new", url.Values{"login": {"reader"}, "role": {"viewer"}})
	temp := regexp.MustCompile(`id="temporary-password">([A-Za-z0-9]{20})<`).FindStringSubmatch(r.body)[1]
	owner.get("/")
	if full.Load() == before {
		t.Error("the queue is not read again after a write")
	}
	v := e.browser()
	v.login("reader", temp)
	v.post("/password", "/password", url.Values{"new": {"viewer passphrase five"}, "confirm": {"viewer passphrase five"}})
	r = v.get("/")
	todo = homeSection(t, r.body, "title-todo")
	if strings.Contains(todo, "temporary password") || !strings.Contains(todo, "The last backup failed") || public.Load() == 0 {
		t.Error("queue of a viewer")
	}
	if !strings.Contains(todo, "An owner must restart the server") || strings.Contains(todo, `href="/restart"`) {
		t.Error("a viewer is sent to the restart")
	}
	if strings.Contains(r.body, `href="/gifts/new"`) || !strings.Contains(homeSection(t, r.body, "title-tasks"), "Help a player") {
		t.Error("task cards of a viewer")
	}
}

// Nothing to do, nothing in the game: every block holds.
func TestHomeEmpty(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Todo = func(context.Context, diag.TodoOptions) diag.Todo { return diag.Todo{} }
		c.Dashboard = func(context.Context) Dashboard { return Dashboard{Week: &catalog.Week{Ends: 1_800_057_600}} }
	})
	r := e.ownerBrowser().get("/")
	if r.code != 200 {
		t.Fatalf("home: %d", r.code)
	}
	for _, want := range []string{"All is well: nothing waits for you", "Checked just now: files waiting for a restart", "admin accounts.", "Nothing waits for you.",
		"No featured gate this week.", "No event this week", "No dungeon of the day", "Nobody in the game"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("empty home without %q", want)
		}
	}
	if strings.Contains(r.body, "btn-gold") {
		t.Error("a filled button with nothing to do")
	}
}

// A hole of the four weeks is flagged when the diagnostics report it, and only then.
func TestHomeTimelineGaps(t *testing.T) {
	c := todoCtx("en")
	weeks := []HomeWeek{{Starts: 1_800_000_000, Ends: 1_800_604_800, Gates: []catalog.GateRef{{ID: 12, Title: "Gate", Art: "x.png"}}}}
	gaps := func(q diag.Todo) (n int) {
		for _, row := range homeTimeline(c, Home{Weeks: weeks, ThemesOff: true}, q).Rows {
			for _, cell := range row.Cells {
				for _, it := range cell {
					if it.Gap {
						n++
					}
				}
			}
		}
		return n
	}
	if n := gaps(diag.Todo{}); n != 0 {
		t.Errorf("%d hole(s) without a finding", n)
	}
	if n := gaps(diag.Todo{Items: todoFindings()}); n != 2 {
		t.Errorf("%d hole(s), want the gate and the event", n)
	}
	if homeTimeline(c, Home{}, diag.Todo{}) != nil {
		t.Error("timeline without a week")
	}
}
