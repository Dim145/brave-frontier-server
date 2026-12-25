package admincore

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/gme"
)

// TestCampaignFrench: each player finds the gifts with the text of the language of their game;
// the next date of a series keeps the French, and a trial follows the language of its player.
func TestCampaignFrench(t *testing.T) {
	_, d := newService(t) // P1, P2, P3
	var clock atomic.Int64
	clock.Store(1_800_000_000)
	s := New(Options{DB: d, Now: func() time.Time { return time.Unix(clock.Load(), 0) }, Log: quiet})
	for id, lang := range map[string]string{"P1": "fr", "P2": "es"} { // P3: never announced
		if _, err := gme.RecordPlayerLanguage(ctx, d, id, lang); err != nil {
			t.Fatal(err)
		}
	}
	text := func(id string) string {
		t.Helper()
		var out []string
		for _, r := range exec(t, d, "SELECT description FROM user_presents WHERE user_id = $1 ORDER BY present_id;", id).Rows() {
			out = append(out, r.String("description"))
		}
		return strings.Join(out, "|")
	}
	at := clock.Load() + 3600
	c := draft(t, s, CampaignInput{Title: "Winter", Description: "Stay warm", TitleFR: " Hiver ", DescriptionFR: " Couvrez-vous ",
		Rewards: gems(1), Target: CampaignTarget{All: true}, ScheduledAt: at, Repeat: CampaignWeekly})
	if c.TitleFR != "Hiver" || c.DescriptionFR != "Couvrez-vous" {
		t.Fatalf("draft: %+v", c)
	}
	if p, err := s.PreviewCampaign(ctx, c.Target, 5); err != nil || p.Total != 3 || p.French != 1 {
		t.Errorf("preview: %+v %v", p, err)
	}
	for _, id := range []string{"P1", "P3"} {
		if _, err := s.SendCampaignTest(ctx, admin, c.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := text("P1"), text("P3"); a != "Couvrez-vous" || b != "Stay warm" {
		t.Errorf("trial: %q, %q", a, b)
	}
	exec(t, d, "DELETE FROM user_presents;")
	if _, err := s.ScheduleCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	clock.Store(at)
	if n := NewScheduler(s, 0).Tick(ctx); n != 1 {
		t.Fatalf("sent: %d", n)
	}
	if a, b, x := text("P1"), text("P2"), text("P3"); a != "Couvrez-vous" || b != "Stay warm" || x != "Stay warm" {
		t.Errorf("delivered: %q, %q, %q", a, b, x)
	}
	next, err := s.Campaign(ctx, c.ID+1)
	if err != nil || next.State != CampaignScheduled || next.TitleFR != "Hiver" || next.DescriptionFR != "Couvrez-vous" {
		t.Errorf("next date of the series: %+v %v", next, err)
	}

	// No French, or the title alone: the English text, for everybody, and nothing about French in
	// the audit log of a campaign that has none.
	exec(t, d, "DELETE FROM user_presents;")
	for i, in := range []CampaignInput{{Description: "Plain"}, {Description: "Plain", TitleFR: "Titre"}} {
		in.Rewards, in.Target = gems(1), CampaignTarget{IDs: []string{"P1"}}
		c := draft(t, s, in)
		if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
			t.Fatal(err)
		}
		NewScheduler(s, 0).Tick(ctx)
		if got := text("P1"); got != strings.TrimPrefix(strings.Repeat("|Plain", i+1), "|") {
			t.Errorf("without a French text: %q", got)
		}
	}
	recs, _ := audit.List(ctx, d, audit.Filter{Action: "gifts.campaign.create", Limit: 9})
	french := 0
	for _, r := range recs {
		if strings.Contains(r.AfterJSON, "_fr") {
			french++
		}
	}
	if len(recs) != 3 || french != 2 {
		t.Errorf("audit: %d creation(s), %d with French", len(recs), french)
	}

	// Emptied: back to the English.
	c = draft(t, s, CampaignInput{TitleFR: "a", DescriptionFR: "b", Rewards: gems(1), Target: CampaignTarget{All: true}})
	in := c.CampaignInput
	in.TitleFR, in.DescriptionFR = "", ""
	if c, err = s.SaveCampaign(ctx, admin, c.ID, in); err != nil || c.TitleFR+c.DescriptionFR != "" {
		t.Errorf("emptied: %+v %v", c, err)
	}
	for field, in := range map[string]CampaignInput{"title_fr": {TitleFR: strings.Repeat("é", 81)}, "description_fr": {DescriptionFR: strings.Repeat("é", 201)}} {
		in.Title, in.Rewards, in.Target = "a", gems(1), CampaignTarget{All: true}
		if _, problems := CheckCampaign(in); len(problems) != 1 || problems[0].Field != field {
			t.Errorf("%s: %+v", field, problems)
		}
	}
}
