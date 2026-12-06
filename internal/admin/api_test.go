package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/metrics"
)

var ctx = context.Background()

const testToken = "0123456789abcdef0123456789abcdef-test"

// logBuf is a captured log, safe for concurrent use.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type env struct {
	t    *testing.T
	d    *db.DB
	h    http.Handler
	logs *logBuf
}

// newEnv creates a fresh, migrated SQLite database with two players (P1 "Alice", P2 "Bob").
func newEnv(t *testing.T) *env {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	gme.SetLogger(quiet)
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	menv := &db.MigrationEnv{}
	gme.FillMigrationEnv(menv)
	cache.New().FillMigrationEnv(menv) // empty cache, like gme without an installed cache
	if err := d.Migrate(ctx, menv); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	for _, p := range []struct{ id, gumi, name string }{{"P1", "G1", "Alice"}, {"P2", "G2", "Bob"}} {
		must(t, d, "INSERT INTO gumi_live_users (id) VALUES ($1);", p.gumi)
		must(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma)"+
			" VALUES ($1, $2, '', $3, 12, 100, 5000, 40);", p.id, p.gumi, p.name)
	}
	logs := &logBuf{}
	return &env{t: t, d: d, logs: logs, h: Handler(Config{
		Token:              testToken,
		DB:                 d,
		Metrics:            metrics.New(),
		Logger:             slog.New(slog.NewTextHandler(logs, nil)),
		PasswordIterations: func() uint32 { return 1000 },
	})}
}

func must(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

// do sends an authenticated request; returns the status code and the decoded JSON body.
func (e *env) do(method, path, body string) (int, map[string]any) {
	e.t.Helper()
	return e.doAuth(method, path, body, "Bearer "+testToken)
}

func (e *env) doAuth(method, path, body, auth string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "10.1.2.3:4567"
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("X-Admin-Actor", "sam")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 && strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("invalid JSON (%d): %v\n%s", rec.Code, err, rec.Body.String())
		}
	}
	return rec.Code, out
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	for name, auth := range map[string]string{
		"without header": "", "wrong token": "Bearer nope", "wrong scheme": "Basic " + testToken,
		"token prefix": "Bearer " + testToken[:10], "jeton + suite": "Bearer " + testToken + "x",
	} {
		code, body := e.doAuth("GET", "/admin/players", "", auth)
		if code != 401 || body["error"] != "unauthorized" {
			t.Errorf("%s: code %d, body %v", name, code, body)
		}
	}
	if code, _ := e.do("GET", "/admin/players", ""); code != 200 {
		t.Errorf("valid token: code %d", code)
	}
	// An unknown path under /admin/ also requires the token, then returns a JSON 404.
	if code, _ := e.doAuth("GET", "/admin/nothing", "", ""); code != 401 {
		t.Errorf("unknown path without a token: %d", code)
	}
	if code, body := e.do("GET", "/admin/nothing", ""); code != 404 || body["error"] != "not_found" {
		t.Errorf("unknown path: %d %v", code, body)
	}
	if !strings.Contains(e.logs.String(), "token rejected") {
		t.Error("a rejected token must be logged")
	}
}

func TestDisabledWithoutToken(t *testing.T) {
	d := newEnv(t).d
	h := Handler(Config{DB: d, Metrics: metrics.New()})
	for _, p := range []string{"/admin/players", "/admin/"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", p, nil)
		req.Header.Set("Authorization", "Bearer ")
		h.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Errorf("%s without a configured token: %d", p, rec.Code)
		}
	}
	// /metrics and /healthz are still served.
	for _, p := range []string{"/metrics", "/healthz"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != 200 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}

func TestMetricsOpenAndHealth(t *testing.T) {
	e := newEnv(t)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil)) // without a token
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Errorf("/metrics: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Errorf("/healthz: %d %q", rec.Code, rec.Body.String())
	}
}

