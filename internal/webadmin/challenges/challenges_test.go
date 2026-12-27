package challenges

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/content"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/raid"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/util"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	forge.SetLogger(quiet)
	gme.SetLogger(quiet)
}

// t0 is the time of the tests, a Wednesday (2027-01-15 08:00 UTC is a Friday: see hunter).
const t0 int64 = 1_800_000_000

// clock is the admin clock and the game clock, moved forward together.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	core  *admincore.Service
	svc   *overlay.Service
	db    *db.DB
	cache *cache.ServerCache
	clock *clock
	// atelier is the creation workshop (batch AT8b: the "Raids: content" page rejects its quests).
	workshop *workshop.Service
	root     string
	pw       string
	// misses and metrics: what the operations pages read (setMisses, setMetrics).
	opsMu   sync.Mutex
	misses  map[string]int
	metrics string
	// record (X24; recordOn false: no record) and the reloads asked for (X23).
	record   []content.MissRecord
	recordOn bool
	reloads  []string
	last     *content.ReloadReport
	// standIns, stale, problems: the stand-ins of the index and their declarations (X42).
	standIns        []content.StandIn
	stale, problems []string
}

func (e *env) setMisses(m map[string]int) { e.opsMu.Lock(); e.misses = m; e.opsMu.Unlock() }

// setStandIns sets the stand-ins of the index and what their declarations leave to look at
// (extension X42).
func (e *env) setStandIns(list []content.StandIn, stale, problems []string) {
	e.opsMu.Lock()
	e.standIns, e.stale, e.problems = list, stale, problems
	e.opsMu.Unlock()
}
func (e *env) setRecord(rec []content.MissRecord) {
	e.opsMu.Lock()
	e.record, e.recordOn = rec, true
	e.opsMu.Unlock()
}
func (e *env) setMetrics(text string) { e.opsMu.Lock(); e.metrics = text; e.opsMu.Unlock() }

// newEnv returns a new, migrated database (Alice P1, Bob P2, Cara P3), the game tables written
// by hand in the cache, the game time and the admin time frozen together.
// What a test changes in the server of newEnvOn: a restart it can do, a game without a table.
var (
	restartHook func() error
	noGame      bool
)

func newEnv(t *testing.T) *env { return newEnvWith(t, true) }

// newEnvWith: with overlayOn false, the overlay is disabled (BF_BALANCE_ROOT empty).
func newEnvWith(t *testing.T, overlayOn bool) *env {
	t.Helper()
	c := cache.New()
	fillCache(t, c)
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	dir := t.TempDir()
	writeImage(t, dir)
	root := filepath.Join(dir, "balance")
	if !overlayOn {
		root = ""
	}
	return newEnvOn(t, c, root, filepath.Join(dir, "mst"), filepath.Join(dir, "archive"))
}

