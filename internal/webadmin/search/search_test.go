package search

import (
	"context"
	"encoding/json"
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
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() { audit.SetLogger(quiet) }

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
	for _, p := range []struct{ id, gumi, name, friend string }{{"P1", "G1", "Alice", "271828182"}, {"P2", "G2", "Bob", ""}} {
		if _, err := d.Exec(ctx, "INSERT INTO gumi_live_users (id) VALUES ($1);", p.gumi); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, 30);",
			p.id, p.gumi, p.name); err != nil {
			t.Fatal(err)
		}
		if p.friend != "" {
			if _, err := d.Exec(ctx, "UPDATE user_info SET friend_id = $1 WHERE id = $2;", p.friend, p.id); err != nil {
				t.Fatal(err)
			}
		}
	}
	return d
}

func testCatalog() *catalog.Snapshot {
	return catalog.Build(catalog.Sources{
		Units: []packets.UnitMst{{ID: 10011, UnitName: "Fencer Vargas", Rarity: 2, Element: 1, Cost: 2},
			{ID: 10014, UnitName: "Fire God Vargas", Rarity: 5, Element: 1, Cost: 10},
			{ID: 20017, UnitName: "Sélena", Rarity: 5, Element: 2}},
		ArchiveUnits: map[uint32]bool{10011: true, 10014: true},
		Items: []packets.ItemMst{{ID: 20000, Name: "Cure", Thumbnail: "item_thum_1.png", ItemType: 1},
			{ID: 20001, Name: "Fire Gem", ItemType: 2}, {ID: 20002, Name: "Fire Blade", ItemType: 3}},
		Tokens:   []packets.EventTokenInfo{{TokenID: 50, Name: "Beach Ball"}, {TokenID: 51, Name: "Pumpkin"}},
		Missions: []packets.MissionMst{{ID: 1001, NameKey: "Leaving Home", DungeonID: 1000, EnergyUse: 3}},
		Dungeons: []packets.DungeonMst{{DungeonID: 1000, Name: "Prairie"}},
		Gates: []catalog.GateSource{{Info: packets.GachaInfoMst{ID: 16920, Name: "Uprising", Gems: 5, Button: "btn.png"},
			Record: packets.GachaRecord{ID: 16920, Pool: []packets.GachaPull{{UnitID: 10014, Weight: 1}}}}},
	})
}

type env struct {
	t   *testing.T
	srv *httptest.Server
	pw  string
}

func newEnv(t *testing.T, withPlayers bool) *env {
	t.Helper()
	return newEnvWith(t, withPlayers, nil)
}

// newEnvWith is newEnv, with the module configuration adjusted by mod (batch 135).
func newEnvWith(t *testing.T, withPlayers bool, mod func(*Config)) *env {
	t.Helper()
	d := testDB(t)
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
	snap := testCatalog()
	refs := &Refs{Keys: []Ref{{ID: "1", Name: "Metal Key", Info: "cap 50", Thumb: "dungeon_key/metal_king_key.png"}},
		Medals:    []Ref{{ID: "1", Name: "Brave Medal"}},
		TicketsV2: []Ref{{ID: "3", Name: "Anniversary 2017 Ticket", Info: "gate 14420"}, {ID: "4", Name: "2018 Cupid Ticket"}},
		Selectors: []Ref{{ID: "1", Name: "Battle Maiden Selector", Info: "6 units · gate 17650"}},
		Arms:      []Ref{{ID: "10", Name: "Brave Sword", Info: "rarity 1"}},
		Skills:    []Ref{{ID: "100", Name: "Spark of Future Flames"}, {ID: "101"}},
		Bursts:    []Ref{{ID: "10011", Name: "Flare Ride", Info: "BB of Fencer Vargas"}},
		Leaders:   []Ref{{ID: "100", Name: "Fire Spirit's Power"}}}
	cfg := Config{Engine: eng, Catalog: func() *catalog.Snapshot { return snap }, Refs: func() *Refs { return refs }, Log: quiet,
		HasContent: func(rel string) bool {
			return rel == "unit/img/unit_ills_thum_10014.png" || rel == "dungeon_key/metal_king_key.png" ||
				rel == "mytown_top/event_token_0050_item_icon.png"
		}}
	if withPlayers {
		cfg.Players = admincore.New(admincore.Options{DB: d, Now: now, Log: quiet})
	}
	if mod != nil {
		mod(&cfg)
	}
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{Module(cfg)}})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	return &env{t: t, srv: hs, pw: pw}
}

