package mcpadmin

// The challenge modes and the guild raids, for the diagnostics (internal/diag/challenges.go,
// docs/web/diagnostics.md): the same functions as the pages.

import (
	"context"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/mcpkeys"
)

type hunterReviewInput struct {
	Event int32  `json:"event" jsonschema:"the event of challenge_mst"`
	From  string `json:"from,omitempty" jsonschema:"when it is put in service, server time: 2027-01-18 00:00 (a Monday at midnight is best); absent: at the next restart, now"`
	Until string `json:"until,omitempty" jsonschema:"when the event before it comes back, server time; absent: it stays"`
}

type hunterRewardsInput struct {
	Event int32 `json:"event,omitempty" jsonschema:"the event of challenge_mst; absent: the one in service"`
	Place int64 `json:"place,omitempty" jsonschema:"a place of the total ranking: at_place says what it receives, every line added up"`
}

func (h *Handler) diagChallengeTools() []tool {
	d := h.cfg.Diag
	if d == nil {
		return nil
	}
	read := func(x spec) spec {
		x.Scope, x.Read, x.Idempotent = mcpkeys.ScopeGameRead, true, true
		return x
	}
	at := func(name, text string) (int64, error) {
		if text == "" {
			return 0, nil
		}
		t, err := time.ParseInLocation("2006-01-02 15:04", text, gme.LocalZone())
		if err != nil {
			return 0, refusal{"\"" + name + "\": a server date and time, 2027-01-18 00:00"}
		}
		return t.Unix(), nil
	}
	return []tool{
		add(h, read(spec{Name: "challenges_check", Title: "Where the challenge modes stand", Desc: "Frontier Hunter, guild raids, Arena, Colosseum, raids, Frontier Gate and daily tasks: the state of each one (live, ending, scheduled, none, off, fix), its season or event, " +
			"until when, the players, what comes next and when, whether it can be scheduled (settable), and its problems (points)."}),
			func(ctx context.Context, _ *call, _ noInput) (any, error) {
				return d.ChallengesCheck(ctx, h.now()), nil
			}),
		add(h, read(spec{Name: "hunter_review", Title: "Review a Frontier Hunter event before it is put in service", Desc: "What an event of the Frontier Hunter would run into: refused by the server, change in the middle of a week, finished weeks not claimed yet, other change scheduled, " +
			"events in turn that stop, rewards missing or unknown to the game. Nothing is written. Then write server/frontier_hunter.json with overlay_write."}),
			func(ctx context.Context, _ *call, in hunterReviewInput) (any, error) {
				from, err := at("from", in.From)
				if err != nil {
					return nil, err
				}
				until, err := at("until", in.Until)
				if err != nil {
					return nil, err
				}
				r, err := d.HunterReview(ctx, diag.HunterPlan{Event: in.Event, From: from, Until: until}, h.now())
				return r, diagErr(err)
			}),
		add(h, read(spec{Name: "hunter_rewards_check", Title: "Check the rank rewards of a Frontier Hunter event", Desc: "What each place of the Frontier Hunter receives, by ranking (board 1 is the total one) and range of places, every line added up as the game pays them, " +
			"with the lots the game does not know and the places that receive nothing."}),
			func(ctx context.Context, _ *call, in hunterRewardsInput) (any, error) {
				if in.Event == 0 {
					in.Event = d.HunterEventNow(h.now())
				}
				r, err := d.HunterRewards(in.Event)
				if err != nil {
					return nil, diagErr(err)
				}
				out := map[string]any{"rewards": r}
				for _, b := range r.Boards {
					if in.Place > 0 && b.Board == 1 {
						out["at_place"] = b.At(in.Place)
					}
				}
				return out, nil
			}),
		add(h, read(spec{Name: "guild_raids_season_review", Title: "Review a guild raid season before it is scheduled", Desc: "The dates of every match of the season, the rewards by rank of the guild, and what it would run into: number taken, unknown map, season at the same time, mode off, " +
			"battles at night, start in the past. Same input as guild_raids_season_schedule; nothing is written."}),
			func(ctx context.Context, _ *call, in raidSeasonInput) (any, error) {
				p, err := in.plan()
				if err != nil {
					return nil, err
				}
				s, err := guildraid.GenerateSeason(p)
				if err != nil {
					return nil, refusal{err.Error()}
				}
				r, err := d.GuildSeasonReview(ctx, s, h.now())
				return r, diagErr(err)
			}),
	}
}
