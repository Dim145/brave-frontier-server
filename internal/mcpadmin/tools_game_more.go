package mcpadmin

// Game tools, continued (batch 131b): unified calendar and "the game at …"; campaign
// templates and gift settings (tuning.json, capture.json, starter.json, boss_drops.json,
// written in two steps like any overlay write); shop offers and categories; two-step
// refund of a purchase. The functions of the "Calendar", "Gifts and bonuses" and "Shop"
// modules.

import (
	"context"
	"errors"
	"strconv"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
	"bfserver/internal/shop"
	"bfserver/internal/webadmin/calendar"
	"bfserver/internal/webadmin/gifts"
)

type calendarInput struct {
	To     string `json:"to,omitempty" jsonschema:"the game at this date (server time, time zone TZ: YYYY-MM-DD or YYYY-MM-DDTHH:MM); empty: now"`
	Before int    `json:"weeks_before,omitempty" jsonschema:"weeks shown before the one of the date (0 to 4, default 1)"`
	After  int    `json:"weeks_after,omitempty" jsonschema:"weeks shown after (0 to 12, default 4)"`
}

type modelInput struct {
	Template string `json:"template" jsonschema:"id of the template (tool campaign_templates)"`
	Title    string `json:"title,omitempty" jsonschema:"title of the campaign (default: the template's)"`
}

