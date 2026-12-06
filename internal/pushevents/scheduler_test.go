package pushevents

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/push"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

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

func exec(t *testing.T, d db.Database, q string, args ...any) {
	t.Helper()
	if _, err := d.Exec(ctx, q, args...); err != nil {
		t.Fatalf("%s : %v", q, err)
	}
}

// ntfy is a test ntfy that counts the sends per topic.
type ntfy struct {
	mu  sync.Mutex
	got map[string]int
}

func (n *ntfy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	n.got[r.URL.Path]++
	n.mu.Unlock()
}

func (n *ntfy) count(path string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.got[path]
}

func service(t *testing.T, d *db.DB) (*push.Service, *ntfy) {
	t.Helper()
	fake := &ntfy{got: map[string]int{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	pub, priv, _ := push.GenerateVAPID()
	s, err := push.New(push.Config{PublicURL: "https://ntfy.example.org", InternalURL: srv.URL, VAPIDPublic: pub,
		VAPIDPrivate: priv, Subject: "https://bf.example.org", PlayerHourly: 100}, d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	s.Start(c)
	return s, fake
}

func register(t *testing.T, d *db.DB, user, topic string) {
	t.Helper()
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	b := base64.RawURLEncoding
	raw := "up1|https://ntfy.example.org/" + topic + "|" + b.EncodeToString(ua.PublicKey().Bytes()) + "|" + b.EncodeToString(auth) + "|31"
	u, _ := url.Parse("https://ntfy.example.org")
	if _, err := push.Register(ctx, d, user, raw, u, 1); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("attente : " + what)
}

func TestWeekAnnouncedOnceInItsWindow(t *testing.T) {
	d := testDB(t)
	s, fake := service(t, d)
	register(t, d, "u1", "upWeekPlayer01")
	p := New(s, quiet)
	start := gme.GameWeekStart(gme.GameWeekAt(1_800_000_000))

	if err := p.Tick(ctx, start-60); err != nil { // the week before, well after its start
		t.Fatal(err)
	}
	if err := p.Tick(ctx, start+120); err != nil {
		t.Fatal(err)
	}
	if err := p.Tick(ctx, start+600); err != nil { // already announced
		t.Fatal(err)
	}
	waitFor(t, "an announcement", func() bool { return fake.count("/upWeekPlayer01") == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := fake.count("/upWeekPlayer01"); n != 1 {
		t.Fatalf("%d annonces de la semaine", n)
	}
	// Server stopped during Monday: more than 30 min late, nothing.
	next := gme.GameWeekStart(gme.GameWeekAt(start) + 1)
	if err := p.Tick(ctx, next+Late+1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := fake.count("/upWeekPlayer01"); n != 1 {
		t.Fatalf("late announcement sent: %d", n)
	}
}

func TestRaidBattleAndRewards(t *testing.T) {
	d := testDB(t)
	s, fake := service(t, d)
	for _, u := range []string{"m1", "m2", "x1"} {
		register(t, d, u, "upRaid"+u+"000000")
	}
	const t0 = int64(1_900_000_000)
	exec(t, d, "INSERT INTO guild_raid_seasons(id, map_id, result_end, end_at) VALUES(1, 1, $1, $2);", t0+90000, t0+100000)
	exec(t, d, "INSERT INTO guild_raid_rounds(season_id, round_id, match_id, prep_start, prep_end, battle_start, battle_end, consolidation_end)"+
		" VALUES(1, 1, 1, $1, $2, $3, $4, $5);", t0, t0+1000, t0+2000, t0+5000, t0+6000)
	exec(t, d, "INSERT INTO user_guild_members(guild_id, member_id) VALUES(7, 'm1'), (7, 'm2'), (8, 'x1');")
	exec(t, d, "INSERT INTO guild_raid_rooms(id, guild_id, season_id, round_id, match_id, difficulty, master_user_id) VALUES(70, 7, 1, 1, 1, 1, 'm1');")
	exec(t, d, "INSERT INTO guild_raid_room_members(room_id, user_id) VALUES(70, 'm1');")
	p := New(s, quiet)
	for _, now := range []int64{t0 + 1999, t0 + 2001, t0 + 2100, t0 + 6001, t0 + 6100} {
		if err := p.Tick(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	// Battle: all of guild 7 (m1, m2), not guild 8; rewards: m1 only (he played).
	waitFor(t, "sends", func() bool { return fake.count("/upRaidm1000000") == 2 && fake.count("/upRaidm2000000") == 1 })
	time.Sleep(50 * time.Millisecond)
	if fake.count("/upRaidx1000000") != 0 || fake.count("/upRaidm2000000") != 1 || fake.count("/upRaidm1000000") != 2 {
		t.Fatalf("sends: %v", fake.got)
	}
}
