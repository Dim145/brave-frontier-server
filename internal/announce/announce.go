// Package announce is the business layer of the announcements of the web admin and of the MCP
// server (docs/web/news.md): the drafts of the journey "Announce something" (table
// admin_announcements), their publication and the notification that goes with them.
//
// What players read stays in news/posts.json, written through internal/overlay with its
// dry-run validation, versions and audit; the game knows nothing of a draft. A notification of
// an announcement that starts later waits here, and the scheduler (Run) sends it when the
// announcement appears.
package announce

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
	"bfserver/internal/web"
)

// Bounds of the texts.
const (
	MaxTitle     = 200
	MaxBody      = 64 << 10
	MaxLink      = 500
	MaxPushTitle = 80
	MaxPushText  = 500
)

// States of an announcement. Publishing: being written (or interrupted while it was).
const (
	Draft      = "draft"
	Publishing = "publishing"
	Published  = "published"
)

// States of the notification of an announcement ("": none).
const (
	PushScheduled = "scheduled"
	PushSending   = "sending"
	PushSent      = "sent"
	PushFailed    = "failed"
	PushCancelled = "cancelled"
)

// Why a notification did not go out (push_error).
const (
	WhyOff         = "off"         // the notifications are off on this server
	WhyLate        = "late"        // the server was stopped at that time, for too long
	WhyGone        = "gone"        // the announcement was withdrawn, deleted, or ended
	WhyInterrupted = "interrupted" // the server stopped while it was sending
)

// lateAfter: a notification later than this no longer goes out.
const lateAfter = 6 * 3600

// Announcement is one row. Start 0: at once; End 0: no end (Unix seconds).
type Announcement struct {
	ID           int64
	State        string
	PostID       int32
	Title        string
	Body         string // restricted Markdown (web.Markdown)
	TitleFR      string // French version, optional: French, FrenchPush
	BodyFR       string
	Image        string // path under content/, shown by the admin
	Link         string // http(s) address or /path, added at the end of the text
	News, Push   bool
	PushTitle    string // empty: the title
	PushText     string // empty: the beginning of the text
	PushTitleFR  string // empty: the French title
	PushTextFR   string // empty: the beginning of the French text
	PushCategory string
	Start, End   int64
	PushState    string
	PushAt       int64
	PushReport   push.Report
	PushError    string
	CreatedAt    int64
	UpdatedAt    int64
	PublishedAt  int64
	Author       string
}

// Text returns the body of the announcement as players read it, link included.
func (a *Announcement) Text() string {
	if a.Link == "" {
		return a.Body
	}
	return strings.TrimRight(a.Body, "\n ") + "\n\n[Read more](" + a.Link + ")"
}

// TextFR is Text in French; "" while the French of the text is missing.
func (a *Announcement) TextFR() string {
	if a.Link == "" || (a.BodyFR == "" && (a.Body != "" || a.TitleFR == "")) {
		return a.BodyFR
	}
	return strings.TrimRight(a.BodyFR, "\n ") + "\n\n[En savoir plus](" + a.Link + ")"
}

// French reports whether the news have a French version: the title, and the text if there is an
// English one. A player reads one language from top to bottom, so half a translation is not
// shown (gmeboot.NewsPost.In applies the same rule to news/posts.json).
func (a *Announcement) French() bool {
	return a.TitleFR != "" && (a.BodyFR != "" || a.Body == "")
}

// FrenchMissing returns the fields whose French keeps a place of the announcement in English
// (title_fr, body_fr, push_title_fr, push_text_fr), none when all of it is translated; started
// is false when nothing is written in French at all.
func (a *Announcement) FrenchMissing() (missing []string, started bool) {
	if a.News && a.TitleFR == "" {
		missing = append(missing, "title_fr")
	}
	if a.News && a.BodyFR == "" && a.Body != "" {
		missing = append(missing, "body_fr")
	}
	if a.Push {
		t := a.FrenchPush()
		if t.Title == "" && !slices.Contains(missing, "title_fr") {
			missing = append(missing, "push_title_fr")
		}
		if t.Body == "" && !slices.Contains(missing, "body_fr") && (t.Title != "" || !a.pushFromTitle()) {
			missing = append(missing, "push_text_fr")
		}
	}
	return missing, a.TitleFR+a.BodyFR+a.PushTitleFR+a.PushTextFR != ""
}

