// Package bounties is the "Bounties" module of the web admin (docs/web/public-site.md): the
// list of what the server is missing, which the public site shows under /bounty when the page
// is enabled. The bounties live in the database (internal/bounty): each write is logged in its
// transaction, and the site serves them on the next request (Invalidate). The page's switch is
// in "Public site".
//
//	GET  /bounties                   the board by category (?state=), the state of the page, the texts
//	GET  /bounties/new, POST     a new bounty, from a model (?model=) or another one (?from=):
//	                             preview (op=preview) or save
//	GET  /bounties/{id}, POST        a bounty: preview, save
//	POST /bounties/{id}/state         wanted, partly found, found
//	POST /bounties/{id}/order        move up or down one rank in its category
//	POST /bounties/{id}/delete    deletion (sensitive mode)
//	GET  /bounties/export            the JSON document of the bounties
//	GET  /bounties/import            the form, or the plan of a checked import (?token=)
//	POST /bounties/import            dry-run check: nothing is written
//	POST /bounties/import/apply  application of a checked import (sensitive mode)
//
// Read: "view" permission. Write: "content.write", like the "Page texts".
package bounties

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/bounty"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webpublic"
)

//go:embed templates/*.html
var templatesFS embed.FS

// maxForm is the size of a bounty form (its list can be 512 KiB, plus the encoding);
// maxUpload is that of an imported document.
const (
	maxForm   = 2 << 20
	maxUpload = bounty.MaxImport + 64<<10
)

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// DB is the database (web_bounties, web_content); nil: no bounties, read-only.
	DB  *db.DB
	Log *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// Enabled is BF_WEB_PUBLIC; Lang is BF_WEB_LANG; BaseURL is BF_WEB_BASE_URL ("": the public
	// address of the site is unknown).
	Enabled bool
	Lang    string
	BaseURL string
	// Site is the public site in service (webpublic.Current); nil, or returning nil: disabled.
	Site func() *webpublic.Site
	// Overlay is the overlay, read when the routes are mounted, to declare the bounties section
	// of the full import and export; nil: the section is not declared.
	Overlay func() *overlay.Service
}

type module struct {
	cfg     Config
	log     *slog.Logger
	now     func() time.Time
	mux     *webadmin.Mux
	store   *bounty.Store
	texts   *news.Texts
	pending *pendingStore
}

// Module is the "Bounties" module, registered by cmd/bfserver/web_bounties.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if !web.ValidLang(m.cfg.Lang) {
		m.cfg.Lang = web.Langs[0]
	}
	m.cfg.BaseURL = strings.TrimRight(m.cfg.BaseURL, "/")
	if !strings.HasPrefix(m.cfg.BaseURL, "https://") && !strings.HasPrefix(m.cfg.BaseURL, "http://") {
		m.cfg.BaseURL = ""
	}
	m.store = bounty.NewStore(cfg.DB, m.now)
	m.texts = news.NewTexts(cfg.DB, m.now)
	m.pending = newPendingStore(m.now)
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/bounties/templates"); err != nil {
			panic("bounties module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "bounties", Group: webadmin.GroupWeb, Label: tr.N("Bounties"), Icon: "search",
		Path: "/bounties", Order: 30, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskTalk, Order: 30, Icon: "scroll-text"}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	if m.cfg.Overlay != nil && m.cfg.DB != nil {
		if s := m.cfg.Overlay(); s != nil {
			s.RegisterRecords(bounty.RecordsSection, m.section())
		}
	}
	mux.Page("/bounties", adminauth.PermView, m.list)
	mux.Page("/bounties/new", adminauth.PermContentWrite, m.newForm)
	mux.Upload("/bounties/new", adminauth.PermContentWrite, maxForm, false, m.create)
	mux.Page("/bounties/export", adminauth.PermView, m.export)
	mux.Page("/bounties/import", adminauth.PermContentWrite, m.importForm)
	mux.Upload("/bounties/import", adminauth.PermContentWrite, maxUpload, false, m.importCheck)
	mux.Sensitive("/bounties/import/apply", adminauth.PermContentWrite, m.importApply) // an import: sensitive mode
	mux.Page("/bounties/{id}", adminauth.PermView, m.edit)
	mux.Upload("/bounties/{id}", adminauth.PermContentWrite, maxForm, false, m.save)
	mux.Action("/bounties/{id}/state", adminauth.PermContentWrite, m.setState)
	mux.Action("/bounties/{id}/order", adminauth.PermContentWrite, m.move)
	mux.Sensitive("/bounties/{id}/delete", adminauth.PermContentWrite, m.remove) // a deletion: sensitive mode
}

