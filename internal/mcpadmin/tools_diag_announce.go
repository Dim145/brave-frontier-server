package mcpadmin

// Announcements (internal/announce, docs/web/news.md): the drafts, the publication in the news
// and by notification, and the checks of internal/diag, as on the pages of the web admin.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"bfserver/internal/announce"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
)

type announcementText struct {
	Title        *string `json:"title,omitempty" jsonschema:"title, 200 characters at most"`
	Text         *string `json:"text,omitempty" jsonschema:"text in restricted Markdown (bold, italic, links, lists), as players read it"`
	TitleFR      *string `json:"title_fr,omitempty" jsonschema:"French title, for the players whose game is in French, 200 characters at most; shown only with text_fr: as long as one of the two is missing, they read the English; empty: none"`
	TextFR       *string `json:"text_fr,omitempty" jsonschema:"French text, in the same restricted Markdown; empty: none"`
	Image        *string `json:"image,omitempty" jsonschema:"picture shown next to it in the admin, a path under content/, for example banner/name.png"`
	Link         *string `json:"link,omitempty" jsonschema:"address added at the end of the text (https://, http:// or /path)"`
	News         *bool   `json:"news,omitempty" jsonschema:"in the news of the game and of the public site (a new draft: true)"`
	Push         *bool   `json:"push,omitempty" jsonschema:"notification to every registered player, when the announcement starts (a new draft: false)"`
	PushTitle    *string `json:"push_title,omitempty" jsonschema:"title of the notification, 80 characters at most; empty: the title"`
	PushText     *string `json:"push_text,omitempty" jsonschema:"text of the notification, 500 characters at most; empty: the beginning of the text"`
	PushTitleFR  *string `json:"push_title_fr,omitempty" jsonschema:"French title of the notification, 80 characters at most; empty: the French title"`
	PushTextFR   *string `json:"push_text_fr,omitempty" jsonschema:"French text of the notification, 500 characters at most; empty: the beginning of the French text"`
	PushCategory *string `json:"push_category,omitempty" jsonschema:"raid, event (default), gift, friend or server"`
	Start        *string `json:"start,omitempty" jsonschema:"start, YYYY-MM-DD HH:MM in server time; empty: at once"`
	End          *string `json:"end,omitempty" jsonschema:"end, YYYY-MM-DD HH:MM in server time; empty: none"`
}

type announcementSaveInput struct {
	ID int64 `json:"id,omitempty" jsonschema:"the draft to change (only the given fields change); 0: a new draft"`
	announcementText
}