// pushFromTitle reports whether the text of the notification is its title, for want of any other.
func (a *Announcement) pushFromTitle() bool { return a.PushText == "" && Plain(a.Body) == "" }

// FrenchPush returns the French of the notification, taken from the French title and text where
// it is not written, as the English is; a half that has no French stays empty.
func (a *Announcement) FrenchPush() push.Text {
	t := push.Text{Title: a.PushTitleFR, Body: a.PushTextFR}
	if t.Title == "" {
		t.Title = cut(a.TitleFR, MaxPushTitle)
	}
	if t.Body == "" {
		t.Body = cut(Plain(a.BodyFR), 160)
	}
	if t.Body == "" && a.pushFromTitle() {
		t.Body = cut(a.TitleFR, MaxPushText)
	}
	return t
}

// Notification returns what the phones receive: the English, and the French for the players
// whose game is in French when both its title and its text have one (never one of each).
func (a *Announcement) Notification() push.Notification {
	cat, ok := push.ParseCategory(a.PushCategory)
	if !ok {
		cat = push.Event
	}
	n := push.Notification{Category: cat, Title: a.PushTitle, Body: a.PushText, Tag: "announce-" + strconv.FormatInt(a.ID, 10)}
	if n.Title == "" {
		n.Title = cut(a.Title, MaxPushTitle)
	}
	if n.Body == "" {
		n.Body = cut(Plain(a.Body), 160)
	}
	if n.Body == "" {
		n.Body = cut(a.Title, MaxPushText)
	}
	if fr := a.FrenchPush(); fr.Title != "" && fr.Body != "" {
		n.Texts = map[string]push.Text{"fr": fr}
	}
	return n
}

// Plain returns the restricted Markdown without its marks, on one line.
func Plain(md string) string {
	var out []string
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>-"))
		if line != "" {
			out = append(out, line)
		}
	}
	s := strings.NewReplacer("**", "", "`", "", "*", "").Replace(strings.Join(out, " "))
	for {
		i := strings.Index(s, "](")
		if i < 0 {
			return s
		}
		open, shut := strings.LastIndex(s[:i], "["), strings.Index(s[i:], ")")
		if open < 0 || shut < 0 {
			return s
		}
		s = s[:open] + s[open+1:i] + s[i+shut+1:]
	}
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

// ArticleHTML returns the <article> fragment of an announcement written by the server (html
// field of posts.json): its title, the day it starts and its body in restricted Markdown,
// rendered as safe HTML. The data: page of NoticeInfo shows it as is; the in-game page
// recognizes it (news.ArticleBody) and takes only its body.
func ArticleHTML(title, start, body string) string {
	date := start[:min(10, len(start))]
	return "<article><h2>" + template.HTMLEscapeString(title) + "</h2><p class=\"date\">" +
		template.HTMLEscapeString(date) + "</p>" + strings.TrimRight(string(web.Markdown(body)), "\n") + "</article>"
}

