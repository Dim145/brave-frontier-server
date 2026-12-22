package guildraid

// Guild raid seasons and rounds (batch R4), scheduled by the admin only (maintainer decision,
// study § 10 bis): tables guild_raid_seasons and guild_raid_rounds. The server derives the
// current round and its phase from them; the client counts the remaining durations from
// reception (Round.PhaseRemaining). docs/guild-raids.md § 7.

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"bfserver/internal/db"
)

// Season is a season: its map, and after the last round, the display of the results (until
// ResultEnd) then the end of season (until End).
type Season struct {
	ID        int32
	MapID     int32
	ResultEnd int64
	End       int64
	Rounds    []RoundTimes
	// GhostOnly: each room faces the ghost, even when other guilds play the match (user
	// decision: other guilds or ghosts, as chosen; batch R9).
	GhostOnly bool
}

// RoundTimes is a match of a round ("Match 1-2": round 1, match 2) and its times (Unix
// seconds): preparation (rooms, guardians) from PrepStart to PrepEnd, closed preparation until
// BattleStart, battle until BattleEnd, tally until ConsolidationEnd; rest (CONSOLIDATION)
// until the next match.
type RoundTimes struct {
	Round            int32
	Match            int32
	PrepStart        int64
	PrepEnd          int64
	BattleStart      int64
	BattleEnd        int64
	ConsolidationEnd int64
}

// Start returns the start of the season (preparation of its first round).
func (s Season) Start() int64 {
	if len(s.Rounds) == 0 {
		return s.End
	}
	return s.Rounds[0].PrepStart
}

// Validate checks: rounds numbered 1, 2… in time order, increasing times, results and end
// after the last round.
func (s Season) Validate() error {
	if s.ID <= 0 || s.MapID <= 0 {
		return errors.New("a season needs an id and a map")
	}
	if len(s.Rounds) == 0 {
		return errors.New("a season needs at least one round")
	}
	prev := int64(0)
	for i, r := range s.Rounds {
		if r.Round < 1 || r.Match < 1 || i > 0 && !(r.Round > s.Rounds[i-1].Round ||
			r.Round == s.Rounds[i-1].Round && r.Match > s.Rounds[i-1].Match) {
			return fmt.Errorf("match %d-%d: rounds and matches start at 1 and go up with time", r.Round, r.Match)
		}
		ts := []int64{r.PrepStart, r.PrepEnd, r.BattleStart, r.BattleEnd, r.ConsolidationEnd}
		for _, t := range ts {
			if t < prev {
				return fmt.Errorf("round %d: times must not go back", r.Round)
			}
			prev = t
		}
		if r.PrepEnd <= r.PrepStart || r.BattleEnd <= r.BattleStart {
			return fmt.Errorf("round %d: preparation and battle must last", r.Round)
		}
	}
	if s.ResultEnd < prev || s.End < s.ResultEnd {
		return errors.New("results and season end come after the last round")
	}
	return nil
}

// RoundAt returns the current round of a season at time now, its phase and the time left;
// false outside the season (before its first preparation or after its end).
func (s Season) RoundAt(now int64) (Round, bool) {
	if len(s.Rounds) == 0 || now < s.Start() || now >= s.End {
		return Round{}, false
	}
	r := Round{SeasonID: s.ID, ServerTime: now}
	set := func(t RoundTimes, phase string, until int64) (Round, bool) {
		r.RoundID, r.MatchID = t.Round, t.Match
		r.PreparationEnd, r.BattlePreparationEnd = t.PrepEnd, t.BattleStart
		r.BattleEnd, r.ConsolidationEnd = t.BattleEnd, t.ConsolidationEnd
		r.Phase, r.PhaseRemaining = phase, until-now
		if phase == PhaseBattle {
			// Outpost relocation: every hour since the start of the battle (batch R6).
			r.OutpostRelocateRemain = 3600 - (now-t.BattleStart)%3600
		}
		return r, true
	}
	for i, t := range s.Rounds {
		switch {
		case now < t.PrepEnd:
			if now < t.PrepStart {
				// Rest between two matches: the previous match, in CONSOLIDATION.
				return set(s.Rounds[i-1], PhaseConsolidation, t.PrepStart)
			}
			return set(t, PhasePrep, t.PrepEnd)
		case now < t.BattleStart:
			return set(t, PhasePrepClosed, t.BattleStart)
		case now < t.BattleEnd:
			return set(t, PhaseBattle, t.BattleEnd)
		case now < t.ConsolidationEnd:
			return set(t, PhaseBattleEnd, t.ConsolidationEnd)
		}
	}
	last := s.Rounds[len(s.Rounds)-1]
	if now < s.ResultEnd {
		return set(last, PhaseSeasonResult, s.ResultEnd)
	}
	return set(last, PhaseSeasonEnd, s.End)
}

