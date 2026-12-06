package guildraid

import (
	"context"
	"errors"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Guild raid admin (batch R10): what the web admin and the MCP tools share. Maintainer decision:
// seasons are scheduled only through the admin.

// SeasonPlan is a season to generate: its matches follow one another from Start, each with its
// preparation, its closed preparation, its battle and its tally, then a rest.
type SeasonPlan struct {
	ID            int32
	MapID         int32
	Start         int64 // start of the first match's preparation (Unix time)
	Rounds        int32 // rounds
	Matches       int32 // matches per round
	Prep          time.Duration
	Closed        time.Duration
	Battle        time.Duration
	Consolidation time.Duration
	Rest          time.Duration // between two matches
	Results       time.Duration // results after the last match
	GhostOnly     bool
}

// DefaultSeasonPlan returns reasonable durations (invented: the wiki gives a battle of a few
// hours and a preparation the day before).
func DefaultSeasonPlan() SeasonPlan {
	return SeasonPlan{MapID: 801, Rounds: 1, Matches: 1, Prep: 24 * time.Hour, Closed: time.Minute,
		Battle: 5 * time.Hour, Consolidation: time.Hour, Rest: 0, Results: 48 * time.Hour}
}

// GenerateSeason returns the season of the plan (checked by Season.Validate).
func GenerateSeason(p SeasonPlan) (Season, error) {
	if p.ID <= 0 || p.MapID <= 0 || p.Start <= 0 {
		return Season{}, errors.New("season needs an id, a map and a start")
	}
	if p.Rounds < 1 || p.Rounds > 20 || p.Matches < 1 || p.Matches > 10 {
		return Season{}, errors.New("season needs 1 to 20 rounds of 1 to 10 matches")
	}
	if p.Prep <= 0 || p.Closed < 0 || p.Battle <= 0 || p.Consolidation < 0 || p.Rest < 0 || p.Results <= 0 {
		return Season{}, errors.New("season durations must be positive")
	}
	sec := func(d time.Duration) int64 { return int64(d / time.Second) }
	s := Season{ID: p.ID, MapID: p.MapID, GhostOnly: p.GhostOnly}
	t := p.Start
	for r := int32(1); r <= p.Rounds; r++ {
		for m := int32(1); m <= p.Matches; m++ {
			rt := RoundTimes{Round: r, Match: m, PrepStart: t, PrepEnd: t + sec(p.Prep)}
			rt.BattleStart = rt.PrepEnd + sec(p.Closed)
			rt.BattleEnd = rt.BattleStart + sec(p.Battle)
			rt.ConsolidationEnd = rt.BattleEnd + sec(p.Consolidation)
			s.Rounds = append(s.Rounds, rt)
			t = rt.ConsolidationEnd + sec(p.Rest)
		}
	}
	last := s.Rounds[len(s.Rounds)-1].ConsolidationEnd
	s.ResultEnd = last + sec(p.Results)
	s.End = s.ResultEnd + 3600
	return s, s.Validate()
}

// SeasonRooms returns the number of rooms opened during a season.
func SeasonRooms(ctx context.Context, d db.Database, id int32) (int64, error) {
	r, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM guild_raid_rooms WHERE season_id = $1;", id)
	if err != nil || r.Len() == 0 {
		return 0, err
	}
	return r.Front().Int64("n"), nil
}

// ErrSeasonPlayed: a season in which rooms were opened cannot be deleted (its battles, its
// scores and its objectives refer to it).
var ErrSeasonPlayed = errors.New("rooms were opened during this season")

// DeleteSeason removes a season that was not played, and its matches.
func DeleteSeason(ctx context.Context, d db.Database, id int32) error {
	n, err := SeasonRooms(ctx, d, id)
	if err != nil {
		return err
	}
	if n > 0 {
		return ErrSeasonPlayed
	}
	if _, err := d.Exec(ctx, "DELETE FROM guild_raid_rounds WHERE season_id = $1;", id); err != nil {
		return err
	}
	_, err = d.Exec(ctx, "DELETE FROM guild_raid_seasons WHERE id = $1;", id)
	return err
}

// SetSeasonGhostOnly: does each room of the season face the ghost?
func SetSeasonGhostOnly(ctx context.Context, d db.Database, id int32, ghost bool) (bool, error) {
	v := 0
	if ghost {
		v = 1
	}
	r, err := d.Exec(ctx, "UPDATE guild_raid_seasons SET ghost_only = $1 WHERE id = $2;", v, id)
	if err != nil {
		return false, err
	}
	return r.AffectedRows() > 0, nil
}

// ReloadContent reloads server/guild_raid.json from the overlay read at startup (after a
// change through the overlay); if rejected, the previous data stays in service.
func ReloadContent() error {
	content.RLock()
	root, prev, status := content.root, content.c, content.status
	content.RUnlock()
	if err := LoadContent(root); err != nil {
		content.Lock()
		content.c, content.status = prev, status
		content.Unlock()
		return err
	}
	return nil
}

// Summary returns what the data in service contains, for the admin.
func Summary(c *Content) i18n.Msg {
	if c == nil {
		return tr.N("no data in service")
	}
	return tr.M("%d guardian groups, %d maps, %d difficulties, %d actions, %d objectives, %d outpost missions",
		len(c.Guardians.Groups), len(c.Raid.Maps), len(c.Raid.Difficulties), len(c.Raid.Actions), len(c.Raid.Quests),
		len(c.Raid.OutpostMissions))
}