// ValidLink reports whether the restricted Markdown makes a link of s.
func ValidLink(s string) bool {
	if len(s) > MaxLink || strings.ContainsAny(s, " \t\r\n()<>\"") {
		return false
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Error is a refusal whose text can be shown, tied to a field ("": the whole).
type Error struct {
	Field string
	Msg   i18n.Msg
}

func (e *Error) Error() string { return e.Msg.String() }

// Unwrap gives the text to i18n.Localize.
func (e *Error) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

func refuse(field string, m i18n.Msg) error { return &Error{field, m} }

// ErrNotFound: no such announcement.
var ErrNotFound error = &Error{"", tr.N("this announcement does not exist any more")}

// Check returns the first thing that keeps a from being published at now; a draft may be
// incomplete, but not longer than the bounds (bounds).
func Check(a *Announcement, now int64) error {
	if err := bounds(a); err != nil {
		return err
	}
	switch {
	case a.Title == "":
		return refuse("title", tr.N("the title is missing"))
	case !a.News && !a.Push:
		return refuse("news", tr.N("choose at least one place"))
	case a.End != 0 && a.End <= max(a.Start, now):
		return refuse("end", tr.N("the end is already over, or comes before the start"))
	}
	return nil
}

// plain keeps the text of a field typed by an operator or sent by a tool: no control character (a
// NUL is refused by PostgreSQL, the others show as squares on a phone) and no byte that is not
// UTF-8. lines: line breaks and tabs stay; otherwise they become spaces.
func plain(s string, lines bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case lines && (r == '\n' || r == '\t'):
			return r
		case !lines && (r == '\n' || r == '\t'):
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\r\n", "\n"))
}

func bounds(a *Announcement) error {
	switch {
	case utf8.RuneCountInString(a.Title) > MaxTitle:
		return refuse("title", tr.M("the title exceeds %d characters", MaxTitle))
	case len(a.Body) > MaxBody:
		return refuse("body", tr.N("the text exceeds 64 KiB"))
	case a.Link != "" && !ValidLink(a.Link):
		return refuse("link", tr.N("the link must start with https://, http:// or /"))
	case strings.Contains(a.Image, "..") || strings.HasPrefix(a.Image, "/") || len(a.Image) > 200:
		return refuse("image", tr.N("the picture must be a file of the game, for example banner/name.png"))
	case utf8.RuneCountInString(a.PushTitle) > MaxPushTitle:
		return refuse("push_title", tr.M("the title of the notification exceeds %d characters", MaxPushTitle))
	case utf8.RuneCountInString(a.PushText) > MaxPushText:
		return refuse("push_text", tr.M("the text of the notification exceeds %d characters", MaxPushText))
	case utf8.RuneCountInString(a.TitleFR) > MaxTitle:
		return refuse("title_fr", tr.M("the French title exceeds %d characters", MaxTitle))
	case len(a.BodyFR) > MaxBody:
		return refuse("body_fr", tr.N("the French text exceeds 64 KiB"))
	case utf8.RuneCountInString(a.PushTitleFR) > MaxPushTitle:
		return refuse("push_title_fr", tr.M("the French title of the notification exceeds %d characters", MaxPushTitle))
	case utf8.RuneCountInString(a.PushTextFR) > MaxPushText:
		return refuse("push_text_fr", tr.M("the French text of the notification exceeds %d characters", MaxPushText))
	}
	if _, ok := push.ParseCategory(a.PushCategory); a.PushCategory != "" && !ok {
		return refuse("push_category", tr.N("unknown kind of notification"))
	}
	return nil
}

// Config is what the service uses. A nil field takes the server's own source.
type Config struct {
	DB      *db.DB
	Overlay func() *overlay.Service
	// Send sends a notification to every registered player; false: the notifications are off.
	Send func(ctx context.Context, n push.Notification) (push.Report, bool)
	Now  func() time.Time
	Log  *slog.Logger
}

// Service keeps the announcements. It holds no state: several may share a database.
type Service struct{ cfg Config }

// New prepares the service.
func New(cfg Config) *Service {
	if cfg.Overlay == nil {
		cfg.Overlay = func() *overlay.Service { return nil }
	}
	if cfg.Send == nil {
		cfg.Send = func(ctx context.Context, n push.Notification) (push.Report, bool) {
			p := push.Current()
			if p == nil {
				return nil, false
			}
			return p.Broadcast(ctx, n), true
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{cfg}
}

func (s *Service) inTx(ctx context.Context, fn func(tx *db.Tx) error) (err error) {
	defer db.Recover(&err)
	return db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, gme.KTakeWriteLock); err != nil {
			return err
		}
		return fn(tx)
	})
}

const columns = "id, state, post_id, title, body, image, link, news, push, push_title, push_text, push_category," +
	" start_at, end_at, push_state, push_at, push_report, push_error, created_at, updated_at, published_at, author," +
	" title_fr, body_fr, push_title_fr, push_text_fr"

func scan(r db.Row) *Announcement {
	a := &Announcement{ID: r.Int64("id"), State: r.String("state"), PostID: r.Int32("post_id"), Title: r.String("title"),
		Body: r.String("body"), Image: r.String("image"), Link: r.String("link"), News: r.Int64("news") != 0, Push: r.Int64("push") != 0,
		PushTitle: r.String("push_title"), PushText: r.String("push_text"), PushCategory: r.String("push_category"),
		Start: r.Int64("start_at"), End: r.Int64("end_at"), PushState: r.String("push_state"), PushAt: r.Int64("push_at"),
		PushError: r.String("push_error"), CreatedAt: r.Int64("created_at"), UpdatedAt: r.Int64("updated_at"),
		PublishedAt: r.Int64("published_at"), Author: r.String("author"),
		TitleFR: r.String("title_fr"), BodyFR: r.String("body_fr"), PushTitleFR: r.String("push_title_fr"), PushTextFR: r.String("push_text_fr")}
	_ = json.Unmarshal([]byte(r.String("push_report")), &a.PushReport)
	return a
}

// Get returns an announcement (ErrNotFound).
func (s *Service) Get(ctx context.Context, id int64) (a *Announcement, err error) {
	defer db.Recover(&err)
	rows, err := s.cfg.DB.Exec(ctx, "SELECT "+columns+" FROM admin_announcements WHERE id = $1;", id)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, ErrNotFound
	}
	return scan(rows.At(0)), nil
}

