package missions

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	forge.SetLogger(quiet)
}

func testDB(t *testing.T) *db.DB {
	t.Helper()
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
	return d
}

// testNow is Friday 2027-01-15 08:00:00 UTC.
var testNow = time.Unix(1_800_000_000, 0)

type env struct {
	keys []packets.DungeonKeyMst
	t    *testing.T
	srv  *httptest.Server
	auth *adminauth.Service
	svc  *overlay.Service
	db   *db.DB
	root string
	pw   string
	cat  *catalog.Snapshot
}

// newEnv returns the admin with the module, on the oracle data (missions, dungeons and areas
// known to the forge). Skips the test without data.
func newEnv(t *testing.T) *env { t.Helper(); return newEnvWith(t, nil) }

// newEnvWith is newEnv with the game state of the test changed by set before the module reads it.
func newEnvWith(t *testing.T, set func(*catalog.MissionLive)) *env {
	t.Helper()
	return newEnvOn(t, cachetest.Load(t).Cache, set)
}

// newEnvOn is newEnvWith on another game cache (cache.New(): no table was read, a new install).
func newEnvOn(t *testing.T, tables *cache.ServerCache, set func(*catalog.MissionLive)) *env {
	t.Helper()
	prev := cache.Instance()
	cache.SetInstance(tables)
	t.Cleanup(func() { cache.SetInstance(prev) })
	d := testDB(t)
	now := func() time.Time { return testNow }
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e := &env{t: t, auth: auth, db: d, root: filepath.Join(dir, "balance"), pw: gen}
	e.cat = catalog.Build(catalog.Sources{Areas: tables.AreaMst(), Dungeons: tables.DungeonMst(), Missions: tables.MissionMst(),
		Units: tables.UnitMst()})
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now})
	// The rules "in service": those of the written file, read as the game would read them.
	live := catalog.MissionLive{
		Rules: func() *forge.RulesSnapshot {
			b, err := os.ReadFile(filepath.Join(e.root, "server", "rules.json"))
			if err != nil {
				return forge.ValidateRules([]byte(`{"format":1}`)).Snapshot
			}
			return forge.ValidateRules(b).Snapshot
		},
		Archived: func(id int32) bool { return id%7 != 0 },
		Handmade: func(id int32) bool { return false },
		Vortex:   catalog.ServerVortexSources,
	}
	if set != nil {
		set(&live)
	}
	diagnostics := diag.New(diag.Config{DB: d, Core: admincore.New(admincore.Options{DB: d, Now: now, Log: quiet}), Rules: live.Rules,
		Overlay: func() *overlay.Service { return e.svc }, Catalog: func() *catalog.Snapshot { return e.cat }, Mission: func() catalog.MissionLive { return live },
		Keys: func() []packets.DungeonKeyMst { return e.keys }, Log: quiet})
	mod := Module(Config{Engine: eng, Service: e.svc, Catalog: func() *catalog.Snapshot { return e.cat }, Live: &live, Diag: diagnostics, Log: quiet, Now: now})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(srv)
	t.Cleanup(e.srv.Close)
	return e
}

type browser struct {
	e *env
	c *http.Client
}

type resp struct {
	code int
	loc  string
	body string
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) send(req *http.Request) resp {
	b.e.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data)}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

var baseRe = regexp.MustCompile(`name="base" value="([0-9a-f]*)"`)

func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	page := b.get(from).body
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	// The file's fingerprint, carried by the form of the originating page.
	if base := baseRe.FindStringSubmatch(page); base != nil && !form.Has("base") {
		form.Set("base", base[1])
	}
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

