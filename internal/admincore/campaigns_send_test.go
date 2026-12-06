package admincore

// Start and sending of a campaign (batch 128, reviews 5-03 and 4-05): the password
// re-entry for a mass start is judged by the service, on the campaign read in the start's
// transaction; the sending reads the remaining players once, not at each batch.

import "testing"

func TestCampaignMassAsksReentry(t *testing.T) {
	s, d := newService(t)
	refusals := func() int64 {
		res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action LIKE 'gifts.campaign.%' AND result <> 'ok';")
		if err != nil {
			t.Fatal(err)
		}
		return res.Front().Int64("n")
	}
	all := draft(t, s, CampaignInput{Title: "All", Rewards: gems(1), Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, all.ID, false); err != ErrNeedsReauth {
		t.Fatalf("start to all without re-entry: %v (want ErrNeedsReauth)", err)
	}
	if _, err := s.ScheduleCampaign(ctx, admin, all.ID, false); err != ErrNeedsReauth {
		t.Fatalf("scheduling to all without re-entry: %v (want ErrNeedsReauth)", err)
	}
	if c, _ := s.Campaign(ctx, all.ID); c.State != CampaignDraft {
		t.Fatalf("the campaign went out: %s", c.State)
	}
	if n := refusals(); n != 0 {
		t.Errorf("%d refusals in the log for a mere re-entry request", n)
	}
	if c, err := s.LaunchCampaign(ctx, admin, all.ID, true); err != nil || c.State != CampaignRunning {
		t.Fatalf("start to all after re-entry: %+v %v", c, err)
	}
	// Named players: no re-entry.
	named := draft(t, s, CampaignInput{Title: "Named", Rewards: gems(1), Target: CampaignTarget{IDs: []string{"P2"}}})
	if c, err := s.LaunchCampaign(ctx, admin, named.ID, false); err != nil || c.State != CampaignRunning {
		t.Fatalf("start to a named player: %+v %v", c, err)
	}
}

// A sending reloaded all players and all deliveries before each batch of 200 (batch 128,
// review 4-05): P/200 reloads of P rows, holding the single connection that long. The
// queue of remaining players is read once, then reloaded to confirm the end.
func TestCampaignReadsPlayersOnce(t *testing.T) {
	s, d := newService(t)
	crowd(t, d, 997) // 1000 players: five batches
	c := draft(t, s, CampaignInput{Description: "File", Rewards: gems(1), Target: CampaignTarget{All: true}})
	if _, err := s.LaunchCampaign(ctx, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	scans := 0
	campaignScan = func() { scans++ }
	t.Cleanup(func() { campaignScan = nil })
	if err := s.RunCampaign(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	done, _ := s.Campaign(ctx, c.ID)
	if done.State != CampaignDone || done.Delivered != 1000 {
		t.Fatalf("campaign: %+v", done)
	}
	noDuplicate(t, d, c.ID, 1000, 1, "File")
	if scans > 2 {
		t.Errorf("%d reads of the players for 5 batches (want 2: the queue, then the end)", scans)
	}
}