// newEnvOn returns the admin on the cache c (already in service), the overlay root ("":
// disabled) on the tables and the archives of the image mst and archive.
func newEnvOn(t *testing.T, c *cache.ServerCache, root, mst, archive string) *env {
	t.Helper()
	clk := &clock{t: time.Unix(t0, 0)}
	prevClock := gme.SystemClock
	gme.SystemClock = clk.now
	t.Cleanup(func() { gme.SystemClock = prevClock })
	audit.SetClock(clk.now)
	t.Cleanup(func() { audit.SetClock(nil) })

	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	menv := &db.MigrationEnv{}
	gme.FillMigrationEnv(menv)
	cache.New().FillMigrationEnv(menv)
	if err := d.Migrate(ctx, menv); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: d, cache: c, clock: clk, misses: map[string]int{}}
	for _, p := range []struct{ id, gumi, name string }{{"P1", "G1", "Alice"}, {"P2", "G2", "Bob"}, {"P3", "G3", "Cara"}} {
		e.exec("INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", p.gumi)
		e.exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, 12);", p.id, p.gumi, p.name)
	}
	e.auth = adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: clk.now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := e.auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	e.pw = gen
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	e.root = root
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: mst, ArchiveRoot: archive, DB: d, Log: quiet, Now: clk.now, Restart: restartHook})
	e.core = admincore.New(admincore.Options{DB: d, Log: quiet, Now: clk.now})
	e.workshop = workshop.New(workshop.Config{DB: d, Overlay: e.svc, Log: quiet})
	snap := catalog.Build(testSources())
	if noGame {
		snap = catalog.Build(catalog.Sources{})
	}
	figures := func(b *bytes.Buffer) { e.opsMu.Lock(); defer e.opsMu.Unlock(); b.WriteString(e.metrics) }
	ch, ops := Modules(Config{Engine: eng, Core: e.core,
		Diag: diag.New(diag.Config{DB: e.db, Core: e.core, Overlay: func() *overlay.Service { return e.svc }, Catalog: func() *catalog.Snapshot { return snap }, Log: quiet,
			Metrics: figures}),
		Overlay: func() *overlay.Service { return e.svc },
		Catalog: func() *catalog.Snapshot { return snap },
		Misses: func() map[string]int {
			e.opsMu.Lock()
			defer e.opsMu.Unlock()
			out := make(map[string]int, len(e.misses))
			for k, v := range e.misses {
				out[k] = v
			}
			return out
		},
		Metrics: figures,
		Record: func(context.Context) ([]content.MissRecord, bool, error) {
			e.opsMu.Lock()
			defer e.opsMu.Unlock()
			return slices.Clone(e.record), e.recordOn, nil
		},
		StandIns: func() []content.StandIn {
			e.opsMu.Lock()
			defer e.opsMu.Unlock()
			return slices.Clone(e.standIns)
		},
		StandInIssues: func() ([]string, []string) {
			e.opsMu.Lock()
			defer e.opsMu.Unlock()
			return slices.Clone(e.stale), slices.Clone(e.problems)
		},
		Reload: func(_ context.Context, actor admincore.Actor) content.ReloadReport {
			by := "admin " + actor.Name
			e.opsMu.Lock()
			defer e.opsMu.Unlock()
			e.reloads = append(e.reloads, by)
			rep := content.ReloadReport{At: clk.now(), By: by, Listed: true, Objects: 1234, Added: 3, Files: 900, Names: 850,
				NamesAdded: 2, Found: []string{"/content/a.png"}}
			e.last = &rep
			return rep
		},
		LastReload: func() (content.ReloadReport, bool) {
			e.opsMu.Lock()
			defer e.opsMu.Unlock()
			if e.last == nil {
				return content.ReloadReport{}, false
			}
			return *e.last, true
		},
		NextReload: func() time.Time { return clk.now().Add(10 * time.Minute) },
		Repair:     true,
		Log:        quiet, Now: clk.now, Workshop: func() *workshop.Service { return e.workshop }})
	srv, err := webadmin.New(webadmin.Config{Auth: e.auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{ch, ops}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(srv)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) exec(sql string, args ...any) db.Result {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql, args...)
	if err != nil {
		e.t.Fatalf("%s : %v", sql, err)
	}
	return res
}

func (e *env) one(sql string, args ...any) db.Row {
	e.t.Helper()
	res := e.exec(sql, args...)
	if res.Empty() {
		e.t.Fatalf("%s: no row", sql)
	}
	return res.At(0)
}

// lastAudit returns the last audit line of an action.
func (e *env) lastAudit(action string) audit.Record {
	e.t.Helper()
	recs, err := audit.List(ctx, e.db, audit.Filter{Action: action, Limit: 1})
	if err != nil || len(recs) == 0 {
		e.t.Fatalf("audit %s: %v, %d row(s)", action, err, len(recs))
	}
	return recs[0]
}

