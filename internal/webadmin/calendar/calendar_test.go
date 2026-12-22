package calendar

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() { audit.SetLogger(quiet) }

// TestCalendar checks the calendar (13 weeks, the current week highlighted, the windows per
// week) and "view the game at …" on hand-written data.
func TestCalendar(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	// Friday 2027-01-15 08:00:00 UTC.
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, pw, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	open, closeAt := int64(1_800_000_000+2*86400), int64(1_800_000_000+20*86400)
	rules := []forge.ScheduleRule{
		{ID: "weekend", Weekly: []forge.WeeklySpan{{From: 5 * 1440, To: 7 * 1440}}},
		{ID: "fete", Open: &open, Close: &closeAt},
		{ID: "passee", Close: func() *int64 { v := int64(1_700_000_000); return &v }()},
		// An item of a rotation: a window entry with no page of its own.
		{ID: "travellers#2", Open: &open, Close: &closeAt},
	}
	snap := catalog.Build(catalog.Sources{Live: catalog.Live{
		Schedules: func() []forge.ScheduleRule { return rules },
		News:      func(int64) []catalog.News { return []catalog.News{{ID: 1, Title: "Maintenance"}} },
	}})
	// Seasonal themes (batch T4): a window that touches the current week, a disabled
	// February theme; without a game table, no switch.
	svc, err := themes.New(ctx, themes.Config{DB: d, BalanceRoot: t.TempDir(), MstRoot: t.TempDir(),
		Find: func(string) (string, bool) { return "", false }, Log: quiet, Now: now, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []themes.Input{
		{Name: "Frost", Enabled: true, Rule: themes.RuleWindow, Starts: "2027-01-10 00:00", Ends: "2027-01-20 23:59"},
		{Name: "Thaw", Rule: themes.RuleYearly, Starts: "02-01 00:00", Ends: "02-10 23:59"},
	} {
		if _, err := svc.Create(ctx, themes.Actor{ID: 1}, in); err != nil {
			t.Fatal(err)
		}
	}
	var checks *diag.Service // set below: the page does without
	cfg := Config{Engine: eng, Catalog: func() *catalog.Snapshot { return snap }, Schedules: func() []forge.ScheduleRule { return rules },
		Themes: func() *themes.Service { return svc }, Log: quiet, Now: now}
	serve := func() *httptest.Server {
		cfg.Diag = checks
		srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{Module(cfg)}})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv)
		t.Cleanup(ts.Close)
		return ts
	}
	ts := serve()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, path string, form url.Values) (int, string) {
		t.Helper()
		var req *http.Request
		if method == http.MethodPost {
			req, _ = http.NewRequest(method, ts.URL+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req, _ = http.NewRequest(method, ts.URL+path, nil)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := do(http.MethodPost, "/login", url.Values{"login": {"admin"}, "password": {pw}}); code != http.StatusSeeOther {
		t.Fatalf("login: %d", code)
	}
	_, page := do(http.MethodGet, "/password", nil)
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page)
	if code, _ := do(http.MethodPost, "/password", url.Values{"csrf": {csrf[1]}, "new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); code != http.StatusSeeOther {
		t.Fatalf("forced change: %d", code)
	}

	code, body := do(http.MethodGet, "/calendar", nil)
	if code != 200 {
		t.Fatalf("calendar: %d", code)
	}
	if strings.Contains(body, " style=") || regexp.MustCompile(`<script[^>]*>`).FindString(strings.ReplaceAll(body, `<script type="module" src=`, "")) != "" {
		t.Error("inline style or script")
	}
	for _, want := range []string{"View the game at", "Game weeks", `class="current"`, `class="past"`, "weekend", "fete", "passee", "ended",
		"next opening", "Maintenance", "Friday", "cycle ", "current", "3 closed", "all week", `href="/missions/rules/window?id=fete"`,
		`href="/missions/rules#title-rotations">travellers#2</a>`,
		"Seasonal theme", "original files (no switch)", "per the rules: <a href=\"/themes/1\">Frost</a>",
		`<th scope="col">Themes</th>`, `<a href="/themes/2">Thaw</a> <span class="subtle">(disabled)</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("calendar: %q missing", want)
		}
	}
	if strings.Contains(body, "window?id=travellers") {
		t.Error("calendar: the item of a rotation links to the form of a window")
	}
	if !strings.Contains(body, "<title>Calendar ·") || !strings.Contains(body, `<a href="/">Dashboard</a>`) {
		t.Error("calendar: title or breadcrumb missing")
	}

	// With the diagnostics: the weeks to come first, their holes, the tables folded.
	checks = diag.New(diag.Config{DB: d, Core: admincore.New(admincore.Options{DB: d, Log: quiet, Now: now}), Catalog: cfg.Catalog,
		Rules: func() *forge.RulesSnapshot { return &forge.RulesSnapshot{Schedules: rules} }, Mission: func() catalog.MissionLive { return catalog.MissionLive{} },
		Keys: func() []packets.DungeonKeyMst { return nil }, Themes: cfg.Themes, Log: quiet})
	plain := ts
	ts = serve()
	u, _ := url.Parse(plain.URL)
	to, _ := url.Parse(ts.URL)
	jar.SetCookies(to, jar.Cookies(u))
	code, body = do(http.MethodGet, "/calendar", nil)
	for _, want := range []string{`class="timeline cal-weeks"`, "Frost", `<details class="cal-details">`, `<select`, `name="at"`} {
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("weeks to come: %d, %q missing", code, want)
		}
	}
	if code, body = do(http.MethodGet, "/calendar?details=1", nil); code != 200 || !strings.Contains(body, `<details class="cal-details" open>`) {
		t.Errorf("tables asked for: %d, folded", code)
	}

	// A week far away: chosen in the picker, without the thousands of weeks in between.
	for _, at := range []string{"0001-01-01", "2020-01-06", "9999-12-31"} {
		code, body = do(http.MethodGet, "/calendar?at="+at, nil)
		_, pick, _ := strings.Cut(body, `<select class="select" id="week"`)
		pick, _, _ = strings.Cut(pick, "</select>")
		if n := strings.Count(pick, "<option"); code != 200 || n != pickBefore+1+pickAfter+1 || strings.Count(pick, " selected") != 1 {
			t.Errorf("weeks from %s: %d, %d week(s) in the picker, %d selected", at, code, n, strings.Count(pick, " selected"))
		}
	}

	// Without the files of the game: the lines say what is missing instead of an empty week.
	dir := t.TempDir()
	cfg.Catalog = func() *catalog.Snapshot { return catalog.Build(catalog.Sources{}) } // plain keeps its own
	checks = diag.New(diag.Config{DB: d, Core: admincore.New(admincore.Options{DB: d, Log: quiet, Now: now}), Catalog: cfg.Catalog,
		Overlay: func() *overlay.Service {
			return overlay.New(overlay.Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"), DB: d, Log: quiet, Now: now})
		},
		Rules: func() *forge.RulesSnapshot { return nil }, Mission: func() catalog.MissionLive { return catalog.MissionLive{} },
		Keys: func() []packets.DungeonKeyMst { return nil }, Themes: cfg.Themes, Log: quiet})
	ts = serve()
	to, _ = url.Parse(ts.URL)
	jar.SetCookies(to, jar.Cookies(u))
	code, body = do(http.MethodGet, "/calendar", nil)
	for _, want := range []string{"A file of the game is missing", "event_rotation.json", "Could not be read"} {
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("without game data: %d, %q missing", code, want)
		}
	}
	if strings.Contains(body, "No event<") {
		t.Error("without game data: a week that could not be read is told empty")
	}
	ts = plain
	// c.T uses the module's domain (Module.Domain): in French, the title and the breadcrumb
	// come from its catalog. The language cookie of the admin asks for French on this request.
	base, _ := url.Parse(ts.URL)
	jar.SetCookies(base, []*http.Cookie{{Name: "bfadmin-lang", Value: "fr", Path: "/"}})
	_, frBody := do(http.MethodGet, "/calendar", nil)
	jar.SetCookies(base, []*http.Cookie{{Name: "bfadmin-lang", Value: "", Path: "/", MaxAge: -1}})
	if !strings.Contains(frBody, "<title>Calendrier ·") || !strings.Contains(frBody, `<a href="/">Tableau de bord</a>`) {
		t.Error("calendar: title or breadcrumb outside the module's catalog")
	}
	if n := strings.Count(body, "<tr"); n < 13+3+2 {
		t.Errorf("calendar: %d rows", n)
	}
	// The game on a Sunday, two weeks later: the weekend window and the festival are open.
	code, body = do(http.MethodGet, "/calendar?at=2027-01-31T12:00", nil)
	if code != 200 || !strings.Contains(body, "simulated date") || !strings.Contains(body, "Sunday") || strings.Count(body, ">open<") < 2 ||
		!strings.Contains(body, "viewed") || !strings.Contains(body, "Back to now") || !strings.Contains(body, "no theme planned") {
		t.Errorf("view the game at: %d", code)
	}
	if code, body = do(http.MethodGet, "/calendar?at=2027-02-05T12:00", nil); code != 200 || !strings.Contains(body, "planned: <a href=\"/themes/2\">Thaw</a>") {
		t.Errorf("theme planned on February 5: %d", code)
	}
	if code, body = do(http.MethodGet, "/calendar?at=n-importe-quoi", nil); code != 200 || strings.Contains(body, "simulated date") {
		t.Errorf("unreadable date: %d", code)
	}
}
