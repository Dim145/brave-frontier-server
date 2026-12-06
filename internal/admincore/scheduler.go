package admincore

// Scheduler of the gift campaigns (batch W10, docs/web/gifts.md). It runs in the game
// server process: at its startup then every 30 seconds (or as soon as it is woken), it reads
// the campaigns waiting for it, and only those:
//
//   - scheduled ones whose time has come: launched on behalf of the server (audit "system");
//   - running ones: served to the end (on the first pass, these are the ones a restart
//     interrupted: the resume is written to the log);
//   - cancelled ones whose withdrawal is not finished: withdrawal resumed.
//
// With no campaign in one of these states, a pass is one read that returns no rows: nothing
// is written, no game request waits.

import (
	"context"
	"log/slog"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
)

// SchedulerInterval is the scheduler period.
const SchedulerInterval = 30 * time.Second

// Scheduler is the campaign scheduler of a service.
type Scheduler struct {
	s     *Service
	every time.Duration
	kick  chan struct{}
	first bool
	log   *slog.Logger
}

// NewScheduler prepares the scheduler; every <= 0: SchedulerInterval.
func NewScheduler(s *Service, every time.Duration) *Scheduler {
	if every <= 0 {
		every = SchedulerInterval
	}
	return &Scheduler{s: s, every: every, kick: make(chan struct{}, 1), first: true, log: s.log}
}

// Kick wakes the scheduler without waiting for the next period (a campaign has just been
// launched or cancelled). Never blocks.
func (sc *Scheduler) Kick() {
	select {
	case sc.kick <- struct{}{}:
	default:
	}
}

// Run is the loop, until ctx is cancelled (server shutdown). A batch in progress finishes
// or is cancelled entirely; the campaign stays "running" and resumes at the next startup.
func (sc *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(sc.every)
	defer ticker.Stop()
	for {
		sc.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-sc.kick:
		}
	}
}

// Tick runs one pass; returns the number of campaigns handled.
func (sc *Scheduler) Tick(ctx context.Context) int {
	resumed := sc.first
	sc.first = false
	n, err := sc.s.RunDueCampaigns(ctx, resumed)
	if err != nil && ctx.Err() == nil {
		sc.log.Error("gift campaign scheduler", "error", err)
	}
	return n
}

// RunDueCampaigns handles the campaigns waiting for the scheduler (see the header) and
// returns their number. resumed: first pass since startup, the campaigns found "running" are
// resumes (gifts.campaign.resume, actor system). The error of one campaign does not stop
// the others; the first one is returned.
func (s *Service) RunDueCampaigns(ctx context.Context, resumed bool) (handled int, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT id, state, title, delivered FROM admin_gift_campaigns WHERE (state = 'scheduled' AND scheduled_at <= $1)"+
			" OR state = 'running' OR (state = 'cancelled' AND error = $2) ORDER BY id;", s.now().Unix(), CampaignWithdrawing)
	if err != nil {
		return 0, err
	}
	var first error
	keep := func(err error) {
		if err != nil && first == nil && ctx.Err() == nil {
			first = err
		}
	}
	for _, row := range rows.Rows() {
		if ctx.Err() != nil {
			break
		}
		id := row.Int64("id")
		handled++
		switch row.String("state") {
		case CampaignScheduled:
			if _, err := s.LaunchCampaign(ctx, SystemActor(), id, true); err != nil {
				// A scheduled campaign that cannot start (gift became invalid) fails.
				if AsError(err) != nil && AsError(err) != ErrCampaignState {
					s.failScheduled(ctx, id, err)
				}
				keep(err)
				continue
			}
			keep(s.RunCampaign(ctx, id))
		case CampaignRunning:
			if resumed {
				c := campaignChange(SystemActor(), "gifts.campaign.resume", id)
				c.summary = tr.M("campaign \"%s\" resumed after a restart: %d player(s) already served", row.String("title"),
					row.Int64("delivered"))
				_, _ = audit.Write(ctx, s.db, c.entry(audit.ResultOK, ""))
			}
			keep(s.RunCampaign(ctx, id))
		case CampaignCancelled:
			_, _, err := s.WithdrawCampaign(ctx, SystemActor(), id)
			keep(err)
		}
	}
	return handled, first
}

// failScheduled moves a scheduled campaign that cannot start to "failed", with the reason
// (gifts.campaign.fail).
func (s *Service) failScheduled(ctx context.Context, id int64, cause error) {
	c := campaignChange(SystemActor(), "gifts.campaign.fail", id)
	c.summary = tr.M("scheduled campaign not started: %s", cause)
	_ = s.write(ctx, c, func(tx *db.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE admin_gift_campaigns SET state = 'failed', finished_at = $1, error = $2"+
			" WHERE id = $3 AND state = 'scheduled';", s.now().Unix(), campaignError(cause), id)
		return err
	})
}
