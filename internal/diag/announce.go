package diag

// Announcements (docs/web/news.md): who a notification would really reach, what an announcement
// runs into before it is published, and the notifications that did not go out.

import (
	"context"
	"strings"
	"time"

	"bfserver/internal/announce"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
)

const (
	// nightFrom, nightTo: the hours, server time, when a notification wakes people up.
	nightFrom, nightTo = 22, 8
	// failedDays: how long a notification that did not go out stays in the queue.
	failedDays = 7
)

// Reach is who a notification to all the registered players would reach now.
type Reach struct {
	Enabled bool `json:"enabled"` // the notifications are on, on this server
	push.Audience
	Findings []Finding `json:"findings"`
}

// PushAudience looks at a notification of this category sent to everybody now.
func (s *Service) PushAudience(ctx context.Context, category push.Category, at time.Time) (*Reach, error) {
	out := &Reach{Findings: []Finding{}}
	action := &Action{"open_notifications", "See the notifications", "/notifications"}
	add := func(code string, sev Severity, text string, f Facts) {
		out.Findings = append(out.Findings, Finding{Code: code, Severity: sev, Module: "notifications", Text: text, Facts: f, Action: action})
	}
	on, err := s.pushHealth(ctx, at)
	if !on {
		add("push.off", Urgent, "The notifications are off on this server (BF_PUSH): nothing will be sent.", Facts{})
		return out, nil
	}
	out.Enabled = true
	if err != nil {
		add("push.unreachable", Urgent, "The notification relay does not answer: phones get no notification.", Facts{})
	}
	if p := push.Current(); p != nil {
		if out.Audience, err = p.Audience(ctx, category); err != nil {
			return nil, err
		}
	}
	a := out.Audience
	switch {
	case a.Registered == 0:
		add("push.nobody_registered", Soon, "No player has registered a phone: nobody will get the notification.", Facts{})
	case a.Reach == 0:
		add("push.nobody_reached", Soon, "None of the "+count(int64(a.Registered), "registered player")+" would get this notification now.",
			Facts{Total: int64(a.Registered)})
	case a.Reach < a.Registered:
		add("push.some_missed", Info, count(int64(a.Registered-a.Reach), "registered player")+" would not get this notification now: "+
			itoa(a.TurnedOff)+" turned this kind off, "+itoa(a.InGame)+" in the game, "+itoa(a.Limited)+" at their limit for the hour.",
			Facts{Count: int64(a.Registered - a.Reach), Total: int64(a.Registered)})
	}
	return out, nil
}

// Announcement is what an announcement runs into.
type Announcement struct {
	Starts   Time      `json:"starts"`          // when players see it
	Ends     Time      `json:"ends"`            // null: no end
	Reach    *Reach    `json:"reach,omitempty"` // with a notification
	Ready    bool      `json:"ready"`           // nothing urgent stands in the way
	Findings []Finding `json:"findings"`
}

// AnnouncementReview looks at an announcement as if it were published at instant at. skip is
// the entry of news/posts.json it replaces (0: none).
func (s *Service) AnnouncementReview(ctx context.Context, a *announce.Announcement, skip int32, at time.Time) (*Announcement, error) {
	now := at.Unix()
	start := max(a.Start, now)
	out := &Announcement{Starts: Time(start), Ends: Time(a.End), Findings: []Finding{}}
	add := func(code string, sev Severity, text, step string, f Facts) {
		path := "/news/announce"
		if a.ID != 0 {
			path += "/" + itoa(a.ID) + step
		}
		out.Findings = append(out.Findings, Finding{Code: code, Severity: sev, Module: "news", Text: text, Facts: f,
			Action: &Action{"edit_announcement", "Change the announcement", path}})
	}
	if a.Title == "" {
		add("announce.title_missing", Urgent, "The announcement has no title.", "/what", Facts{})
	}
	if !a.News && !a.Push {
		add("announce.nowhere", Urgent, "The announcement goes nowhere: choose the news, a notification, or both.", "/where", Facts{})
	}
	if a.News && strings.TrimSpace(a.Text()) == "" {
		add("announce.text_missing", Soon, "The announcement has no text: players will only read its title.", "/what", Facts{})
	}
	if a.Image != "" && s.cfg.HasFile != nil && !s.cfg.HasFile(a.Image) {
		add("announce.image_missing", Soon, "The picture "+a.Image+" does not exist among the game's files.", "/what", Facts{Paths: []string{a.Image}})
	}
	switch {
	case a.End != 0 && a.End <= now:
		add("announce.end_past", Urgent, "The end, "+stamp(a.End)+", is already over.", "/when", Facts{Until: Time(a.End)})
	case a.End != 0 && a.End <= a.Start:
		add("announce.end_before_start", Urgent, "The end comes before the start.", "/when", Facts{At: Time(a.Start), Until: Time(a.End)})
	case a.End == 0 && a.News:
		add("announce.no_end", Info, "No end is given: the announcement stays until someone withdraws it.", "/when", Facts{})
	}
	if a.News {
		o := s.overlay()
		if o == nil {
			add("announce.news_off", Urgent, "The overlay is off on this server: the news cannot be written.", "/where", Facts{})
		} else {
			f, _, err := o.News()
			if err != nil {
				return nil, err
			}
			s.reviewPosts(a, f.Posts, skip, start, add)
		}
	}
	if a.Push {
		cat, _ := push.ParseCategory(a.PushCategory)
		if cat == "" {
			cat = push.Event
		}
		reach, err := s.PushAudience(ctx, cat, at)
		if err != nil {
			return nil, err
		}
		out.Reach = reach
		out.Findings = append(out.Findings, reach.Findings...)
		if h := gme.GameTime(start).Hour(); h >= nightFrom || h < nightTo {
			add("announce.night", Soon, "The notification goes out at "+gme.GameTime(start).Format("15:04")+", server time: it may wake people up.", "/when", Facts{At: Time(start)})
		}
	}
	if a.News || a.Push {
		if err := s.reviewFrench(ctx, a, add); err != nil {
			return nil, err
		}
	}
	sortFindings(out.Findings)
	out.Ready = len(out.Findings) == 0 || out.Findings[0].Severity != Urgent
	return out, nil
}