// site returns the site in service; nil if it is disabled.
func (m *module) site() *webpublic.Site {
	if !m.cfg.Enabled || m.cfg.Site == nil {
		return nil
	}
	return m.cfg.Site()
}

// invalidate makes the site reload the bounties and rebuild its pages on the next request.
func (m *module) invalidate() {
	if site := m.site(); site != nil {
		site.Invalidate()
	}
}

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"created":   tr.N("The bounty is created."),
	"modified":  tr.N("The bounty is saved."),
	"state":     tr.N("The state of the bounty has changed."),
	"order":     tr.N("The bounty has moved."),
	"end":       tr.N("Nothing to move: the bounty is already at the end of its category."),
	"unchanged": tr.N("Nothing to write: the bounty already has this state."),
	"deleted":   tr.N("The bounty is deleted. The log keeps its texts."),
	"import":    tr.N("The import is applied: the site shows the new list."),
	"nothing":   tr.N("Nothing to write: the document is identical to the bounties in the database."),
}

func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Bounties"), Href: "/bounties"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/bounties"
	if len(crumbs) > 0 {
		return p // a sheet and a form write their own receipt
	}
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "bounties/"+name, p)
}

// messageView is a message page (not found, no database, error).
type messageView struct {
	Icon  string
	Title string
	Text  string
	Href  string
	Link  string
}

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v messageView) {
	if v.Href == "" {
		v.Href, v.Link = "/bounties", c.T("Back to bounties")
	}
	p := m.page(r, c, v.Title, web.Crumb{Label: v.Title})
	p.Lead = c.T("This page cannot be shown. The reason is below, with the way back.")
	p.Data = v
	m.render(w, r, status, "message", p)
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, http.StatusNotFound, messageView{Icon: "circle-x", Title: c.T("Bounty not found"),
		Text: c.T("This bounty does not exist, or no longer exists.")})
}

// noDB: without a database, nothing is written; true: the message page is rendered.
func (m *module) noDB(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.cfg.DB != nil {
		return false
	}
	m.message(w, r, c, http.StatusConflict, messageView{Icon: "triangle-alert", Title: c.T("No database"),
		Text: c.T("Without a database, the server has no bounties and nothing can be written.")})
	return true
}