// dump returns all the rows of the given tables, to check that a rejection wrote nothing.
func (e *env) dump(tables ...string) string {
	e.t.Helper()
	var lines []string
	for _, table := range tables {
		res := e.exec("SELECT * FROM " + table + ";")
		for _, row := range res.Rows() {
			cells := make([]string, 0, res.Columns())
			for i := 0; i < res.Columns(); i++ {
				cells = append(cells, res.ColumnName(i)+"="+row.At(i).String())
			}
			lines = append(lines, table+" "+strings.Join(cells, " "))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

var raidTableNames = []string{"raid_user", "raid_room", "raid_room_member", "raid_room_mission", "raid_mission_user",
	"raid_mission_party", "raid_mission_boss", "raid_mission_event", "raid_mission_bag", "raid_mission_kill", "raid_chat",
	"raid_blacklist", "raid_clear", "raid_user_stat", "raid_equip_items"}

// sharedRoom returns a room shared in the lobby, its members seen now.
func (e *env) sharedRoom(mission, master string, others ...string) int64 {
	e.t.Helper()
	now := raid.NowSeconds()
	id := e.one("INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status, created_at, updated_at)"+
		" VALUES ('1', $1, $2, 0, 0, $3, $4) RETURNING room_id;", master, mission, now, now).Int64("room_id")
	for _, u := range append([]string{master}, others...) {
		if _, err := raid.LoadRaidUser(ctx, e.db, u); err != nil {
			e.t.Fatal(err)
		}
		e.exec("INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen) VALUES ($1, $2, 1, $3, $4);", id, u, now, now)
		e.exec("UPDATE raid_user SET login_world_id = '1', login_room_id = $1 WHERE user_id = $2;", id, u)
	}
	return id
}

// startRun opens a run of the mission in the room, with the given players in it.
func (e *env) startRun(room int64, mission string, users ...string) raid.RaidRun {
	e.t.Helper()
	mst := raid.FindMission(mission)
	if mst == nil {
		e.t.Fatalf("unknown raid mission %s", mission)
	}
	run, err := raid.StartRun(ctx, e.db, itoa(room), *mst)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, u := range users {
		if err := raid.JoinRun(ctx, e.db, run, u, nil, *mst); err != nil {
			e.t.Fatal(err)
		}
	}
	return run
}

// ---- Browser -----------------------------------------------------------------------------

type browser struct {
	e *env
	c *http.Client
}

type resp struct {
	code int
	loc  string
	body string
	typ  string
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
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data), typ: res.Header.Get("Content-Type")}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var (
	csrfRe   = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	baseRe   = regexp.MustCompile(`name="base" value="([^"]*)"`)
	scriptRe = regexp.MustCompile(`<script[^>]*>`)
)

// post sends the form of the page from (its CSRF token, its database fingerprint) to path.
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	page := b.get(from).body
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	if _, given := form["base"]; !given {
		if bm := baseRe.FindStringSubmatch(page); bm != nil {
			form.Set("base", bm[1])
		}
	}
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

func (e *env) login(login, pw, newPw string) *browser {
	e.t.Helper()
	b := e.browser()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {login}, "password": {pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := b.send(req); r.code != http.StatusSeeOther {
		e.t.Fatalf("login of %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {newPw}, "confirm": {newPw}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change of %s: %d", login, r.code)
	}
	return b
}

const ownerPassword = "owner passphrase one"

// owner is the initial admin account, password changed (fresh session: sensitive mode).
func (e *env) owner() *browser { return e.login("admin", e.pw, ownerPassword) }

func (e *env) account(login string, role adminauth.Role, pw string) *browser {
	e.t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		e.t.Fatal(err)
	}
	_, gen, err := e.auth.CreateAccount(ctx, acc, adminauth.NewAccount{Login: login, Role: role}, "127.0.0.1")
	if err != nil {
		e.t.Fatal(err)
	}
	return e.login(login, gen, pw)
}

func (e *env) viewer() *browser {
	return e.account("viewer", adminauth.RoleViewer, "viewer passphrase two")
}
func (e *env) manager() *browser {
	return e.account("manager", adminauth.RoleEditor, "manager passphrase three")
}

// checkPage checks the expected status, no inline style or script, the wanted texts.
func checkPage(t *testing.T, label string, r resp, code int, want ...string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("%s: %d, want %d\n%s", label, r.code, code, r.body)
	}
	if strings.Contains(r.body, " style=") {
		t.Errorf("%s: inline style", label)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, "src=") {
			t.Errorf("%s: inline script %s", label, s)
		}
	}
	for _, w := range want {
		if !strings.Contains(r.body, w) {
			t.Errorf("%s: \"%s\" missing", label, w)
		}
	}
}

func absent(t *testing.T, label string, r resp, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(r.body, s) {
			t.Errorf("%s: \"%s\" should not appear", label, s)
		}
	}
}

// ---- Game tables written by hand ---------------------------------------------------------