// List returns the most recent announcements first, 500 at most.
func (s *Service) List(ctx context.Context) (out []*Announcement, err error) {
	defer db.Recover(&err)
	rows, err := s.cfg.DB.Exec(ctx, "SELECT "+columns+" FROM admin_announcements ORDER BY id DESC LIMIT 500;")
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		out = append(out, scan(r))
	}
	return out, nil
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Save writes a draft: a new one when a.ID is 0. It returns its id.
func (s *Service) Save(ctx context.Context, actor overlay.Actor, a *Announcement) (int64, error) {
	a.Title, a.PushTitle = plain(a.Title, false), plain(a.PushTitle, false)
	a.Body, a.PushText = plain(a.Body, true), plain(a.PushText, true)
	a.TitleFR, a.PushTitleFR = plain(a.TitleFR, false), plain(a.PushTitleFR, false)
	a.BodyFR, a.PushTextFR = plain(a.BodyFR, true), plain(a.PushTextFR, true)
	if err := bounds(a); err != nil {
		return 0, err
	}
	if cat, ok := push.ParseCategory(a.PushCategory); ok {
		a.PushCategory = string(cat.Canonical())
	} else {
		a.PushCategory = string(push.Event)
	}
	now, id := s.cfg.Now().Unix(), a.ID
	err := s.inTx(ctx, func(tx *db.Tx) error {
		summary := tr.M("draft announcement \"%s\" saved", a.Title)
		if id == 0 {
			if _, err := tx.Exec(ctx, "INSERT INTO admin_announcements (state, title, body, image, link, news, push, push_title, push_text,"+
				" push_category, start_at, end_at, created_at, updated_at, author, title_fr, body_fr, push_title_fr, push_text_fr)"+
				" VALUES ('draft', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18);",
				a.Title, a.Body, a.Image, a.Link, flag(a.News), flag(a.Push), a.PushTitle, a.PushText, a.PushCategory, a.Start, a.End,
				now, now, actor.Login, a.TitleFR, a.BodyFR, a.PushTitleFR, a.PushTextFR); err != nil {
				return err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM admin_announcements;")
			if err != nil {
				return err
			}
			id = last.At(0).Int64("id")
			summary = tr.M("draft announcement \"%s\" created", a.Title)
		} else {
			res, err := tx.Exec(ctx, "UPDATE admin_announcements SET title = $1, body = $2, image = $3, link = $4, news = $5, push = $6,"+
				" push_title = $7, push_text = $8, push_category = $9, start_at = $10, end_at = $11, updated_at = $12,"+
				" title_fr = $13, body_fr = $14, push_title_fr = $15, push_text_fr = $16"+
				" WHERE id = $17 AND state = 'draft';",
				a.Title, a.Body, a.Image, a.Link, flag(a.News), flag(a.Push), a.PushTitle, a.PushText, a.PushCategory, a.Start, a.End, now,
				a.TitleFR, a.BodyFR, a.PushTitleFR, a.PushTextFR, id)
			if err != nil {
				return err
			}
			if res.AffectedRows() == 0 {
				return ErrNotFound
			}
		}
		_, err := audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "announce.save", TargetKind: "announcement",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(summary)}))
		return err
	})
	return id, err
}

