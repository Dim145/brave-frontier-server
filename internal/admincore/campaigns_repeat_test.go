package admincore

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/gme"
)

// Recurring campaigns (extension X28): the next date, the checks, a series served by the
// scheduler, one occurrence after another.

func TestNextOccurrence(t *testing.T) {
	zone := gme.LocalZone()
	at := time.Date(2026, 1, 28, 20, 30, 0, 0, zone).Unix()
	day := func(y int, m time.Month, d int) int64 { return time.Date(y, m, d, 20, 30, 0, 0, zone).Unix() }
	for _, c := range []struct {
		name, repeat string
		at, now      int64
		want         int64
	}{
		{"once", CampaignOnce, at, at, 0},
		{"no time", CampaignWeekly, 0, at, 0},
		{"unknown", "hourly", at, at, 0},
		{"daily", CampaignDaily, at, at + 60, day(2026, 1, 29)},
		{"weekly, end included", "weekly until 2026-02-04", at, at, day(2026, 2, 4)},
		{"weekly, over", "weekly until 2026-02-03", at, at, 0},
		{"unreadable end", "weekly until soon", at, at, 0},
		{"weekly", CampaignWeekly, at, at + 60, day(2026, 2, 4)},
		{"monthly, February", CampaignMonthly, at, at + 60, day(2026, 2, 28)},
		{"monthly, then March", CampaignMonthly, day(2026, 2, 28), day(2026, 2, 28) + 60, day(2026, 3, 28)},
		{"weekly, server off for three weeks", CampaignWeekly, at, day(2026, 2, 18) + 1, day(2026, 2, 25)},
		{"monthly, server off until the date", CampaignMonthly, at, day(2026, 3, 28), day(2026, 4, 28)},
	} {
		if got := NextOccurrence(c.at, c.repeat, c.now); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, time.Unix(got, 0).In(zone), time.Unix(c.want, 0).In(zone))
		}
	}
}

func TestCheckCampaignRepeat(t *testing.T) {
	zone := gme.LocalZone()
	base := CampaignInput{Title: "Weekly", Rewards: gems(5), Target: CampaignTarget{All: true}}
	for _, c := range []struct {
		name   string
		repeat string
		at     int64
		field  string // "" : accepted
	}{
		{"once without a time", "", 0, ""},
		{"weekly", " weekly ", time.Date(2026, 1, 31, 9, 0, 0, 0, zone).Unix(), ""},
		{"monthly on the 28th", "monthly", time.Date(2026, 1, 28, 9, 0, 0, 0, zone).Unix(), ""},
		{"weekly without a time", "weekly", 0, "repeat"},
		{"monthly on the 29th", "monthly", time.Date(2026, 1, 29, 9, 0, 0, 0, zone).Unix(), "repeat"},
		{"daily, with an end", "daily until 2026-01-02", time.Date(2026, 1, 2, 9, 0, 0, 0, zone).Unix(), ""},
		{"over before it starts", "daily until 2026-01-01", time.Date(2026, 1, 2, 9, 0, 0, 0, zone).Unix(), "repeat"},
		{"unreadable end", "daily until 2026-13-01", time.Date(2026, 1, 2, 9, 0, 0, 0, zone).Unix(), "repeat"},
		{"an end alone", " until 2026-01-09", time.Date(2026, 1, 2, 9, 0, 0, 0, zone).Unix(), "repeat"},
		{"unknown", "hourly", time.Date(2026, 1, 2, 9, 0, 0, 0, zone).Unix(), "repeat"},
	} {
		in := base
		in.Repeat, in.ScheduledAt = c.repeat, c.at
		out, problems := CheckCampaign(in)
		switch {
		case c.field == "" && len(problems) > 0:
			t.Errorf("%s: refused: %+v", c.name, problems)
		case c.field != "" && (len(problems) != 1 || problems[0].Field != c.field):
			t.Errorf("%s: problems %+v, want one on %q", c.name, problems, c.field)
		case c.field == "" && out.Repeat != strings.TrimSpace(c.repeat):
			t.Errorf("%s: repeat %q", c.name, out.Repeat)
		}
	}
	for _, r := range CampaignRepeats {
		if CampaignRepeatLabel(r).In("en") == "" || CampaignRepeatLabel(r).In("fr") == CampaignRepeatLabel(r).In("en") {
			t.Errorf("label of %q: %q / %q", r, CampaignRepeatLabel(r).In("en"), CampaignRepeatLabel(r).In("fr"))
		}
	}
}