// fillCache writes the tables that the pages read in the game cache.
func fillCache(t *testing.T, c *cache.ServerCache) {
	t.Helper()
	c.Feature().Raid = true
	c.Feature().FrontierHunter = true
	setCacheField(t, c, "raidWorldMst", []packets.RaidWorldMst{{ID: 1, Name: "WORLD1", WorldCode: "rw1"}})
	setCacheField(t, c, "raidMapMst", []packets.RaidMapMst{{MapID: 1, Name: "Moize Plains Lv. 1"}})
	setCacheField(t, c, "raidMissionMst", []packets.RaidMissionMst{
		{ID: 2000, Name: "Fire Eater", RcID: 1, MapID: 1, TimeLimit: 1800, Unk1: 4},
		{ID: 2001, Name: "Class up", RcID: 2, MapID: 1, TimeLimit: 2100, Unk1: 2, Unk2: 1, NeedMissionID: packets.I32CommaList{2000}},
	})
	setCacheField(t, c, "raidRcMst", []packets.RaidRcMst{{RcID: 2, RewardInfo: packets.StrCommaList{"4:20001:3:0:0"}}})

	// Frontier Gate: three gates (the third without a dungeon), floor, score and FG+
	// rewards.
	setCacheField(t, c, "frontierGateMst", []packets.FrontierGateMst{
		{ID: 1, Name: "Hall of Challengers", DungeonID: 3000001},
		{ID: 2, Name: "Hall of Heroes", DungeonID: 3000002},
		{ID: 3, Name: "Sealed Hall"},
	})
	setCacheField(t, c, "frontierGateRewardMst", []packets.FrontierGateRewardMst{
		{FrogateID: 1, RewardID: 1, CondType: 1, CondParam: 5, PresentType: 3, TargetID: "0", TargetCnt: 1000, TargetParam: "0"},
		{FrogateID: 1, RewardID: 2, CondType: 2, CondParam: 100000, PresentType: 4, TargetID: "21000", TargetCnt: 2, TargetParam: "0"},
		{FrogateID: 1, RewardID: 3, CondType: 8001, CondParam: 1, PresentType: 8, TargetID: "0", TargetCnt: 5, TargetParam: "0"},
		{FrogateID: 2, RewardID: 10, CondType: 1, CondParam: 5, PresentType: 8, TargetID: "0", TargetCnt: 1, TargetParam: "0"},
	})
	var byDungeon util.SortedMap[int32, []int32]
	byDungeon.Set(3000001, []int32{80000001, 80000002})
	byDungeon.Set(3000002, []int32{80000011})
	setCacheField(t, c, "missionsByDungeon", byDungeon)

	// Frontier Hunter: two events (97, the last, is current), its two quests, five
	// Hunter Ranks, four MVP boards (207 is never counted) and its rank rewards
	// (those of rankImage, which the overlay reads).
	init := c.InitializeResp()
	init.Challenge = []packets.ChallengeMst{{ID: 96, DungeonID: 900, Description: "Old hunt"}, {ID: 97, DungeonID: 901, Description: "Hunt of the Gods"}}
	setCacheField(t, c, "activeChallengeID", int32(97))
	init.ChallengeMis = []packets.ChallengeMisMst{
		{ID: 97, MissionID: 5001, ScoreRate: "0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,2.5"},
		{ID: 97, MissionID: 5002, ScoreRate: "0"},
	}
	for hr := 1; hr <= 5; hr++ {
		init.ChallengeHr = append(init.ChallengeHr, packets.ChallengeHrMst{ID: packets.I32Str(hr), PresentTyp: 4, TargetID: 21000, TargetCnt: 1})
	}
	init.ChallengeMvp = []packets.ChallengeMvpMst{
		{ID: 97, RankType: 101, MissionID: 5001, Title: "MVP Heaven Sword"},
		{ID: 97, RankType: 201, Title: "MVP Spark Geyser"},
		{ID: 97, RankType: 206, Title: "MVP Challenger"},
		{ID: 97, RankType: 207, Title: "MVP Ally Savior"},
	}
	init.ChallengeRankReward = []packets.ChallengeRankRewardMst{
		{RewardID: 6001, FronhunID: 96, RankType: 1, RankMin: 1, RankMax: 5, RewardType: 10, TargetCnt: 9, RewardParam: "0", Commentm: "Old"},
		{RewardID: 7001, FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 10, RewardType: 10, TargetCnt: 2, RewardParam: "0", Commentm: "Wow, you're the best!"},
		{RewardID: 7002, FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 10, RewardType: 4, TargetID: 21000, TargetCnt: 3, RewardParam: " ", Commentm: "Wow, you're the best!"},
		{RewardID: 7003, FronhunID: 97, RankType: 101, RankMin: 1, RankMax: 1, RewardType: 7, TargetID: 36700, TargetCnt: 1, RewardParam: "0", Commentm: "MVP Heaven Sword"},
	}

	// Colosseum, Arena, daily tasks and challenges.
	setCacheField(t, c, "colosseumClassMst", []packets.ColosseumClassMst{{ID: 1, MaxCost: 55}, {ID: 2, MaxCost: 40}})
	init.ArenaRanks = []packets.ArenaRankMst{{ID: 1, Name: "Newbie", RankPointStart: 0, RankPointEnd: 99},
		{ID: 2, Name: "Fighter", RankPointStart: 100, RankPointEnd: 299}, {ID: 3, Name: "Champion", RankPointStart: 300, RankPointEnd: 999999}}
	for _, code := range events.KDailyTaskCodes {
		init.DailyTasks = append(init.DailyTasks, packets.DailyTaskMst{Key: code, Title: "Task " + code, Desc: "Do " + code + " twice", TaskCount: 2, TaskBravePts: 10})
	}
	init.DailyTaskBonuses.BonusBravePoints = 5
	init.DailyTaskPrizes = []packets.DailyTaskPrizeMst{
		{ID: 1, Title: "Potion prize", PresentType: 4, RewardID: 21000, RewardCount: 2, BravePointsCost: 10, MaxClaimCount: 3},
		{ID: 2, Title: "Gem milestone", PresentType: 8, RewardCount: 1, BravePointsCost: 100, MaxClaimCount: 1, MilestonePrize: true},
		// 4294967295 in the client's table: no limit.
		{ID: 3, Title: "Zel bundle", PresentType: 9, RewardCount: 1000, BravePointsCost: 5, MaxClaimCount: 4294967295},
		// A key of the client's built-in texts as title: the admin shows its words.
		{ID: 4, Title: "SUMMON_TICKET_PLURAL", PresentType: 8000, RewardCount: 2, BravePointsCost: 20, MaxClaimCount: 1},
	}
	var subjects []packets.AchievementSubjectMst
	for i, id := range events.Challenge.WindowAt(t0).SubjectIDs {
		order, param := packets.I32Str(8500), "3"
		if i == 1 {
			order, param = 1, "9" // a condition the server cannot count
		}
		// The client's texts break their lines with "<br>": the admin shows them on one line.
		subjects = append(subjects, packets.AchievementSubjectMst{ID: packets.I32Str(id), Name: "Daily<br>challenge", Description: "Clear 3<br>Quests.",
			Category: 2, DispOrder: order, CondParam: param})
	}
	setCacheField(t, c, "achievementSubjectMst", subjects)
}

