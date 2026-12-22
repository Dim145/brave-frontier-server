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
	// The form names the kinds in words, and one only is preselected.
	if !strings.Contains(body, `<option value="event" selected>Event</option>`) ||
		!strings.Contains(body, `<option value="raid">Raid</option>`) || strings.Count(body, " selected>") != 1 {
		t.Error("kind select: the event kind must be the only preselected option")
	}
	if !strings.Contains(body, "1 player has registered a phone. 1 would get this notification now.") {
		t.Error("the audience is missing")
	}
	// Another page fills the form through the address.
	if _, body, _ := do(http.MethodGet, "/notifications?title=Gate&text=Come+%3Cb%3E&category=gift", nil); !strings.Contains(body, `value="Gate"`) ||
		!strings.Contains(body, ">Come &lt;b&gt;</textarea>") || !strings.Contains(body, `<option value="gift" selected>`) {
		t.Error("prefilled form")
	}
	csrf = regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(body)[1]
	send := url.Values{"csrf": {csrf}, "to": {"one"}, "player": {"u1"}, "category": {"serveur"}, "title": {"Test"}, "text": {"Hello"}}
	if code, _, loc := do(http.MethodPost, "/notifications/send", send); code != http.StatusSeeOther || !strings.Contains(loc, "done=sent") {
		t.Fatalf("test: %d %s", code, loc)
	}
	if _, body, _ := do(http.MethodGet, "/notifications?done=sent&queued=1&in_game=2", nil); !strings.Contains(body, "1 phone is being notified") ||
		!strings.Contains(body, "2 players are in the game: not disturbed") {
		t.Error("receipt")
	}
	// What was sent is offered to the news, and the form starts afresh.
	if _, body, _ := do(http.MethodGet, "/notifications?done=sent&queued=1&title=Gate&text=Come&category=gift", nil); !strings.Contains(body,
		`href="/news/announce?category=gift&amp;text=Come&amp;title=Gate"`) || strings.Contains(body, `value="Gate"`) {
		t.Error("receipt: no link to the announcement, or the form still filled")
	}
	// The check sends nothing: the sentence, then a test to one player.
	send.Set("op", "check")
	send.Set("to", "all")
	if code, body, _ := do(http.MethodPost, "/notifications/send", send); code != 200 || !strings.Contains(body, "goes at once to the phone of 1 player") ||
		!strings.Contains(body, "Send to 1 player") || !strings.Contains(body, "Send me a test first") {
		t.Errorf("check: %d", code)
	}
	send.Set("op", "test")
	if code, body, _ := do(http.MethodPost, "/notifications/send", send); code != http.StatusUnprocessableEntity || !strings.Contains(body, "Pick the player who gets the test") {
		t.Errorf("test without a player: %d", code)
	}
	send.Set("test", "u1")
	if code, body, _ := do(http.MethodPost, "/notifications/send", send); code != 200 || !strings.Contains(body, "The test is on its way") {
		t.Errorf("test: %d", code)
	}
	send.Set("op", "edit")
	if code, body, _ := do(http.MethodPost, "/notifications/send", send); code != 200 || !strings.Contains(body, ">Hello</textarea>") {
		t.Errorf("back to the form: %d", code)
	}
	send.Del("op")
	send.Del("test")
	send.Set("to", "one")
	// A refusal shows the form again, with what was typed.
	refused := func(name, want string) string {
		t.Helper()
		code, body, _ := do(http.MethodPost, "/notifications/send", send)
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, want) || !strings.Contains(body, ">Hello</textarea>") ||
			!strings.Contains(body, `name="title" maxlength="80" value="Test"`) {
			t.Fatalf("%s: %d", name, code)
		}
		return body
	}
	send.Set("player", "")
	refused("one player, none given", "pick the player")
	send.Set("player", "nobody")
	if body := refused("unknown player", "Unknown player."); !strings.Contains(body, `value="nobody"`) {
		t.Error("unknown player: the typed id is lost")
	}
	send.Del("to")
	refused("no recipient", "Pick the recipient")
	send.Set("to", "all")
	send.Set("player", "")
	if body := refused("send to all without confirmation", "check it first"); !strings.Contains(body, `name="to" value="all" required checked`) ||
		!strings.Contains(body, "All registered players (1)") || !strings.Contains(body, `<option value="server" selected>`) {
		t.Error("send to all without confirmation: recipient, number or category lost")
	}
	if code, _, loc := do(http.MethodGet, "/notifications/send", nil); code != http.StatusSeeOther || loc != "/notifications" {
		t.Errorf("form address opened: %d %s", code, loc)
	}
	send.Set("confirm", "1")
	// To every phone: the password again when it was entered too long ago (the sign of its
	// time is flipped, then put back).
	flip := func() {
		t.Helper()
		if _, err := d.Exec(t.Context(), "UPDATE admin_sessions SET reauth_at = -reauth_at;"); err != nil {
			t.Fatal(err)
		}
	}
	flip()
	if code, _, loc := do(http.MethodPost, "/notifications/send", send); code != http.StatusSeeOther || !strings.HasPrefix(loc, "/reauth") {
		t.Fatalf("send to all without re-entering the password: %d %s", code, loc)
	}
	flip()
	if _, _, loc := do(http.MethodPost, "/notifications/send", send); !strings.Contains(loc, "done=sent") {
		t.Fatalf("send to all: %s", loc)
	}
	send.Set("category", "unknown")
	refused("unknown category", "Not sent")
	for i := 0; i < 200 && sent.Load() < 3; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if sent.Load() != 3 {
		t.Fatalf("%d sends received by ntfy, want 3", sent.Load())
	}
}