// ADM-1: /healthz answers without a token; a database error keeps its text in the log.
func TestHealthDatabaseErrorHidden(t *testing.T) {
	e := newEnv(t)
	_ = e.d.Close()
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != "database unreachable" {
		t.Errorf("/healthz with the database closed: %d %q", rec.Code, rec.Body.String())
	}
}

func TestValidateToken(t *testing.T) {
	if err := (Config{Token: "short"}).Validate(); err == nil {
		t.Error("a short token must be rejected")
	}
	if err := (Config{Token: testToken}).Validate(); err != nil {
		t.Error(err)
	}
	if err := (Config{}).Validate(); err != nil {
		t.Error("no token: admin disabled, not an error")
	}
}

func TestListAndSearchPlayers(t *testing.T) {
	e := newEnv(t)
	_, body := e.do("GET", "/admin/players", "")
	if body["total"].(float64) != 2 || len(body["players"].([]any)) != 2 {
		t.Fatalf("list: %v", body)
	}
	_, body = e.do("GET", "/admin/players?q=ALI", "")
	ps := body["players"].([]any)
	if len(ps) != 1 || ps[0].(map[string]any)["id"] != "P1" {
		t.Errorf("search by name: %v", body)
	}
	_, body = e.do("GET", "/admin/players?q=p2", "")
	if ps = body["players"].([]any); len(ps) != 1 || ps[0].(map[string]any)["username"] != "Bob" {
		t.Errorf("search by id: %v", body)
	}
	_, body = e.do("GET", "/admin/players?limit=1&offset=1", "")
	if ps = body["players"].([]any); len(ps) != 1 || ps[0].(map[string]any)["id"] != "P2" || body["total"].(float64) != 2 {
		t.Errorf("pagination: %v", body)
	}
	if code, body := e.do("GET", "/admin/players?limit=0", ""); code != 400 || body["error"] != "bad_parameter" {
		t.Errorf("limit=0: %d %v", code, body)
	}
}

func TestGetPlayer(t *testing.T) {
	e := newEnv(t)
	code, p := e.do("GET", "/admin/players/P1", "")
	if code != 200 || p["username"] != "Alice" || p["gems"].(float64) != 100 || p["zel"].(float64) != 5000 ||
		p["karma"].(float64) != 40 || p["level"].(float64) != 12 || p["gifts_unclaimed"].(float64) != 0 {
		t.Errorf("player: %d %v", code, p)
	}
	if code, body := e.do("GET", "/admin/players/NOPE", ""); code != 404 || body["error"] != "player_not_found" {
		t.Errorf("unknown: %d %v", code, body)
	}
}

func get(t *testing.T, e *env, id, col string) int64 {
	t.Helper()
	return must(t, e.d, "SELECT "+col+" AS v FROM user_info WHERE id = $1;", id).At(0).Int64("v")
}