type browser struct {
	e *env
	c *http.Client
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// owner returns the initial admin account, logged in, password changed.
func (e *env) owner() *browser {
	e.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	b.post("/login", url.Values{"login": {"admin"}, "password": {e.pw}})
	_, body, _ := b.get("/password", "")
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		e.t.Fatal("no CSRF token")
	}
	if code := b.post("/password", url.Values{"csrf": {m[1]}, "new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); code != http.StatusSeeOther {
		e.t.Fatalf("forced change: %d", code)
	}
	return b
}

func (b *browser) post(path string, form url.Values) int {
	b.e.t.Helper()
	res, err := b.c.PostForm(b.e.srv.URL+path, form)
	if err != nil {
		b.e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func (b *browser) get(path, accept string) (int, string, http.Header) {
	b.e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data), res.Header
}

func (b *browser) items(path string) []Item {
	b.e.t.Helper()
	out, _ := b.itemsMore(path)
	return out
}

// itemsMore returns the JSON results and the next-page announcement (X-Plus).
func (b *browser) itemsMore(path string) ([]Item, bool) {
	b.e.t.Helper()
	code, body, h := b.get(path, "application/json")
	if code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		b.e.t.Fatalf("%s: %d %s", path, code, h.Get("Content-Type"))
	}
	var out []Item
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		b.e.t.Fatalf("%s: %v\n%s", path, err, body)
	}
	return out, h.Get("X-Plus") == "1"
}

func TestSearchJSON(t *testing.T) {
	e := newEnv(t, true)
	b := e.owner()
	got := b.items("/search/units?q=vargas")
	if len(got) != 2 || got[0].ID != "10011" || got[0].Label != "Fencer Vargas" || got[1].Thumb != "/content/unit/img/unit_ills_thum_10014.png" ||
		got[0].Thumb != "" || !strings.Contains(got[1].Sub, "5★") || !strings.Contains(got[1].Sub, "fire") {
		t.Errorf("units: %+v", got)
	}
	if got := b.items("/search/units?q=selena"); len(got) != 1 || got[0].ID != "20017" {
		t.Errorf("accents: %+v", got)
	}
	if got := b.items("/search/items?q=cure"); len(got) != 1 || got[0].ID != "20000" || got[0].Thumb != "" {
		t.Errorf("items: %+v", got)
	}
	if got := b.items("/search/missions?q=prairie"); len(got) != 1 || got[0].ID != "1001" || !strings.Contains(got[0].Sub, "Prairie") {
		t.Errorf("missions: %+v", got)
	}
	if got := b.items("/search/gates?q=16920"); len(got) != 1 || got[0].Label != "Uprising" || !strings.Contains(got[0].Sub, "5 gems") {
		t.Errorf("gates: %+v", got)
	}
	if got := b.items("/search/players?q=271%20828%20182"); len(got) != 1 || got[0].ID != "P1" || !strings.Contains(got[0].Sub, "Friend ID 271828182") {
		t.Errorf("players: %+v", got)
	}
	if got := b.items("/search/players?q=" + url.QueryEscape("<b>")); len(got) != 0 {
		t.Errorf("nothing: %+v", got)
	}
	if got := b.items("/search/units?format=json&q=fire+god"); len(got) != 1 || got[0].ID != "10014" {
		t.Errorf("format=json: %+v", got)
	}
	// The JSON has only what the script reads.
	_, body, h := b.get("/search/units?q=fire", "application/json")
	if strings.Contains(body, "Rarity") || strings.Contains(body, "Tags") || h.Get("Cache-Control") != "no-store" ||
		!strings.Contains(h.Get("Vary"), "Accept") {
		t.Errorf("JSON: %s %v", body, h)
	}
	// Unknown kind.
	if code, body, _ := b.get("/search/dragons?q=x", "application/json"); code != 404 || strings.TrimSpace(body) != "[]" {
		t.Errorf("unknown kind (JSON): %d %s", code, body)
	}
	if code, body, _ := b.get("/search/dragons?q=x", ""); code != 404 || !strings.Contains(body, "This kind of entity") {
		t.Errorf("unknown kind (page): %d", code)
	}
}

