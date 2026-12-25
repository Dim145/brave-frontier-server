package news

// The announcements: list (visible in game order, upcoming, past), editing with double
// preview, withdrawal, deletion, page and stylesheet, export, previews.

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/announce"
	"bfserver/internal/audit"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// Field bounds.
const (
	maxTitle = 200
	maxBody  = 64 << 10
	maxCSS   = 64 << 10
	maxEmpty = 500
	// maxDataURL: the WebView rejects URLs longer than 2 MiB.
	maxDataURL = 2 << 20
)

// postLine is an entry of news/posts.json with its state.
type postLine struct {
	overlay.NewsPost
	Status  string
	Rank    int // position in the in-game page (visible), from 1
	StartAt int64
	EndAt   int64
	Hidden  bool // visible but beyond the 30 the page shows
}

// StateKey is the state in the shared vocabulary (c-state).
func (l postLine) StateKey(now int64) string {
	switch l.Status {
	case overlay.NewsVisible:
		if l.EndAt != 0 && l.EndAt-now < int64(endingSoon/time.Second) {
			return web.StateEnding
		}
		return web.StateLive
	case overlay.NewsUpcoming:
		return web.StateScheduled
	case overlay.NewsExpired:
		return web.StateEnded
	}
	return web.StateFix
}

func newsTime(s string) int64 {
	if s == "" {
		return 0
	}
	return max(gmeboot.ParseNewsTime(s), 0)
}

// lines returns the announcements of f, split up.
func lines(f *overlay.NewsFile, now int64) (visible, upcoming, past []postLine) {
	rank := map[int32]int{}
	for i, p := range overlay.NewsVisibleAt(f.Posts, now) {
		rank[p.ID] = i + 1
	}
	for _, p := range f.Posts {
		l := postLine{NewsPost: p, Status: overlay.NewsStatus(p, now),
			StartAt: newsTime(p.Start), EndAt: newsTime(p.End)}
		switch l.Status {
		case overlay.NewsVisible:
			l.Rank = rank[p.ID]
			l.Hidden = l.Rank > gmeboot.KMaxPagePosts
			visible = append(visible, l)
		case overlay.NewsUpcoming:
			upcoming = append(upcoming, l)
		default:
			past = append(past, l)
		}
	}
	sortLines(visible, func(a, b postLine) bool { return a.Rank < b.Rank })
	sortLines(upcoming, func(a, b postLine) bool { return a.StartAt < b.StartAt })
	sortLines(past, func(a, b postLine) bool { return a.EndAt > b.EndAt })
	return visible, upcoming, past
}

func sortLines(v []postLine, less func(a, b postLine) bool) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && less(v[j], v[j-1]); j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// ---- One announcement --------------------------------------------------------------------

type postForm struct {
	Title, Body, Start, End, Priority string
	TitleFR, BodyFR                   string
	Republish                         bool
}

type postView struct {
	Tabs      []tab
	CanWrite  bool
	New       bool
	ID        int32
	Line      postLine
	Form      postForm
	Base      string
	Files     []overlay.FileState
	Errors    []fieldErr
	Report    *overlay.Report
	Preview   string // token of the draft shown ("": none)
	PreviewAt int64
	HasGame   bool
	State     string
	Src       string // picture
	PushLine  string // where its notification stands
}

// HasFrench and HalfFrench say whether the French fields hold something, and whether it is not
// enough to be shown.
func (v postView) HasFrench() bool { return v.Form.TitleFR != "" || v.Form.BodyFR != "" }

func (v postView) HalfFrench() bool {
	a := announce.Announcement{Title: v.Form.Title, Body: v.Form.Body, TitleFR: v.Form.TitleFR, BodyFR: v.Form.BodyFR}
	return v.HasFrench() && !a.French()
}

// ErrFor returns the error of the field field ("": none).
func (v postView) ErrFor(field string) string { return errFor(v.Errors, field) }

// inputTime turns a posts.json time (UTC) into a datetime-local field (server time, to the
// minute).
func inputTime(s string) string {
	t := gmeboot.ParseNewsTime(s)
	if t < 0 || s == "" {
		return ""
	}
	return web.InZone(t).Format("2006-01-02T15:04")
}