func (e *env) login(login, pw, next string) *browser {
	e.t.Helper()
	b := e.browser()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {login}, "password": {pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := b.send(req); r.code != http.StatusSeeOther {
		e.t.Fatalf("sign-in of %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {next}, "confirm": {next}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change of %s: %d", login, r.code)
	}
	return b
}

func (e *env) owner() *browser { return e.login("admin", e.pw, "owner passphrase one") }

func (e *env) viewer() *browser {
	e.t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		e.t.Fatal(err)
	}
	_, pw, err := e.auth.CreateAccount(ctx, acc, adminauth.NewAccount{Login: "viewer", Role: adminauth.RoleViewer}, "127.0.0.1")
	if err != nil {
		e.t.Fatal(err)
	}
	return e.login("viewer", pw, "viewer passphrase two")
}

func (e *env) rulesFile() string {
	b, _ := os.ReadFile(filepath.Join(e.root, "server", "rules.json"))
	return string(b)
}

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

var tagRe = regexp.MustCompile(`(?s)<svg.*?</svg>|<[^>]+>|\s+`)

// main returns the text of the page content (without the menu), for a readable failure
// message.
func main(body string) string {
	if i := strings.Index(body, "<main"); i >= 0 {
		body = body[i:]
	}
	if i := strings.Index(body, "</main>"); i >= 0 {
		body = body[:i]
	}
	body = tagRe.ReplaceAllString(body, " ")
	if len(body) > 1500 {
		body = body[:1500]
	}
	return body
}

// checkPage checks the expected status, no inline style or script, the wanted texts.
func checkPage(t *testing.T, path string, r resp, code int, want ...string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("%s: %d instead of %d\n%s", path, r.code, code, main(r.body))
	}
	if strings.Contains(r.body, " style=") {
		t.Errorf("%s: inline style", path)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, "src=") {
			t.Errorf("%s: inline script %s", path, s)
		}
	}
	for _, w := range want {
		if !strings.Contains(r.body, w) && !strings.Contains(r.body, html.EscapeString(w)) {
			t.Errorf("%s: %q missing", path, w)
		}
	}
}