// LoadSeasons returns the scheduled seasons, oldest first.
func LoadSeasons(ctx context.Context, d db.Database) ([]Season, error) {
	rows, err := d.Exec(ctx, "SELECT id, map_id, result_end, end_at, ghost_only FROM guild_raid_seasons ORDER BY id;")
	if err != nil {
		return nil, err
	}
	byID := map[int32]*Season{}
	var out []Season
	for _, r := range rows.Rows() {
		out = append(out, Season{ID: r.Int32("id"), MapID: r.Int32("map_id"), ResultEnd: r.Int64("result_end"), End: r.Int64("end_at"),
			GhostOnly: r.Int32("ghost_only") == 1})
	}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	rr, err := d.Exec(ctx, "SELECT season_id, round_id, match_id, prep_start, prep_end, battle_start, battle_end, consolidation_end"+
		" FROM guild_raid_rounds ORDER BY season_id, round_id, match_id;")
	if err != nil {
		return nil, err
	}
	for _, r := range rr.Rows() {
		s := byID[r.Int32("season_id")]
		if s == nil {
			continue
		}
		s.Rounds = append(s.Rounds, RoundTimes{Round: r.Int32("round_id"), Match: r.Int32("match_id"), PrepStart: r.Int64("prep_start"),
			PrepEnd: r.Int64("prep_end"), BattleStart: r.Int64("battle_start"), BattleEnd: r.Int64("battle_end"),
			ConsolidationEnd: r.Int64("consolidation_end")})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start() < out[j].Start() })
	return out, nil
}

// SaveSeason creates or replaces a season and its rounds (the admin).
func SaveSeason(ctx context.Context, d db.Database, s Season) error {
	if err := s.Validate(); err != nil {
		return err
	}
	// One transaction: a reader never finds the season without its rounds.
	return db.RunInTx(ctx, d, func(tx *db.Tx) error { return writeSeason(ctx, tx, s) })
}

// ErrSeasonExists: CreateSeason found a season of this number.
var ErrSeasonExists = errors.New("guildraid: this season is already scheduled")

// takeWriteLock is the first query of every game transaction (gme.KTakeWriteLock): an UPDATE
// that touches no row and makes the transaction a writer from its start.
const takeWriteLock = "UPDATE migration_status SET hash = hash WHERE 0;"

// CreateSeason writes a new season; ErrSeasonExists when its number is taken. The check and the
// write share one transaction that takes the write lock first: of two schedulings of the same
// number at the same moment, one is refused instead of replacing the other.
func CreateSeason(ctx context.Context, d db.Database, s Season) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return db.RunInTx(ctx, d, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, takeWriteLock); err != nil {
			return err
		}
		taken, err := tx.Exec(ctx, "SELECT id FROM guild_raid_seasons WHERE id = $1;", s.ID)
		if err != nil {
			return err
		}
		if !taken.Empty() {
			return ErrSeasonExists
		}
		return writeSeason(ctx, tx, s)
	})
}

// writeSeason replaces the season of this number and its rounds.
func writeSeason(ctx context.Context, tx *db.Tx, s Season) error {
	ghost := 0
	if s.GhostOnly {
		ghost = 1
	}
	if _, err := tx.Exec(ctx, "INSERT OR REPLACE INTO guild_raid_seasons (id, map_id, result_end, end_at, ghost_only) VALUES ($1, $2, $3, $4, $5);",
		s.ID, s.MapID, s.ResultEnd, s.End, ghost); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM guild_raid_rounds WHERE season_id = $1;", s.ID); err != nil {
		return err
	}
	for _, r := range s.Rounds {
		if _, err := tx.Exec(ctx, "INSERT INTO guild_raid_rounds (season_id, round_id, match_id, prep_start, prep_end, battle_start, battle_end, consolidation_end)"+
			" VALUES ($1, $2, $3, $4, $5, $6, $7, $8);", s.ID, r.Round, r.Match, r.PrepStart, r.PrepEnd, r.BattleStart, r.BattleEnd, r.ConsolidationEnd); err != nil {
			return err
		}
	}
	return nil
}

// CurrentRound returns the current round, across all seasons (the most recent that covers
// now), and the list of started seasons (most recent first) for the ranking selector.
func CurrentRound(ctx context.Context, d db.Database, now int64) (Round, Season, []int32, bool, error) {
	seasons, err := LoadSeasons(ctx, d)
	if err != nil {
		return Round{}, Season{}, nil, false, err
	}
	var started []int32
	for i := len(seasons) - 1; i >= 0; i-- {
		if seasons[i].Start() <= now {
			started = append(started, seasons[i].ID)
		}
	}
	for i := len(seasons) - 1; i >= 0; i-- {
		if r, ok := seasons[i].RoundAt(now); ok {
			return r, seasons[i], started, true, nil
		}
	}
	return Round{}, Season{}, started, false, nil
}