// Delete removes a draft, or an announcement that only sent a notification.
func (s *Service) Delete(ctx context.Context, actor overlay.Actor, id int64) error {
	a, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "DELETE FROM admin_announcements WHERE id = $1 AND push_state <> 'sending'"+
			// Not while it is being published: its entry may already be in the news.
			" AND (state = 'draft' OR (state = 'published' AND post_id = 0) OR (state = 'publishing' AND updated_at < $2));", id, s.cfg.Now().Unix()-120)
		if err != nil {
			return err
		}
		if res.AffectedRows() == 0 {
			return ErrNotFound
		}
		_, err = audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "announce.delete", TargetKind: "announcement",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.M("draft announcement \"%s\" deleted", a.Title))}))
		return err
	})
}

// PostOf returns the announcement as an entry of news/posts.json, with this id.
func (s *Service) PostOf(a *Announcement, id int32) overlay.NewsPost {
	now := s.cfg.Now()
	start := now
	if a.Start > now.Unix() {
		start = time.Unix(a.Start, 0)
	}
	p := overlay.NewsPost{ID: id, Title: a.Title, Body: a.Text(), Start: overlay.FormatNewsTime(start), Published: overlay.FormatNewsTime(now),
		TitleFR: a.TitleFR, BodyFR: a.TextFR()}
	if a.End != 0 {
		p.End = overlay.FormatNewsTime(time.Unix(a.End, 0))
	}
	Render(&p)
	return p
}

// Render writes the HTML of an announcement of news/posts.json from its texts: the English one,
// and the French one when the French has all the texts the English has.
func Render(p *overlay.NewsPost) {
	p.HTML, p.HTMLFR = ArticleHTML(p.Title, p.Start, p.Body), ""
	if p.TitleFR != "" && (p.BodyFR != "" || p.Body == "") {
		p.HTMLFR = ArticleHTML(p.TitleFR, p.Start, p.BodyFR)
	}
}

// ErrBusy: the announcement is being published, or already is.
var ErrBusy error = &Error{"", tr.N("this announcement is already published")}

// ErrChanged: the draft is no longer the one that was read (PublishSeen).
var ErrChanged error = &Error{"", tr.N("the draft was changed at the same moment: read it again, then publish it")}

// Publish writes the announcement in the news and sends its notification, or plans it for when
// it starts. A refusal of the overlay (overlay.ConflictError, overlay.RefusedError) leaves the
// draft as it was. Calling it twice publishes once.
func (s *Service) Publish(ctx context.Context, actor overlay.Actor, id int64) (*Announcement, error) {
	a, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.PublishSeen(ctx, actor, a)
}

