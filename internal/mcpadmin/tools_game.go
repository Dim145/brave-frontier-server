package mcpadmin

// Game tools: gift campaigns, shop, events and Bazaar, login calendar, mission and Vortex
// rules, gates, challenges, announcements. Reads go through the same functions as the
// pages; writes of overlay files (rotation, Bazaar, rules.json, vortex.json, gates,
// announcements…) go through overlay_write, with the admin validators.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"bfserver/internal/admincore"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/shop"
)

// campaignFingerprint is what the preview of a launch or a scheduling shows of the campaign
// (title, text, rewards, target, time): the confirmation refuses a campaign edited since.
func campaignFingerprint(camp admincore.Campaign) string {
	b, _ := json.Marshal(camp.CampaignInput)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// confirmCampaign redeems the token of a launch or a scheduling and checks that the campaign,
// read again, is still the one the preview showed.
func confirmCampaign(c *call, in campaignActInput, camp admincore.Campaign) error {
	state, err := c.confirm(in, in.Confirmation)
	if err != nil {
		return err
	}
	if state != campaignFingerprint(camp) {
		return refusal{"the campaign changed since the preview: nothing is done, redo the preview"}
	}
	return nil
}

type idInput struct {
	ID int64 `json:"id" jsonschema:"id"`
}

type limitInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"number of rows at most (default 50, 200 at most)"`
}

type campaignInput struct {
	ID          int64                      `json:"id,omitempty" jsonschema:"campaign to modify (draft or scheduled); absent: a new campaign"`
	Title       string                     `json:"title" jsonschema:"title of the campaign, in English, 80 characters at most: also the title of its notification on the phones"`
	TitleFR     *string                    `json:"title_fr,omitempty" jsonschema:"French title of the notification, for the players whose game is in French; empty: the title; absent on an existing campaign: unchanged"`
	Description string                     `json:"description,omitempty" jsonschema:"text of the gift in the box, in English, 200 characters at most (default: standard text)"`
	TextFR      *string                    `json:"description_fr,omitempty" jsonschema:"French text of the gift in the box, for the players whose game is in French; empty: the description; absent on an existing campaign: unchanged"`
	Rewards     []admincore.CampaignReward `json:"rewards" jsonschema:"the gifts: type (gems, zel, karma, item, unit…), id, count"`
	Target      admincore.CampaignTarget   `json:"target" jsonschema:"the targeted players: all, or ids and filters (levels, active_days, inactive_days: away for N days, new_days: signed up within N days, sign-up dates, username, sandbox)"`
	ScheduledAt int64                      `json:"scheduled_at,omitempty" jsonschema:"planned start time (Unix seconds UTC), taken by campaign_schedule; 0: none"`
	Repeat      string                     `json:"repeat,omitempty" jsonschema:"repetition: daily, weekly or monthly (day 1 to 28), with an end or not (weekly until 2027-01-17, that day included), which needs scheduled_at; absent: sent once"`
}

type campaignActInput struct {
	ID           int64  `json:"id" jsonschema:"id of the campaign"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

type purchasesInput struct {
	Player string `json:"player,omitempty" jsonschema:"exact id of a player (empty: all)"`
	Offer  int64  `json:"offer,omitempty" jsonschema:"id of an offer (0: all)"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of purchases at most (default 50, 500 at most)"`
}

type offerStateInput struct {
	ID    int64  `json:"id" jsonschema:"id of the offer"`
	State string `json:"state" jsonschema:"active, paused or archived (archived: final)"`
}

// section is one part of a composite read; an error does not prevent the others.
func section(out map[string]any, name string, v any, err error) {
	if err != nil {
		out[name+"_error"] = err.Error()
		return
	}
	out[name] = v
}

func (h *Handler) gameTools() []tool {
	core := h.cfg.Core
	var out []tool
	if core != nil {
		out = append(out,
			add(h, spec{Name: "campaigns_list", Title: "Gift campaigns", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The gift campaigns, most recent first: title, state, target, rewards, players served."},
				func(ctx context.Context, c *call, in limitInput) (any, error) {
					list, err := core.ListCampaigns(ctx, clamp(in.Limit, 50, 200))
					if err != nil {
						return nil, err
					}
					return map[string]any{"campaigns": list}, nil
				}),
			add(h, spec{Name: "campaign_view", Title: "A campaign", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "A gift campaign: content, state, progress (served, remaining), claim statistics, preview of the targeted players."},
				func(ctx context.Context, c *call, in idInput) (any, error) {
					camp, err := core.Campaign(ctx, in.ID)
					if err != nil {
						return nil, err
					}
					res := map[string]any{"campaign": camp}
					served, remaining, err := core.CampaignProgress(ctx, camp)
					section(res, "progression", map[string]int64{"served": served, "remaining": remaining}, err)
					st, err := core.CampaignStats(ctx, in.ID)
					section(res, "statistics", st, err)
					pv, err := core.PreviewCampaign(ctx, camp.Target, 10)
					section(res, "targeted_players", pv, err)
					return res, nil
				}),
			add(h, spec{Name: "campaign_save", Title: "Save a campaign", Scope: mcpkeys.ScopeGameWrite,
				Desc: "Creates or modifies a gift campaign draft, checked as in the admin. Nothing is sent: campaign_launch sends it right away, campaign_schedule at the \"scheduled_at\" time."},
				func(ctx context.Context, c *call, in campaignInput) (any, error) {
					input := admincore.CampaignInput{Title: in.Title, Description: in.Description,
						Rewards: in.Rewards, Target: in.Target, ScheduledAt: in.ScheduledAt, Repeat: in.Repeat}
					if in.ID != 0 { // a client that says nothing of the French does not erase it
						old, err := core.Campaign(ctx, in.ID)
						if err != nil {
							return nil, err
						}
						input.TitleFR, input.DescriptionFR = old.TitleFR, old.DescriptionFR
					}
					if in.TitleFR != nil {
						input.TitleFR = *in.TitleFR
					}
					if in.TextFR != nil {
						input.DescriptionFR = *in.TextFR
					}
					camp, err := core.SaveCampaign(ctx, c.coreActor(), in.ID, input)
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "campaign": camp}, nil
				}),
			add(h, spec{Name: "campaign_launch", Title: "Launch a campaign", Scope: mcpkeys.ScopeGameWrite, Destructive: true,
				Desc: "Launches a campaign right away (draft or scheduled): the gifts go out in batches of 200 players. " +
					"Two steps: without \"confirmation\", the preview (targeted players, rewards) and a token; with the token, the launch."},
				func(ctx context.Context, c *call, in campaignActInput) (any, error) {
					camp, err := core.Campaign(ctx, in.ID)
					if err != nil {
						return nil, err
					}
					c.target = "campaign " + itoa(in.ID)
					if in.Confirmation == "" {
						pv, err := core.PreviewCampaign(ctx, camp.Target, 10)
						if err != nil {
							return nil, err
						}
						return c.preview(in, "launch of campaign "+itoa(in.ID), map[string]any{"campaign": camp, "targeted_players": pv}, campaignFingerprint(camp))
					}
					if err := confirmCampaign(c, in, camp); err != nil {
						return nil, err
					}
					camp, err = core.LaunchCampaign(ctx, c.coreActor(), in.ID, true)
					if err != nil {
						return nil, err
					}
					if h.cfg.Kick != nil {
						h.cfg.Kick()
					}
					return map[string]any{"status": "done", "campaign": camp}, nil
				}),
			add(h, spec{Name: "campaign_schedule", Title: "Schedule a campaign", Scope: mcpkeys.ScopeGameWrite, Destructive: true,
				Desc: "Schedules a draft: the server's scheduler launches it at its start time (\"scheduled_at\", in the future). " +
					"Two steps: without \"confirmation\", the preview (players targeted today, time) and a token; with the token, the scheduling."},
				func(ctx context.Context, c *call, in campaignActInput) (any, error) {
					camp, err := core.Campaign(ctx, in.ID)
					if err != nil {
						return nil, err
					}
					c.target = "campaign " + itoa(in.ID)
					if in.Confirmation == "" {
						pv, err := core.PreviewCampaign(ctx, camp.Target, 10)
						if err != nil {
							return nil, err
						}
						return c.preview(in, "scheduling of campaign "+itoa(in.ID), map[string]any{"campaign": camp,
							"scheduled_at": camp.ScheduledAt, "repeat": camp.Repeat, "targeted_players": pv}, campaignFingerprint(camp))
					}
					if err := confirmCampaign(c, in, camp); err != nil {
						return nil, err
					}
					camp, err = core.ScheduleCampaign(ctx, c.coreActor(), in.ID, true)
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "campaign": camp}, nil
				}),
			add(h, spec{Name: "campaign_cancel", Title: "Cancel a campaign", Scope: mcpkeys.ScopeGameWrite, Destructive: true,
				Desc: "Cancels a campaign: a draft or a scheduled campaign stops; a launched campaign stops sending and its unclaimed gifts are removed. " +
					"Two steps: without \"confirmation\", the preview and a token; with the token, the cancellation."},
				func(ctx context.Context, c *call, in campaignActInput) (any, error) {
					camp, err := core.Campaign(ctx, in.ID)
					if err != nil {
						return nil, err
					}
					c.target = "campaign " + itoa(in.ID)
					if in.Confirmation == "" {
						served, remaining, err := core.CampaignProgress(ctx, camp)
						if err != nil {
							return nil, err
						}
						return c.preview(in, "cancellation of campaign "+itoa(in.ID), map[string]any{"campaign": camp,
							"served": served, "remaining": remaining}, "")
					}
					if _, err := c.confirm(in, in.Confirmation); err != nil {
						return nil, err
					}
					camp, err = core.CancelCampaign(ctx, c.coreActor(), in.ID)
					if err != nil {
						return nil, err
					}
					if h.cfg.Kick != nil {
						h.cfg.Kick()
					}
					return map[string]any{"status": "done", "campaign": camp}, nil
				}),
			add(h, spec{Name: "challenges_state", Title: "Challenges", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The challenges at a glance: open raid rooms, Frontier Gate, Colosseum, tasks and challenges of the day." + untrusted},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					res := map[string]any{}
					rooms, truncated, err := core.RaidRooms(ctx)
					section(res, "raids", map[string]any{"rooms": rooms, "truncated": truncated}, err)
					gate, err := core.FrontierGateStats(ctx)
					section(res, "frontier_gate", gate, err)
					colo, err := core.ColosseumStats(ctx)
					section(res, "colosseum", colo, err)
					daily, err := core.DailyOverview(ctx)
					section(res, "day", daily, err)
					return res, nil
				}),
		)
	}
	if h.cfg.Shop != nil {
		sh := h.cfg.Shop
		out = append(out,
			add(h, spec{Name: "shop_offers", Title: "Shop offers", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The offers and categories of the shop managed by the admin: state, price, content, periods, sales."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					res := map[string]any{}
					offers, err := sh.Offers(ctx)
					section(res, "offers", offers, err)
					cats, err := sh.Categories(ctx)
					section(res, "categories", cats, err)
					return res, nil
				}),
			add(h, spec{Name: "shop_purchases", Title: "Shop purchases", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The shop purchase log, most recent first, filterable by player or by offer."},
				func(ctx context.Context, c *call, in purchasesInput) (any, error) {
					list, err := sh.Purchases(ctx, shop.PurchaseFilter{UserID: in.Player, OfferID: in.Offer, Limit: clamp(in.Limit, 50, 500)})
					if err != nil {
						return nil, err
					}
					return map[string]any{"purchases": list}, nil
				}),
			add(h, spec{Name: "shop_offer_set_state", Title: "State of an offer", Scope: mcpkeys.ScopeGameWrite, Idempotent: true,
				Desc: "Activates, pauses or archives a shop offer, checked as in the admin (archived: final)."},
				func(ctx context.Context, c *call, in offerStateInput) (any, error) {
					c.target = "offer " + itoa(in.ID)
					switch in.State {
					case shop.StateActive, shop.StatePaused, shop.StateArchived:
					default:
						return nil, refusal{"expected state: active, paused or archived"}
					}
					o, err := sh.SetOfferState(ctx, c.coreActor(), in.ID, in.State)
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "offer": o}, nil
				}),
		)
	}
	if h.cfg.Overlay != nil {
		out = append(out,
			add(h, spec{Name: "events", Title: "Events and Bazaar", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The featured event rotation and the Bazaar, as the game serves them. To change them: overlay_write on their files."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					res := map[string]any{}
					rot, err := s.EventRotation()
					section(res, "rotation", rot, err)
					baz, err := s.Bazaar()
					section(res, "bazaar", baz, err)
					return res, nil
				}),
			add(h, spec{Name: "login_calendar", Title: "Login calendar", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The login calendar (days and rewards) and its displayed window."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					res := map[string]any{}
					cal, err := s.LoginCalendar()
					section(res, "calendar", cal, err)
					win, err := s.LoginWindow()
					section(res, "window", win, err)
					return res, nil
				}),
			add(h, spec{Name: "missions_rules", Title: "Mission and Vortex rules", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "server/rules.json (opening windows, conditions, squad rules; reloaded live) and server/vortex.json (Vortex days), with their digests."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					res := map[string]any{}
					rules, sha, err := s.Rules()
					section(res, "rules", map[string]any{"file": rules, "digest": sha}, err)
					vortex, vsha, err := s.Vortex()
					section(res, "vortex", map[string]any{"file": vortex, "digest": vsha}, err)
					return res, nil
				}),
			add(h, spec{Name: "gates", Title: "Summon gates", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The gates, their pools and rates, and the weekly rotation."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					res := map[string]any{}
					gates, err := s.SummonGates()
					section(res, "gates", gates, err)
					rot, err := s.SummonRotation()
					section(res, "rotation", rot, err)
					return res, nil
				}),
			add(h, spec{Name: "news", Title: "Game news", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The game's announcements (news/posts.json) and their digest. To change them: overlay_write on news/posts.json." + untrusted},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					f, sha, err := s.News()
					if err != nil {
						return nil, err
					}
					return map[string]any{"news": f, "digest": sha, "path": "news/posts.json"}, nil
				}),
		)
	}
	return out
}

func itoa(v int64) string { return sprintf("%d", v) }