// fail reports an internal error, logged with the request id.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	if errors.Is(err, bounty.ErrNotFound) {
		m.notFound(w, r, c)
		return
	}
	m.log.Error("bounties (admin): error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

func canWrite(c *webadmin.Ctx) bool { return c.Account.Can(adminauth.PermContentWrite) }

func actorOf(c *webadmin.Ctx) bounty.Actor {
	return bounty.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

func noticeID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// fieldErr is a form error, tied to its field.
type fieldErr struct {
	Field string // id of the field
	Msg   string
}

// fieldErrs returns the validation rejections, tied to the form fields.
func fieldErrs(c *webadmin.Ctx, problems []bounty.Problem) []fieldErr {
	out := make([]fieldErr, 0, len(problems))
	for _, p := range problems {
		field := p.Field
		if field == "links" {
			field = "link-url-1"
		}
		out = append(out, fieldErr{field, c.Text(p.Msg)})
	}
	return out
}

// ---- List ---------------------------------------------------------------------------------------

type row struct {
	bounty.Notice
	Title      string
	TitleLang  string
	What       string // first line of what it is
	Icon       string
	StateLabel string
	StatePill  string
	StateIcon  string
	Priority   string
	Lines      int
	First      bool // first of its category: does not move up
	Last       bool // last of its category: does not move down
	Langs      string
}

type group struct {
	Key   string
	Label string
	Icon  string
	Rows  []row
}

// textLink is a text of the bounties page, to edit in "Page texts".
type textLink struct {
	Key    string
	Label  string
	Help   string
	Stored map[string]bool // per language: a stored text (otherwise: default)
}

// openLang is the public page in one language.
type openLang struct {
	Lang string
	Path string
	Href string // absolute address; "": unknown
}

type listView struct {
	CanWrite bool
	NoDB     bool
	// The state of the public page.
	SiteOn  bool // the public site is in service
	Enabled bool // bounty.enabled
	Auto    bool // bounty.auto
	Open    []openLang

	Total, Wanted, Partial, Found int
	Groups                        []group
	States                        []option
	Texts                         []textLink
	Filters                       []filter
	Filter                        string // "", or a state

	// The change of state just made, and what puts it back.
	Receipt, Undo string
	UndoFields    map[string]string
}

// filter is a tab of the board.
type filter struct {
	Key, Label string
	Count      int
	Current    bool
}

type option struct {
	Value string
	Label string
}

func stateOptions(c *webadmin.Ctx) []option {
	out := make([]option, 0, len(bounty.States))
	for _, s := range bounty.States {
		out = append(out, option{s, c.Text(bounty.StateLabel(s))})
	}
	return out
}

func priorityOptions(c *webadmin.Ctx) []option {
	out := make([]option, 0, len(bounty.Priorities))
	for _, p := range bounty.Priorities {
		out = append(out, option{p, c.Text(bounty.PriorityLabel(p))})
	}
	return out
}

// statePill returns the pill of a state (kind, icon).
func statePill(state string) (kind, icon string) {
	switch state {
	case bounty.StateFound:
		return "ok", "circle-check"
	case bounty.StatePartial:
		return "info", "hourglass"
	}
	return "gold", "search"
}

func rowOf(c *webadmin.Ctx, n bounty.Notice) row {
	t, lang := inLang(c, n)
	r := row{Notice: n, Title: t.Title, TitleLang: lang, What: firstLine(t.What), StateLabel: c.Text(bounty.StateLabel(n.State)), Priority: c.Text(bounty.PriorityLabel(n.Priority)), Lines: n.ListLines()}
	r.StatePill, r.StateIcon = statePill(n.State)
	switch {
	case !n.EN.Empty() && !n.FR.Empty():
		r.Langs = c.T("English and French")
	case !n.FR.Empty():
		r.Langs = c.T("French only")
	default:
		r.Langs = c.T("English only")
	}
	return r
}

// flag reads a switch of web_content, in the default language of the site.
func (m *module) flag(r *http.Request, key string) bool {
	t, ok, err := m.texts.Get(r.Context(), key, m.cfg.Lang)
	return err == nil && ok && strings.TrimSpace(t.Body) == "true"
}

// open returns the public bounties page in each language, anchor included.
func (m *module) open(anchor string) []openLang {
	out := make([]openLang, 0, len(web.Langs))
	for _, lang := range web.Langs {
		p := "/bounty"
		if lang != m.cfg.Lang {
			p += "?lang=" + lang
		}
		if anchor != "" {
			p += "#" + anchor
		}
		o := openLang{Lang: lang, Path: p}
		if m.site() != nil && m.cfg.BaseURL != "" {
			o.Href = m.cfg.BaseURL + p
		}
		out = append(out, o)
	}
	return out
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	notices, err := m.store.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := listView{CanWrite: canWrite(c) && m.cfg.DB != nil, NoDB: m.cfg.DB == nil, SiteOn: m.site() != nil,
		Enabled: m.flag(r, "bounty.enabled"), Auto: m.flag(r, "bounty.auto"), Open: m.open(""), Total: len(notices), States: stateOptions(c)}
	if s := r.URL.Query().Get("state"); s == bounty.StateWanted || s == bounty.StatePartial || s == bounty.StateFound {
		v.Filter = s
	}
	byCat := map[string]*group{}
	for _, n := range notices {
		switch n.State {
		case bounty.StateFound:
			v.Found++
		case bounty.StatePartial:
			v.Partial++
		default:
			v.Wanted++
		}
		if v.Filter != "" && n.State != v.Filter {
			continue
		}
		g := byCat[n.Category]
		if g == nil {
			g = &group{Key: n.Category}
			byCat[n.Category] = g
		}
		g.Rows = append(g.Rows, rowOf(c, n))
	}
	for _, cat := range bounty.Categories {
		g := byCat[cat.Key]
		if g == nil {
			continue
		}
		g.Label, g.Icon = c.Text(cat.Label), cat.Icon
		for i := range g.Rows {
			g.Rows[i].Icon = cat.Icon
		}
		g.Rows[0].First, g.Rows[len(g.Rows)-1].Last = true, true
		v.Groups = append(v.Groups, *g)
	}
	stored, err := m.texts.Stored(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, key := range []string{"bounty.intro", "bounty.howto", "bounty.have"} {
		k, ok := news.LookupText(key)
		if !ok {
			continue
		}
		t := textLink{Key: key, Label: c.Text(k.Label), Help: c.Text(k.Help), Stored: map[string]bool{}}
		for _, s := range stored {
			if s.Key == key {
				t.Stored[s.Lang] = true
			}
		}
		v.Texts = append(v.Texts, t)
	}
	v.Filters = []filter{{"", c.T("All##bounties"), v.Total, v.Filter == ""}, {bounty.StateWanted, c.T("Wanted##tab"), v.Wanted, v.Filter == bounty.StateWanted},
		{bounty.StatePartial, c.T("Partly found##tab"), v.Partial, v.Filter == bounty.StatePartial}, {bounty.StateFound, c.T("Found##tab"), v.Found, v.Filter == bounty.StateFound}}
	p := m.page(r, c, c.T("Bounties"))
	p.Lead = c.T("What the server is missing and the community can help find. The public site shows it to everyone.")
	q := r.URL.Query()
	if was := q.Get("was"); q.Get("done") == "state" && v.CanWrite && (was == bounty.StateWanted || was == bounty.StatePartial || was == bounty.StateFound) {
		for _, n := range notices {
			if strconv.FormatInt(n.ID, 10) == q.Get("id") && n.State != was {
				p.Notice = ""
				v.Receipt = c.T("%s is now \"%s\".", n.Code, c.Text(bounty.StateLabel(n.State)))
				v.Undo, v.UndoFields = "/bounties/"+q.Get("id")+"/state", map[string]string{"state": was}
			}
		}
	}
	switch {
	case v.NoDB:
	case !v.Enabled && v.Total > 0:
		webadmin.Guide(p, c.T("Your bounties are ready, but nobody can read them: the page is off."), web.MoodWorried)
	case v.Total == 0:
		webadmin.Guide(p, c.T("Someone out there still has the video or the file you miss. Ask!"), web.MoodNeutral)
	case v.Found > 0 && v.Wanted+v.Partial == 0:
		webadmin.Guide(p, c.T("Everything is found. Thank those who searched!"), web.MoodHappy)
	default:
		webadmin.Guide(p, c.T("A bounty with a clear \"What we accept\" gets more answers."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "list", p)
}

// ---- Short writes: state, order, deletion ----------------------------------------------------

func (m *module) setState(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := noticeID(r)
	if !ok {
		m.notFound(w, r, c)
		return
	}
	if m.noDB(w, r, c) {
		return
	}
	was := ""
	if n, found, err := m.store.Get(r.Context(), id); err == nil && found {
		was = n.State
	}
	changed, err := m.store.SetState(r.Context(), actorOf(c), id, r.PostFormValue("state"))
	var invalid *bounty.Invalid
	switch {
	case errors.As(err, &invalid):
		m.message(w, r, c, http.StatusUnprocessableEntity, messageView{Icon: "circle-alert", Title: c.T("Unknown state"), Text: c.Localize(invalid)})
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	if !changed {
		http.Redirect(w, r, "/bounties?done=unchanged", http.StatusSeeOther)
		return
	}
	m.invalidate()
	http.Redirect(w, r, "/bounties?done=state&id="+strconv.FormatInt(id, 10)+"&was="+was, http.StatusSeeOther)
}

func (m *module) move(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := noticeID(r)
	if !ok {
		m.notFound(w, r, c)
		return
	}
	if m.noDB(w, r, c) {
		return
	}
	moved, err := m.store.Move(r.Context(), actorOf(c), id, r.PostFormValue("direction") == "up")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !moved {
		http.Redirect(w, r, "/bounties?done=end", http.StatusSeeOther)
		return
	}
	m.invalidate()
	http.Redirect(w, r, "/bounties?done=order", http.StatusSeeOther)
}

func (m *module) remove(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := noticeID(r)
	if !ok {
		m.notFound(w, r, c)
		return
	}
	if m.noDB(w, r, c) {
		return
	}
	if _, err := m.store.Delete(r.Context(), actorOf(c), id); err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.invalidate()
	http.Redirect(w, r, "/bounties?done=deleted", http.StatusSeeOther)
}

// ---- Export -----------------------------------------------------------------------------------

func (m *module) export(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	notices, err := m.store.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	data, err := bounty.Export(notices)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "bounties.export", TargetKind: "bounty", TargetID: "export",
		Summary: i18n.Encode(tr.M("export of %d bounties", len(notices))), After: map[string]any{"bounties": len(notices), "bytes": len(data)}})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="bounties-`+m.now().UTC().Format("20060102-150405")+`.json"`)
	_, _ = w.Write(data)
}
