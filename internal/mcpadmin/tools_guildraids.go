package mcpadmin

// MCP tools of the guild raids (batch R10, docs/guild-raids.md § 13): the state of the mode
// and the data, the seasons (scheduled by the admin only, the maintainer's decision), their
// opponent, their removal (two steps), the reload of the data. Same rules as the "Guild
// raids" module of the web admin (guildraid.GenerateSeason, DeleteSeason…).

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/mcpkeys"
)

type raidSeasonInput struct {
	Season       int32   `json:"season" jsonschema:"the number of the season (\"Season N\"), free"`
	Map          int32   `json:"map,omitempty" jsonschema:"the map of the data (801 by default)"`
	Start        string  `json:"start" jsonschema:"start of the first preparation, server time: 2026-12-01 20:00"`
	Rounds       int32   `json:"rounds,omitempty" jsonschema:"rounds, 1 to 20 (1 by default)"`
	Matches      int32   `json:"matches,omitempty" jsonschema:"matches per round, 1 to 10 (1 by default)"`
	Preparation  float64 `json:"prep_h,omitempty" jsonschema:"preparation of each match, in hours (24 by default)"`
	Close        float64 `json:"close_min,omitempty" jsonschema:"closed preparation, in minutes (1 by default)"`
	Combat       float64 `json:"battle_h,omitempty" jsonschema:"battle of each match, in hours (5 by default)"`
	Countdown    float64 `json:"countdown_h,omitempty" jsonschema:"count after the battle, in hours (1 by default)"`
	Rest         float64 `json:"rest_h,omitempty" jsonschema:"rest between two matches, in hours (0 by default)"`
	ResultsHours float64 `json:"results_h,omitempty" jsonschema:"results after the last match, in hours (48 by default)"`
	Ghost        bool    `json:"ghost,omitempty" jsonschema:"each room faces the ghost (otherwise the guilds of the same match face each other)"`
}

// plan is the season plan of the input, the defaults filled in.
func (in raidSeasonInput) plan() (guildraid.SeasonPlan, error) {
	p := guildraid.DefaultSeasonPlan()
	p.ID, p.GhostOnly = in.Season, in.Ghost
	if in.Map != 0 {
		p.MapID = in.Map
	}
	if in.Rounds != 0 {
		p.Rounds = in.Rounds
	}
	if in.Matches != 0 {
		p.Matches = in.Matches
	}
	set := func(d *time.Duration, v float64, unit time.Duration) {
		if v != 0 {
			*d = time.Duration(v * float64(unit))
		}
	}
	set(&p.Prep, in.Preparation, time.Hour)
	set(&p.Closed, in.Close, time.Minute)
	set(&p.Battle, in.Combat, time.Hour)
	set(&p.Consolidation, in.Countdown, time.Hour)
	set(&p.Rest, in.Rest, time.Hour)
	set(&p.Results, in.ResultsHours, time.Hour)
	t, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(in.Start), gme.LocalZone())
	if err != nil {
		return p, refusal{"\"start\": a server date and time, 2026-12-01 20:00"}
	}
	p.Start = t.Unix()
	return p, nil
}

type raidOpponentInput struct {
	Season int32 `json:"season" jsonschema:"the number of the season"`
	Ghost  bool  `json:"ghost" jsonschema:"true: each room faces the ghost; false: the guilds of the same match face each other"`
}