// newPost was the creation form: the journey replaces it, and keeps what the address gives. The
// POST of /news/new stays, for the scripts that use it.
func (m *module) newPost(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
	to := announcePath
	if r.URL.RawQuery != "" {
		to += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (m *module) editPost(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		m.notFound(w, r, c)
		return
	}
	f, sha, err := m.s.News()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	post, ok := f.Post(id)
	if !ok {
		m.notFound(w, r, c)
		return
	}
	v := postView{Tabs: m.tabs(c, "/news"), CanWrite: canWrite(c), ID: id, Base: sha, HasGame: m.cfg.Game != nil,
		Files: m.fileStates(r, overlay.PathNews), Line: m.lineOf(post),
		Form: postForm{Title: post.Title, Body: post.Body, TitleFR: post.TitleFR, BodyFR: post.BodyFR, Start: inputTime(post.Start), End: inputTime(post.End),
			Priority: strconv.Itoa(int(post.Priority))}}
	if post.HTML != "" && post.HTML != ArticleHTML(post.Title, post.Start, post.Body) {
		v.Errors = append(v.Errors, fieldErr{"body", c.T("This announcement carries HTML written outside the admin: saving it replaces it with the rendering of the body (restricted Markdown).")})
	}
	if post.HTMLFR != "" && post.HTMLFR != ArticleHTML(post.TitleFR, post.Start, post.BodyFR) {
		v.Errors = append(v.Errors, fieldErr{"body_fr", c.T("The French version carries HTML written outside the admin: saving it replaces it with the rendering of the French text (restricted Markdown).")})
	}
	m.renderPost(w, r, c, http.StatusOK, v, "")
}

func (m *module) lineOf(p overlay.NewsPost) postLine {
	now := m.now().Unix()
	return postLine{NewsPost: p, Status: overlay.NewsStatus(p, now),
		StartAt: newsTime(p.Start), EndAt: newsTime(p.End)}
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, http.StatusNotFound, messageView{Tabs: m.tabs(c, "/news"), Icon: "circle-x", Title: c.T("Announcement not found"),
		Text: c.T("This announcement does not exist (or no longer exists) in news/posts.json."), Href: "/news", Link: c.T("Back to the announcements")})
}

func (m *module) renderPost(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v postView, problem string) {
	title := c.T("New announcement")
	if !v.New {
		title = v.Line.Title
		v.State = v.Line.StateKey(m.now().Unix())
		if a := m.byPost(r)[v.ID]; a != nil {
			v.PushLine = m.pushLine(c, a)
			if a.Image != "" && (m.cfg.HasContent == nil || m.cfg.HasContent(a.Image)) {
				v.Src = "/content/" + a.Image
			}
		}
	}
	p := m.page(r, c, title, web.Crumb{Label: title})
	p.Lead = c.T("What you save is read by the players at once.")
	webadmin.Guide(p, c.T("Look at the preview first: a corrected text does not light the NEW badge again."), web.MoodNeutral)
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "post", p)
}

func parseID(s string) (int32, bool) {
	n, err := strconv.ParseInt(s, 10, 32)
	return int32(n), err == nil && n > 0
}

// parseInputTime turns a date field (server time; UTC with a trailing "Z") into a posts.json
// time, which keeps the UTC time; "" stays "".
func parseInputTime(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	t := gmeboot.ParseNewsTime(s)
	if t < 0 {
		return "", false
	}
	if !strings.HasSuffix(s, "Z") {
		w := time.Unix(t, 0).UTC() // the input time, read as UTC by ParseNewsTime
		t = time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, gme.LocalZone()).Unix()
	}
	return overlay.FormatNewsTime(time.Unix(t, 0)), true
}