// reviewFrench tells how many of the players it is for would read the English although their game
// is in French, and what a French version already begun still lacks. Never more than a remark.
func (s *Service) reviewFrench(ctx context.Context, a *announce.Announcement, add func(string, Severity, string, string, Facts)) (err error) {
	defer db.Recover(&err)
	missing, started := a.FrenchMissing()
	if len(missing) == 0 {
		return nil
	}
	// The news are for everyone; a notification alone, for those who registered a phone.
	q := "SELECT COUNT(*) AS n FROM player_languages l JOIN user_info u ON u.id = l.user_id WHERE l.lang = 'fr';"
	if !a.News {
		q = "SELECT COUNT(DISTINCT l.user_id) AS n FROM player_languages l JOIN push_endpoints e ON e.user_id = l.user_id WHERE l.lang = 'fr';"
	}
	rows, err := s.cfg.DB.Exec(ctx, q)
	if err != nil {
		return err
	}
	n := rows.At(0).Int64("n")
	if n == 0 {
		return nil
	}
	f := Facts{Count: n, Items: refsOf(missing)}
	who := count(n, "player") + " with the game in French"
	if !started {
		add("announce.french_missing", Info, "There is no French version: "+who+" will read the English.", "/what", f)
		return nil
	}
	step := "/what"
	if strings.HasPrefix(missing[0], "push_") {
		step = "/where"
	}
	add("announce.french_partial", Info, "The French version is not complete ("+strings.Join(missing, ", ")+"): "+who+" will read the English where it is missing.", step, f)
	return nil
}

func (s *Service) reviewPosts(a *announce.Announcement, posts []overlay.NewsPost, skip int32, start int64, add func(string, Severity, string, string, Facts)) {
	for _, p := range posts {
		if p.ID == skip || !overlay.NewsValid(p) || !strings.EqualFold(strings.TrimSpace(p.Title), strings.TrimSpace(a.Title)) {
			continue
		}
		from, to := gmeboot.ParseNewsTime(p.Start), int64(1<<62)
		if p.End != "" {
			to = gmeboot.ParseNewsTime(p.End)
		}
		if to <= start || (a.End != 0 && from >= a.End) {
			continue
		}
		f := Facts{ID: itoa(p.ID), Name: p.Title, At: Time(from)}
		if p.End != "" {
			f.Until = Time(to)
		}
		add("announce.duplicate", Soon, "Announcement "+itoa(p.ID)+" already has this title at the same dates: players will read it twice.", "/what", f)
	}
	visible := 1
	for _, p := range overlay.NewsVisibleAt(posts, start) {
		if p.ID != skip {
			visible++
		}
	}
	if visible > gmeboot.KMaxPagePosts {
		add("announce.page_full", Soon, "The news page shows "+itoa(gmeboot.KMaxPagePosts)+" announcements at most, and "+itoa(visible)+
			" will be online: the oldest ones disappear.", "/when", Facts{Count: int64(visible), Total: gmeboot.KMaxPagePosts})
	}
}

// todoAnnounce lists the notifications of announcements that did not go out these last days.
func (s *Service) todoAnnounce(ctx context.Context, now int64) (out []Finding, err error) {
	defer db.Recover(&err)
	rows, err := s.cfg.DB.Exec(ctx, "SELECT id, title, push_at, push_error FROM admin_announcements"+
		" WHERE push_state = 'failed' AND push_at > $1 ORDER BY push_at DESC LIMIT 5;", now-failedDays*86400)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		id := itoa(r.Int64("id"))
		out = append(out, Finding{Code: "announce.push_failed", Severity: Soon, Module: "news",
			Text:   "The notification of the announcement " + quoted(r.String("title"), id) + " did not go out on " + stamp(r.Int64("push_at")) + ".",
			Facts:  Facts{ID: id, Name: r.String("title"), At: Time(r.Int64("push_at")), Reason: r.String("push_error")},
			Action: &Action{"open_announcement", "See the announcement", "/news/announce/" + id + "/done"}})
	}
	return out, nil
}