func TestCurrency(t *testing.T) {
	e := newEnv(t)

	code, body := e.do("POST", "/admin/players/P1/currency",
		`{"gems":{"delta":50},"zel":{"set":123456},"karma":{"delta":-100},"reason":"test"}`)
	if code != 200 {
		t.Fatalf("code %d %v", code, body)
	}
	if get(t, e, "P1", "gems") != 150 || get(t, e, "P1", "zel") != 123456 || get(t, e, "P1", "karma") != 0 {
		t.Errorf("balances: %d %d %d", get(t, e, "P1", "gems"), get(t, e, "P1", "zel"), get(t, e, "P1", "karma"))
	}
	if after := body["after"].(map[string]any); after["gems"].(float64) != 150 || body["before"].(map[string]any)["gems"].(float64) != 100 {
		t.Errorf("response: %v", body)
	}
	// The other player has not changed.
	if get(t, e, "P2", "gems") != 100 {
		t.Error("P2 modified")
	}

	// Cap of an addition.
	e.do("POST", "/admin/players/P1/currency", `{"gems":{"delta":9900}}`)
	if get(t, e, "P1", "gems") != 9999 {
		t.Errorf("capped gems: %d", get(t, e, "P1", "gems"))
	}
	// A balance already above the cap is not lowered by an addition.
	must(t, e.d, "UPDATE user_info SET gems = 20000 WHERE id = 'P2';")
	e.do("POST", "/admin/players/P2/currency", `{"gems":{"delta":1}}`)
	if get(t, e, "P2", "gems") != 20000 {
		t.Errorf("balance above the cap: %d", get(t, e, "P2", "gems"))
	}

	for name, req := range map[string]string{
		"value out of bounds":   `{"gems":{"set":10000}}`,
		"negative value":        `{"zel":{"set":-1}}`,
		"delta out of bounds":   `{"karma":{"delta":100000000}}`,
		"neither delta nor set": `{"gems":{}}`,
		"delta and set":         `{"gems":{"delta":1,"set":1}}`,
		"nothing":               `{"reason":"x"}`,
		"unknown field":         `{"gem":{"delta":1}}`,
		"invalid JSON":          `{`,
		"two objects":           `{"gems":{"delta":1}} {}`,
		"double half":           `{"gems":{"delta":1},"zel":{"set":-5}}`,
	} {
		before := get(t, e, "P1", "gems")
		code, body := e.do("POST", "/admin/players/P1/currency", req)
		if code != 400 {
			t.Errorf("%s: code %d %v", name, code, body)
		}
		if get(t, e, "P1", "gems") != before {
			t.Errorf("%s: a rejected request modified the database (transaction not rolled back)", name)
		}
	}
	if code, _ := e.do("POST", "/admin/players/NOPE/currency", `{"gems":{"delta":1}}`); code != 404 {
		t.Errorf("unknown player: %d", code)
	}

	// Log: who, what, player, values.
	logs := e.logs.String()
	for _, want := range []string{"admin: write", "action=players.currencies.update", "player=P1", "actor=sam", "ip=10.1.2.3", `\"reason\":\"test\"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("log without %q:\n%s", want, logs)
		}
	}
}

func TestGifts(t *testing.T) {
	e := newEnv(t)

	code, body := e.do("POST", "/admin/players/P1/gifts", `{"type":"gems","count":50,"description":"Excuses"}`)
	if code != 201 || body["present_id"].(float64) < 1 {
		t.Fatalf("gift: %d %v", code, body)
	}
	code, _ = e.do("POST", "/admin/players/P1/gifts", `{"type":"unit","id":"10017"}`)
	if code != 201 {
		t.Fatalf("unit gift: %d", code)
	}
	code, body = e.do("POST", "/admin/players/P1/gifts", `{"type":"item","id":"20000","count":3}`)
	if code != 201 {
		t.Fatalf("item gift: %d %v", code, body)
	}

	// The rows are those PresentList reads: unclaimed, in the player's name.
	rows := must(t, e.d, "SELECT present_type, target_id, target_cnt, description, is_receipt, present_date, receipt_type"+
		" FROM user_presents WHERE user_id = 'P1' ORDER BY present_id;")
	if rows.Len() != 3 {
		t.Fatalf("%d gifts in the database", rows.Len())
	}
	r0, r1, r2 := rows.At(0), rows.At(1), rows.At(2)
	if r0.Int32("present_type") != 8 || r0.String("target_id") != "" || r0.Int32("target_cnt") != 50 ||
		r0.String("description") != "Excuses" || r0.Int32("is_receipt") != 0 || r0.Int64("present_date") == 0 {
		t.Errorf("gems: type %d id %q n %d", r0.Int32("present_type"), r0.String("target_id"), r0.Int32("target_cnt"))
	}
	if r1.Int32("present_type") != 6 || r1.String("target_id") != "10017" || r1.String("description") != defaultGiftText {
		t.Errorf("unit: %d %q %q", r1.Int32("present_type"), r1.String("target_id"), r1.String("description"))
	}
	if r2.Int32("present_type") != 4 || r2.Int32("target_cnt") != 3 {
		t.Errorf("item: %d x%d", r2.Int32("present_type"), r2.Int32("target_cnt"))
	}
	// Nothing is paid out until the player has claimed.
	if get(t, e, "P1", "gems") != 100 {
		t.Error("gems must not change before PresentReceipt")
	}

	_, list := e.do("GET", "/admin/players/P1/gifts", "")
	gifts := list["gifts"].([]any)
	if len(gifts) != 3 || gifts[0].(map[string]any)["type"] != "item" || gifts[0].(map[string]any)["claimed"] != false {
		t.Errorf("list: %v", list)
	}
	if _, p := e.do("GET", "/admin/players/P1", ""); p["gifts_unclaimed"].(float64) != 3 {
		t.Errorf("gifts_unclaimed: %v", p["gifts_unclaimed"])
	}

	// Removal of an unclaimed gift, rejection for a claimed one or another player's.
	pid := int64(gifts[2].(map[string]any)["present_id"].(float64))
	if code, _ := e.do("DELETE", "/admin/players/P2/gifts/"+itoa(pid), ""); code != 404 {
		t.Errorf("gift of another player: %d", code)
	}
	if code, _ := e.do("DELETE", "/admin/players/P1/gifts/"+itoa(pid), ""); code != 200 {
		t.Errorf("withdrawal: %d", code)
	}
	if code, _ := e.do("DELETE", "/admin/players/P1/gifts/"+itoa(pid), ""); code != 404 {
		t.Errorf("second removal: %d", code)
	}
	must(t, e.d, "UPDATE user_presents SET is_receipt = 1 WHERE present_id = $1;", int64(gifts[1].(map[string]any)["present_id"].(float64)))
	if code, body := e.do("DELETE", "/admin/players/P1/gifts/"+itoa(int64(gifts[1].(map[string]any)["present_id"].(float64))), ""); code != 409 {
		t.Errorf("claimed gift: %d %v", code, body)
	}

	for name, req := range map[string]string{
		"unknown type":               `{"type":"dragon"}`,
		"no type":                    `{}`,
		"missing id":                 `{"type":"unit"}`,
		"non-numeric id":             `{"type":"item","id":"abc"}`,
		"superfluous id":             `{"type":"gems","id":"1"}`,
		"zero quantity":              `{"type":"gems","count":0}`,
		"excessive quantity":         `{"type":"gems","count":10000}`,
		"extra_skill outside a unit": `{"type":"gems","extra_skill":3}`,
		"unknown field":              `{"type":"gems","qty":1}`,
	} {
		if code, body := e.do("POST", "/admin/players/P1/gifts", req); code != 400 {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	if code, _ := e.do("POST", "/admin/players/NOPE/gifts", `{"type":"gems"}`); code != 404 {
		t.Errorf("unknown player: %d", code)
	}
	if n := must(t, e.d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P2';").At(0).Int64("n"); n != 0 {
		t.Errorf("P2 has %d gifts", n)
	}
	if !strings.Contains(e.logs.String(), "action=players.gift.send") {
		t.Errorf("log without the gift action:\n%s", e.logs.String())
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestBanners(t *testing.T) {
	e := newEnv(t)
	code, body := e.do("GET", "/admin/banners", "")
	if code != 200 {
		t.Fatalf("code %d", code)
	}
	if _, ok := body["static_tiles"]; !ok || body["rotation_active"] == nil || body["now"] == nil {
		t.Errorf("banners: %v", body)
	}
}

func TestServeShutdown(t *testing.T) {
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- Serve(cctx, "127.0.0.1:0", http.NotFoundHandler(), nil) }()
	cancel()
	if err := <-done; err != nil && err != http.ErrServerClosed {
		t.Errorf("shutdown: %v", err)
	}
	if err := Serve(ctx, "", nil, nil); err != nil {
		t.Errorf("empty listener: %v", err)
	}
}