type raidDeleteInput struct {
	Season       int32  `json:"season" jsonschema:"the number of the season"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

func raidWhen(t int64) string {
	if t == 0 {
		return ""
	}
	return time.Unix(t, 0).In(gme.LocalZone()).Format("2006-01-02 15:04")
}

func raidSeasonView(ctx context.Context, h *Handler, s guildraid.Season) map[string]any {
	rooms, _ := guildraid.SeasonRooms(ctx, h.cfg.DB, s.ID)
	matches := []map[string]any{}
	for _, t := range s.Rounds {
		matches = append(matches, map[string]any{"match": strconv.Itoa(int(t.Round)) + "-" + strconv.Itoa(int(t.Match)),
			"preparation": raidWhen(t.PrepStart), "battle": raidWhen(t.BattleStart), "battle_end": raidWhen(t.BattleEnd),
			"countdown_end": raidWhen(t.ConsolidationEnd)})
	}
	return map[string]any{"season": s.ID, "map": s.MapID, "ghost_only": s.GhostOnly, "rooms": rooms,
		"results_until": raidWhen(s.ResultEnd), "end": raidWhen(s.End), "matches": matches}
}

func raidSeason(ctx context.Context, h *Handler, id int32) (guildraid.Season, error) {
	seasons, err := guildraid.LoadSeasons(ctx, h.cfg.DB)
	if err != nil {
		return guildraid.Season{}, err
	}
	for _, s := range seasons {
		if s.ID == id {
			return s, nil
		}
	}
	return guildraid.Season{}, refusal{"season " + strconv.Itoa(int(id)) + " not found"}
}

func (h *Handler) guildRaidTools() []tool {
	if h.cfg.DB == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "guild_raids_state", Title: "Guild raids", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The guild raid mode (BF_GUILD_RAID), the data in service (server/guild_raid.json), the current match and the seasons " +
				"(map, matches and their times, opponent, open rooms). Server times."},
			func(ctx context.Context, c *call, _ noInput) (any, error) {
				seasons, err := guildraid.LoadSeasons(ctx, h.cfg.DB)
				if err != nil {
					return nil, err
				}
				out := map[string]any{"mode": guildraid.Enabled(), "data": guildraid.ContentStatus(),
					"content": guildraid.Summary(guildraid.CurrentContent()).String()}
				if round, _, _, open, err := guildraid.CurrentRound(ctx, h.cfg.DB, time.Now().Unix()); err == nil && open {
					out["in_progress"] = map[string]any{"season": round.SeasonID, "round": round.RoundID, "match": round.MatchID, "phase": round.Phase}
				}
				list := []map[string]any{}
				for _, s := range seasons {
					list = append(list, raidSeasonView(ctx, h, s))
				}
				out["seasons"] = list
				return out, nil
			}),
		add(h, spec{Name: "guild_raids_season_schedule", Title: "Schedule a guild raid season", Scope: mcpkeys.ScopeGameWrite,
			Desc: "Schedules a season: its matches follow one another from \"start\" (preparation, preparation closed, battle, count, rest), " +
				"then the results. Rejected: season already there, map missing from the data, durations or numbers out of bounds. Audited " +
				"(guild_raids.season.create)."},
			func(ctx context.Context, c *call, in raidSeasonInput) (any, error) {
				p, err := in.plan()
				if err != nil {
					return nil, err
				}
				if content := guildraid.CurrentContent(); content != nil {
					if _, ok := content.MapOf(p.MapID); !ok {
						return nil, refusal{"map " + strconv.Itoa(int(p.MapID)) + " missing from the data"}
					}
				}
				s, err := guildraid.GenerateSeason(p)
				if err != nil {
					return nil, refusal{err.Error()}
				}
				if _, err := raidSeason(ctx, h, s.ID); err == nil {
					return nil, refusal{"season " + strconv.Itoa(int(s.ID)) + " already scheduled"}
				}
				if d := h.cfg.Diag; d != nil { // what guild_raids_season_review blocks is refused here too
					rev, err := d.GuildSeasonReview(ctx, s, h.now())
					if err != nil {
						return nil, diagErr(err)
					}
					if rev.Blocked {
						return nil, refusal{"season refused by its review: guild_raids_season_review, with the same input, says why"}
					}
				}
				c.target = "season:" + strconv.Itoa(int(s.ID))
				if err := guildraid.CreateSeason(ctx, h.cfg.DB, s); errors.Is(err, guildraid.ErrSeasonExists) {
					return nil, refusal{"season " + strconv.Itoa(int(s.ID)) + " already scheduled"}
				} else if err != nil {
					return nil, err
				}
				_, _ = audit.Write(ctx, h.cfg.DB, c.entry(audit.Entry{Action: "guild_raids.season.create", TargetKind: "guild_raids",
					TargetID: strconv.Itoa(int(s.ID)), Summary: "season " + strconv.Itoa(int(s.ID)) + " scheduled (" + strconv.Itoa(len(s.Rounds)) + " match(es))",
					After: map[string]any{"season": s.ID, "map": s.MapID, "rounds": len(s.Rounds), "ghost": s.GhostOnly}}))
				return map[string]any{"season": raidSeasonView(ctx, h, s)}, nil
			}),
		add(h, spec{Name: "guild_raids_season_opponent", Title: "Opponent of a guild raid season", Scope: mcpkeys.ScopeGameWrite, Idempotent: true,
			Desc: "For a season: the guilds of the same match face each other in pairs (a guild or a room with no counterpart faces the ghost), " +
				"or each room faces the ghost (the reflection of its own guardians). Applies to the following battles. Audited (guild_raids.season.update)."},
			func(ctx context.Context, c *call, in raidOpponentInput) (any, error) {
				s, err := raidSeason(ctx, h, in.Season)
				if err != nil {
					return nil, err
				}
				c.target = "season:" + strconv.Itoa(int(s.ID))
				if _, err := guildraid.SetSeasonGhostOnly(ctx, h.cfg.DB, s.ID, in.Ghost); err != nil {
					return nil, err
				}
				_, _ = audit.Write(ctx, h.cfg.DB, c.entry(audit.Entry{Action: "guild_raids.season.update", TargetKind: "guild_raids",
					TargetID: strconv.Itoa(int(s.ID)), Summary: "opponent of season " + strconv.Itoa(int(s.ID)),
					Before: map[string]any{"ghost": s.GhostOnly}, After: map[string]any{"ghost": in.Ghost}}))
				s.GhostOnly = in.Ghost
				return map[string]any{"season": raidSeasonView(ctx, h, s)}, nil
			}),
		add(h, spec{Name: "guild_raids_season_remove", Title: "Remove a guild raid season", Scope: mcpkeys.ScopeGameWrite, Destructive: true,
			Desc: "Removes a season in which no room was opened, and its matches (a played season stays: its battles, scores and objectives refer to it). " +
				"Two steps: without \"confirmation\", the season and a token; with the token, the removal. Audited (guild_raids.season.delete)."},
			func(ctx context.Context, c *call, in raidDeleteInput) (any, error) {
				s, err := raidSeason(ctx, h, in.Season)
				if err != nil {
					return nil, err
				}
				c.target = "season:" + strconv.Itoa(int(s.ID))
				if in.Confirmation == "" {
					return c.preview(in, "removal of season "+strconv.Itoa(int(s.ID)), raidSeasonView(ctx, h, s), "")
				}
				if _, err := c.confirm(in, in.Confirmation); err != nil {
					return nil, err
				}
				if err := guildraid.DeleteSeason(ctx, h.cfg.DB, s.ID); errors.Is(err, guildraid.ErrSeasonPlayed) {
					return nil, refusal{"rooms were opened during this season: it stays"}
				} else if err != nil {
					return nil, err
				}
				_, _ = audit.Write(ctx, h.cfg.DB, c.entry(audit.Entry{Action: "guild_raids.season.delete", TargetKind: "guild_raids",
					TargetID: strconv.Itoa(int(s.ID)), Summary: "season " + strconv.Itoa(int(s.ID)) + " removed",
					Before: map[string]any{"season": s.ID, "rounds": len(s.Rounds)}}))
				return map[string]any{"removed": s.ID}, nil
			}),
		add(h, spec{Name: "guild_raids_data_reload", Title: "Reload the guild raid data", Scope: mcpkeys.ScopeGameWrite, Idempotent: true,
			Desc: "Reloads server/guild_raid.json from the overlay (after a write by overlay_write) and puts it in service if it is valid; " +
				"rejected, the previous data stays. Audited (guild_raids.data.reload)."},
			func(ctx context.Context, c *call, _ noInput) (any, error) {
				c.target = guildraid.ContentPath
				before := guildraid.Summary(guildraid.CurrentContent()).String()
				if err := guildraid.ReloadContent(); err != nil {
					return nil, refusal{"data rejected (" + err.Error() + "); the previous data stays in service"}
				}
				after := guildraid.Summary(guildraid.CurrentContent()).String()
				_, _ = audit.Write(ctx, h.cfg.DB, c.entry(audit.Entry{Action: "guild_raids.data.reload", TargetKind: "guild_raids",
					TargetID: guildraid.ContentPath, Summary: "data reloaded", Before: before, After: after}))
				return map[string]any{"data": guildraid.ContentStatus(), "content": after}, nil
			}),
	}
}