// TestRulesEditor checks the rules.json editor end to end: a rule the forge would reject is
// never written and its message is shown; a valid rule is written, reloaded by the forge
// without dropping anything, edited, renamed, removed.
func TestRulesEditor(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	ms := e.cat.Missions()
	m1, m2 := ms[10], ms[40]
	id1, id2 := strconv.Itoa(int(m1.ID)), strconv.Itoa(int(m2.ID))
	dungeon := strconv.Itoa(int(m2.Dungeon))

	checkPage(t, "/missions/rules", b.get("/missions/rules"), 200, "No rule yet", "Everything the game offers stays open all the time.", "server/rules.json")
	checkPage(t, "form", b.get("/missions/rules/window?mission="+id1), 200, `value="`+id1+`"`, "Validate as a dry run", "Weekly time slots", m1.Name)
	if r := b.get("/missions/rules/unknown"); r.code != http.StatusNotFound {
		t.Errorf("unknown kind: %d", r.code)
	}

	form := "/missions/rules/window"
	// Forge rejections: unknown mission, reversed dates, empty slot, invalid id.
	for _, c := range []struct {
		name string
		v    url.Values
		want string
	}{
		{"unknown mission", url.Values{"id": {"w"}, "missions": {"999999999"}}, "Quest 999999999 is not in the game."},
		{"reversed dates", url.Values{"id": {"w"}, "missions": {id1}, "open": {"2027-02-01T08:00"}, "close": {"2027-01-01T08:00"}}, "must be later than open"},
		{"empty time slot", url.Values{"id": {"w"}, "missions": {id1}, "day_from": {"sat"}, "time_from": {"08:00"}, "day_to": {"sat"}, "time_to": {"08:00"}}, "is empty."},
		{"invalid id", url.Values{"id": {"a b"}, "missions": {id1}}, "A rule id must be 1-64 letters"},
		{"no target", url.Values{"id": {"w"}}, "The rule names no quest, dungeon, area or banner."},
		{"unreadable date", url.Values{"id": {"w"}, "missions": {id1}, "open": {"tomorrow"}}, "is not a UTC time like"},
	} {
		c.v.Set("op", "save")
		r := b.post(form, form, c.v)
		checkPage(t, c.name, r, http.StatusUnprocessableEntity, c.want, "Nothing was written", "The server would reject this rule")
		if e.rulesFile() != "" {
			t.Fatalf("%s: rules.json written\n%s", c.name, e.rulesFile())
		}
	}
	if r := b.post(form, form, url.Values{"id": {"w"}, "missions": {"abc"}, "op": {"save"}}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "numeric ids") {
		t.Errorf("non-numeric input: %d", r.code)
	}

	// Dry-run validation of a valid window: preview, state now, nothing written.
	valid := url.Values{"id": {"w6-test"}, "missions": {id1}, "dungeon_chosen": {dungeon}, "open": {"2027-01-01T08:00"},
		"day_from": {"sat", "mon"}, "time_from": {"00:00", ""}, "day_to": {"sun", "mon"}, "time_to": {"23:59", ""}, "message": {"Closed for now."}}
	r := b.post(form, form, valid)
	checkPage(t, "dry-run validation", r, 200, "Preview", `Window "w6-test" added`, "closed", "next opening", "Next openings",
		m1.Name, e.cat.DungeonName(m2.Dungeon), "The server would take this change")
	if e.rulesFile() != "" {
		t.Fatal("the dry-run validation wrote")
	}
	// Simulation on a Saturday: open.
	valid.Set("at", "2027-01-16T10:00")
	checkPage(t, "simulation", b.post(form, form, valid), 200, "(simulation)", "open")
	valid.Del("at")

	// Write.
	valid.Set("op", "save")
	if r = b.post(form, form, valid); r.code != http.StatusSeeOther || r.loc != "/missions/rules?done=saved&version=1" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	parsed := forge.ValidateRules([]byte(e.rulesFile()))
	if parsed.Snapshot == nil || len(parsed.RuleErrors) != 0 || len(parsed.Snapshot.Schedules) != 1 {
		t.Fatalf("the forge does not take the written file: %+v\n%s", parsed, e.rulesFile())
	}
	rule := parsed.Snapshot.Schedules[0]
	if rule.ID != "w6-test" || len(rule.Targets.Missions) != 1 || len(rule.Targets.Dungeons) != 1 || len(rule.Weekly) != 1 ||
		rule.Open == nil || *rule.Open != time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC).Unix() || rule.Message != "Closed for now." {
		t.Fatalf("written rule: %+v", rule)
	}
	checkPage(t, "list", b.get("/missions/rules?done=saved"), 200, "w6-test", "Written to the overlay", "every week, Saturday 00:00 → Sunday 23:59", "Its hours open next on Sat 16 Jan at 00:00.", "Closed for now.", "Live")
	checkPage(t, "simulated list", b.get("/missions/rules?at=2027-01-16T10:00"), 200, "(simulation)", "Its hours are open now, until Sun 17 Jan at 23:59.")

	// Edit with a rename; then a conflict on a stale base.
	edit := "/missions/rules/window?id=w6-test"
	page := b.get(edit)
	checkPage(t, "edit", page, 200, `value="w6-test"`, `value="2027-01-01T08:00"`, `value="23:59"`, "Closed for now.")
	base := regexp.MustCompile(`name="base" value="([0-9a-f]+)"`).FindStringSubmatch(page.body)
	if base == nil {
		t.Fatal("no digest in the form")
	}
	renamed := url.Values{"origin": {"w6-test"}, "base": {base[1]}, "id": {"w6-test-2"}, "missions": {id1}, "close": {"2027-03-01T00:00:30"}, "op": {"save"}}
	if r = b.post(edit, form, renamed); r.code != http.StatusSeeOther {
		t.Fatalf("rename: %d\n%s", r.code, main(r.body))
	}
	if f := e.rulesFile(); strings.Contains(f, `"w6-test"`) || !strings.Contains(f, `"w6-test-2"`) || !strings.Contains(f, `"2027-03-01 00:00:30"`) || strings.Contains(f, "weekly") {
		t.Fatalf("after the rename:\n%s", f)
	}
	renamed.Set("id", "w6-test-3")
	if r = b.post(edit, form, renamed); r.code != http.StatusConflict || !strings.Contains(r.body, "Conflict") || strings.Contains(e.rulesFile(), "w6-test-3") {
		t.Fatalf("conflict: %d", r.code)
	}

	// Condition: forge rejection, then write.
	cond := "/missions/rules/condition"
	bad := url.Values{"id": {"c1"}, "missions": {id1}, "required": {id1}, "mode": {"all"}, "op": {"save"}}
	checkPage(t, "circular condition", b.post(cond, cond, bad), http.StatusUnprocessableEntity, "which it also needs")
	checkPage(t, "condition without a mission", b.post(cond, cond, url.Values{"id": {"c1"}, "missions": {id1}, "op": {"save"}}), http.StatusUnprocessableEntity, "needs must list 1 to 20 quests.")
	if r = b.post(cond, cond, url.Values{"id": {"c1"}, "missions": {id2}, "require_chosen": {id1}, "mode": {"any"}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("condition: %d\n%s", r.code, main(r.body))
	}
	// Squad rule: rejection, id already taken, then write.
	sq := "/missions/rules/squad"
	checkPage(t, "inconsistent helper", b.post(sq, sq, url.Values{"id": {"s1"}, "missions": {id1}, "help": {"none"}, "element_help": {"1"}, "op": {"save"}}),
		http.StatusUnprocessableEntity, "helper none takes no helper_elements")
	checkPage(t, "cost out of bounds", b.post(sq, sq, url.Values{"id": {"s1"}, "missions": {id1}, "help": {"any"}, "cost_max": {"5000"}, "op": {"save"}}),
		http.StatusUnprocessableEntity, "max_cost must be 1 to 999.")
	checkPage(t, "id already taken", b.post(sq, sq, url.Values{"id": {"c1"}, "missions": {id1}, "help": {"any"}, "op": {"save"}}),
		http.StatusUnprocessableEntity, "Another rule already uses the id")
	if r = b.post(sq, sq, url.Values{"id": {"s1"}, "dungeons": {dungeon}, "elements": {"1", "3"}, "one_element": {"1"}, "cost_max": {"30"},
		"units_max": {"4"}, "help": {"friends_only"}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("squad: %d\n%s", r.code, main(r.body))
	}
	parsed = forge.ValidateRules([]byte(e.rulesFile()))
	if parsed.Snapshot == nil || len(parsed.RuleErrors) != 0 || len(parsed.Snapshot.Schedules) != 1 || len(parsed.Snapshot.Unlocks) != 1 || len(parsed.Snapshot.Squads) != 1 {
		t.Fatalf("final file: %+v\n%s", parsed, e.rulesFile())
	}
	if s := parsed.Snapshot.Squads[0]; s.MaxCost != 30 || s.MaxUnits != 4 || !s.OneElement || s.Helper != forge.HelperFriendsOnly || len(s.Elements) != 2 {
		t.Fatalf("written squad: %+v", s)
	}
	if u := parsed.Snapshot.Unlocks[0]; u.NeedsAll || len(u.Needs) != 1 {
		t.Fatalf("written condition: %+v", u)
	}
	checkPage(t, "full list", b.get("/missions/rules"), 200, "w6-test-2", "c1", "s1", "must have finished one of these missions", "cost ≤ 30", "elements: Fire, Earth", m1.Name)
	checkPage(t, "squad edit", b.get("/missions/rules/squad?id=s1"), 200, `value="30"`, `value="friends_only" selected`, `value="3" checked`)

	// The viewer sees without being able to write.
	v := e.viewer()
	list := v.get("/missions/rules")
	checkPage(t, "viewer", list, 200, "w6-test-2")
	if strings.Contains(list.body, "/missions/rules/remove") {
		t.Error("viewer: removal button")
	}
	if r = v.post("/missions/rules", form, url.Values{"id": {"x"}, "missions": {id1}, "op": {"save"}}); r.code != http.StatusForbidden {
		t.Errorf("write by the viewer: %d", r.code)
	}

	// Dungeon and area pickers.
	d2, _ := e.cat.Dungeon(m2.Dungeon)
	var items []pickItem
	if r = b.get("/missions/search/dungeons?q=" + url.QueryEscape(d2.Name)); r.code != 200 || json.Unmarshal([]byte(r.body), &items) != nil || len(items) == 0 {
		t.Fatalf("dungeon search: %d %s", r.code, r.body)
	}
	if r = b.get("/missions/search/zones?q=" + url.QueryEscape(m1.AreaName)); r.code != 200 || !strings.Contains(r.body, `"id"`) {
		t.Fatalf("area search: %d %s", r.code, r.body)
	}

	// Removals: once the last rule is removed, the file disappears (empty overlay).
	for _, x := range [][2]string{{"window", "w6-test-2"}, {"condition", "c1"}, {"squad", "s1"}} {
		page := b.get("/missions/rules/remove?kind=" + x[0] + "&id=" + x[1])
		base := regexp.MustCompile(`name="base" value="([0-9a-f]+)"`).FindStringSubmatch(page.body)
		if base == nil {
			t.Fatalf("removal page of %s: %d", x[1], page.code)
		}
		if r = b.post("/missions/rules", "/missions/rules/remove", url.Values{"kind": {x[0]}, "id": {x[1]}, "base": {base[1]}}); r.code != http.StatusSeeOther {
			t.Fatalf("removal of %s: %d\n%s", x[1], r.code, main(r.body))
		}
	}
	if _, err := os.Stat(filepath.Join(e.root, "server", "rules.json")); !os.IsNotExist(err) {
		t.Fatalf("rules.json stays after the last removal: %v\n%s", err, e.rulesFile())
	}
	vs, err := e.svc.Versions(ctx, overlay.PathRules, 50)
	if err != nil || len(vs) != 7 {
		t.Fatalf("versions: %d %v", len(vs), err)
	}
}

// TestTreeAndVortex checks the tree (lands, areas, dungeons, missions), a mission's page and
// the Vortex matrix; a closed window shows on the mission, and the simulated date reopens it.
func TestTreeAndVortex(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	var m1 catalog.Mission
	for _, ms := range e.cat.Missions() {
		if ms.ID%7 != 0 && ms.Land == 1 && ms.Name != "" {
			m1 = ms
			break
		}
	}
	id1 := strconv.Itoa(int(m1.ID))
	checkPage(t, "lands", b.get("/missions"), 200, "Lands (", "Vortex and special modes", "Without a battle", "/missions?land=1")
	land := "/missions?land=" + strconv.Itoa(int(m1.Land))
	checkPage(t, "land, filtered", b.get(land+"&filter="+strconv.Itoa(int(m1.Area))), 200, m1.AreaName, "/missions?zone="+strconv.Itoa(int(m1.Area)), "Open all the time: nothing limits it.")
	checkPage(t, "land, closed only", b.get(land+"&state=closed"), 200, "No area")
	checkPage(t, "dungeon by name", b.get("/missions?q="+url.QueryEscape(m1.DungeonName)), 200, "Dungeons and areas", m1.DungeonName, "Open now")
	checkPage(t, "land, filter without a match", b.get(land+"&filter=zzzzzz"), 200, "No area")
	// A land with more than 30 areas is paginated: page 2 exists and links back to the first.
	for _, l := range e.cat.Lands() {
		if len(l.Areas) > areasPerPage {
			p := "/missions?land=" + strconv.Itoa(int(l.ID))
			checkPage(t, "land, page 1", b.get(p), 200, "Page 1 of", p+"&page=2")
			checkPage(t, "land, page 2", b.get(p+"&page=2"), 200, "Page 2 of", p+"&page=1")
			break
		}
	}
	zone := "/missions?zone=" + strconv.Itoa(int(m1.Area))
	checkPage(t, "area", b.get(zone), 200, m1.Name, m1.DungeonName, "open", "/missions/"+id1, "Open or close the whole area", "what=dungeon-"+strconv.Itoa(int(m1.Dungeon)), "mission(s)")
	// Folds: the dungeon targeted by ?dungeon= and "unfold all" open the missions.
	if n := len(e.cat.DungeonsOf(m1.Area)); n > unfoldedDungeons {
		if body := b.get(zone).body; strings.Contains(body, "<details open>") || !strings.Contains(body, "Unfold all the missions") {
			t.Error("long area: missions are unfolded without asking")
		}
		if body := b.get(zone + "&dungeon=" + strconv.Itoa(int(m1.Dungeon))).body; strings.Count(body, "<details open>") != 1 {
			t.Errorf("area, targeted dungeon: %d open fold(s)", strings.Count(body, "<details open>"))
		}
		if body := b.get(zone + "&expand=1").body; strings.Count(body, "<details open>") != n || !strings.Contains(body, "Fold the missions") {
			t.Errorf("unfolded area: %d open fold(s) for %d dungeons", strings.Count(body, "<details open>"), n)
		}
	}
	checkPage(t, "search", b.get("/missions?q="+url.QueryEscape(m1.Name)), 200, m1.Name, "mission(s) for")
	checkPage(t, "mission", b.get("/missions/"+id1), 200, m1.Name, "open", "No rule limits this mission", "Nobody has finished it yet.", "/missions/rules/window?mission="+id1)
	for _, p := range []string{"/missions?land=424242", "/missions?zone=424242", "/missions/424242", "/missions/abc"} {
		if r := b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}

	// A window closed on Friday (testNow), open on the weekend, on m1's dungeon.
	file := &overlay.RulesFile{Schedules: []overlay.ScheduleRule{{ID: "we", Dungeons: []int32{m1.Dungeon},
		Weekly: []overlay.RuleWeekly{{From: "sat 00:00", To: "mon 00:00"}}, Message: "Weekend only."}}}
	change, err := e.svc.RulesChange(file, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{Login: "test"}, overlay.OriginAdmin, "test", []overlay.Change{change}); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "closed mission", b.get("/missions/"+id1), 200, "closed", "/missions/rules/window?id=we", "Weekend only.", "every Saturday and Sunday, all day", "It opens on Sat 16 Jan at 00:00.", "Its hours open next on")
	checkPage(t, "closed dungeon", b.get(zone+"&state=closed"), 200, m1.DungeonName, "Closed now")
	checkPage(t, "closed area", b.get(zone), 200, "closed by a window")
	checkPage(t, "lands, one closed", b.get("/missions"), 200, "closed by a window")
	checkPage(t, "mission, simulated Saturday", b.get("/missions/"+id1+"?at=2027-01-16T10:00"), 200, "open", "simulation")

	// Vortex: the server's permit matrix; the day shown follows the simulated date.
	src := catalog.ServerVortexSources()
	checkPage(t, "vortex, today", b.get("/missions/vortex"), 200, "Rotation (", "whole week", "/missions/vortex?day=all")
	page := b.get("/missions/vortex?day=all")
	checkPage(t, "vortex", page, 200, "Rotation (", "Open every day (", "BF_VORTEX_WEEKEND_OPENS_ALL", "Fri", "Editable days")
	for day := 0; day < 7; day++ {
		for _, id := range src.Day[day] {
			if !strings.Contains(page.body, e.cat.DungeonName(id)) && !strings.Contains(page.body, ">"+strconv.Itoa(int(id))+"<") {
				t.Fatalf("vortex: dungeon %d of day %d missing", id, day)
			}
		}
	}
	checkPage(t, "simulated vortex", b.get("/missions/vortex?at=2027-01-18T10:00"), 200, "simulated day", "Mon")
}

