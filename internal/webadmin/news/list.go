package news

// The list of the announcements: drafts, scheduled, live, ended, each with its picture, where
// it is shown and what can be done with it.

import (
	"net/http"
	"slices"
	"strconv"

	"bfserver/internal/announce"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// row is an announcement of the list.
type row struct {
	State, Title, Extract, Src string
	Href                       string
	When                       string
	News, Push                 bool
	PushLine                   string
	Post                       int32 // entry of posts.json (0: none)
	Draft                      int64 // draft (0: published)
	Copy                       string
	CanWithdraw                bool
}

type filter struct {
	Href, Label string
	Count       int
	Current     bool
}

type listView struct {
	CanWrite bool
	Enabled  bool
	Files    []overlay.FileState
	Problem  string
	Filters  []filter
	Rows     []row
	Total    int
	Base     string // fingerprint of posts.json (optimistic concurrency of the actions)
	Over     bool
	Badge    int32
	BadgeAt  int64
	DataSize string
	DataBig  bool
	HasGame  bool
}

// tabs of the list: which states each one shows.
var filters = []struct {
	key    string
	label  i18n.Msg
	states []string
}{{"", tr.N("All##announcements"), nil}, {"live", tr.N("Live##announcements"), []string{web.StateLive, web.StateEnding, web.StateFix}},
	{"scheduled", tr.N("Scheduled##announcements"), []string{web.StateScheduled}}, {"draft", tr.N("Drafts"), []string{web.StateDraft}},
	{"ended", tr.N("Ended##announcements"), []string{web.StateEnded}}}

// order of the states in the list.
var order = []string{web.StateFix, web.StateDraft, web.StateScheduled, web.StateEnding, web.StateLive, web.StateEnded}

func (m *module) rows(c *webadmin.Ctx, f *overlay.NewsFile, list []*announce.Announcement, now int64) []row {
	src := func(a *announce.Announcement) string {
		if a == nil || a.Image == "" || (m.cfg.HasContent != nil && !m.cfg.HasContent(a.Image)) {
			return ""
		}
		return "/content/" + a.Image
	}
	by := map[int32]*announce.Announcement{}
	var out []row
	for _, a := range list {
		if a.PostID != 0 {
			by[a.PostID] = a
			continue
		}
		x := row{Title: a.Title, Extract: extract(a.Body), Src: src(a), News: a.News, Push: a.Push, Href: draftPath(a.ID),
			Copy: announcePath + "?again=" + strconv.FormatInt(a.ID, 10)}
		if x.Title == "" {
			x.Title = c.T("Without a title")
		}
		if a.State != announce.Published {
			x.State, x.Draft, x.When = web.StateDraft, a.ID, c.T("saved %s", m.instant(c.Lang, a.UpdatedAt))
		} else {
			// Only a notification: nothing of it stays once it is sent.
			x.State, x.Href, x.PushLine = web.StateEnded, x.Href+"/done", m.pushLine(c, a)
			switch a.PushState {
			case announce.PushScheduled:
				x.State = web.StateScheduled
			case announce.PushFailed:
				if now-a.PushAt < 7*86400 {
					x.State = web.StateFix
				}
			}
		}
		out = append(out, x)
	}
	visible, upcoming, past := lines(f, now)
	for _, l := range slices.Concat(upcoming, visible, past) {
		a := by[l.ID]
		x := row{State: l.StateKey(now), Title: l.Title, Extract: extract(l.Body), Src: src(a), News: true, Post: l.ID, Href: "/news/" + itoa32(l.ID),
			Copy: announcePath + "?copy=" + itoa32(l.ID), CanWithdraw: l.Status == overlay.NewsVisible}
		if a != nil && a.Push {
			x.Push, x.PushLine = true, m.pushLine(c, a)
		}
		switch {
		case l.Status == overlay.NewsSkipped:
			x.When = c.T("the server cannot read it: open it, then save it again")
		case l.Status == overlay.NewsUpcoming && l.EndAt != 0:
			x.When = c.T("from %s to %s", m.instant(c.Lang, l.StartAt), m.instant(c.Lang, l.EndAt))
		case l.Status == overlay.NewsUpcoming:
			x.When = c.T("from %s", m.instant(c.Lang, l.StartAt))
		case l.Status == overlay.NewsExpired:
			x.When = c.T("ended on %s", m.instant(c.Lang, l.EndAt))
		case l.Hidden:
			x.When = c.T("not shown: the game stops at %d announcements", gmeboot.KMaxPagePosts)
		case l.EndAt != 0:
			x.When = c.T("until %s", m.instant(c.Lang, l.EndAt))
		default:
			x.When = c.T("since %s, without an end", m.instant(c.Lang, l.StartAt))
		}
		out = append(out, x)
	}
	slices.SortStableFunc(out, func(a, b row) int { return slices.Index(order, a.State) - slices.Index(order, b.State) })
	return out
}

func itoa32(n int32) string { return strconv.Itoa(int(n)) }

// extract is the beginning of a text, on one line.
func extract(md string) string {
	s := []rune(announce.Plain(md))
	if len(s) > 110 {
		return string(s[:109]) + "…"
	}
	return string(s)
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	now := m.now().Unix()
	v := listView{CanWrite: canWrite(c) && m.s.Enabled(), Enabled: m.s.Enabled(), HasGame: m.cfg.Game != nil}
	live, drafts := 0, 0
	if v.Enabled {
		v.Files = m.fileStates(r, overlay.PathNews)
		f, sha, err := m.s.News()
		v.Base = sha
		if err != nil {
			v.Problem = c.Localize(err)
			f, _ = overlay.ParseNews(nil)
		}
		list, err := m.ann.List(r.Context())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		all, show := m.rows(c, f, list, now), r.URL.Query().Get("show")
		v.Total = len(all)
		for _, x := range filters {
			n := filter{Href: "/news", Label: c.Text(x.label), Current: x.key == show}
			if x.key != "" {
				n.Href += "?show=" + x.key
			}
			for _, a := range all {
				if x.states == nil || slices.Contains(x.states, a.State) {
					n.Count++
					if n.Current {
						v.Rows = append(v.Rows, a)
					}
				}
			}
			switch x.key {
			case "live":
				live = n.Count
			case "draft":
				drafts = n.Count
			}
			v.Filters = append(v.Filters, n)
		}
		v.Badge, v.BadgeAt = overlay.NewsBadgeAt(f.Posts, now)
		v.Over = len(overlay.NewsVisibleAt(f.Posts, now)) > gmeboot.KMaxPagePosts
		page, posts := overlay.NewsBoardAt(f, now)
		u := gmeboot.NewsPageURL(page, posts)
		v.DataSize, v.DataBig = c.Text(kib(len(u))), len(u) > maxDataURL
	}
	p := m.page(r, c, c.T("News"))
	p.Lead = c.T("What players read in the game and on the public site, what is planned, and what you have not finished.")
	switch {
	case !v.Enabled:
	case drafts > 0:
		webadmin.Guide(p, tr.Plural(c.Lang, drafts, "%d draft is waiting for you: take it up again, or delete it.", "%d drafts are waiting for you: take them up again, or delete them.", drafts), web.MoodNeutral)
	case live == 0:
		webadmin.Guide(p, c.T("Players find an empty news page. A few words are enough: what is open this week?"), web.MoodNeutral)
	default:
		webadmin.Guide(p, tr.Plural(c.Lang, live, "%d announcement is online. Withdraw what is over: players read the first ones only.", "%d announcements are online. Withdraw what is over: players read the first ones only.", live), web.MoodHappy)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "posts", p)
}