type settingInput struct {
	File         string `json:"file" jsonschema:"tuning, capture, starter or boss_drops"`
	Content      string `json:"content" jsonschema:"the complete file, in JSON (the form gifts_settings returns)"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

type offerInput struct {
	ID             int64         `json:"id,omitempty" jsonschema:"offer to modify; absent: a new offer (draft)"`
	Version        int64         `json:"version,omitempty" jsonschema:"the version of the offer as read (shop_offers), required for a modification"`
	Category       int64         `json:"category,omitempty" jsonschema:"category (0: none, page only)"`
	Channels       string        `json:"channels,omitempty" jsonschema:"page (default), native or both"`
	TitleEN        string        `json:"title_en" jsonschema:"English title (required)"`
	TitleFR        string        `json:"title_fr,omitempty" jsonschema:"French title (empty: the English one)"`
	TextEN         string        `json:"text_en,omitempty" jsonschema:"English description"`
	TextFR         string        `json:"text_fr,omitempty" jsonschema:"French description"`
	Image          string        `json:"image,omitempty" jsonschema:"image: a file the server already knows (uploading stays in the admin)"`
	Icon           string        `json:"icon,omitempty" jsonschema:"icon (native channel)"`
	Rewards        []shop.Line   `json:"rewards" jsonschema:"what is received: type, id, count, param"`
	Cost           []shop.Line   `json:"cost,omitempty" jsonschema:"the cost (no line: free)"`
	PlayerLimit    int64         `json:"player_limit,omitempty" jsonschema:"purchases per player and per window (0: no limit)"`
	Renewal        string        `json:"limit_reset,omitempty" jsonschema:"window of the limit (default: the period)"`
	MaxPerPurchase int64         `json:"max_per_purchase,omitempty" jsonschema:"quantity per purchase on the page (0: 1)"`
	Stock          int64         `json:"stock,omitempty" jsonschema:"purchases across all players (0: no stock)"`
	MinLevel       int64         `json:"min_level,omitempty" jsonschema:"minimum level (0: none)"`
	Sandbox        bool          `json:"sandbox,omitempty" jsonschema:"players in Sandbox mode can also buy"`
	Always         bool          `json:"always_open,omitempty" jsonschema:"always on sale (no period)"`
	Periods        []shop.Period `json:"periods,omitempty" jsonschema:"sale periods [start, end) in Unix seconds UTC"`
	Order          int64         `json:"order,omitempty" jsonschema:"rank in the category"`
}

type categoryInput struct {
	ID      int64  `json:"id,omitempty" jsonschema:"category to modify; absent: a new category"`
	TitleEN string `json:"title_en" jsonschema:"English title"`
	TitleFR string `json:"title_fr,omitempty" jsonschema:"French title"`
	Image   string `json:"image,omitempty" jsonschema:"image"`
	Order   int64  `json:"order,omitempty" jsonschema:"rank"`
}

type stateInput struct {
	ID    int64  `json:"id" jsonschema:"id"`
	State string `json:"state" jsonschema:"draft, active or archived"`
}

type refundInput struct {
	Purchase     int64  `json:"purchase" jsonschema:"id of the purchase (tool shop_purchases)"`
	Reason       string `json:"reason" jsonschema:"reason, written to the audit log"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

// settingFiles are the gift settings and their path in the overlay.
var settingFiles = map[string]string{"tuning": overlay.PathTuning, "capture": overlay.PathCapture,
	"starter": overlay.PathStarter, "boss_drops": overlay.PathBossDrops}

// settingChange returns the change of a gift setting: the content reread by the admin
// form's parser (overlay.Parse…File), then rewritten by its builder (…Change); base: the
// fingerprint it is prepared against ("": the current one, returned).
func settingChange(ctx context.Context, s *overlay.Service, name, content, base string) (overlay.Change, string, error) {
	path, ok := settingFiles[name]
	if !ok {
		return overlay.Change{}, "", refusal{"expected file: tuning, capture, starter or boss_drops"}
	}
	st, err := s.State(ctx, path)
	if err != nil {
		return overlay.Change{}, "", err
	}
	if base == "" {
		base = st.SHA
	}
	b := []byte(content)
	var ch overlay.Change
	switch name {
	case "tuning":
		var f *overlay.TuningFile
		if f, err = overlay.ParseTuningFile(b); err == nil {
			ch, err = s.TuningChange(f, base)
		}
	case "capture":
		var f *overlay.CaptureFile
		if f, err = overlay.ParseCaptureFile(b); err == nil {
			ch, err = s.CaptureChange(f, base)
		}
	case "starter":
		var f *overlay.StarterFile
		if f, err = overlay.ParseStarterFile(b); err == nil {
			ch, err = s.StarterChange(f, base)
		}
	case "boss_drops":
		var f *overlay.BossDropsFile
		if f, err = overlay.ParseBossDropsFile(b); err == nil {
			ch, err = s.BossDropsChange(f, base)
		}
	}
	var fe *overlay.ErrForm
	if errors.As(err, &fe) {
		return overlay.Change{}, "", refusal{"content rejected: " + fe.Why.String()}
	}
	return ch, st.SHA, err
}

func (h *Handler) gameMoreTools() []tool {
	var out []tool
	out = append(out,
		add(h, spec{Name: "calendar", Title: "Unified calendar", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The game's unified calendar (game weeks: featured gates and event, Frontier Hunter, Colosseum, login campaign, rules.json windows, announcements) " +
				"and \"the game on …\": everything active on a date, with the game clocks, like the Calendar page."},
			func(ctx context.Context, c *call, in calendarInput) (any, error) {
				var cat *catalog.Snapshot
				if h.cfg.Catalog != nil {
					cat = h.cfg.Catalog()
				}
				if cat == nil {
					return nil, refusal{"game catalog unavailable"}
				}
				var rules []forge.ScheduleRule
				if h.cfg.Schedules != nil {
					rules = h.cfg.Schedules()
				} else if r := forge.Rules(); r != nil {
					rules = r.Schedules
				}
				now := h.now().UTC()
				at, simulated := now, false
				if in.To != "" {
					t, ok := calendar.ParseAtIn(in.To, gme.LocalZone())
					if !ok {
						return nil, refusal{"unreadable date: YYYY-MM-DD or YYYY-MM-DDTHH:MM (server time)"}
					}
					at, simulated = t, true
				}
				before, after := in.Before, in.After
				if before == 0 && after == 0 {
					before, after = 1, 4
				}
				if before < 0 || before > 4 || after < 0 || after > 12 {
					return nil, refusal{"weeks_before: 0 to 4; weeks_after: 0 to 12"}
				}
				return map[string]any{"calendar": calendar.Compute(cat, rules, now, at, simulated, before, after)}, nil
			}),
		add(h, spec{Name: "campaign_templates", Title: "Campaign templates", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The admin's gift campaign templates (outage compensation, event gift): what they prefill."},
			func(ctx context.Context, c *call, _ noInput) (any, error) {
				return map[string]any{"templates": gifts.Models()}, nil
			}),
	)
	if core := h.cfg.Core; core != nil {
		out = append(out,
			add(h, spec{Name: "campaign_from_template", Title: "Campaign from a template", Scope: mcpkeys.ScopeGameWrite,
				Desc: "Creates a campaign draft prefilled by a template, like the template's button in the admin. Nothing is sent: review with campaign_view, then campaign_launch."},
				func(ctx context.Context, c *call, in modelInput) (any, error) {
					for _, m := range gifts.Models() {
						if m.ID != gifts.CurrentModelID(in.Template) {
							continue
						}
						input := m.Input
						if in.Title != "" {
							input.Title = in.Title
						}
						camp, err := core.SaveCampaign(ctx, c.coreActor(), 0, input)
						if err != nil {
							return nil, err
						}
						return map[string]any{"status": "done", "campaign": camp}, nil
					}
					return nil, refusal{"unknown template (tool campaign_templates)"}
				}),
		)
	}
	if h.cfg.Overlay != nil {
		out = append(out,
			add(h, spec{Name: "gifts_settings", Title: "Gift settings", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
				Desc: "The server settings that the \"Gifts and bonuses\" page edits: tuning.json (fusion, SP), capture.json (captures), starter.json (starter pack), boss_drops.json (boss drops), with their digests."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					res := map[string]any{}
					for _, name := range []string{"tuning", "capture", "starter", "boss_drops"} {
						path := settingFiles[name]
						st, err := s.State(ctx, path)
						if err != nil {
							section(res, name, nil, err)
							continue
						}
						data, present, err := s.ReadFile(path)
						section(res, name, map[string]any{"path": path, "present": present, "digest": st.SHA, "content": string(data)}, err)
					}
					return res, nil
				}),
			add(h, spec{Name: "gifts_setting_write", Title: "Write a gift setting", Scope: mcpkeys.ScopeGameWrite, Destructive: true,
				Desc: "Writes a gift setting (tuning, capture, starter, boss_drops) through the admin form's builder: a version of the overlay. " +
					"Two steps: without \"confirmation\", the dry-run validation and a token; with the token and the same arguments, the write."},
				func(ctx context.Context, c *call, in settingInput) (any, error) {
					s, err := h.overlay()
					if err != nil {
						return nil, err
					}
					if in.Confirmation == "" {
						ch, base, err := settingChange(ctx, s, in.File, in.Content, "")
						if err != nil {
							return nil, err
						}
						c.target = ch.Path
						rep, err := s.Validate(ctx, []overlay.Change{ch})
						if err != nil {
							return nil, err
						}
						if rep.Blocked {
							return nil, refusal{"the dry-run validation rejects this change: " + reportText(rep)}
						}
						return c.preview(in, "write of "+ch.Path, map[string]any{"report": reportView(rep)}, base)
					}
					base, err := c.confirm(in, in.Confirmation)
					if err != nil {
						return nil, err
					}
					ch, _, err := settingChange(ctx, s, in.File, in.Content, base)
					if err != nil {
						return nil, err
					}
					c.target = ch.Path
					results, _, err := s.Write(ctx, c.overlayActor(), overlay.OriginAdmin, "setting "+in.File+" (MCP tool)", []overlay.Change{ch})
					if err != nil {
						var ce *overlay.ConflictError
						if errors.As(err, &ce) {
							return nil, refusal{ce.Error() + " (redo the preview)"}
						}
						return nil, err
					}
					return map[string]any{"status": "done", "written": writeResults(results)}, nil
				}),
		)
	}
	if sh := h.cfg.Shop; sh != nil {
		out = append(out,
			add(h, spec{Name: "shop_offer_save", Title: "Save an offer", Scope: mcpkeys.ScopeGameWrite,
				Desc: "Creates a shop offer (draft) or modifies an offer, checked as in the admin (CheckOffer). A modification requires the version read (shop_offers)."},
				func(ctx context.Context, c *call, in offerInput) (any, error) {
					if in.ID != 0 && in.Version == 0 {
						return nil, refusal{"\"version\" required to modify an offer (the one shop_offers returns)"}
					}
					c.target = "offer " + strconv.FormatInt(in.ID, 10)
					o, err := sh.SaveOffer(ctx, c.coreActor(), in.ID, in.Version, shop.OfferInput{CategoryID: in.Category, Channels: in.Channels,
						TitleEN: in.TitleEN, TitleFR: in.TitleFR, TextEN: in.TextEN, TextFR: in.TextFR, Image: in.Image, Icon: in.Icon,
						Rewards: in.Rewards, Cost: in.Cost, PlayerLimit: in.PlayerLimit, LimitReset: in.Renewal,
						MaxPerPurchase: in.MaxPerPurchase, GlobalStock: in.Stock, MinLevel: in.MinLevel, Sandbox: in.Sandbox, Always: in.Always,
						Periods: in.Periods, SortOrder: in.Order})
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "offer": o}, nil
				}),
			add(h, spec{Name: "shop_offer_duplicate", Title: "Duplicate an offer", Scope: mcpkeys.ScopeGameWrite,
				Desc: "Duplicates a shop offer into a new draft (to sell an archived offer again), like the admin."},
				func(ctx context.Context, c *call, in idInput) (any, error) {
					c.target = "offer " + strconv.FormatInt(in.ID, 10)
					o, err := sh.DuplicateOffer(ctx, c.coreActor(), in.ID)
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "offer": o}, nil
				}),
			add(h, spec{Name: "shop_category_save", Title: "Save a category", Scope: mcpkeys.ScopeGameWrite,
				Desc: "Creates or modifies a shop category, checked as in the admin."},
				func(ctx context.Context, c *call, in categoryInput) (any, error) {
					c.target = "category " + strconv.FormatInt(in.ID, 10)
					cat, err := sh.SaveCategory(ctx, c.coreActor(), in.ID, shop.CategoryInput{TitleEN: in.TitleEN, TitleFR: in.TitleFR,
						Image: in.Image, SortOrder: in.Order})
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "category": cat}, nil
				}),
			add(h, spec{Name: "shop_category_set_state", Title: "State of a category", Scope: mcpkeys.ScopeGameWrite, Idempotent: true,
				Desc: "Sets a shop category to draft, active or archived, like the admin."},
				func(ctx context.Context, c *call, in stateInput) (any, error) {
					c.target = "category " + strconv.FormatInt(in.ID, 10)
					switch in.State {
					case shop.CategoryDraft, shop.CategoryActive, shop.CategoryArchived:
					default:
						return nil, refusal{"expected state: draft, active or archived"}
					}
					cat, err := sh.SetCategoryState(ctx, c.coreActor(), in.ID, in.State)
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "category": cat}, nil
				}),
			add(h, spec{Name: "shop_purchase_refund", Title: "Refund a purchase", Scope: mcpkeys.ScopePlayersWrite, Destructive: true,
				Desc: "Refunds a shop purchase (cost returned through the Presents box, unclaimed gifts removed), like the admin, which files it under joueurs.ecrire. " +
					"Two steps: without \"confirmation\", the purchase and a token; with the token and the same arguments, the refund."},
				func(ctx context.Context, c *call, in refundInput) (any, error) {
					c.target = "purchase " + strconv.FormatInt(in.Purchase, 10)
					if in.Confirmation == "" {
						p, err := sh.Purchase(ctx, in.Purchase)
						if err != nil {
							return nil, err
						}
						return c.preview(in, "refund of purchase "+strconv.FormatInt(in.Purchase, 10), map[string]any{"purchase": p}, "")
					}
					if _, err := c.confirm(in, in.Confirmation); err != nil {
						return nil, err
					}
					p, err := sh.Refund(ctx, c.coreActor(), in.Purchase, in.Reason)
					if err != nil {
						return nil, err
					}
					return map[string]any{"status": "done", "purchase": p}, nil
				}),
		)
	}
	return out
}

// writeResults returns the files written by the overlay.
func writeResults(results []overlay.WriteResult) []map[string]any {
	out := []map[string]any{}
	for _, r := range results {
		out = append(out, map[string]any{"path": r.Path, "digest": r.SHA, "version": r.Version, "verdict": r.Verdict.Label()})
	}
	return out
}
