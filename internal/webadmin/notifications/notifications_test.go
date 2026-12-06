package notifications

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/push"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() { audit.SetLogger(quiet) }

// TestNotificationsAdmin checks the page disabled, then active (state, registered players),
// the test send to one player, the send to all rejected without the confirmation checkbox,
// then accepted.
func TestNotificationsAdmin(t *testing.T) {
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
	if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ('u1', 'g1', '', 'Hero');"); err != nil {
		t.Fatal(err)
	}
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

	var sent atomic.Int64
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			_, _ = w.Write([]byte(`{"healthy":true}`))
			return
		}
		sent.Add(1)
	}))
	t.Cleanup(ntfy.Close)
	pub, priv, _ := push.GenerateVAPID()
	svc, err := push.New(push.Config{PublicURL: "https://ntfy.example.org", InternalURL: ntfy.URL, VAPIDPublic: pub,
		VAPIDPrivate: priv, Subject: "https://bf.example.org"}, d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	svc.Start(c)
	var active atomic.Bool

	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet,
		Modules: []webadmin.Module{Module(Config{Engine: eng, Log: quiet, Service: func() *push.Service {
			if active.Load() {
				return svc
			}
			return nil
		}})}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, path string, form url.Values) (int, string, string) {
		t.Helper()
		var req *http.Request
		if method == http.MethodPost {
			req, _ = http.NewRequest(method, ts.URL+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req, _ = http.NewRequest(method, ts.URL+path, nil)
		}
		res, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Header.Get("Location")
	}
	if code, _, _ := do(http.MethodPost, "/login", url.Values{"login": {"admin"}, "password": {pw}}); code != http.StatusSeeOther {
		t.Fatalf("login: %d", code)
	}
	_, page, _ := do(http.MethodGet, "/password", nil)
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page)[1]
	if code, _, _ := do(http.MethodPost, "/password", url.Values{"csrf": {csrf}, "new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); code != http.StatusSeeOther {
		t.Fatalf("forced change: %d", code)
	}

	if code, body, _ := do(http.MethodGet, "/notifications", nil); code != 200 || !strings.Contains(body, "Module disabled") {
		t.Fatalf("disabled page: %d", code)
	}
	active.Store(true)
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth16 := make([]byte, 16)
	_, _ = rand.Read(auth16)
	b := base64.RawURLEncoding
	u, _ := url.Parse("https://ntfy.example.org")
	raw := "up1|https://ntfy.example.org/upAdminTest01|" + b.EncodeToString(ua.PublicKey().Bytes()) + "|" + b.EncodeToString(auth16) + "|31"
	if _, err := push.Register(ctx, d, "u1", raw, u, 1); err != nil {
		t.Fatal(err)
	}
	code, body, _ := do(http.MethodGet, "/notifications", nil)
	if code != 200 || !strings.Contains(body, "reachable") || !strings.Contains(body, "Hero") || strings.Contains(body, "upAdminTest01") {
		t.Fatalf("active page: %d (the address must never appear)", code)
	}
	if strings.Contains(body, " style=") {
		t.Error("inline style")
	}
	// The form offers the categories under their Go names and preselects the server one.
	if !strings.Contains(body, `<option value="server" selected>server</option>`) ||
		!strings.Contains(body, `<option value="raid">raid</option>`) || strings.Count(body, " selected>") != 1 {
		t.Error("category select: the server category must be the only preselected option")
	}
	csrf = regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(body)[1]
	send := url.Values{"csrf": {csrf}, "player": {"u1"}, "category": {"serveur"}, "title": {"Test"}, "text": {"Hello"}}
	if code, _, loc := do(http.MethodPost, "/notifications/send", send); code != http.StatusSeeOther || !strings.Contains(loc, "done=sent") {
		t.Fatalf("test: %d %s", code, loc)
	}
	send.Set("player", "")
	if _, _, loc := do(http.MethodPost, "/notifications/send", send); !strings.Contains(loc, "done=confirm") {
		t.Fatalf("send to all without confirmation: %s", loc)
	}
	send.Set("confirm", "1")
	if _, _, loc := do(http.MethodPost, "/notifications/send", send); !strings.Contains(loc, "done=sent") {
		t.Fatalf("send to all: %s", loc)
	}
	send.Set("category", "unknown")
	if _, _, loc := do(http.MethodPost, "/notifications/send", send); !strings.Contains(loc, "done=rejected") {
		t.Fatalf("unknown category: %s", loc)
	}
	for i := 0; i < 200 && sent.Load() < 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if sent.Load() != 2 {
		t.Fatalf("%d sends received by ntfy, want 2", sent.Load())
	}
}