// PublishSeen is Publish for the draft as the caller read it, and on which it decided (its right
// to notify, a preview): ErrChanged when the draft has another content by then.
func (s *Service) PublishSeen(ctx context.Context, actor overlay.Actor, seen *Announcement) (*Announcement, error) {
	id, now := seen.ID, s.cfg.Now().Unix()
	if err := Check(seen, now); err != nil {
		return nil, err
	}
	// The claim: one publication at a time; one that a crash interrupted starts again after two
	// minutes, and recognises its entry if it was already written.
	resumed := seen.State == Publishing
	res, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET state = 'publishing', updated_at = $1"+
		" WHERE id = $2 AND (state = 'draft' OR (state = 'publishing' AND updated_at < $3));", now, id, now-120)
	if err != nil {
		return nil, err
	}
	if res.AffectedRows() == 0 {
		return nil, ErrBusy
	}
	// From here to the end, even if the caller leaves: half of it would be in the news without its
	// notification.
	ctx = context.WithoutCancel(ctx)
	giveBack := func() {
		if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET state = 'draft' WHERE id = $1;", id); err != nil {
			s.cfg.Log.Error("announce: draft not restored", "id", id, "error", err)
		}
	}
	a, err := s.Get(ctx, id) // no Save can change it any more
	if err != nil {
		giveBack()
		return nil, err
	}
	if !sameContent(a, seen) {
		giveBack()
		return nil, ErrChanged
	}
	if a.News {
		if a.PostID, err = s.writePost(ctx, actor, a, resumed); err != nil {
			giveBack()
			return nil, err
		}
	}
	state, at := "", int64(0)
	if a.Push {
		state, at = PushScheduled, max(a.Start, now)
	}
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET state = 'published', post_id = $1, published_at = $2,"+
		" push_state = $3, push_at = $4 WHERE id = $5;", a.PostID, now, state, at, id); err != nil {
		return nil, err
	}
	if state != "" && at <= now {
		if err := s.send(ctx, actor.AuditEntry, id); err != nil {
			s.cfg.Log.Error("announce: notification", "id", id, "error", err) // the scheduler takes it again
		}
	} else if state != "" && !a.News {
		// Nothing else tells who planned it: the news have no entry, and the server signs the sending.
		if _, err := audit.Write(ctx, s.cfg.DB, actor.AuditEntry(audit.Entry{Action: "announce.publish", TargetKind: "announcement",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.M("notification of the announcement \"%s\"", a.Title)),
			After: map[string]any{"send_at": at}})); err != nil {
			s.cfg.Log.Error("announce: audit", "id", id, "error", err)
		}
	}
	return s.Get(ctx, id)
}

// sameContent reports whether two readings of a row hold the same announcement.
func sameContent(a, b *Announcement) bool {
	x, y := *a, *b
	x.State, y.State, x.UpdatedAt, y.UpdatedAt = "", "", 0, 0
	return reflect.DeepEqual(x, y)
}

func (s *Service) writePost(ctx context.Context, actor overlay.Actor, a *Announcement, resumed bool) (int32, error) {
	o := s.cfg.Overlay()
	if !o.Enabled() {
		return 0, overlay.ErrDisabled
	}
	f, sha, err := o.News()
	if err != nil {
		return 0, err
	}
	if resumed {
		for _, p := range f.Posts {
			if p.Title == a.Title && p.Body == a.Text() {
				return p.ID, nil
			}
		}
	}
	post := s.PostOf(a, f.NextID())
	f.Posts = append(f.Posts, post)
	change, err := o.NewsChange(f, sha)
	if err != nil {
		return 0, err
	}
	summary := tr.M("announcement %d \"%s\" published", post.ID, post.Title)
	if a.Start > s.cfg.Now().Unix() {
		abbr, _ := gme.ZoneAbbrev(a.Start)
		summary = tr.M("announcement %d \"%s\" scheduled for %s %s", post.ID, post.Title, i18n.DateTime(web.InZone(a.Start)), abbr)
	}
	if _, _, err := o.Write(ctx, actor, overlay.OriginAdmin, i18n.Encode(summary), []overlay.Change{change}); err != nil {
		return 0, err
	}
	return post.ID, nil
}