type announcementPublishInput struct {
	ID           int64  `json:"id" jsonschema:"the draft to publish (announcements)"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

type audienceInput struct {
	Category string `json:"category,omitempty" jsonschema:"raid, event (default), gift, friend or server"`
}

// announceErr turns the refusals of internal/announce and of the overlay into ones the client
// can read.
func announceErr(err error) error {
	var refused *announce.Error
	var conflict *overlay.ConflictError
	var invalid *overlay.RefusedError
	switch {
	case errors.As(err, &refused):
		return refusal{refused.Error()}
	case errors.As(err, &conflict), errors.As(err, &invalid), errors.Is(err, overlay.ErrDisabled):
		return refusal{err.Error()}
	}
	return err
}

func (t announcementText) apply(a *announce.Announcement) error {
	for _, f := range []struct {
		from *string
		to   *string
	}{{t.Title, &a.Title}, {t.Text, &a.Body}, {t.Image, &a.Image}, {t.Link, &a.Link}, {t.PushTitle, &a.PushTitle},
		{t.TitleFR, &a.TitleFR}, {t.TextFR, &a.BodyFR}, {t.PushTitleFR, &a.PushTitleFR}, {t.PushTextFR, &a.PushTextFR},
		{t.PushText, &a.PushText}, {t.PushCategory, &a.PushCategory}} {
		if f.from != nil {
			*f.to = strings.TrimSpace(*f.from)
		}
	}
	if t.News != nil {
		a.News = *t.News
	}
	if t.Push != nil {
		a.Push = *t.Push
	}
	for _, f := range []struct {
		from *string
		to   *int64
	}{{t.Start, &a.Start}, {t.End, &a.End}} {
		switch {
		case f.from == nil:
		case *f.from == "":
			*f.to = 0
		default:
			at, err := time.ParseInLocation("2006-01-02 15:04", strings.Replace(*f.from, "T", " ", 1), gme.LocalZone())
			if err != nil {
				return refusal{"a date is written YYYY-MM-DD HH:MM, in server time"}
			}
			*f.to = at.Unix()
		}
	}
	return nil
}

func announcementView(a *announce.Announcement) map[string]any {
	n := a.Notification()
	out := map[string]any{"id": a.ID, "state": a.State, "title": a.Title, "text": a.Text(), "image": a.Image, "news": a.News, "push": a.Push,
		"start": instantOr(a.Start, "at once"), "end": instantOr(a.End, "no end"), "author": a.Author}
	if a.PostID != 0 {
		out["news_id"] = a.PostID
	}
	// The French as written: announcement_review says when it is not enough to be shown.
	if a.TitleFR != "" || a.BodyFR != "" {
		out["title_fr"], out["text_fr"] = a.TitleFR, a.BodyFR
		if text := a.TextFR(); text != "" {
			out["text_fr"] = text // with the link, as text
		}
	}
	if a.Push {
		sent := map[string]any{"category": n.Category, "title": n.Title, "text": n.Body, "state": a.PushState,
			"at": instantOr(a.PushAt, ""), "report": a.PushReport, "error": a.PushError}
		if fr, ok := n.Texts["fr"]; ok {
			sent["title_fr"], sent["text_fr"] = fr.Title, fr.Body
		}
		out["notification"] = sent
	}
	return out
}

func instantOr(t int64, none string) string {
	if t == 0 {
		return none
	}
	return gme.GameTime(t).Format(time.RFC3339)
}

func (h *Handler) announceTools() []tool {
	svc := announce.New(announce.Config{DB: h.cfg.DB, Overlay: h.cfg.Overlay, Now: h.cfg.Now, Log: h.cfg.Log})
	now := h.cfg.Now
	if now == nil {
		now = time.Now
	}
	out := []tool{
		add(h, spec{Name: "announcements", Title: "Announcements and their drafts", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "The announcements made in the admin or here, the most recent first: drafts, published ones (news_id: their entry in the news tool), " +
				"and the state of their notification (scheduled, sent with the counts per result, failed, cancelled)."},
			func(ctx context.Context, _ *call, _ struct{}) (any, error) {
				list, err := svc.List(ctx)
				if err != nil {
					return nil, err
				}
				rows := make([]map[string]any, 0, len(list))
				for _, a := range list {
					rows = append(rows, announcementView(a))
				}
				return map[string]any{"announcements": rows}, nil
			}),
		add(h, spec{Name: "announcement_save", Title: "Write a draft announcement", Scope: mcpkeys.ScopeOverlayWrite,
			Desc: "Creates or changes a draft: title, text, their optional French version, places (news, notification), dates. Players see nothing before announcement_publish. " +
				"Without news nor push, a new draft goes to the news."},
			func(ctx context.Context, c *call, in announcementSaveInput) (any, error) {
				a := &announce.Announcement{News: true}
				if in.ID != 0 {
					var err error
					if a, err = svc.Get(ctx, in.ID); err != nil {
						return nil, announceErr(err)
					}
				}
				if err := in.apply(a); err != nil {
					return nil, err
				}
				id, err := svc.Save(ctx, c.overlayActor(), a)
				if err != nil {
					return nil, announceErr(err)
				}
				if a, err = svc.Get(ctx, id); err != nil {
					return nil, err
				}
				return announcementView(a), nil
			}),
		add(h, spec{Name: "announcement_publish", Title: "Publish a draft announcement", Scope: mcpkeys.ScopeOverlayWrite,
			Desc: "Publishes a draft: written in the news (dry-run validation, version, audit), notification sent now or when the announcement starts. " +
				"With a notification, the players.write scope is needed too. Two steps: without \"confirmation\", the preview with the checks and a token; with the token, the publication."},
			func(ctx context.Context, c *call, in announcementPublishInput) (any, error) {
				a, err := svc.Get(ctx, in.ID)
				if err != nil {
					return nil, announceErr(err)
				}
				if a.Push && !c.has(mcpkeys.ScopePlayersWrite) {
					return nil, refusal{"this announcement sends a notification: the key needs the players.write scope"}
				}
				if err := announce.Check(a, now().Unix()); err != nil {
					return nil, announceErr(err)
				}
				// The whole draft, not its date: two writes may fall in the same second.
				raw, err := json.Marshal(a)
				if err != nil {
					return nil, err
				}
				state := fmt.Sprintf("%x", sha256.Sum256(raw))
				if in.Confirmation == "" {
					data := map[string]any{"announcement": announcementView(a)}
					if h.cfg.Diag != nil {
						if rev, err := h.cfg.Diag.AnnouncementReview(ctx, a, 0, now()); err == nil {
							data["review"] = rev
						}
					}
					return c.preview(in, fmt.Sprintf("publication of the announcement %q", a.Title), data, state)
				}
				seen, err := c.confirm(in, in.Confirmation)
				if err != nil {
					return nil, err
				}
				if seen != state {
					return nil, refusal{"the draft changed since the preview: ask for a new one"}
				}
				if a, err = svc.PublishSeen(ctx, c.overlayActor(), a); err != nil {
					return nil, announceErr(err)
				}
				return announcementView(a), nil
			}),
		add(h, spec{Name: "announcement_delete", Title: "Delete a draft announcement", Scope: mcpkeys.ScopeOverlayWrite,
			Desc: "Deletes a draft. An announcement already in the news is withdrawn from there (overlay tools, or the News page)."},
			func(ctx context.Context, c *call, in struct {
				ID int64 `json:"id" jsonschema:"the draft"`
			}) (any, error) {
				if err := svc.Delete(ctx, c.overlayActor(), in.ID); err != nil {
					return nil, announceErr(err)
				}
				return map[string]any{"status": "deleted", "id": in.ID}, nil
			}),
	}
	d := h.cfg.Diag
	if d == nil {
		return out
	}
	return append(out,
		add(h, spec{Name: "push_audience", Title: "Who a notification would reach", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "Who a notification to everybody would reach now, without sending anything: registered players, those reached, and those left out because they turned " +
				"this kind off, are in the game, or already got their number of notifications this hour. Findings: relay down, nobody registered."},
			func(ctx context.Context, _ *call, in audienceInput) (any, error) {
				cat := push.Event
				if in.Category != "" {
					var ok bool
					if cat, ok = push.ParseCategory(in.Category); !ok {
						return nil, refusal{"unknown category: raid, event, gift, friend or server"}
					}
				}
				return d.PushAudience(ctx, cat, now())
			}),
		add(h, spec{Name: "announcement_review", Title: "What an announcement runs into", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "What an announcement would run into if it were published now, without writing anything: missing title, end already over, same title at the same dates, " +
				"missing picture, news page full, notification at night or that reaches nobody, French missing or not complete while players have the game in French (a remark only). Give the id of a draft, fields, or both (the fields replace those of the draft)."},
			func(ctx context.Context, _ *call, in announcementSaveInput) (any, error) {
				a := &announce.Announcement{News: true}
				if in.ID != 0 {
					var err error
					if a, err = svc.Get(ctx, in.ID); err != nil {
						return nil, announceErr(err)
					}
				}
				if err := in.apply(a); err != nil {
					return nil, err
				}
				return d.AnnouncementReview(ctx, a, a.PostID, now())
			}))
}