// readPost turns the form into an announcement (based on old); errors by field.
func (m *module) readPost(r *http.Request, c *webadmin.Ctx, old overlay.NewsPost, isNew bool) (overlay.NewsPost, postForm, []fieldErr) {
	form := postForm{Title: strings.TrimSpace(r.PostFormValue("title")), Body: strings.ReplaceAll(r.PostFormValue("body"), "\r\n", "\n"),
		Start: strings.TrimSpace(r.PostFormValue("start")), End: strings.TrimSpace(r.PostFormValue("end")),
		TitleFR: strings.TrimSpace(r.PostFormValue("title_fr")), BodyFR: strings.ReplaceAll(r.PostFormValue("body_fr"), "\r\n", "\n"),
		Priority: strings.TrimSpace(r.PostFormValue("priority")), Republish: r.PostFormValue("republish") == "1"}
	var errs []fieldErr
	p := old
	p.Title, p.Body, p.TitleFR, p.BodyFR = form.Title, form.Body, form.TitleFR, form.BodyFR
	switch {
	case form.Title == "":
		errs = append(errs, fieldErr{"title", c.T("The title is required: it is what the game page shows at the top of the announcement.")})
	case utf8.RuneCountInString(form.Title) > maxTitle:
		errs = append(errs, fieldErr{"title", c.T("The title exceeds %d characters.", maxTitle)})
	}
	if len(form.Body) > maxBody {
		errs = append(errs, fieldErr{"body", c.T("The body exceeds 64 KiB: the news page is sent whole at each login.")})
	}
	if utf8.RuneCountInString(form.TitleFR) > maxTitle {
		errs = append(errs, fieldErr{"title_fr", c.T("The title exceeds %d characters.", maxTitle)})
	}
	if len(form.BodyFR) > maxBody {
		errs = append(errs, fieldErr{"body_fr", c.T("The body exceeds 64 KiB: the news page is sent whole at each login.")})
	}
	now := m.now()
	if form.Start == "" {
		form.Start = now.In(gme.LocalZone()).Format("2006-01-02T15:04")
	}
	start, ok := parseInputTime(form.Start)
	if !ok {
		errs = append(errs, fieldErr{"start", c.T("Invalid start date: YYYY-MM-DD HH:MM, in server time.")})
	}
	end, ok2 := parseInputTime(form.End)
	switch {
	case !ok2:
		errs = append(errs, fieldErr{"end", c.T("Invalid end date: YYYY-MM-DD HH:MM, in server time, or empty (no end).")})
	case ok && end != "" && gmeboot.ParseNewsTime(end) <= gmeboot.ParseNewsTime(start):
		errs = append(errs, fieldErr{"end", c.T("The end must come after the start.")})
	}
	p.Start, p.End = start, end
	if form.Priority == "" {
		form.Priority = "0"
	}
	if n, err := strconv.ParseInt(form.Priority, 10, 32); err != nil {
		errs = append(errs, fieldErr{"priority", c.T("The priority is a whole number: the highest goes to the top of the page.")})
	} else {
		p.Priority = int32(n)
	}
	if isNew || form.Republish {
		// The publication dates the appearance: the NEW badge rises at the publication or
		// the start, whichever is later; a simple edit does not move it.
		p.Published = overlay.FormatNewsTime(now)
	}
	announce.Render(&p)
	return p, form, errs
}