func TestCampaignRepeatSeries(t *testing.T) {
	_, d := newService(t)
	var clock atomic.Int64
	clock.Store(1_800_000_000)
	s := New(Options{DB: d, Now: func() time.Time { return time.Unix(clock.Load(), 0) }, Log: quiet})
	sched := NewScheduler(s, 0)
	const week = 7 * 86400
	at := clock.Load() + 3600
	first := draft(t, s, CampaignInput{Description: "Weekly gems", Rewards: gems(7), Target: CampaignTarget{All: true},
		ScheduledAt: at, Repeat: CampaignWeekly})
	if first.Repeat != CampaignWeekly {
		t.Fatalf("draft read back: %+v", first)
	}
	if _, err := s.ScheduleCampaign(ctx, admin, first.ID, true); err != nil {
		t.Fatal(err)
	}
	next := func(after int64) Campaign {
		t.Helper()
		rows, err := d.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns WHERE id > $1 ORDER BY id;", after)
		if err != nil || rows.Len() != 1 {
			t.Fatalf("next occurrence after %d: %d row(s), %v", after, rows.Len(), err)
		}
		return readCampaign(rows.At(0))
	}

	// First occurrence: served, done, and the next one scheduled a week later, a copy.
	clock.Store(at)
	if n := sched.Tick(ctx); n != 1 {
		t.Fatalf("first occurrence: %d", n)
	}
	if c, _ := s.Campaign(ctx, first.ID); c.State != CampaignDone || c.Delivered != 3 {
		t.Fatalf("first occurrence: %+v", c)
	}
	second := next(first.ID)
	if second.State != CampaignScheduled || second.ScheduledAt != at+week || second.Repeat != CampaignWeekly ||
		second.Title != first.Title || second.Description != "Weekly gems" || second.Delivered != 0 ||
		second.CreatedBy != first.CreatedBy || !sameTarget(second.Target, first.Target) || len(second.Rewards) != 1 ||
		second.Rewards[0] != first.Rewards[0] {
		t.Fatalf("second occurrence: %+v", second)
	}
	recs, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.finish", Limit: 5})
	if len(recs) != 1 {
		t.Fatalf("finish audit: %+v", recs)
	}
	var after map[string]any
	_ = json.Unmarshal([]byte(recs[0].AfterJSON), &after)
	if after["next"] != float64(second.ID) || after["next_at"] != float64(at+week) {
		t.Errorf("finish audit, after: %s", recs[0].AfterJSON)
	}

	// Nothing before its date; then served again: each player has a gift per occurrence.
	clock.Store(at + week - 1)
	if n := sched.Tick(ctx); n != 0 {
		t.Fatalf("before the second date: %d", n)
	}
	// The server was off for three weeks: the second occurrence goes out late, once, and the
	// third one is the next date to come, not the ones missed.
	clock.Store(at + 3*week + 10)
	if n := sched.Tick(ctx); n != 1 {
		t.Fatalf("second occurrence: %d", n)
	}
	if c, _ := s.Campaign(ctx, second.ID); c.State != CampaignDone || c.Delivered != 3 {
		t.Fatalf("second occurrence: %+v", c)
	}
	// One delivery per player and per occurrence.
	for _, id := range []int64{first.ID, second.ID} {
		if n := count(t, d, "SELECT COUNT(DISTINCT user_id) AS n FROM admin_gift_deliveries WHERE campaign_id = $1;", id); n != 3 {
			t.Errorf("campaign %d: %d player(s) served", id, n)
		}
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Weekly gems';"); n != 6 {
		t.Errorf("gifts after two occurrences: %d", n)
	}
	third := next(second.ID)
	if third.State != CampaignScheduled || third.ScheduledAt != at+4*week {
		t.Fatalf("third occurrence: %+v", third)
	}

	// Back to draft: the series stops; nothing is created after it.
	if _, err := s.UnscheduleCampaign(ctx, admin, third.ID); err != nil {
		t.Fatal(err)
	}
	clock.Store(at + 10*week)
	if n := sched.Tick(ctx); n != 0 {
		t.Fatalf("stopped series: %d", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_campaigns;"); n != 3 {
		t.Errorf("campaigns after the series stopped: %d", n)
	}

	// A campaign sent once creates nothing after it.
	once := draft(t, s, CampaignInput{Description: "Once", Rewards: gems(1), Target: CampaignTarget{All: true},
		ScheduledAt: clock.Load() + 60})
	if _, err := s.ScheduleCampaign(ctx, admin, once.ID, true); err != nil {
		t.Fatal(err)
	}
	clock.Store(clock.Load() + 60)
	if n := sched.Tick(ctx); n != 1 {
		t.Fatalf("campaign sent once: %d", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE id > $1;", once.ID); n != 0 {
		t.Errorf("a campaign sent once came back: %d", n)
	}
}

// TestCampaignRepeatEnd: a series with an end stops there; the end is a day of the server.
func TestCampaignRepeatEnd(t *testing.T) {
	_, d := newService(t)
	var clock atomic.Int64
	clock.Store(1_800_000_000)
	s := New(Options{DB: d, Now: func() time.Time { return time.Unix(clock.Load(), 0) }, Log: quiet})
	sched := NewScheduler(s, 0)
	at := clock.Load() + 3600
	last := NextOccurrence(at, CampaignDaily, at)
	c := draft(t, s, CampaignInput{Rewards: gems(1), Target: CampaignTarget{All: true}, ScheduledAt: at, Repeat: CampaignRepeatUntil(CampaignDaily, last)})
	if _, err := s.ScheduleCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, now := range []int64{at, last, last + 86400, last + 2*86400} {
		clock.Store(now)
		sched.Tick(ctx)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE state = 'done';"); n != 2 {
		t.Errorf("sendings: %d, want 2", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_campaigns;"); n != 2 {
		t.Errorf("campaigns: %d, want 2 (nothing scheduled after the end)", n)
	}
	if got := CampaignRepeatLabel("weekly until 2027-01-17").In("en"); !strings.HasPrefix(got, "every week until ") {
		t.Errorf("label: %q", got)
	}
}
