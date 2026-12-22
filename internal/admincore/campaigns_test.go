package admincore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// crowd adds n more players U0001… (level i, device account created at 1000+i), in one
// transaction.
func crowd(t *testing.T, d *db.DB, n int) {
	t.Helper()
	err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
		for i := 1; i <= n; i++ {
			id, gumi := fmt.Sprintf("U%04d", i), fmt.Sprintf("G%04d", i)
			if _, err := tx.Exec(ctx, "INSERT INTO gumi_live_users (id, last_login_at, created_at) VALUES ($1, 0, $2);", gumi, 1000+i); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma)"+
				" VALUES ($1, $2, '', 'crowd', $3, 0, 0, 0);", id, gumi, i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// faultAt injects a fault in the middle of the batch that serves player id (their gifts
// are already in the transaction).
func faultAt(t *testing.T, id, why string) {
	t.Helper()
	campaignFault = func(user string) error {
		if user == id {
			return errors.New(why)
		}
		return nil
	}
	t.Cleanup(func() { campaignFault = nil })
}

func count(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	return exec(t, d, sql, args...).At(0).Int64("n")
}

func gems(n int64) []CampaignReward { return []CampaignReward{{Type: "gems", Count: n}} }

// draft returns a saved draft.
func draft(t *testing.T, s *Service, in CampaignInput) Campaign {
	t.Helper()
	if in.Title == "" {
		in.Title = "Test"
	}
	c, err := s.SaveCampaign(ctx, admin, 0, in)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	return c
}

// noDuplicate checks that each player served is served once, with perPlayer gifts from
// the campaign.
func noDuplicate(t *testing.T, d *db.DB, id int64, players, perPlayer int64, text string) {
	t.Helper()
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_deliveries WHERE campaign_id = $1;", id); n != players {
		t.Errorf("deliveries: %d, want %d", n, players)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = $1;", text); n != players*perPlayer {
		t.Errorf("gifts: %d, want %d", n, players*perPlayer)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM (SELECT user_id FROM user_presents WHERE description = $1"+
		" GROUP BY user_id HAVING COUNT(*) <> $2) x;", text, perPlayer); n != 0 {
		t.Errorf("%d player(s) do not have exactly %d gift(s)", n, perPlayer)
	}
}

func TestCheckCampaign(t *testing.T) {
	ok := CampaignInput{Title: " Outage ", Rewards: []CampaignReward{{Type: "gems", Count: 5}, {}}, Target: CampaignTarget{All: true, MinLevel: 5}}
	out, problems := CheckCampaign(ok)
	if len(problems) != 0 || out.Title != "Outage" || out.Description != DefaultGiftText || len(out.Rewards) != 1 || out.Target.MinLevel != 0 || !out.Target.All {
		t.Fatalf("valid input: %+v %+v", out, problems)
	}
	for _, c := range []struct {
		name  string
		in    CampaignInput
		field string
	}{
		{"no title", CampaignInput{Rewards: gems(1), Target: CampaignTarget{All: true}}, "title"},
		{"long title", CampaignInput{Title: strings.Repeat("x", 81), Rewards: gems(1), Target: CampaignTarget{All: true}}, "title"},
		{"long text", CampaignInput{Title: "a", Description: strings.Repeat("x", 201), Rewards: gems(1), Target: CampaignTarget{All: true}}, "description"},
		{"no gift", CampaignInput{Title: "a", Target: CampaignTarget{All: true}}, "reward-0"},
		{"gems out of bounds", CampaignInput{Title: "a", Rewards: gems(10000), Target: CampaignTarget{All: true}}, "reward-0"},
		{"unknown type", CampaignInput{Title: "a", Rewards: []CampaignReward{{Type: "gold", Count: 1}}, Target: CampaignTarget{All: true}}, "reward-0"},
		{"unit without id", CampaignInput{Title: "a", Rewards: []CampaignReward{{Type: "gems", Count: 1}, {Type: "unit", Count: 1}}, Target: CampaignTarget{All: true}}, "reward-1"},
		{"no target", CampaignInput{Title: "a", Rewards: gems(1)}, "target"},
		{"crossed levels", CampaignInput{Title: "a", Rewards: gems(1), Target: CampaignTarget{MinLevel: 50, MaxLevel: 10}}, "max_level"},
		{"crossed registration", CampaignInput{Title: "a", Rewards: gems(1), Target: CampaignTarget{RegisteredAfter: 20, RegisteredBefore: 10}}, "registered"},
		{"invalid id", CampaignInput{Title: "a", Rewards: gems(1), Target: CampaignTarget{IDs: []string{"a b\x01"}}}, "ids"},
		{"days out of bounds", CampaignInput{Title: "a", Rewards: gems(1), Target: CampaignTarget{ActiveDays: 4000}}, "active_days"},
	} {
		if _, problems := CheckCampaign(c.in); len(problems) == 0 || problems[0].Field != c.field {
			t.Errorf("%s: %+v, want %s", c.name, problems, c.field)
		}
	}
	if out, problems := CheckCampaign(CampaignInput{Title: "a", Rewards: gems(1), Target: CampaignTarget{IDs: []string{" 271 828 182 ", "P1", "P1", ""}}}); len(problems) != 0 ||
		!slices.Equal(out.Target.IDs, []string{"271828182", "P1"}) {
		t.Errorf("normalized list: %+v %+v", out.Target.IDs, problems)
	}
	rewards := make([]CampaignReward, MaxCampaignRewards+1)
	for i := range rewards {
		rewards[i] = CampaignReward{Type: "zel", Count: 1}
	}
	if _, problems := CheckCampaign(CampaignInput{Title: "a", Rewards: rewards, Target: CampaignTarget{All: true}}); len(problems) != 1 {
		t.Errorf("too many gifts: %+v", problems)
	}
}

func TestCampaignTargets(t *testing.T) {
	s, d := newService(t) // P1 Alice (Friend ID 271828182, username Hero), P2 Bob, P3 Alicia; level 12
	now := s.Now().Unix()
	exec(t, d, "UPDATE user_info SET level = 40 WHERE id = 'P2';")
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'P3';")
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = $1, created_at = $2 WHERE id = 'GUMI-A1';", now-3600, now-90*86400)
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = $1, created_at = $2 WHERE id = 'GUMI-B2';", now-10*86400, now-5*86400)
	for _, c := range []struct {
		name string
		t    CampaignTarget
		want string
	}{
		{"all, Sandbox excluded", CampaignTarget{All: true}, "P1 P2"},
		{"all, Sandbox included", CampaignTarget{All: true, Sandbox: true}, "P1 P2 P3"},
		{"list of ids and Friend IDs", CampaignTarget{IDs: []string{"P2", "271 828 182", "nope"}}, "P1 P2"},
		{"Sandbox in the list: excluded", CampaignTarget{IDs: []string{"P3"}}, ""},
		{"Sandbox in the list, included", CampaignTarget{IDs: []string{"123456789"}, Sandbox: true}, "P3"},
		{"minimum level", CampaignTarget{MinLevel: 13}, "P2"},
		{"maximum level", CampaignTarget{MaxLevel: 12}, "P1"},
		{"active in the last 7 days", CampaignTarget{ActiveDays: 7}, "P1"},
		{"active in the last 30 days", CampaignTarget{ActiveDays: 30}, "P1 P2"},
		{"away for 7 days", CampaignTarget{InactiveDays: 7}, ""}, // P2 registered 5 days ago
		{"away for 4 days", CampaignTarget{InactiveDays: 4}, "P2"},
		{"registered within 7 days", CampaignTarget{NewDays: 7}, "P2"},
		{"not chosen", CampaignTarget{Undecided: true}, ""},
		{"registered before (30 days)", CampaignTarget{RegisteredBefore: now - 30*86400}, "P1"},
		{"registered after (30 days)", CampaignTarget{RegisteredAfter: now - 30*86400}, "P2"},
		{"with username", CampaignTarget{WithAccount: true}, "P1"},
		{"combined filters", CampaignTarget{IDs: []string{"P1", "P2"}, MinLevel: 20}, "P2"},
	} {
		p, err := s.PreviewCampaign(ctx, c.t, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, pl := range p.Sample {
			got = append(got, pl.ID)
		}
		if strings.Join(got, " ") != c.want || p.Total != len(got) {
			t.Errorf("%s: %v (%d), want %s", c.name, got, p.Total, c.want)
		}
	}
	p, _ := s.PreviewCampaign(ctx, CampaignTarget{IDs: []string{"P2", "nope", "000000000"}}, 1)
	if p.Total != 1 || len(p.Sample) != 1 || !slices.Equal(p.Unknown, []string{"nope", "000000000"}) {
		t.Errorf("unknown: %+v", p)
	}
}

func TestCampaignLifecycle(t *testing.T) {
	s, d := newService(t)
	c := draft(t, s, CampaignInput{Title: "Outage of the 11th", Description: "Sorry!", Rewards: []CampaignReward{{Type: "gems", Count: 3}, {Type: "zel", Count: 5000}},
		Target: CampaignTarget{All: true}})
	if c.ID == 0 || c.State != CampaignDraft || c.Description != "Sorry!" || len(c.Rewards) != 2 || !c.Target.All || c.CreatedBy != 1 {
		t.Fatalf("draft: %+v", c)
	}
	// A draft can be modified; a rejection writes nothing.
	if _, err := s.SaveCampaign(ctx, admin, c.ID, CampaignInput{Title: "", Rewards: gems(1), Target: CampaignTarget{All: true}}); AsError(err) == nil {
		t.Fatalf("empty title accepted: %v", err)
	}
	c, err := s.SaveCampaign(ctx, admin, c.ID, CampaignInput{Title: "Outage of the 12th", Description: "Sorry!", Rewards: []CampaignReward{{Type: "gems", Count: 3}, {Type: "zel", Count: 5000}},
		Target: CampaignTarget{All: true}})
	if err != nil || c.Title != "Outage of the 12th" {
		t.Fatalf("edit: %+v %v", c, err)
	}
	if _, err := s.SaveCampaign(ctx, admin, 999, CampaignInput{Title: "x", Rewards: gems(1), Target: CampaignTarget{All: true}}); err != ErrNoCampaign {
		t.Fatalf("unknown campaign: %v", err)
	}
	// Scheduling requires a time in the future.
	if _, err := s.ScheduleCampaign(ctx, admin, c.ID, true); AsError(err) == nil || AsError(err).Code != "past_schedule" {
		t.Fatalf("scheduling without a time: %v", err)
	}
	// Start: running, then served; nothing goes out twice.
	if c, err = s.LaunchCampaign(ctx, admin, c.ID, true); err != nil || c.State != CampaignRunning || c.StartedAt == 0 {
		t.Fatalf("launch: %+v %v", c, err)
	}
	if _, err := s.SaveCampaign(ctx, admin, c.ID, c.CampaignInput); err != ErrCampaignState {
		t.Fatalf("edit of a launched campaign: %v", err)
	}
	if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != ErrCampaignState {
		t.Fatalf("second launch: %v", err)
	}
	if err := s.RunCampaign(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RunCampaign(ctx, c.ID); err != nil { // no effect on a finished campaign
		t.Fatal(err)
	}
	c, _ = s.Campaign(ctx, c.ID)
	if c.State != CampaignDone || c.Delivered != 3 || c.FinishedAt == 0 {
		t.Fatalf("end: %+v", c)
	}
	noDuplicate(t, d, c.ID, 3, 2, "Sorry!")
	row := exec(t, d, "SELECT present_ids FROM admin_gift_deliveries WHERE campaign_id = $1 AND user_id = 'P2';", c.ID).At(0)
	ids := strings.Split(row.String("present_ids"), ",")
	if len(ids) != 2 {
		t.Fatalf("gift ids: %v", ids)
	}
	firstID, _ := strconv.ParseInt(ids[0], 10, 64)
	first := exec(t, d, "SELECT present_type, target_cnt, user_id, is_receipt FROM user_presents WHERE present_id = $1;", firstID).At(0)
	if first.Int64("present_type") != 8 || first.Int64("target_cnt") != 3 || first.String("user_id") != "P2" || first.Int64("is_receipt") != 0 {
		t.Errorf("first gift: type %d ×%d", first.Int64("present_type"), first.Int64("target_cnt"))
	}
	// Log: creation, modification, start by the admin; batch and end by the server.
	for action, actor := range map[string]string{"gifts.campaign.create": audit.ActorAdmin, "gifts.campaign.update": audit.ActorAdmin,
		"gifts.campaign.start": audit.ActorAdmin, "gifts.campaign.deliver": audit.ActorSystem, "gifts.campaign.finish": audit.ActorSystem} {
		recs, _ := audit.List(ctx, d, audit.Filter{Action: action, Result: audit.ResultOK, Limit: 10})
		if len(recs) != 1 || recs[0].ActorKind != actor || recs[0].TargetID != itoa(c.ID) || recs[0].TargetKind != "campaign" {
			t.Errorf("log %s: %+v", action, recs)
		}
	}
	list, err := s.ListCampaigns(ctx, 10)
	if err != nil || len(list) != 1 || list[0].ID != c.ID {
		t.Errorf("list: %+v %v", list, err)
	}
	// A campaign that targets nobody cannot be started by hand.
	empty := draft(t, s, CampaignInput{Rewards: gems(1), Target: CampaignTarget{MinLevel: 900}})
	if _, err := s.LaunchCampaign(ctx, admin, empty.ID, true); err != ErrNoTarget {
		t.Fatalf("campaign without players: %v", err)
	}
}

// 1 000 players: five batches of 200, each one a short transaction; during the sending,
// game requests (transactions that take the write lock) get through between batches and
// never wait more than one batch.
func TestCampaignThousandPlayers(t *testing.T) {
	s, d := newService(t)
	exec(t, d, "DELETE FROM user_info WHERE id IN ('P2', 'P3');")
	crowd(t, d, 999) // 1 000 players with P1
	c := draft(t, s, CampaignInput{Description: "Mille", Rewards: []CampaignReward{{Type: "gems", Count: 5}, {Type: "zel", Count: 1000}},
		Target: CampaignTarget{All: true}})
	if p, err := s.PreviewCampaign(ctx, c.Target, 5); err != nil || p.Total != 1000 || len(p.Sample) != 5 {
		t.Fatalf("preview: %+v %v", p, err)
	}
	if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	// The "game": one write transaction after another, wait measured.
	stop, done := make(chan struct{}), make(chan struct{})
	var games atomic.Int64
	var worst atomic.Int64
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			start := time.Now()
			err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
				if _, err := tx.Exec(ctx, gme.KTakeWriteLock); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, "UPDATE user_info SET zel = zel + 1 WHERE id = 'P1';")
				return err
			})
			if err != nil {
				t.Errorf("game request: %v", err)
				return
			}
			if wait := time.Since(start).Nanoseconds(); wait > worst.Load() {
				worst.Store(wait)
			}
			games.Add(1)
			time.Sleep(200 * time.Microsecond)
		}
	}()
	start := time.Now()
	if err := s.RunCampaign(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	total := time.Since(start)
	close(stop)
	<-done
	c, _ = s.Campaign(ctx, c.ID)
	if c.State != CampaignDone || c.Delivered != 1000 {
		t.Fatalf("end: %+v", c)
	}
	noDuplicate(t, d, c.ID, 1000, 2, "Mille")
	batches, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.deliver", Limit: 20})
	if len(batches) != 5 {
		t.Errorf("batches: %d, want 5 (200 players per transaction)", len(batches))
	}
	for _, l := range batches {
		if !strings.Contains(i18n.Decode("en", l.Summary), "batch of 200 player(s), 400 gift(s)") {
			t.Errorf("batch: %s", l.Summary)
		}
	}
	// The game got through between batches (at least one request per respite) and never
	// waited more than a fraction of the sending: one batch, not the campaign.
	if games.Load() < 4 {
		t.Errorf("the game made only %d request(s) during the delivery", games.Load())
	}
	if w := time.Duration(worst.Load()); w > 2*time.Second || (total > 200*time.Millisecond && w > total*2/3) {
		t.Errorf("a game request waited %v (delivery: %v)", w, total)
	}
	t.Logf("measure: 1,000 players, 2,000 gifts, 5 batches in %v; %d game requests during the delivery, longest wait %v",
		total.Round(time.Millisecond), games.Load(), time.Duration(worst.Load()).Round(100*time.Microsecond))

	// Duration of each batch transaction, measured alone on a second campaign.
	c2 := draft(t, s, CampaignInput{Description: "Mille bis", Rewards: gems(1), Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, c2.ID, true); err != nil {
		t.Fatal(err)
	}
	var longest time.Duration
	for {
		start := time.Now()
		_, more, err := s.deliverBatch(ctx, c2.ID)
		if err != nil {
			t.Fatal(err)
		}
		longest = max(longest, time.Since(start))
		if !more {
			break
		}
	}
	t.Logf("measure: longest batch (reading the targets and a 200-player transaction) %v", longest.Round(100*time.Microsecond))
	if longest > 2*time.Second {
		t.Errorf("a batch took %v", longest)
	}
}

// A restart in the middle of a campaign: the interrupted batch is rolled back entirely,
// the campaign stays "running", and the new process's scheduler finishes it without
// duplicates.
func TestCampaignResumeAfterRestart(t *testing.T) {
	s, d := newService(t)
	crowd(t, d, 497) // 500 players
	c := draft(t, s, CampaignInput{Description: "Reprise", Rewards: []CampaignReward{{Type: "gems", Count: 1}, {Type: "karma", Count: 10}, {Type: "zel", Count: 10}},
		Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	// First batch served, then the shutdown hits in the middle of the second: the context is
	// cancelled during the transaction (at the 50th player of the batch), which is rolled back
	// entirely.
	if n, more, err := s.deliverBatch(ctx, c.ID); err != nil || n != 200 || !more {
		t.Fatalf("first batch: %d %v %v", n, more, err)
	}
	faultAt(t, "U0250", "server shutdown")
	stopping, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.RunCampaign(stopping, c.ID); err == nil {
		t.Fatal("the interrupted batch returned no error")
	}
	campaignFault = nil
	mid, _ := s.Campaign(ctx, c.ID)
	if mid.State != CampaignRunning || mid.Delivered != 200 {
		t.Fatalf("after the shutdown: %+v", mid)
	}
	noDuplicate(t, d, c.ID, 200, 3, "Reprise") // nothing from the interrupted batch remained
	served, remaining, err := s.CampaignProgress(ctx, mid)
	if err != nil || served != 200 || remaining != 300 {
		t.Fatalf("progress: %d %d %v", served, remaining, err)
	}
	// A player created after the start is not served (that is the role of the starter pack).
	exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at, created_at) VALUES ('G-LATE', 0, $1);", mid.StartedAt+60)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma) VALUES ('ULATE', 'G-LATE', '', 'late', 1, 0, 0, 0);")

	// "Restart": a fresh service and scheduler on the same database.
	s2 := New(Options{DB: d, Now: s.now, Log: quiet})
	sched := NewScheduler(s2, time.Hour)
	if n := sched.Tick(ctx); n != 1 {
		t.Fatalf("resume: %d campaign(s) handled", n)
	}
	end, _ := s2.Campaign(ctx, c.ID)
	if end.State != CampaignDone || end.Delivered != 500 {
		t.Fatalf("after the resume: %+v", end)
	}
	noDuplicate(t, d, c.ID, 500, 3, "Reprise")
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'ULATE';"); n != 0 {
		t.Errorf("the player created after the start received %d gift(s)", n)
	}
	recs, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.resume", Limit: 5})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorSystem || !strings.Contains(i18n.Decode("en", recs[0].Summary), "200 player(s) already served") {
		t.Errorf("resume log: %+v", recs)
	}
	// A second pass finds nothing more and writes nothing.
	before := count(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log;")
	if n := sched.Tick(ctx); n != 0 {
		t.Errorf("second pass: %d", n)
	}
	if after := count(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log;"); after != before {
		t.Errorf("a pass without a campaign wrote %d row(s)", after-before)
	}
}