func (m *module) savePost(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	isNew := r.PathValue("id") == ""
	f, _, err := m.s.News()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	var old overlay.NewsPost
	var id int32
	if isNew {
		id = f.NextID()
		old = overlay.NewsPost{ID: id}
	} else {
		var ok bool
		if id, ok = parseID(r.PathValue("id")); !ok {
			m.notFound(w, r, c)
			return
		}
		if old, ok = f.Post(id); !ok {
			m.notFound(w, r, c)
			return
		}
	}
	post, form, errs := m.readPost(r, c, old, isNew)
	v := postView{Tabs: m.tabs(c, "/news"), CanWrite: true, New: isNew, ID: id, Form: form, Errors: errs,
		Base: r.PostFormValue("base"), Files: m.fileStates(r, overlay.PathNews), HasGame: m.cfg.Game != nil, Line: m.lineOf(old)}
	if !isNew {
		v.Line = m.lineOf(post)
	}
	if len(errs) > 0 {
		m.renderPost(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	next := *f
	next.Posts = append([]overlay.NewsPost(nil), f.Posts...)
	if isNew {
		next.Posts = append(next.Posts, post)
	} else {
		for i := range next.Posts {
			if next.Posts[i].ID == id {
				next.Posts[i] = post
			}
		}
	}
	change, err := m.s.NewsChange(&next, v.Base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if op := r.PostFormValue("op"); op != "publish" && op != "save" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		when := m.now().Unix()
		if s := gmeboot.ParseNewsTime(post.Start); s > when {
			when = s
		}
		v.PreviewAt = when
		v.Preview = m.drafts.put(&draft{account: c.Account.ID, when: when, file: &next})
		m.renderPost(w, r, c, http.StatusOK, v, "")
		return
	}
	// The audit summary is stored language-neutral (i18n.Encode), shown in the reader's language.
	summary := tr.M("announcement %d \"%s\" edited", id, post.Title)
	code := "saved"
	switch {
	case isNew && gmeboot.ParseNewsTime(post.Start) > m.now().Unix():
		start := gmeboot.ParseNewsTime(post.Start)
		abbr, _ := gme.ZoneAbbrev(start)
		summary, code = tr.M("announcement %d \"%s\" scheduled for %s %s", id, post.Title, i18n.DateTime(web.InZone(start)), abbr), "scheduled"
	case isNew:
		summary, code = tr.M("announcement %d \"%s\" published", id, post.Title), "published"
	case form.Republish:
		summary, code = tr.M("announcement %d \"%s\" republished", id, post.Title), "republished"
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(summary), []overlay.Change{change})
	if err != nil {
		v.Report = rep
		if msg := writeError(c.Lang, err); msg != "" {
			m.renderPost(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	if len(results) == 0 {
		code = "unchanged"
	}
	m.sync(r)
	http.Redirect(w, r, "/news?done="+code, http.StatusSeeOther)
}

// writeNews writes f (withdrawal, deletion, page) and redirects to back?done=code; summary is
// the audit summary, stored language-neutral.
func (m *module) writeNews(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, f *overlay.NewsFile, summary i18n.Msg, back, code string) {
	change, err := m.s.NewsChange(f, r.PostFormValue("base"))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	results, _, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(summary), []overlay.Change{change})
	if err != nil {
		if msg := writeError(c.Lang, err); msg != "" {
			m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs(c, "/news"), Icon: "git-compare", Title: c.T("Nothing was written"),
				Text: msg, Href: back, Link: c.T("Reload")})
			return
		}
		m.fail(w, r, c, err)
		return
	}
	if len(results) == 0 {
		code = "unchanged"
	}
	m.sync(r)
	http.Redirect(w, r, back+"?done="+code, http.StatusSeeOther)
}

func (m *module) withdraw(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := parseID(r.PathValue("id"))
	f, _, err := m.s.News()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if _, found := f.Post(id); !ok || !found {
		m.notFound(w, r, c)
		return
	}
	now := overlay.FormatNewsTime(m.now())
	var title string
	for i := range f.Posts {
		if f.Posts[i].ID == id {
			f.Posts[i].End = now
			title = f.Posts[i].Title
		}
	}
	abbr, _ := gme.ZoneAbbrev(m.now().Unix())
	m.writeNews(w, r, c, f, tr.M("announcement %d \"%s\" withdrawn (end %s %s)", id, title, i18n.DateTime(web.InZone(m.now().Unix())), abbr), "/news", "removed")
}

func (m *module) deletePost(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := parseID(r.PathValue("id"))
	f, _, err := m.s.News()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	post, found := f.Post(id)
	if !ok || !found {
		m.notFound(w, r, c)
		return
	}
	kept := f.Posts[:0]
	for _, p := range f.Posts {
		if p.ID != id {
			kept = append(kept, p)
		}
	}
	f.Posts = kept
	m.writeNews(w, r, c, f, tr.M("announcement %d \"%s\" deleted", id, post.Title), "/news", "deleted")
}

// ---- Page and stylesheet -----------------------------------------------------------------

type pageView struct {
	Tabs     []tab
	CanWrite bool
	Page     overlay.NewsPage
	Base     string
	Files    []overlay.FileState
	Errors   []fieldErr
	Report   *overlay.Report
	Design   bool // the stylesheet is the design's
	Fallback bool // empty stylesheet: the server's
	Preview  string
	HasGame  bool
}

// ErrFor returns the error of the field field ("": none).
func (v pageView) ErrFor(field string) string { return errFor(v.Errors, field) }

func (m *module) pageForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	f, sha, err := m.s.News()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := pageView{Tabs: m.tabs(c, "/news/page"), CanWrite: canWrite(c), Page: f.Page, Base: sha,
		Files: m.fileStates(r, overlay.PathNews), HasGame: m.cfg.Game != nil}
	m.renderPage(w, r, c, http.StatusOK, v, "")
}

func (m *module) renderPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v pageView, problem string) {
	css, err := PageCSS(m.cfg.Engine)
	v.Design = err == nil && v.Page.CSS == css
	v.Fallback = v.Page.CSS == ""
	p := m.page(r, c, c.T("News page"), web.Crumb{Label: c.T("News page")})
	p.Lead = c.T("Its title, and what players read when there is nothing new.")
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "page", p)
}

