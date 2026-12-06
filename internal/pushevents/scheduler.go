// Package pushevents sends the scheduled push notifications (Go extension,
// docs/push-notifications.md): the new game week, the start of the battle of a guild raid
// round, the rewards of a finished round. One loop per minute; each announcement is recorded in
// push_milestones (name is unique), so that a restart announces nothing twice. An announcement
// missed by more than 30 minutes (server stopped) is not made at all.
package pushevents

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/push"
)

// Late is the delay beyond which a scheduled announcement is abandoned.
const Late = 30 * 60

// Scheduler is the loop of scheduled announcements.
type Scheduler struct {
	s   *push.Service
	d   db.Database
	log *slog.Logger
}

// New returns the scheduler of module s (its database).
func New(s *push.Service, log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.Default()
	}
	return &Scheduler{s: s, d: s.DB(), log: log}
}

// Run calls Tick every minute until ctx ends.
func (p *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := p.Tick(ctx, time.Now().Unix()); err != nil && ctx.Err() == nil {
			p.log.Warn("push: scheduled announcements", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// claim records the milestone key; true if it was not recorded yet (a single announcement per
// milestone, even with two servers on the same database).
func (p *Scheduler) claim(ctx context.Context, key string, now int64) (bool, error) {
	res, err := p.d.Exec(ctx, "INSERT INTO push_milestones(name, done_at) VALUES($1,$2) ON CONFLICT(name) DO NOTHING;", key, now)
	if err != nil {
		return false, err
	}
	return res.AffectedRows() == 1, nil
}

// due reports whether the instant at passed less than Late seconds ago.
func due(at, now int64) bool { return at > 0 && now >= at && now-at < Late }

// Tick makes the announcements due at the instant now.
func (p *Scheduler) Tick(ctx context.Context, now int64) error {
	if err := p.week(ctx, now); err != nil {
		return err
	}
	return p.raids(ctx, now)
}

// week announces the new game week (Monday midnight, server time zone) to all registered players.
func (p *Scheduler) week(ctx context.Context, now int64) error {
	week := gme.GameWeekAt(now)
	start := gme.GameWeekStart(week)
	if !due(start, now) {
		return nil
	}
	ok, err := p.claim(ctx, fmt.Sprintf("week:%d", week), now)
	if err != nil || !ok {
		return err
	}
	event, gates := "", []string(nil)
	if cat := catalog.Current(); cat != nil {
		m := cat.At(time.Unix(start+3600, 0).UTC())
		if m.Event != nil {
			event = m.Event.Name
		}
		for _, g := range m.Featured {
			if g.Title != "" && len(gates) < 3 {
				gates = append(gates, g.Title)
			}
		}
	}
	rep := p.s.Broadcast(ctx, push.WeekNotification(week, event, gates))
	p.log.Info("push: new week announced", "week", week, "report", fmt.Sprint(rep))
	return nil
}

// raids announces the start of the battle of each round (to the guilds that have a room in it),
// then the rewards of a finished round (to the players who played in it).
func (p *Scheduler) raids(ctx context.Context, now int64) error {
	seasons, err := guildraid.LoadSeasons(ctx, p.d)
	if err != nil {
		return err
	}
	for _, s := range seasons {
		ends := map[int32]int64{}
		for _, t := range s.Rounds {
			ends[t.Round] = max(ends[t.Round], t.ConsolidationEnd)
			if !due(t.BattleStart, now) {
				continue
			}
			ok, err := p.claim(ctx, fmt.Sprintf("battle:%d:%d:%d", s.ID, t.Round, t.Match), now)
			if err != nil {
				return err
			}
			if ok {
				if err := p.battle(ctx, s.ID, t.Round); err != nil {
					return err
				}
			}
		}
		for round, end := range ends {
			if !due(end, now) {
				continue
			}
			ok, err := p.claim(ctx, fmt.Sprintf("rewards:%d:%d", s.ID, round), now)
			if err != nil {
				return err
			}
			if ok {
				if err := p.rewards(ctx, s.ID, round); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (p *Scheduler) battle(ctx context.Context, season, round int32) error {
	res, err := p.d.Exec(ctx, "SELECT DISTINCT guild_id FROM guild_raid_rooms WHERE season_id=$1 AND round_id=$2 AND guild_id>0;", season, round)
	if err != nil {
		return err
	}
	for _, row := range res.Rows() {
		g := row.Int32("guild_id")
		p.s.NotifyGuild(ctx, g, guildraid.PresentMembers(g), push.RaidBattleNotification(round))
	}
	p.log.Info("push: round battle announced", "season", season, "round", round, "guilds", res.Len())
	return nil
}

func (p *Scheduler) rewards(ctx context.Context, season, round int32) error {
	res, err := p.d.Exec(ctx,
		"SELECT DISTINCT m.user_id AS user_id FROM guild_raid_room_members m JOIN guild_raid_rooms r ON r.id = m.room_id"+
			" WHERE r.season_id=$1 AND r.round_id=$2"+
			" UNION SELECT DISTINCT l.user_id AS user_id FROM guild_raid_battle_log l JOIN guild_raid_rooms r ON r.id = l.room_id"+
			" WHERE r.season_id=$1 AND r.round_id=$2;", season, round)
	if err != nil {
		return err
	}
	ids := make([]string, 0, res.Len())
	for _, row := range res.Rows() {
		ids = append(ids, row.String("user_id"))
	}
	p.s.Notify(ctx, ids, push.RaidRewardsNotification(round))
	p.log.Info("push: round rewards announced", "season", season, "round", round, "players", len(ids))
	return nil
}
