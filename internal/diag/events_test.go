package diag

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

const twoEvents = `{"about":"","first_week":"2026-10-26","grace_seconds":900,"pool":[` +
	`{"name":"Gods","token":48,"payouts":[{"mission":1,"amount":5,"mode":"each"}],"offers":[{"id":"g1","token_id":48,"name":"Cure","price":10,"limit":1,"reward_type":4,"target_id":20000,"quantity":1}]},` +
	`{"name":"Summer","token":50,"payouts":[],"offers":[]}]}`

// eventFixture: week 0 of the rotation is Gods; the present is a week of Gods or Summer
// depending on the parity, returned as the week of Gods to look at.
func eventFixture(t *testing.T) (*fixture, int64) {
	e := newFixture(t)
	write(t, filepath.Join(e.dir, "archive/event_rotation.json"), twoEvents)
	write(t, filepath.Join(e.dir, "archive/event_exchange.json"), `[]`)
	snap := catalog.Build(catalog.Sources{Now: func() time.Time { return now },
		Items:    []packets.ItemMst{{ID: 20000, Name: "Cure"}},
		Areas:    []packets.AreaMst{{AreaID: 100, Name: "Vortex", LandID: 1}},
		Dungeons: []packets.DungeonMst{{DungeonID: 1000, Name: "Metal Parade", AreaID: 100}},
		Missions: []packets.MissionMst{{ID: 1, NameKey: "Metal 1", AreaID: 100, DungeonID: 1000}},
		Tokens:   []packets.EventTokenInfo{{TokenID: 48, Name: "Valiant Medal"}, {TokenID: 50, Name: "Shell"}},
	})
	e.cfg.Catalog = func() *catalog.Snapshot { return snap }
	e.s = New(e.cfg)
	week := gme.GameWeekAt(now.Unix())
	st, err := e.s.rotation()
	if err != nil {
		t.Fatal(err)
	}
	if ev := eventOf(&st.Rotation, week); ev == nil || ev.Name != "Gods" {
		week++
	}
	return e, week
}

func pointOf(t *testing.T, f EventFolder, code string) EventPoint {
	t.Helper()
	i := slices.IndexFunc(f.Points, func(p EventPoint) bool { return p.Code == code })
	if i < 0 {
		t.Fatalf("point %s missing: %+v", code, f.Points)
	}
	return f.Points[i]
}

func TestEventFolder(t *testing.T) {
	e, week := eventFixture(t)
	folder := func(w int64) EventFolder {
		t.Helper()
		f, err := e.s.EventFolder(ctx, w, now)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	f := folder(week)
	if f.Name != "Gods" || f.Token.Name != "Valiant Medal" || f.Summary != "3 of 6" || f.Ready || len(f.Dungeons) != 1 || f.Dungeons[0].Open != 1 {
		t.Fatalf("folder: %+v", f)
	}
	if p := pointOf(t, f, PointToken); p.State != CheckFailed || p.Facts.Reason != "no_picture" {
		t.Errorf("token without picture: %+v", p)
	}
	// The picture, a gift and a piece of news: complete.
	e.files["mytown_top/event_token_0048_item_icon.png"] = true
	c := e.campaign("Weekly", 5, int64(f.End)-3600, "")
	if _, err := e.core.ScheduleCampaign(ctx, actor, c.ID, true); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.root, "news/posts.json"), `{"page":{"title":"News","css":"","empty":""},"posts":[{"id":1,"title":"Gods are back","body":"x","html":"","start":"","end":"","priority":0,"published":""}]}`)
	if f = folder(week); f.Summary != "6 of 6" || !f.Ready || f.Gifts[0].Name != "Weekly" || f.News[0].Name != "Gods are back" {
		t.Errorf("complete folder: %+v", f)
	}

	// The windows of the dungeon do not close an event week (X35); a window of the mission does.
	past := now.Unix() - 1
	e.rules = &forge.RulesSnapshot{Schedules: []forge.ScheduleRule{{ID: "d", Targets: forge.Targets{Dungeons: []int32{1000}}, Close: &past}}}
	if p := pointOf(t, folder(week), PointBattles); p.State != CheckOK {
		t.Errorf("dungeon window during the event: %+v", p)
	}
	e.rules = &forge.RulesSnapshot{Schedules: []forge.ScheduleRule{{ID: "m", Targets: forge.Targets{Missions: []int32{1}}, Close: &past}}}
	f = folder(week)
	if p := pointOf(t, f, PointBattles); p.State != CheckFailed || p.Facts.Reason != "closed" || p.Action.Path != "/missions/open?what=dungeon-1000" || f.Ready {
		t.Errorf("mission window: %+v", p)
	}
	if f.Dungeons[0].Open != 0 || f.Dungeons[0].Why.Code != LevelWindow {
		t.Errorf("dungeon: %+v", f.Dungeons)
	}

	// Summer pays nothing and sells nothing.
	f = folder(week + 1)
	if p := pointOf(t, f, PointBattles); p.Facts.Reason != "no_mission" {
		t.Errorf("event without mission: %+v", p)
	}
	if p := pointOf(t, f, PointBazaar); p.Facts.Reason != "none" || p.Action.Path != "/events/bazaar?token=50" {
		t.Errorf("event without offer: %+v", p)
	}

	// A week without event.
	write(t, filepath.Join(e.dir, "archive/event_rotation.json"), `{"about":"","first_week":"2026-10-26","grace_seconds":900,"pool":[]}`)
	if f = folder(week); f.Name != "" || f.Ready || pointOf(t, f, PointEvent).State != CheckFailed {
		t.Errorf("no event: %+v", f)
	}
}