// send claims the notification of an announcement and sends it; it never goes out twice.
func (s *Service) send(ctx context.Context, by func(audit.Entry) audit.Entry, id int64) error {
	res, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET push_state = 'sending' WHERE id = $1 AND push_state = 'scheduled';", id)
	if err != nil || res.AffectedRows() == 0 {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	a, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	n := a.Notification()
	rep, on := s.cfg.Send(ctx, n)
	state, why, result := PushSent, "", audit.ResultOK
	if !on {
		state, why, result, rep = PushFailed, WhyOff, audit.ResultError, push.Report{}
	}
	b, _ := json.Marshal(rep)
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET push_state = $1, push_error = $2, push_report = $3, push_at = $4 WHERE id = $5;",
		state, why, string(b), s.cfg.Now().Unix(), id); err != nil {
		return err
	}
	after := map[string]any{"category": n.Category, "title": n.Title, "text": n.Body, "report": rep}
	if fr, ok := n.Texts["fr"]; ok {
		after["title_fr"], after["text_fr"] = fr.Title, fr.Body
	}
	_, err = audit.Write(ctx, s.cfg.DB, by(audit.Entry{Action: "push.send", TargetKind: "announcement",
		TargetID: strconv.FormatInt(id, 10), Result: result, Summary: i18n.Encode(tr.M("notification of the announcement \"%s\"", a.Title)),
		After: after, Error: why}))
	return err
}

// bySystem signs what the scheduler does.
func bySystem(e audit.Entry) audit.Entry {
	e.ActorKind, e.ActorName = audit.ActorSystem, "server"
	return e
}

func (s *Service) setPush(ctx context.Context, id int64, state, why string, at int64) error {
	_, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET push_state = $1, push_error = $2, push_at = $3 WHERE id = $4 AND push_state = 'scheduled';",
		state, why, at, id)
	return err
}

// Sync aligns the planned notifications with news/posts.json: an announcement withdrawn,
// deleted or ended loses its own, one whose start moved takes it along. To call after a write
// of the file; the scheduler does it too, for the changes made elsewhere.
func (s *Service) Sync(ctx context.Context) error { return s.pass(ctx, false) }

// Tick sends the planned notifications whose time has come.
func (s *Service) Tick(ctx context.Context) error { return s.pass(ctx, true) }

func (s *Service) pass(ctx context.Context, sending bool) (err error) {
	defer db.Recover(&err)
	rows, err := s.cfg.DB.Exec(ctx, "SELECT "+columns+" FROM admin_announcements WHERE push_state = 'scheduled' ORDER BY push_at;")
	if err != nil || rows.Empty() {
		return err
	}
	now := s.cfg.Now().Unix()
	var file *overlay.NewsFile
	for _, r := range rows.Rows() {
		a := scan(r)
		if a.PostID != 0 {
			if file == nil {
				o := s.cfg.Overlay()
				if !o.Enabled() {
					return overlay.ErrDisabled
				}
				if file, _, err = o.News(); err != nil {
					return err
				}
			}
			p, ok := file.Post(a.PostID)
			st := overlay.NewsStatus(p, now)
			if !ok || st == overlay.NewsExpired || st == overlay.NewsSkipped {
				if err := s.setPush(ctx, a.ID, PushCancelled, WhyGone, a.PushAt); err != nil {
					return err
				}
				continue
			}
			if start := gmeboot.ParseNewsTime(p.Start); start != a.PushAt && (start > now || a.PushAt > now) {
				a.PushAt = max(start, now)
				if err := s.setPush(ctx, a.ID, PushScheduled, "", a.PushAt); err != nil {
					return err
				}
			}
		}
		if !sending || a.PushAt > now {
			continue
		}
		if now-a.PushAt > lateAfter || (a.End != 0 && a.End <= now) {
			if err := s.setPush(ctx, a.ID, PushFailed, WhyLate, a.PushAt); err != nil {
				return err
			}
			continue
		}
		if err := s.send(ctx, bySystem, a.ID); err != nil {
			return err
		}
	}
	return nil
}

// Interval is the period of the scheduler.
const Interval = 30 * time.Second

// Run sends the planned notifications until ctx ends. A notification that was being sent when
// the server stopped is marked as interrupted, never sent again.
func (s *Service) Run(ctx context.Context) {
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_announcements SET push_state = 'failed', push_error = 'interrupted' WHERE push_state = 'sending';"); err != nil {
		s.cfg.Log.Error("announce: interrupted notifications", "error", err)
	}
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, overlay.ErrDisabled) {
			s.cfg.Log.Error("announce: planned notifications", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