func TestSearchPages(t *testing.T) {
	e := newEnv(t, true)
	b := e.owner()
	// Without a query: the catalog in numbers.
	code, body, h := b.get("/search", "")
	if code != 200 || !strings.Contains(body, "The catalog") || !strings.Contains(body, `role="search"`) ||
		h.Get("Content-Security-Policy") != web.CSPAdmin {
		t.Fatalf("page: %d", code)
	}
	// Everything: each kind that answers, with its badges and the existing thumbnail.
	code, body, _ = b.get("/search?q=vargas", "")
	if code != 200 || !strings.Contains(body, "Fire God Vargas") || !strings.Contains(body, "summonable") ||
		!strings.Contains(body, `src="/content/unit/img/unit_ills_thum_10014.png"`) || strings.Contains(body, "unit_ills_thum_10011") ||
		!strings.Contains(body, `id="title-units"`) || strings.Contains(body, `id="title-items"`) {
		t.Fatalf("all: %d", code)
	}
	// One kind (without script: the picker page).
	code, body, _ = b.get("/search/players?q=bob", "")
	if code != 200 || !strings.Contains(body, "Bob") || !strings.Contains(body, `<option value="players" selected>`) {
		t.Fatalf("players: %d", code)
	}
	code, body, _ = b.get("/search?in=items&q=zzz", "")
	if code != 200 || !strings.Contains(body, "No item matches") {
		t.Fatalf("no item: %d", code)
	}
	code, body, _ = b.get("/search?q=zzz", "")
	if code != 200 || !strings.Contains(body, "Nothing matches") {
		t.Fatalf("no result: %d", code)
	}
	// Escaping of the query.
	code, body, _ = b.get("/search?q="+url.QueryEscape(`<script>"x`), "")
	if code != 200 || strings.Contains(body, "<script>\"x") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("escaping: %d", code)
	}
	// Without a session: to the sign-in page, for the JSON too.
	anon := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := anon.Get(e.srv.URL + "/search/units?q=x")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Errorf("without a session: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

// Without the player service, the "players" kind returns nothing, without error.
func TestSearchWithoutPlayers(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	if got := b.items("/search/players?q=bob"); len(got) != 0 {
		t.Errorf("players: %+v", got)
	}
	if code, body, _ := b.get("/search?q=bob", ""); code != 200 || strings.Contains(body, `id="title-players"`) {
		t.Errorf("page: %d", code)
	}
}

func TestPresenceCache(t *testing.T) {
	var p presence
	calls := 0
	f := func(string) bool { calls++; return true }
	for i := 0; i < 3; i++ {
		if !p.has("a", f) {
			t.Fatal("present")
		}
	}
	if calls != 1 {
		t.Errorf("%d calls", calls)
	}
}

// Batch 133: the reference tables, paginated browsing, the filters, the exact id.
func TestSearchRefsBrowseAndFilters(t *testing.T) {
	e := newEnv(t, true)
	b := e.owner()
	// The new kinds, by name and by id.
	if got := b.items("/search/keys?q=metal"); len(got) != 1 || got[0].ID != "1" || got[0].Thumb != "/content/dungeon_key/metal_king_key.png" ||
		!strings.Contains(got[0].Sub, "cap 50") {
		t.Errorf("keys: %+v", got)
	}
	if got := b.items("/search/tickets?q=cupid"); len(got) != 1 || got[0].ID != "4" {
		t.Errorf("tickets: %+v", got)
	}
	if got := b.items("/search/selectors?q=maiden"); len(got) != 1 || !strings.Contains(got[0].Sub, "6 units") {
		t.Errorf("selectors: %+v", got)
	}
	// A token's icon comes from its id (event_token_mst has no image column).
	if got := b.items("/search/tokens?q=beach"); len(got) != 1 || got[0].ID != "50" || got[0].Label != "Beach Ball" ||
		got[0].Thumb != "/content/mytown_top/event_token_0050_item_icon.png" {
		t.Errorf("tokens: %+v", got)
	}
	if got := b.items("/search/tokens?id=51"); len(got) != 1 || got[0].Thumb != "" {
		t.Errorf("token without an icon: %+v", got)
	}
	if got := b.items("/search/medals?q=1"); len(got) != 1 || got[0].Label != "Brave Medal" {
		t.Errorf("medals: %+v", got)
	}
	if got := b.items("/search/arms?q=sword"); len(got) != 1 || got[0].ID != "10" {
		t.Errorf("arms: %+v", got)
	}
	// A skill without a name: "compétence <id>".
	if got := b.items("/search/skills?id=101"); len(got) != 1 || got[0].Label != "skill 101" {
		t.Errorf("skill without a name: %+v", got)
	}
	// Batch AT5: Brave Bursts and leader skills (workshop, units).
	if got := b.items("/search/bb?q=flare"); len(got) != 1 || got[0].ID != "10011" || !strings.Contains(got[0].Sub, "Fencer Vargas") {
		t.Errorf("Brave Burst: %+v", got)
	}
	if got := b.items("/search/leaders?id=100"); len(got) != 1 || got[0].Label != "Fire Spirit's Power" {
		t.Errorf("leader skills: %+v", got)
	}
	// The exact id: the preview of a field; nothing for an unknown id; the mission and the
	// player lead to their page.
	if got := b.items("/search/units?id=10014"); len(got) != 1 || got[0].Label != "Fire God Vargas" {
		t.Errorf("exact ID: %+v", got)
	}
	if got := b.items("/search/units?id=1001"); len(got) != 0 {
		t.Errorf("unknown ID: %+v", got)
	}
	if got := b.items("/search/missions?id=1001"); len(got) != 1 || got[0].Href != "/missions/1001" {
		t.Errorf("mission: %+v", got)
	}
	if got := b.items("/search/players?id=271828182"); len(got) != 1 || got[0].ID != "P1" || got[0].Href != "/players/P1" {
		t.Errorf("player by Friend ID: %+v", got)
	}
	if got := b.items("/search/players?id=P"); len(got) != 0 {
		t.Errorf("player, partial ID: %+v", got)
	}
	// Without a query: the table in its order, page by page.
	got, more := b.itemsMore("/search/units?limit=2")
	if len(got) != 2 || !more || got[0].ID != "10011" || got[1].ID != "10014" {
		t.Errorf("browse, page 1: %+v %v", got, more)
	}
	got, more = b.itemsMore("/search/units?limit=2&page=2")
	if len(got) != 1 || more || got[0].ID != "20017" {
		t.Errorf("browse, page 2: %+v %v", got, more)
	}
	// Filters: element and rarity of units, type of items.
	if got := b.items("/search/units?element=water"); len(got) != 1 || got[0].ID != "20017" {
		t.Errorf("element: %+v", got)
	}
	if got := b.items("/search/units?q=vargas&rarity=5"); len(got) != 1 || got[0].ID != "10014" {
		t.Errorf("rarity: %+v", got)
	}
	if got := b.items("/search/items?q=fire&type=3"); len(got) != 1 || got[0].ID != "20002" || !strings.Contains(got[0].Sub, "sphere") {
		t.Errorf("item type: %+v", got)
	}
	// Players without a query: all, the most recently active first.
	if got := b.items("/search/players"); len(got) != 2 {
		t.Errorf("players, browse: %+v", got)
	}
	// The palette: each kind that answers, grouped.
	_, body, _ := b.get("/search?q=fire&format=json", "")
	var groups []paletteGroup
	if err := json.Unmarshal([]byte(body), &groups); err != nil {
		t.Fatalf("palette: %v\n%s", err, body)
	}
	keys := []string{}
	for _, g := range groups {
		keys = append(keys, g.Key)
	}
	// Leader skills answer too (batch AT5: "Fire Spirit's Power").
	if strings.Join(keys, ",") != "units,items,leaders" {
		t.Errorf("palette: %v", keys)
	}
	// Without a request: what is done most, and nothing else.
	groups = nil
	_, body, _ = b.get("/search?q=&format=json", "")
	if err := json.Unmarshal([]byte(body), &groups); err != nil || len(groups) != 1 || groups[0].Key != "do" || len(groups[0].Items) == 0 {
		t.Errorf("empty palette: %v %s", err, body)
	}
	// The page: the reference tables counted, and searched with the rest.
	_, page, _ := b.get("/search", "")
	if !strings.Contains(page, "Dungeon keys") || !strings.Contains(page, `data-live-search="#results"`) || !strings.Contains(page, `class="kind-chip"`) {
		t.Errorf("page without a query: reference tables missing")
	}
	_, page, _ = b.get("/search?q=metal", "")
	if !strings.Contains(page, `id="title-keys"`) || !strings.Contains(page, "Metal Key") {
		t.Errorf("page: key missing")
	}
	// Without reference tables: these kinds return nothing, without error.
	m := &module{cfg: Config{}}
	if items, more := m.searchRefs(ctx, kind{Key: "keys"}, req{Limit: 5}); len(items) != 0 || more {
		t.Errorf("without tables: %+v", items)
	}
}
