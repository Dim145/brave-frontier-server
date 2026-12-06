package mcpadmin

// Public site and text tools: state of the site and its caches, cache purge; page texts
// (public site, free pages, in-game pages); bounties. The same functions as the "Public
// site", "Page texts" and "Bounties" modules.

import (
	"context"
	"strconv"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/webadmin/news"
)

type textInput struct {
	Key      string `json:"key" jsonschema:"key of the text (site.name, home.hero, page.terms, page.<free page>, bounty.intro…)"`
	Language string `json:"lang" jsonschema:"en or fr"`
	Title    string `json:"title,omitempty" jsonschema:"title (Markdown texts only)"`
	Body     string `json:"body,omitempty" jsonschema:"the text (restricted Markdown or one line, depending on the key)"`
	Default  bool   `json:"default,omitempty" jsonschema:"restore the default text (title and body ignored)"`
}

type textsInput struct {
	Language string `json:"lang,omitempty" jsonschema:"en or fr (default: both)"`
}

type textRef struct {
	Key      string `json:"key" jsonschema:"key of the text (site.name, home.hero, page.terms, page.<free page>, bounty.intro…)"`
	Language string `json:"lang" jsonschema:"en or fr"`
}

type bountyStateInput struct {
	ID    int64  `json:"id" jsonschema:"id of the bounty (tool bounties_list)"`
	State string `json:"state" jsonschema:"wanted, partial (partly found) or found"`
}

// textScope returns the write scope of a text key: the in-game pages (page.terms…) belong
// to the game; the public site, its free pages and its bounties, to the site.
func textScope(k news.TextKey) string {
	if strings.HasPrefix(k.Key, "page.") && !k.Free {
		return mcpkeys.ScopeGameWrite
	}
	return mcpkeys.ScopeSiteWrite
}