// TestMissionLinksOpen: the mission pages write no link that cannot open (found by the crawl of
// every admin link on real data): a prerequisite mission_mst does not hold, the archive's battle
// of a mission the archive does not have, the wave editor of a mission the loader never lets be
// replaced.
func TestMissionLinksOpen(t *testing.T) {
	var with, without catalog.Mission // chosen below, read by the game state at each request
	e := newEnvWith(t, func(l *catalog.MissionLive) {
		l.InArchive = func(id int32) bool { return id != without.ID }
		l.Needs = func(id int32) []int32 {
			if id == without.ID {
				return []int32{with.ID, 999999999}
			}
			return nil
		}
	})
	for _, ms := range e.cat.Missions() {
		if ms.ID%7 == 0 || ms.Name == "" || reservedMission(ms.ID) {
			continue
		}
		if with.ID == 0 {
			with = ms
			continue
		}
		without = ms
		break
	}
	if without.ID == 0 {
		t.Fatal("two missions with a battle are needed")
	}
	if _, ok := e.cat.Mission(999999999); ok {
		t.Fatal("mission 999999999 exists: choose another unknown number")
	}
	b := e.owner()
	idWith, idWithout := strconv.Itoa(int(with.ID)), strconv.Itoa(int(without.ID))

	// Prerequisites: the known one is a link, the unknown one is only named.
	page := b.get("/missions/" + idWithout)
	checkPage(t, "mission under prerequisites", page, 200, "under a prerequisite", `href="/missions/`+idWith+`"`, "999999999")
	if strings.Contains(page.body, `href="/missions/999999999"`) {
		t.Error("the mission page links to a prerequisite that mission_mst does not hold")
	}
	area := b.get("/missions?zone=" + strconv.Itoa(int(without.Area)) + "&expand=1")
	if area.code != 200 || strings.Contains(area.body, `href="/missions/999999999"`) {
		t.Errorf("area page: %d, or a link to the unknown prerequisite", area.code)
	}

	// The archive's battle is offered only where the archive has one.
	if r := b.get("/missions/battles?mission=" + idWith); r.code != 200 || !strings.Contains(r.body, "mission="+idWith+"&amp;source=archive") {
		t.Errorf("battle page of a mission of the archive: %d, the template link is missing", r.code)
	}
	if r := b.get("/missions/battles?mission=" + idWithout); r.code != 200 || strings.Contains(r.body, "source=archive") ||
		!strings.Contains(r.body, "/missions/battles/editor?mission="+idWithout) {
		t.Errorf("battle page of a mission outside the archive: %d, a template link, or no editor link", r.code)
	}

	// The wave editor: offered for an ordinary mission, where it opens; not for a reserved one.
	editor := "/missions/battles/editor?mission="
	if !strings.Contains(b.get("/missions/"+idWith).body, editor+idWith+`"`) {
		t.Error("the mission page of an ordinary mission has no wave editor link")
	}
	if r := b.get(editor + idWith); r.code != 200 {
		t.Errorf("wave editor of an ordinary mission: %d", r.code)
	}
	seen := 0
	for _, id := range editorReserved {
		if _, ok := e.cat.Mission(id); !ok {
			continue
		}
		seen++
		n := strconv.Itoa(int(id))
		for _, p := range []string{"/missions/" + n, "/missions/battles?mission=" + n} {
			r := b.get(p)
			if r.code != 200 || strings.Contains(r.body, editor+n+`"`) {
				t.Errorf("%s: %d, or a link to the wave editor, which refuses this mission", p, r.code)
			}
		}
		if r := b.get("/missions/" + n); !strings.Contains(r.body, `id="battle-reserved"`) || strings.Contains(r.body, "mission="+n+"#upload") {
			t.Errorf("/missions/%s: no word on the reserved battle, or an upload link", n)
		}
	}
	if seen == 0 {
		t.Error("no reserved mission in mission_mst: the reserved case was not tested")
	}
}