func TestEventSwap(t *testing.T) {
	e, week := eventFixture(t)
	p, err := e.s.EventSwap(week+1, week, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.A.Before != "Gods" || p.A.After != "Summer" || p.B.After != "Gods" || p.Every != 2 || len(p.Weeks) < 25 || !p.ThisWeek {
		t.Errorf("swap: %+v", p)
	}
	if p.Rotation.Pool[0].Name != "Summer" || p.Rotation.Pool[1].Name != "Gods" || len(p.Rotation.Pool[1].Payouts) != 1 {
		t.Errorf("pool: %+v", p.Rotation.Pool)
	}
	// The rotation in place did not move.
	if st, _ := e.s.rotation(); st.Rotation.Pool[0].Name != "Gods" {
		t.Error("the rotation was changed")
	}
	present := gme.GameWeekAt(now.Unix())
	for _, w := range [][2]int64{{present, present + 2}, {present, present}, {present - 1, present}} {
		if _, err := e.s.EventSwap(w[0], w[1], now); !errors.Is(err, ErrInput) {
			t.Errorf("swap %v: %v", w, err)
		}
	}
}

// The text of a read error names the storage: a report does not repeat it.
func TestUnreadSourcesStayNeutral(t *testing.T) {
	e, week := eventFixture(t)
	for _, p := range []string{"news/posts.json", "server/archive/event_exchange.json"} {
		if err := os.MkdirAll(filepath.Join(e.root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f, err := e.s.EventFolder(ctx, week, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{PointNews, PointBazaar} {
		if p := pointOf(t, f, code); p.State != CheckUnknown || strings.Contains(p.Text, e.root) {
			t.Errorf("%s: %+v", code, p)
		}
	}
	if err := os.MkdirAll(filepath.Join(e.root, "server/archive/event_rotation.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := e.s.WeeksCheck(ctx, now, 2, now)
	if err != nil || len(r.Unchecked) != 1 || r.Unchecked[0].Check != "events" || strings.Contains(r.Unchecked[0].Reason, e.root) || r.Errors["events"] == nil {
		t.Errorf("%+v %v", r.Unchecked, err)
	}
}

func TestWeeksCheck(t *testing.T) {
	e, week := eventFixture(t)
	check := func(n int) WeeksCheck {
		t.Helper()
		r, err := e.s.WeeksCheck(ctx, now, n, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := check(6)
	if len(r.Weeks) != 6 || !r.Weeks[0].Current || len(r.Weeks[0].Gates) != 1 || r.Weeks[0].Event == nil || len(r.Unchecked) != 0 {
		t.Fatalf("plan: %+v", r)
	}
	// Summer has no mission: said once, for its first week.
	f := find(t, r.Findings, "weeks.event_closed")
	if f.Facts.Name != "Summer" || f.Facts.Reason != "no_mission" || !strings.HasPrefix(f.Action.Path, "/events?week=20") || len(r.Findings) != 1 {
		t.Errorf("findings: %+v", r.Findings)
	}

	// A gate closed by a window, an opening within the second week, two gifts on one day.
	start := gme.GameWeekStart(gme.GameWeekAt(now.Unix()) + 1)
	from, to, past := start+4*day+18*3600, start+6*day+22*3600, now.Unix()-1
	e.rules = &forge.RulesSnapshot{Schedules: []forge.ScheduleRule{
		{ID: "g", Targets: forge.Targets{Gates: []int32{3000, 4000}}, Close: &past},
		{ID: "d", Targets: forge.Targets{Dungeons: []int32{1000}}, Open: &from, Close: &to}}}
	for _, name := range []string{"One", "Two"} {
		c := e.campaign(name, 5, start+day, "")
		if _, err := e.core.ScheduleCampaign(ctx, actor, c.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	r = check(6)
	if f = find(t, r.Findings, "weeks.gate_closed"); f.Facts.Reason != "all_week" || f.Facts.Message != "g" || !strings.HasPrefix(f.Action.Path, "/missions/open?what=gate-") {
		t.Errorf("closed gate: %+v", f)
	}
	if f = find(t, r.Findings, "weeks.gifts_same_day"); f.Facts.Count != 2 || f.Severity != Info {
		t.Errorf("gifts: %+v", f)
	}
	var kinds []string
	for _, it := range r.Weeks[1].Items {
		kinds = append(kinds, it.Kind)
		if it.Kind == ItemOpening && (it.Name != "Metal Parade" || int64(it.From) != from || int64(it.Until) != to) {
			t.Errorf("opening: %+v", it)
		}
	}
	if !slices.Equal(kinds, []string{ItemGift, ItemGift, ItemOpening}) || len(r.Weeks[2].Items) != 0 {
		t.Errorf("items: %v, then %+v", kinds, r.Weeks[2].Items)
	}

	// Empty rotations: one line for all the weeks.
	write(t, filepath.Join(e.dir, "archive/event_rotation.json"), `{"about":"","first_week":"2026-10-26","grace_seconds":900,"pool":[]}`)
	write(t, filepath.Join(e.dir, "archive/summon_rotation.json"), `{"about":"test","first_week":"2026-10-26","grace_seconds":900,"default_art":"def.png","after_tile":3,"slot_tiles":[21],"pool":[]}`)
	r = check(4)
	for _, code := range []string{"weeks.no_event", "weeks.no_gate"} {
		if f = find(t, r.Findings, code); f.Facts.Count != 4 || f.Severity != Soon || f.Facts.Until != r.Weeks[3].End {
			t.Errorf("%s: %+v", code, f)
		}
	}
	if _, err := e.s.WeeksCheck(ctx, now, 99, now); !errors.Is(err, ErrInput) {
		t.Errorf("99 weeks: %v", err)
	}
	_ = week
}

func TestLoginReview(t *testing.T) {
	e := newFixture(t)
	e.exec("INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ('P1', 25, '2027-01-14'), ('P2', 3, '2027-01-14');")
	r, err := e.s.LoginReview(ctx, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Last != 25 || r.Finished != 1 || !r.Stuck || r.NotStarted != 1 || len(r.ByDay) != 2 || r.ByDay[0] != (LoginDayPlayers{3, 1}) || len(r.Empty) != 2 {
		t.Errorf("review: %+v", r)
	}
	prize := func(kind string, id, n int32) overlay.LoginDay {
		return overlay.LoginDay{Rewards: []overlay.LoginPrize{{Kind: kind, ID: id, Count: n}}}
	}
	days := []overlay.LoginDay{prize("gem", 0, 1), prize("item", 20000, 3), prize("gem", 0, 2)}
	for i := range days {
		days[i].Day = int32(i + 1)
	}
	r, err = e.s.LoginReview(ctx, days, "loop")
	if err != nil || len(r.Totals) != 2 || r.Totals[0].Count != 3 || r.Totals[1].Name != "Cure" || r.Finished != 2 || r.Stuck {
		t.Errorf("draft: %+v %v", r, err)
	}
}