func (h *Handler) siteTools() []tool {
	var out []tool
	if h.cfg.Site != nil {
		out = append(out,
			add(h, spec{Name: "public_site_state", Title: "Public site status", Scope: mcpkeys.ScopeSiteRead, Read: true, Idempotent: true,
				Desc: "The public site status: enabled or disabled, cached pages, battle animations kept in memory."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					site := h.cfg.Site()
					if site == nil {
						return map[string]any{"enabled": false}, nil
					}
					return map[string]any{"enabled": true, "state": site.Overview(ctx)}, nil
				}),
			add(h, spec{Name: "public_site_clear_cache", Title: "Clear the site cache", Scope: mcpkeys.ScopeSiteWrite, Idempotent: true,
				Desc: "Clears the public site cache (rendered pages, texts, counters, recorded images, composed animations), like the \"Public site\" page."},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					site := h.cfg.Site()
					if site == nil {
						return nil, refusal{"the public site is disabled (BF_WEB_PUBLIC)"}
					}
					c.target = "public site"
					before := site.Overview(ctx)
					site.Flush()
					_, _ = audit.Write(ctx, h.cfg.DB, c.entry(audit.Entry{Action: "public_site.cache.clear", TargetKind: "site", TargetID: "public",
						Summary: "public site cache cleared: " + strconv.Itoa(before.Cached) + " rendered page(s), " +
							strconv.Itoa(before.BattleImages) + " battle animation(s)",
						Before: map[string]any{"pages": before.Cached, "animations": before.BattleImages, "animation_bytes": before.BattleBytes}}))
					return map[string]any{"status": "done", "pages_cleared": before.Cached, "animations_cleared": before.BattleImages}, nil
				}),
		)
	}
	if h.cfg.Texts != nil {
		out = append(out,
			add(h, spec{Name: "texts_list", Title: "Page texts", Scope: mcpkeys.ScopeSiteRead, Read: true, Idempotent: true,
				Desc: "The in-service texts of the public site and in-game pages (server name, tagline, terms, contact, free pages, bounties…), " +
					"those written in the database and the default ones." + untrusted},
				func(ctx context.Context, c *call, in textsInput) (any, error) {
					stored, err := h.cfg.Texts.Stored(ctx)
					if err != nil {
						return nil, err
					}
					langs := news.Langs
					if in.Language != "" {
						if in.Language != "en" && in.Language != "fr" {
							return nil, refusal{"expected language: en or fr"}
						}
						langs = []string{in.Language}
					}
					var rows []map[string]any
					for _, t := range stored {
						for _, l := range langs {
							if t.Lang == l {
								rows = append(rows, map[string]any{"key": t.Key, "lang": t.Lang, "title": t.Title, "body": t.Body,
									"modified": t.UpdatedAt, "in_database": true})
							}
						}
					}
					return map[string]any{"texts_in_database": rows, "instruction": "a text missing from this list has its default value; texts_read shows it"}, nil
				}),
			add(h, spec{Name: "texts_read", Title: "Read a text", Scope: mcpkeys.ScopeSiteRead, Read: true, Idempotent: true,
				Desc: "A page text, as served (from the database, otherwise the default), and its definition (kind, help)." + untrusted},
				func(ctx context.Context, c *call, in textRef) (any, error) {
					k, ok := news.LookupText(in.Key)
					if !ok {
						return nil, refusal{"unknown text key"}
					}
					t, ok, err := h.cfg.Texts.Get(ctx, in.Key, in.Language)
					if err != nil {
						return nil, err
					}
					if !ok {
						return nil, refusal{"unknown text for this language (en or fr)"}
					}
					return map[string]any{"key": k.Key, "group": k.Group.String(), "label": k.Label.String(), "kind": k.Kind, "help": k.Help.String(),
						"lang": t.Lang, "title": t.Title, "body": t.Body, "in_database": t.Stored, "modified": t.UpdatedAt}, nil
				}),
			add(h, spec{Name: "texts_edit", Title: "Modify a text", Scope: mcpkeys.ScopeSiteWrite, Idempotent: true,
				Desc: "Writes a page text (or resets it to its default value), checked as in the admin; the site and the game serve it within 30 seconds. " +
					"In-game page texts (page.terms, page.contact…) require the game.write scope instead of site.write."},
				func(ctx context.Context, c *call, in textInput) (any, error) {
					k, ok := news.LookupText(in.Key)
					if !ok || (in.Language != "en" && in.Language != "fr") {
						return nil, refusal{"unknown text key, or language other than en and fr"}
					}
					c.target = in.Key + "/" + in.Language
					if need := textScope(k); !c.has(need) {
						return nil, refusal{"scope " + need + " required for this text"}
					}
					if in.Default {
						if err := h.cfg.Texts.Reset(ctx, c.overlayActor(), in.Key, in.Language); err != nil {
							return nil, err
						}
					} else {
						title := strings.TrimSpace(in.Title)
						body := strings.ReplaceAll(in.Body, "\r\n", "\n")
						if k.Kind != news.KindMarkdown {
							body = strings.TrimSpace(body)
						}
						if _, msg := news.CheckText(in.Key, title, body); !msg.IsZero() {
							return nil, refusal{msg.String()}
						}
						if err := h.cfg.Texts.Set(ctx, c.overlayActor(), in.Key, in.Language, title, body); err != nil {
							return nil, err
						}
					}
					if h.cfg.Site != nil {
						if site := h.cfg.Site(); site != nil {
							site.Invalidate()
						}
					}
					return map[string]any{"status": "done", "key": in.Key, "lang": in.Language, "default": in.Default}, nil
				}),
		)
	}
	if h.cfg.Bounties != nil {
		out = append(out,
			add(h, spec{Name: "bounties_list", Title: "Bounties", Scope: mcpkeys.ScopeSiteRead, Read: true, Idempotent: true,
				Desc: "The public site's bounties (what the server lacks), by section and rank: code, state, priority, texts, list." + untrusted},
				func(ctx context.Context, c *call, _ noInput) (any, error) {
					list, err := h.cfg.Bounties.List(ctx)
					if err != nil {
						return nil, err
					}
					return map[string]any{"bounties": list}, nil
				}),
			add(h, spec{Name: "bounty_set_state", Title: "Bounty state", Scope: mcpkeys.ScopeSiteWrite, Idempotent: true,
				Desc: "Changes the state of a bounty (wanted, partly found, found), like the \"Bounties\" page."},
				func(ctx context.Context, c *call, in bountyStateInput) (any, error) {
					c.target = "bounty " + strconv.FormatInt(in.ID, 10)
					changed, err := h.cfg.Bounties.SetState(ctx, c.bountyActor(), in.ID, in.State)
					if err != nil {
						return nil, err
					}
					if h.cfg.Site != nil {
						if site := h.cfg.Site(); site != nil {
							site.Invalidate()
						}
					}
					return map[string]any{"status": "done", "change": changed}, nil
				}),
		)
	}
	return out
}
