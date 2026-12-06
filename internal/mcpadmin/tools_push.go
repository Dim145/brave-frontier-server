package mcpadmin

// Push notifications (docs/push-notifications.md): the state of the module, a player's
// registration, and sending a notification to one player or to all registered (two steps).

import (
	"context"
	"strings"

	"bfserver/internal/mcpkeys"
	"bfserver/internal/push"
)

type pushPlayerInput struct {
	Player string `json:"player" jsonschema:"player id or username"`
}

type pushSendInput struct {
	Player       string `json:"player,omitempty" jsonschema:"player id or username; empty: all subscribers"`
	Category     string `json:"category" jsonschema:"raid, event, gift, friend or server (an Android channel, which the player can turn off); the older words evenement, cadeau, ami and serveur are still accepted"`
	Title        string `json:"title,omitempty" jsonschema:"title of the notification (80 characters at most; empty: the game's name)"`
	Text         string `json:"text" jsonschema:"text of the notification (500 characters at most), sent as is to the phones"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

func pushState(ctx context.Context, s *push.Service) map[string]any {
	out := map[string]any{"enabled": s != nil}
	if s == nil {
		out["reason"] = "BF_PUSH disabled: no route, no registration, no sending"
		return out
	}
	out["ntfy_public"] = s.PublicURL().String()
	out["ntfy_send"] = s.InternalURL().String()
	if err := s.Health(ctx); err != nil {
		out["ntfy_reachable"], out["ntfy_error"] = false, err.Error()
	} else {
		out["ntfy_reachable"] = true
	}
	n, err := push.Count(ctx, s.DB())
	section(out, "registered_count", n, err)
	out["file"], out["dropped"], out["counters_since_startup"] = s.QueueLen(), s.Dropped(), s.Stats()
	return out
}

func (h *Handler) pushTools() []tool {
	return []tool{
		add(h, spec{Name: "push_state", Title: "Push notifications: status", Scope: mcpkeys.ScopeServerRead, Read: true, Idempotent: true,
			Desc: "Push notifications (UnifiedPush, ntfy): module enabled, ntfy reachable, subscribers, send queue, counters by category and by result since startup."},
			func(ctx context.Context, c *call, in struct{}) (any, error) {
				return pushState(ctx, push.Current()), nil
			}),
		add(h, spec{Name: "player_push", Title: "A player's push notifications", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "A player's push subscription: allowed categories, dates, last successful send, failures. The send address is never shown (only its hash)."},
			func(ctx context.Context, c *call, in pushPlayerInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				s := push.Current()
				if s == nil {
					return map[string]any{"player": hit.ID, "enabled": false}, nil
				}
				ep, err := push.Get(ctx, s.DB(), hit.ID)
				if err != nil {
					return nil, err
				}
				if ep == nil {
					return map[string]any{"player": hit.ID, "registered": false}, nil
				}
				var cats []string
				for _, cat := range push.Categories {
					if ep.Categories&cat.Bit() != 0 {
						cats = append(cats, string(cat))
					}
				}
				return map[string]any{"player": hit.ID, "registered": true, "endpoint_digest": push.ShortHash(ep.Endpoint),
					"categories": cats, "registered_at": ep.CreatedAt, "updated_at": ep.UpdatedAt, "last_success_at": ep.LastOKAt,
					"failures": ep.Failures, "last_error": ep.LastError, "contract": ep.Contract}, nil
			}),
		add(h, spec{Name: "push_send", Title: "Send a push notification", Scope: mcpkeys.ScopePlayersWrite,
			Desc: "Sends a notification to the phones: to one player (test send, without the \"in game\" and \"per hour\" filters), or to all subscribers. " +
				"The text is sent as is. Two steps: without \"confirmation\", the preview and a token; with the token, the sending."},
			func(ctx context.Context, c *call, in pushSendInput) (any, error) {
				s := push.Current()
				if s == nil {
					return nil, refusal{"push notifications disabled (BF_PUSH)"}
				}
				cat, ok := push.ParseCategory(in.Category)
				text := strings.TrimSpace(in.Text)
				if !ok {
					return nil, refusal{"unknown category: raid, event, gift, friend or server"}
				}
				if text == "" || len([]rune(text)) > 500 || len([]rune(in.Title)) > 80 {
					return nil, refusal{"text of 1 to 500 characters, title of 80 at most"}
				}
				n := push.Notification{Category: cat, Title: strings.TrimSpace(in.Title), Body: text, Tag: "admin"}
				var target []string
				var targetID string // the player the preview showed; empty: all subscribers
				what := "notification to all subscribers"
				if in.Player != "" {
					hit, err := h.player(ctx, c, in.Player)
					if err != nil {
						return nil, err
					}
					target, what, n.Force = []string{hit.ID}, "test notification to player "+hit.ID, true
					c.target, targetID = hit.ID, hit.ID
				} else {
					c.target = "all"
				}
				if in.Confirmation == "" {
					count, _ := push.Count(ctx, s.DB())
					return c.preview(in, what, map[string]any{"category": cat, "title": n.Title, "text": text, "registered_count": count}, targetID)
				}
				if err := confirmPlayer(c, in, in.Confirmation, targetID); err != nil {
					return nil, err
				}
				var rep push.Report
				if target == nil {
					rep = s.Broadcast(ctx, n)
				} else {
					rep = s.Notify(ctx, target, n)
				}
				return map[string]any{"status": "done", "report": rep}, nil
			}),
	}
}
