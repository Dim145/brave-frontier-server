package guildraids

import (
	"context"
	"errors"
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
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() { audit.SetLogger(quiet) }

// TestGuildRaidsAdmin checks the guild raids page, a season scheduled by the generator
// (rejected first, then accepted), its page, its opponent, its removal; reloading the data.
func TestGuildRaidsAdmin(t *testing.T) {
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
	c := &guildraid.Content{}
	c.Raid.Maps = []guildraid.Map{{ID: 801}}
	c.Raid.RoundRewards = []guildraid.RoundReward{{MaxRank: 1, Gems: 20}}
	guildraid.SetContent(c)
	t.Cleanup(func() { guildraid.SetContent(nil) })

	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet,
		Modules: []webadmin.Module{Module(Config{Engine: eng, DB: d, Log: quiet, Now: now})}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, path string, form url.Values) (int, string) {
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
		return res.StatusCode, string(b)
	}
	if code, _ := do(http.MethodPost, "/login", url.Values{"login": {"admin"}, "password": {pw}}); code != http.StatusSeeOther {
		t.Fatalf("login: %d", code)
	}
	_, page := do(http.MethodGet, "/password", nil)
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page)[1]
	if code, _ := do(http.MethodPost, "/password", url.Values{"csrf": {csrf}, "new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); code != http.StatusSeeOther {
		t.Fatalf("forced change: %d", code)
	}
	_, page = do(http.MethodGet, "/guild-raids", nil)
	csrf = regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page)[1]
	clean := func(name, body string) {
		t.Helper()
		if strings.Contains(body, " style=") || regexp.MustCompile(`<script[^>]*>`).FindString(strings.ReplaceAll(body, `<script type="module" src=`, "")) != "" {
			t.Errorf("%s: inline style or script", name)
		}
	}

	code, body := do(http.MethodGet, "/guild-raids", nil)
	if code != 200 || !strings.Contains(body, "No season is scheduled") || !strings.Contains(body, "New season") {
		t.Fatalf("empty page: %d", code)
	}
	clean("page", body)
	code, body = do(http.MethodGet, "/guild-raids/season/new", nil)
	if code != 200 || !strings.Contains(body, `value="1"`) || !strings.Contains(body, `name="map" value="801" checked`) || !strings.Contains(body, "First guild") || !strings.Contains(body, "20 gems") {
		t.Errorf("first step: %d\n%s", code, body)
	}
	clean("first step", body)
	// The second step fills a ready-made season; its fields can be changed and read back.
	code, body = do(http.MethodGet, "/guild-raids/season/when?id=1&map=801&ghost=0&preset=weekend", nil)
	for _, id := range []string{"rounds", "match_count", "preparation", "battle", "results"} { // every field is filled
		if strings.Contains(body, `id="`+id+`" name="`+id+`" type="number" value=""`) || strings.Contains(body, `id="`+id+`" name="`+id+`" type="text" value=""`) || !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("model: field %s is empty", id)
		}
	}
	if code != 200 || !strings.Contains(body, `value="2027-01-16T00:00"`) || !strings.Contains(body, "for <strong>2 matches</strong>") || !strings.Contains(body, `aria-current="true"`) {
		t.Errorf("second step: %d\n%s", code, body)
	}
	clean("second step", body)
	fields := url.Values{"id": {"1"}, "map": {"801"}, "ghost": {"0"}, "start": {"2027-01-16T08:00"}, "rounds": {"0"}, "match_count": {"1"},
		"preparation": {"24"}, "close": {"1"}, "battle": {"5"}, "countdown": {"1"}, "rest": {"0"}, "results": {"48"}}
	if code, body = do(http.MethodGet, "/guild-raids/season/check?"+fields.Encode(), nil); code != http.StatusUnprocessableEntity || !strings.Contains(body, "error(s)") {
		t.Errorf("check with rounds at 0: %d", code)
	}
	fields.Set("rounds", "2")
	code, body = do(http.MethodGet, "/guild-raids/season/check?"+fields.Encode(), nil)
	if code != 200 || !strings.Contains(body, "Schedule the season") || !strings.Contains(body, "4 of 5") || !strings.Contains(body, "switched off") {
		t.Errorf("last step, mode off: %d\n%s", code, body)
	}
	clean("last step", body)

	form := url.Values{"csrf": {csrf}, "id": {"1"}, "map": {"802"}, "start": {"2027-01-16T08:00"}, "rounds": {"2"}, "match_count": {"1"},
		"preparation": {"24"}, "close": {"1"}, "battle": {"5"}, "countdown": {"1"}, "rest": {"0"}, "results": {"48"}}
	if code, body = do(http.MethodPost, "/guild-raids/season", form); code != http.StatusUnprocessableEntity || !strings.Contains(body, "Map missing") {
		t.Errorf("unknown map: %d", code)
	}
	form.Set("map", "801")
	form.Set("rounds", "0")
	if code, body = do(http.MethodPost, "/guild-raids/season", form); code != http.StatusUnprocessableEntity || !strings.Contains(body, "error(s)") {
		t.Errorf("rounds at 0: %d", code)
	}
	form.Set("rounds", "2")
	if code, _ = do(http.MethodPost, "/guild-raids/season", form); code != http.StatusSeeOther {
		t.Fatalf("scheduling: %d", code)
	}
	seasons, err := guildraid.LoadSeasons(ctx, d)
	if err != nil || len(seasons) != 1 || len(seasons[0].Rounds) != 2 || seasons[0].GhostOnly {
		t.Fatalf("seasons = %+v, %v", seasons, err)
	}
	if code, _ = do(http.MethodPost, "/guild-raids/season", form); code != http.StatusUnprocessableEntity {
		t.Errorf("duplicate season: %d", code)
	}
	// The creation checks and writes together: a second one of the same number, arrived between
	// the check of a request and its write, is refused and leaves the first as it is.
	if err := guildraid.CreateSeason(ctx, d, seasons[0]); !errors.Is(err, guildraid.ErrSeasonExists) {
		t.Fatalf("second creation of season %d: %v", seasons[0].ID, err)
	}
	if again, err := guildraid.LoadSeasons(ctx, d); err != nil || len(again) != 1 || len(again[0].Rounds) != 2 {
		t.Fatalf("the refused creation changed the season: %+v, %v", again, err)
	}
	code, body = do(http.MethodGet, "/guild-raids/season/1/scheduled", nil)
	if code != 200 || !strings.Contains(body, "Season scheduled.") || !strings.Contains(body, "And now?") || !strings.Contains(body, "Gather&#43;your&#43;guild") || !strings.Contains(body, `href="/notifications?`) {
		t.Errorf("after the write: %d", code)
	}
	clean("after the write", body)
	if code, body = do(http.MethodGet, "/guild-raids/season/check?"+fields.Encode(), nil); code != 200 || !strings.Contains(body, "already exists") || strings.Contains(body, "Schedule the season") {
		t.Errorf("number taken: %d", code)
	}
	code, body = do(http.MethodGet, "/guild-raids", nil)
	if !strings.Contains(body, "Season 1 opens on") || !strings.Contains(body, "the mode is off") || !strings.Contains(body, `href="/guild-raids/season/1"`) {
		t.Errorf("list after scheduling: %d", code)
	}
	code, body = do(http.MethodGet, "/guild-raids/season/1", nil)
	if code != 200 || !strings.Contains(body, "2-1") || !strings.Contains(body, "Ghost only") || !strings.Contains(body, "Remove season 1") {
		t.Errorf("season page: %d", code)
	}
	clean("season", body)
	if code, _ = do(http.MethodPost, "/guild-raids/season/1/opponent", url.Values{"csrf": {csrf}, "ghost": {"1"}}); code != http.StatusSeeOther {
		t.Errorf("opponent: %d", code)
	}
	if seasons, _ = guildraid.LoadSeasons(ctx, d); !seasons[0].GhostOnly {
		t.Error("season not switched to ghost")
	}
	if code, _ = do(http.MethodGet, "/guild-raids/season/9", nil); code != http.StatusNotFound {
		t.Errorf("unknown season: %d", code)
	}
	if code, _ = do(http.MethodPost, "/guild-raids/data/reload", url.Values{"csrf": {csrf}}); code != http.StatusSeeOther {
		t.Errorf("reload: %d", code)
	}
	if code, _ = do(http.MethodPost, "/guild-raids/season/1/delete", url.Values{"csrf": {csrf}}); code != http.StatusSeeOther {
		t.Errorf("removal: %d", code)
	}
	if seasons, _ = guildraid.LoadSeasons(ctx, d); len(seasons) != 0 {
		t.Errorf("seasons after the removal = %+v", seasons)
	}
}