func (m *module) savePage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	f, _, err := m.s.News()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := pageView{Tabs: m.tabs(c, "/news/page"), CanWrite: true, Base: r.PostFormValue("base"),
		Files: m.fileStates(r, overlay.PathNews), HasGame: m.cfg.Game != nil,
		Page: overlay.NewsPage{Title: strings.TrimSpace(r.PostFormValue("title")), Empty: strings.TrimSpace(r.PostFormValue("empty")),
			CSS: strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("css"), "\r\n", "\n"))}}
	op := r.PostFormValue("op")
	switch op {
	case "design":
		css, err := PageCSS(m.cfg.Engine)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Page.CSS = css
	case "server":
		v.Page.CSS = ""
	}
	if v.Page.Title == "" || utf8.RuneCountInString(v.Page.Title) > maxTitle {
		v.Errors = append(v.Errors, fieldErr{"title", c.T("The page title is required (200 characters at most).")})
	}
	if v.Page.Empty == "" || utf8.RuneCountInString(v.Page.Empty) > maxEmpty {
		v.Errors = append(v.Errors, fieldErr{"empty", c.T("The \"nothing new\" text is required (500 characters at most).")})
	}
	if len(v.Page.CSS) > maxCSS {
		v.Errors = append(v.Errors, fieldErr{"css", c.T("The stylesheet exceeds 64 KiB.")})
	} else if strings.Contains(strings.ToLower(v.Page.CSS), "</style") {
		v.Errors = append(v.Errors, fieldErr{"css", c.T("The stylesheet cannot contain \"</style\": it would close the tag of the page.")})
	}
	if len(v.Errors) > 0 {
		m.renderPage(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	next := *f
	next.Page = v.Page
	change, err := m.s.NewsChange(&next, v.Base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if op != "save" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		v.Preview = m.drafts.put(&draft{account: c.Account.ID, when: m.now().Unix(), file: &next})
		m.renderPage(w, r, c, http.StatusOK, v, "")
		return
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.N("news page (title, text, stylesheet)")), []overlay.Change{change})
	if err != nil {
		v.Report = rep
		if msg := writeError(c.Lang, err); msg != "" {
			m.renderPage(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "page"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/news/page?done="+code, http.StatusSeeOther)
}

// ---- Export and previews -----------------------------------------------------------------

// export serves posts.json as is (the domain's export is the file), audited.
func (m *module) export(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	data, present, err := m.s.ReadFile(overlay.PathNews)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !present {
		f, _ := overlay.ParseNews(nil)
		if data, err = f.Marshal(); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	if m.cfg.DB != nil {
		if _, err := audit.Write(r.Context(), m.cfg.DB, audit.Entry{ActorKind: audit.ActorAdmin, ActorID: strconv.FormatInt(c.Account.ID, 10),
			ActorName: c.Account.Login, IP: c.IP, Action: "overlay.export", TargetKind: "file", TargetID: overlay.PathNews,
			Summary: i18n.Encode(tr.M("export of news/posts.json (%s)", kib(len(data))))}); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="posts.json"`)
	_, _ = w.Write(data)
}

// preview serves the in-game page or the data: page, for the announcement in service (key
// "current"; "actuel", its name before 2026-12-06, for one release) or a draft (token), in the
// phone frame (same origin, no script). ?lang=fr: as a player whose game is in French reads it.
func (m *module) preview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var f *overlay.NewsFile
	when := m.now().Unix()
	if key := r.PathValue("key"); key == "current" || key == "actuel" {
		var err error
		if f, _, err = m.s.News(); err != nil {
			f, _ = overlay.ParseNews(nil)
		}
	} else if strings.HasPrefix(key, "draft-") {
		f, when = m.draftFile(r, key)
	} else if d, ok := m.drafts.get(key, c.Account.ID); ok {
		f, when = d.file, d.when
	}
	view := r.PathValue("view")
	if f == nil || (view != "game" && view != "data") || (view == "game" && m.cfg.Game == nil) {
		web.SetSecurityHeaders(w.Header(), web.SpaceAdmin, web.HeaderOptions{HTTPS: c.HTTPS, Preview: true})
		web.WriteMinimalError(w, http.StatusNotFound, c.Lang, c.RequestID)
		return
	}
	page, posts := overlay.NewsBoardAt(f, when)
	web.SetSecurityHeaders(w.Header(), web.SpaceAdmin, web.HeaderOptions{HTTPS: c.HTTPS, Preview: true})
	lang := "en"
	if r.URL.Query().Get("lang") == "fr" {
		lang = "fr"
	}
	if view == "game" {
		m.cfg.Game(w, r, lang, page, posts)
		return
	}
	html, err := dataPageHTML(gmeboot.NewsPageURL(page, gmeboot.NewsIn(posts, lang)))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	w.Header().Set("Content-Security-Policy", cspDataPage)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(html))
}
