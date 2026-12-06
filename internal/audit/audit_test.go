package audit

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
)

var ctx = context.Background()

func init() { SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil))) }

func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"))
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

func TestRedact(t *testing.T) {
	in := map[string]any{"login": "sam", "password": "hunter2", "new_password": "x", "Token": "abc",
		"nested": map[string]any{"password_hash": "pbkdf2$…", "ok": 1}, "list": []any{map[string]any{"csrf": "t"}}}
	out := Redact(in).(map[string]any)
	if out["login"] != "sam" || out["password"] != "***" || out["new_password"] != "***" || out["Token"] != "***" {
		t.Fatalf("masking: %v", out)
	}
	if n := out["nested"].(map[string]any); n["password_hash"] != "***" || n["ok"] != 1 {
		t.Fatalf("nested masking: %v", n)
	}
	if l := out["list"].([]any)[0].(map[string]any); l["csrf"] != "***" {
		t.Fatalf("masking in a list: %v", l)
	}
	type secretStruct struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	s := Redact(secretStruct{Name: "a", Password: "b"}).(map[string]any)
	if s["password"] != "***" || s["name"] != "a" {
		t.Fatalf("structure: %v", s)
	}
}

func TestWriteListFilter(t *testing.T) {
	d := testDB(t)
	base := time.Unix(1_800_000_000, 0)
	tick := base
	SetClock(func() time.Time { return tick })
	defer SetClock(nil)
	write := func(e Entry) int64 {
		t.Helper()
		id, err := Write(ctx, d, e)
		if err != nil || id <= 0 {
			t.Fatalf("Write: %d %v", id, err)
		}
		tick = tick.Add(time.Hour)
		return id
	}
	write(Entry{ActorKind: ActorAdmin, ActorName: "sam", Action: "auth.login", Summary: "ok"})
	write(Entry{ActorKind: ActorAdmin, ActorName: "sam", Action: "accounts.create", TargetKind: "account", TargetID: "2",
		After: map[string]any{"login": "bob", "password": "secret!"}})
	write(Entry{ActorKind: ActorAdmin, ActorName: "bob", Action: "accounts.role.update", TargetKind: "account", TargetID: "2", Result: ResultRefused,
		Error: "last owner"})
	id4 := write(Entry{ActorKind: ActorCLI, Action: "accounts.password.recover", TargetKind: "account", TargetID: "1",
		Summary: strings.Repeat("é", 2000)})
	write(Entry{ActorKind: ActorSystem, Action: "accountsx", Summary: "not an account domain"})

	count := func(f Filter) int64 {
		n, err := Count(ctx, d, f)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(Filter{}); n != 5 {
		t.Fatalf("total %d", n)
	}
	if n := count(Filter{Actor: "sam"}); n != 2 {
		t.Fatalf("by actor %d", n)
	}
	if n := count(Filter{Action: "accounts"}); n != 3 { // domain: accounts.* (not accountsx)
		t.Fatalf("by domain %d", n)
	}
	if n := count(Filter{Action: "accounts.role.update"}); n != 1 {
		t.Fatalf("by action %d", n)
	}
	if n := count(Filter{TargetKind: "account", TargetID: "2"}); n != 2 {
		t.Fatalf("by target %d", n)
	}
	if n := count(Filter{Result: ResultRefused}); n != 1 {
		t.Fatalf("by result %d", n)
	}
	if n := count(Filter{From: base.Unix() + 3600, To: base.Unix() + 3*3600}); n != 2 {
		t.Fatalf("by period %d", n)
	}
	recs, err := List(ctx, d, Filter{Limit: 2})
	if err != nil || len(recs) != 2 || recs[0].Action != "accountsx" || recs[1].ID != id4 {
		t.Fatalf("most recent first: %+v %v", recs, err)
	}
	page2, _ := List(ctx, d, Filter{Limit: 2, Offset: 2})
	if len(page2) != 2 || page2[0].Action != "accounts.role.update" {
		t.Fatalf("page 2: %+v", page2)
	}
	// The password of an after is masked; the overlong summary is cut.
	created, _ := List(ctx, d, Filter{Action: "accounts.create"})
	if strings.Contains(created[0].AfterJSON, "secret!") || !strings.Contains(created[0].AfterJSON, `"***"`) {
		t.Fatalf("after: %s", created[0].AfterJSON)
	}
	r4, _ := Get(ctx, d, id4)
	if r4 == nil || len(r4.Summary) > maxSummary+len("…") || !strings.HasSuffix(r4.Summary, "…") {
		t.Fatalf("truncated summary: %d", len(r4.Summary))
	}
	if r, _ := Get(ctx, d, 999); r != nil {
		t.Fatal("missing entry")
	}
	// Purge of old entries.
	n, err := Purge(ctx, d, base.Unix()+2*3600)
	if err != nil || n != 2 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if n := count(Filter{}); n != 3 {
		t.Fatalf("after the purge: %d", n)
	}
}

func TestTruncatedJSON(t *testing.T) {
	d := testDB(t)
	big := map[string]any{"data": strings.Repeat("x", MaxJSON+10)}
	id, err := Write(ctx, d, Entry{ActorKind: ActorSystem, Action: "test.big", After: big})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := Get(ctx, d, id)
	if !strings.Contains(r.AfterJSON, `{"truncated":true,"size":`) || len(r.AfterJSON) > 100 {
		t.Fatalf("truncated JSON: %s", r.AfterJSON[:min(80, len(r.AfterJSON))])
	}
}

func TestClipControlChars(t *testing.T) {
	if got := clip("a\x00b\nc", 100, false); got != "a b c" {
		t.Fatalf("%q", got)
	}
	if got := clip("a\nb", 100, true); got != "a\nb" {
		t.Fatalf("%q", got)
	}
}