// rankImage is challenge_rank_reward_mst of the image, the same rows as the cache.
const rankImage = `{"P8V71kbw":[` +
	`{"N1b6SUW4":"6001","c5yZnpB4":"96","9w5e3ZJB":"1","u7Ijep5o":"1","4BtYr6Eg":"5","30Kw4WBa":"10","TdDHf59J":"0","wJsB35iH":"9","37moriMq":"0","WDUyI85C":"Old"},` +
	`{"N1b6SUW4":"7001","c5yZnpB4":"97","9w5e3ZJB":"1","u7Ijep5o":"1","4BtYr6Eg":"10","30Kw4WBa":"10","TdDHf59J":"0","wJsB35iH":"2","37moriMq":"0","WDUyI85C":"Wow, you're the best!"},` +
	`{"N1b6SUW4":"7002","c5yZnpB4":"97","9w5e3ZJB":"1","u7Ijep5o":"1","4BtYr6Eg":"10","30Kw4WBa":"4","TdDHf59J":"21000","wJsB35iH":"3","37moriMq":" ","WDUyI85C":"Wow, you're the best!"},` +
	`{"N1b6SUW4":"7003","c5yZnpB4":"97","9w5e3ZJB":"101","u7Ijep5o":"1","4BtYr6Eg":"1","30Kw4WBa":"7","TdDHf59J":"36700","wJsB35iH":"1","37moriMq":"0","WDUyI85C":"MVP Heaven Sword"}]}`

// testSources returns the catalog of the pages (names of items, units and missions).
func testSources() catalog.Sources {
	return catalog.Sources{
		Items:    []packets.ItemMst{{ID: 21000, Name: "Potion"}, {ID: 800907, Name: "Hunter Crest"}, {ID: 36700, Name: "Heaven Sword"}},
		Missions: []packets.MissionMst{{ID: 5001, NameKey: "Heaven's Trial"}, {ID: 5002, NameKey: "Abyss Trial"}},
	}
}

// writeImage writes what the overlay reads from the image: the rank rewards (mst_root) and
// the archived battles (archive_root: the two quests of event 97).
func writeImage(t *testing.T, dir string) {
	t.Helper()
	for path, text := range map[string]string{
		filepath.Join(dir, "mst", "challenge_rank_reward_mst.json"): rankImage,
		filepath.Join(dir, "archive", "mission.json"):               `[{"id": 5001, "name": "Heaven's Trial"}, {"id": 5002, "name": "Abyss Trial"}]`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// read returns a file of the overlay ("" if it does not exist).
func (e *env) read(p string) string {
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	return string(b)
}