// An error in mid-batch: the batch is rolled back, the campaign becomes "failed", what
// went out stays; the manual retry finishes without duplicates.
func TestCampaignFailureAndRetry(t *testing.T) {
	s, d := newService(t)
	crowd(t, d, 297) // 300 players
	c := draft(t, s, CampaignInput{Description: "Outage", Rewards: gems(2), Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	faultAt(t, "U0250", "disk full")
	if err := s.RunCampaign(ctx, c.ID); err == nil {
		t.Fatal("the error of the second batch went through")
	}
	failed, _ := s.Campaign(ctx, c.ID)
	if failed.State != CampaignFailed || failed.Delivered != 200 || failed.Error == "" || strings.Contains(failed.Error, "disk") {
		t.Fatalf("failure: %+v", failed)
	}
	noDuplicate(t, d, c.ID, 200, 1, "Outage")
	campaignFault = nil
	if c, err := s.RetryCampaign(ctx, admin, c.ID, true); err != nil || c.State != CampaignRunning || c.Error != "" {
		t.Fatalf("resume: %+v %v", c, err)
	}
	if err := s.RunCampaign(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if end, _ := s.Campaign(ctx, c.ID); end.State != CampaignDone || end.Delivered != 300 {
		t.Fatalf("end: %+v", end)
	}
	noDuplicate(t, d, c.ID, 300, 1, "Outage")
	if recs, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.fail", Limit: 5}); len(recs) != 1 || recs[0].Result != audit.ResultError {
		t.Errorf("failure log: %+v", recs)
	}
}

// Cancellation withdraws only the campaign's gifts not yet claimed.
func TestCampaignCancel(t *testing.T) {
	s, d := newService(t)
	crowd(t, d, 447) // 450 players: three withdrawal batches
	// A gift from another source, unclaimed: it must not move.
	exec(t, d, "INSERT INTO user_presents (user_id, present_type, target_id, target_cnt, description) VALUES ('P1', 3, '', 10, 'autre');")
	c := draft(t, s, CampaignInput{Description: "Annulable", Rewards: []CampaignReward{{Type: "gems", Count: 1}, {Type: "zel", Count: 10}},
		Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.RunCampaign(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	noDuplicate(t, d, c.ID, 450, 2, "Annulable")
	// Claimed in game: both of P1's gifts, P2's gems, everything for U0001 to U0100.
	exec(t, d, "UPDATE user_presents SET is_receipt = 1, receipt_date = 5 WHERE description = 'Annulable' AND user_id = 'P1';")
	exec(t, d, "UPDATE user_presents SET is_receipt = 1, receipt_date = 5 WHERE description = 'Annulable' AND user_id = 'P2' AND present_type = 8;")
	exec(t, d, "UPDATE user_presents SET is_receipt = 1, receipt_date = 5 WHERE description = 'Annulable' AND user_id >= 'U0001' AND user_id <= 'U0100';")
	const claimed = 2 + 1 + 200
	st, err := s.CampaignStats(ctx, c.ID)
	if err != nil || st != (CampaignStats{Players: 450, Presents: 900, Claimed: claimed, Unclaimed: 900 - claimed}) {
		t.Fatalf("tally before: %+v %v", st, err)
	}
	if _, _, err := s.WithdrawCampaign(ctx, admin, c.ID); err != ErrCampaignState {
		t.Fatalf("withdrawal without cancellation: %v", err)
	}
	cancelled, err := s.CancelCampaign(ctx, admin, c.ID)
	if err != nil || cancelled.State != CampaignCancelled || !cancelled.Withdrawing() {
		t.Fatalf("cancellation: %+v %v", cancelled, err)
	}
	// The scheduler does the withdrawal.
	if n, err := s.RunDueCampaigns(ctx, false); n != 1 || err != nil {
		t.Fatalf("withdrawal: %d %v", n, err)
	}
	after, _ := s.Campaign(ctx, c.ID)
	if after.State != CampaignCancelled || after.Withdrawing() || after.Error != "" {
		t.Fatalf("after the withdrawal: %+v", after)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Annulable' AND is_receipt = 0;"); n != 0 {
		t.Errorf("%d unclaimed gift(s) remain", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Annulable' AND is_receipt = 1;"); n != claimed {
		t.Errorf("claimed gifts kept: %d, want %d", n, claimed)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'autre';"); n != 1 {
		t.Errorf("the gift from another origin disappeared")
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_deliveries WHERE campaign_id = $1;", c.ID); n != 450 {
		t.Errorf("deliveries kept: %d", n)
	}
	st, _ = s.CampaignStats(ctx, c.ID)
	if st != (CampaignStats{Players: 450, Presents: 900, Claimed: claimed, Gone: 900 - claimed}) {
		t.Errorf("tally after: %+v", st)
	}
	recs, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.withdraw", Limit: 10})
	if len(recs) != 4 || !strings.Contains(i18n.Decode("en", recs[0].Summary), "withdrawal done, 697 unclaimed gift(s) withdrawn, 203 kept") {
		t.Errorf("withdrawal log: %d row(s), %+v", len(recs), recs[0])
	}
	// Cancelling twice: rejected; withdrawing again: nothing more.
	if _, err := s.CancelCampaign(ctx, admin, c.ID); err != ErrCampaignState {
		t.Errorf("second cancellation: %v", err)
	}
	if removed, kept, err := s.WithdrawCampaign(ctx, admin, c.ID); err != nil || removed != 0 || kept != 900 {
		t.Errorf("second withdrawal: %d %d %v", removed, kept, err)
	}

	// A draft and a scheduled campaign are cancelled without withdrawal.
	b := draft(t, s, CampaignInput{Rewards: gems(1), Target: CampaignTarget{All: true}})
	if b, err = s.CancelCampaign(ctx, admin, b.ID); err != nil || b.State != CampaignCancelled || b.Withdrawing() {
		t.Errorf("cancellation of a draft: %+v %v", b, err)
	}
	// A cancellation during sending stops the following batches.
	r := draft(t, s, CampaignInput{Description: "Stop", Rewards: gems(1), Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, r.ID, true); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.deliverBatch(ctx, r.ID); err != nil || n != 200 {
		t.Fatalf("first batch: %d %v", n, err)
	}
	if _, err := s.CancelCampaign(ctx, admin, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RunCampaign(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Stop';"); n != 200 {
		t.Errorf("after the cancellation, %d gift(s): the delivery went on", n)
	}
	if n, err := s.RunDueCampaigns(ctx, false); n != 1 || err != nil {
		t.Fatalf("withdrawal: %d %v", n, err)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Stop';"); n != 0 {
		t.Errorf("%d gift(s) remain after the cancellation during delivery", n)
	}
}

// The scheduler: nothing without a campaign, a scheduled campaign started at its time on
// behalf of the server, a draft never.
func TestCampaignScheduler(t *testing.T) {
	_, d := newService(t)
	var clock atomic.Int64
	clock.Store(1_800_000_000)
	s := New(Options{DB: d, Now: func() time.Time { return time.Unix(clock.Load(), 0) }, Log: quiet})
	sched := NewScheduler(s, 0)
	if sched.every != SchedulerInterval {
		t.Errorf("period: %v", sched.every)
	}
	// Without a campaign: nothing to do, nothing written.
	if n := sched.Tick(ctx); n != 0 {
		t.Fatalf("without a campaign: %d", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log;"); n != 0 {
		t.Fatalf("without a campaign, %d row(s) in the log", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents;"); n != 0 {
		t.Fatalf("without a campaign, %d gift(s)", n)
	}
	at := clock.Load() + 3600
	c := draft(t, s, CampaignInput{Description: "Scheduled", Rewards: gems(7), Target: CampaignTarget{All: true}, ScheduledAt: at})
	idle := draft(t, s, CampaignInput{Description: "Brouillon", Rewards: gems(1), Target: CampaignTarget{All: true}, ScheduledAt: at})
	if c, err := s.ScheduleCampaign(ctx, admin, c.ID, true); err != nil || c.State != CampaignScheduled {
		t.Fatalf("scheduling: %+v %v", c, err)
	}
	// Before the time: nothing goes out. A scheduled campaign becomes a draft again, and vice
	// versa.
	if n := sched.Tick(ctx); n != 0 {
		t.Fatalf("before the time: %d", n)
	}
	if c, err := s.UnscheduleCampaign(ctx, admin, c.ID); err != nil || c.State != CampaignDraft {
		t.Fatalf("back to draft: %+v %v", c, err)
	}
	if _, err := s.ScheduleCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	// At the time: started by the server, served, done.
	clock.Store(at)
	if n := sched.Tick(ctx); n != 1 {
		t.Fatalf("on time: %d", n)
	}
	end, _ := s.Campaign(ctx, c.ID)
	if end.State != CampaignDone || end.Delivered != 3 || end.StartedAt != at {
		t.Fatalf("scheduled campaign: %+v", end)
	}
	noDuplicate(t, d, c.ID, 3, 1, "Scheduled")
	recs, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.start", Limit: 5})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorSystem || recs[0].Result != audit.ResultOK {
		t.Errorf("start in the server's name: %+v", recs)
	}
	if b, _ := s.Campaign(ctx, idle.ID); b.State != CampaignDraft {
		t.Errorf("the draft went out: %+v", b)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Brouillon';"); n != 0 {
		t.Errorf("the draft served %d gift(s)", n)
	}

	// The loop: a wake-up starts a due campaign right away; shutdown exits it.
	k := draft(t, s, CampaignInput{Description: "Wake-up", Rewards: gems(1), Target: CampaignTarget{IDs: []string{"P1", "P2"}}})
	loop, cancel := context.WithCancel(ctx)
	looping := NewScheduler(s, time.Hour)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); looping.Run(loop) }()
	if _, err := s.LaunchCampaign(ctx, admin, k.ID, true); err != nil {
		t.Fatal(err)
	}
	looping.Kick()
	looping.Kick() // does not block
	deadline := time.Now().Add(10 * time.Second)
	for {
		if c, _ := s.Campaign(ctx, k.ID); c.State == CampaignDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the launched campaign was not served")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	noDuplicate(t, d, k.ID, 2, 1, "Wake-up")

	// A scheduled campaign with a gift that is no longer valid fails at its time, with the
	// reason.
	bad := draft(t, s, CampaignInput{Description: "Broken", Rewards: gems(1), Target: CampaignTarget{All: true}, ScheduledAt: clock.Load() + 60})
	if _, err := s.ScheduleCampaign(ctx, admin, bad.ID, true); err != nil {
		t.Fatal(err)
	}
	exec(t, d, `UPDATE admin_gift_campaigns SET rewards_json = '[{"type":"gems","id":"","count":99999}]' WHERE id = $1;`, bad.ID)
	clock.Add(120)
	sched.Tick(ctx)
	if c, _ := s.Campaign(ctx, bad.ID); c.State != CampaignFailed || !strings.Contains(i18n.Decode("en", c.Error), "count") {
		t.Errorf("invalid scheduled campaign: %+v", c)
	}
}

// TestCampaignMarks: a draft without players and a model never go out, nor lose their mark.
func TestCampaignMarks(t *testing.T) {
	s, d := newService(t)
	open := draft(t, s, CampaignInput{Rewards: gems(1), Target: CampaignTarget{Undecided: true, MinLevel: 3}, ScheduledAt: s.Now().Unix() + 3600})
	if !open.Target.Undecided || open.Target.MinLevel != 0 {
		t.Errorf("undecided draft: %+v", open.Target)
	}
	model := draft(t, s, CampaignInput{Rewards: gems(1), Target: CampaignTarget{All: true, Model: true}, ScheduledAt: s.Now().Unix() + 3600})
	if !model.Target.Model || !model.Target.All {
		t.Errorf("model: %+v", model.Target)
	}
	for id, want := range map[int64]*Error{open.ID: ErrNoTarget, model.ID: ErrCampaignModel} {
		if _, err := s.LaunchCampaign(ctx, admin, id, true); AsError(err) != want {
			t.Errorf("launch %d: %v, want %v", id, err, want)
		}
		if _, err := s.ScheduleCampaign(ctx, admin, id, true); AsError(err) != want {
			t.Errorf("schedule %d: %v, want %v", id, err, want)
		}
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE state = 'draft';"); n != 2 {
		t.Errorf("drafts left: %d", n)
	}
}

// TestSendCampaignTest: the gifts to one player, all or none, the campaign unchanged.
func TestSendCampaignTest(t *testing.T) {
	s, d := newService(t)
	c := draft(t, s, CampaignInput{Description: "Try me", Rewards: []CampaignReward{{Type: "gems", Count: 2}, {Type: "zel", Count: 300}}, Target: CampaignTarget{IDs: []string{"P2"}}})
	res, err := s.SendCampaignTest(ctx, admin, c.ID, "271 828 182")
	if err != nil || res.PlayerID != "P1" || res.Gifts != 2 {
		t.Fatalf("test: %+v %v", res, err)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1' AND description = 'Try me';"); n != 2 {
		t.Errorf("gifts of the test: %d", n)
	}
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id != 'P1';") + count(t, d, "SELECT COUNT(*) AS n FROM admin_gift_deliveries;"); n != 0 {
		t.Errorf("something else was sent or marked as served: %d", n)
	}
	if got, _ := s.Campaign(ctx, c.ID); got.State != CampaignDraft || got.Delivered != 0 {
		t.Errorf("campaign after the test: %+v", got)
	}
	if _, err = s.SendCampaignTest(ctx, admin, c.ID, "nope"); AsError(err) != ErrNoPlayer {
		t.Errorf("unknown player: %v", err)
	}
	if _, err = s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SendCampaignTest(ctx, admin, c.ID, "P1"); AsError(err) != ErrCampaignState {
		t.Errorf("test of a campaign on its way: %v", err)
	}
	ok, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.test", Result: audit.ResultOK, Limit: 5})
	refused, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.test", Limit: 9})
	if len(ok) != 1 || len(refused) != 3 {
		t.Errorf("audit: %d done, %d in all", len(ok), len(refused))
	}
}
