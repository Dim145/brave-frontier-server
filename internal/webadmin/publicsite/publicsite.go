// Package publicsite is the "Public site" page of the web admin (batch W12,
// docs/web/public-site.md): the state of the site (switch, language, public address,
// indexing, trusted proxies), what it shows right now (visible and hidden gates, units,
// announcements, free pages), its caches (rendering, battle animations) and the means to
// flush them, the site settings gathered together (English and French, default value
// alongside), the free pages, and a preview: a link to each public page and the rendering
// of the editable texts.
//
// The settings live in web_content. They are written only through the "Page texts" service
// (internal/webadmin/news: Texts.Set and Texts.Reset, validation by news.CheckText, audit in
// the same transaction): this package has no SQL.
//
//	GET  /public-site           the page
//	POST /public-site           settings, including the switches (indexing, bounties page
//	                            and its automatic section): preview (op=apercu) or
//	                            saving (op=enregistrer)
//	POST /public-site/default    resets a setting to its default value (cle=<key>@<lang>)
//	POST /public-site/cache     flushes the site cache
package publicsite

import (
	"context"
	"embed"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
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

// Config is what the page reads from the server.
type Config struct {
	Engine *web.Engine
	// DB is the database (web_content); nil: default values, read-only.
	DB  *db.DB
	Log *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// Enabled is BF_WEB_PUBLIC; Lang is BF_WEB_LANG; BaseURL is BF_WEB_BASE_URL ("": the
	// public address of the site is unknown); TrustedProxies is BF_WEB_TRUSTED_PROXIES.
	Enabled        bool
	Lang           string
	BaseURL        string
	TrustedProxies []netip.Prefix
	// Site returns the public site in service (webpublic.Current); nil, or returning nil:
	// disabled.
	Site func() *webpublic.Site
}

type module struct {
	cfg   Config
	log   *slog.Logger
	now   func() time.Time
	mux   *webadmin.Mux
	texts *news.Texts
}

// Module is the "Public site" page, registered by cmd/bfserver/web_publicsite.go. It
// replaces the "coming soon" page with the same id (internal/webadmin/modules.go).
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
	m.texts = news.NewTexts(cfg.DB, m.now)
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/publicsite/templates"); err != nil {
			panic("public site module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "public-site", Group: webadmin.GroupWeb, Label: tr.N("Public site"), Icon: "globe",
		Path: "/public-site", Order: 20, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Under: "/pages", Order: 30}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/public-site", adminauth.PermView, m.show)
	mux.Action("/public-site", adminauth.PermContentWrite, m.save)
	mux.Action("/public-site/default", adminauth.PermContentWrite, m.reset)
	mux.Action("/public-site/cache", adminauth.PermContentWrite, m.flush)
}

// site returns the site in service; nil if it is disabled.
func (m *module) site() *webpublic.Site {
	if !m.cfg.Enabled || m.cfg.Site == nil {
		return nil
	}
	return m.cfg.Site()
}

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"settings":  tr.N("Settings saved: visitors read them from now on."),
	"unchanged": tr.N("Nothing to write: the settings are the ones in service."),
	"default":   tr.N("Default value restored: visitors read it from now on."),
	"cache":     tr.N("Site cache flushed: the next visit rebuilds every page."),
	"disabled":  tr.N("The public site is off: it has no cache to flush."),
}

func (m *module) page(r *http.Request, c *webadmin.Ctx, title string) *web.Page {
	p := m.mux.NewPage(r, c, title, web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Public site")})
	p.Path = "/public-site"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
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
	p := m.page(r, c, v.Title)
	p.Lead = c.T("This page cannot be shown. The reason is below, with the way back.")
	p.Data = v
	m.mux.Render(w, r, status, "public-site/message", p)
}

// fail reports an internal error, logged with the request id.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	m.log.Error("public site (admin): error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID),
		Href: "/public-site", Link: c.T("Back to the public site")})
}

func canWrite(c *webadmin.Ctx) bool { return c.Account.Can(adminauth.PermContentWrite) }

func actorOf(c *webadmin.Ctx) overlay.Actor {
	return overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// ---- Page ---------------------------------------------------------------------------------

func (m *module) show(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.stored(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.render(w, r, c, http.StatusOK, st, m.settings(c.Lang, st, nil), nil)
}

// render renders the page, with the given settings (those in service, or those of a form).
func (m *module) render(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, st storedSet, settings []setting, errs []fieldErr) {
	v := m.view(r.Context(), c, st, settings)
	v.Errors = errs
	p := m.page(r, c, c.T("Public site"))
	p.Lead = c.T("The site your visitors read before they play: its name, its home page, its links.")
	webadmin.Guide(p, c.T("The name, the tagline and the Discord link are enough to start. The rest already has a text."), web.MoodNeutral)
	p.Data = v
	m.mux.Render(w, r, status, "public-site/site", p)
}

// ---- Writes -------------------------------------------------------------------------------

// save saves the settings of the form. Each changed value is checked by the "Page texts"
// validation; a single rejection and nothing is written. "Preview" shows the rendering
// without writing; "Save" writes through Texts.Set (or Texts.Reset when the typed value is
// the default one), each write recorded in the log.
func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.cfg.DB == nil {
		m.message(w, r, c, http.StatusConflict, messageView{Icon: "triangle-alert", Title: c.T("No database"),
			Text: c.T("Without a database, the settings keep their default value: nothing can be written."), Href: "/public-site", Link: c.T("Back to the public site")})
		return
	}
	if err := r.ParseForm(); err != nil {
		m.message(w, r, c, http.StatusBadRequest, messageView{Icon: "circle-x", Title: c.T("Unreadable form"),
			Text: c.T("The form could not be read."), Href: "/public-site", Link: c.T("Back to the public site")})
		return
	}
	st, err := m.stored(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	settings := m.settings(c.Lang, st, r.PostForm)
	if errs := validate(c.Lang, settings); len(errs) > 0 {
		m.render(w, r, c, http.StatusUnprocessableEntity, st, settings, errs)
		return
	}
	if r.PostFormValue("op") != "save" {
		m.render(w, r, c, http.StatusOK, st, settings, nil)
		return
	}
	written := 0
	for _, s := range settings {
		for _, cl := range s.Cells {
			if !cl.Draft {
				continue
			}
			if cl.isDefault() {
				err = m.texts.Reset(r.Context(), actorOf(c), cl.Key, cl.Lang)
			} else {
				err = m.texts.Set(r.Context(), actorOf(c), cl.Key, cl.Lang, cl.Title, cl.Body)
			}
			if err != nil {
				m.invalidate()
				m.fail(w, r, c, err)
				return
			}
			written++
		}
	}
	if written == 0 {
		http.Redirect(w, r, "/public-site?done=unchanged#settings", http.StatusSeeOther)
		return
	}
	m.invalidate()
	http.Redirect(w, r, "/public-site?done=settings#settings", http.StatusSeeOther)
}

// invalidate makes the site reload its texts and rebuild its pages at the next request.
func (m *module) invalidate() {
	if site := m.site(); site != nil {
		site.Invalidate()
	}
}

// reset resets a setting of the page to its default value (Texts.Reset, audited).
func (m *module) reset(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	key, lang, _ := strings.Cut(r.PostFormValue("key"), "@")
	if m.cfg.DB == nil || !m.isCell(key, lang) {
		m.message(w, r, c, http.StatusNotFound, messageView{Icon: "circle-x", Title: c.T("Setting not found"),
			Text: c.T("This setting is not on this page."), Href: "/public-site", Link: c.T("Back to the public site")})
		return
	}
	if err := m.texts.Reset(r.Context(), actorOf(c), key, lang); err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.invalidate()
	http.Redirect(w, r, "/public-site?done=default#settings", http.StatusSeeOther)
}

// flush flushes the site cache (rendered pages, texts, counters, recorded images, composed
// battle animations), recorded in the log.
func (m *module) flush(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	site := m.site()
	if site == nil {
		http.Redirect(w, r, "/public-site?done=disabled#state", http.StatusSeeOther)
		return
	}
	before := site.Overview(r.Context())
	site.Flush()
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "public_site.cache.clear", TargetKind: "site", TargetID: "public",
		Summary: i18n.Encode(tr.M("public site cache flushed: %d rendered page(s), %d battle animation(s), %d downscaled artwork(s)", before.Cached, before.BattleImages, before.SmallImages)),
		Before: map[string]any{"pages": before.Cached, "animations": before.BattleImages, "animation_bytes": before.BattleBytes,
			"artworks": before.SmallImages, "artwork_bytes": before.SmallBytes}})
	http.Redirect(w, r, "/public-site?done=cache#state", http.StatusSeeOther)
}

// ---- Settings -----------------------------------------------------------------------------

// settingKeys lists the site settings gathered on the page, in order.
// The ones after firstExpert are folded.
var settingKeys = []string{"site.name", "site.tagline", "home.hero", keyParty, "home.howto", "site.discord_url",
	keyBounty, keyIndexing, keyBountyAuto, "site.source_url", "footer.disclaimer"}

// firstExpert is the first setting an owner rarely changes.
const firstExpert = keyIndexing

// keyParty is the party of the home page: like a switch, a single value for the whole site
// (unit ids have no language), but typed in a line.
const keyParty = "home.party"

// singles lists the settings that are not switches but of which only the value of the
// site's default language counts.
var singles = map[string]bool{keyParty: true}

// single reports whether only the value of the site's default language counts for key.
func single(key string) bool {
	_, toggle := toggles[key]
	return toggle || singles[key]
}

// The switches: yes-no settings for which only the value of the site's default language
// counts (robots.txt has no language; a page exists or does not).
const (
	keyIndexing   = "site.indexing"
	keyBounty     = "bounty.enabled" // the bounties page
	keyBountyAuto = "bounty.auto"    // its automatic section
)

// toggle is the question of a switch and its two answers.
type toggle struct {
	Question i18n.Msg
	No       i18n.Msg
	Yes      i18n.Msg
}

// toggles lists the switches of the page.
var toggles = map[string]toggle{
	keyIndexing: {tr.N("Can search engines read the site?"),
		tr.N("No: the site asks not to be indexed"), tr.N("Yes: the site lets itself be indexed")},
	keyBounty: {tr.N("Does the site serve the bounties page?"),
		tr.N("No: the /bounty page does not exist and no link leads to it"), tr.N("Yes: the /bounty page is served and linked in the navigation")},
	keyBountyAuto: {tr.N("Does the bounties page show what the server itself knows of its gaps?"),
		tr.N("No: only the bounties written in the admin are shown"), tr.N("Yes: requested and missing files, missions without a battle, units with a missing image")},
}

// storedSet is the texts in the database, by key then language.
type storedSet map[string]map[string]news.Text

func (m *module) stored(ctx context.Context) (storedSet, error) {
	rows, err := m.texts.Stored(ctx)
	if err != nil {
		return nil, err
	}
	st := storedSet{}
	for _, t := range rows {
		if st[t.Key] == nil {
			st[t.Key] = map[string]news.Text{}
		}
		st[t.Key][t.Lang] = t
	}
	return st, nil
}

// effective returns the text in service: the one in the database, otherwise the default
// text.
func (st storedSet) effective(key, lang string) (title, body string, stored bool, at int64) {
	if t, ok := st[key][lang]; ok {
		return t.Title, t.Body, true, t.UpdatedAt
	}
	title, body, _ = news.DefaultText(key, lang)
	return title, body, false, 0
}

// cell is a setting in one language.
type cell struct {
	Key      string
	Lang     string
	LangName string // the language's name, as a heading ("French")
	LangWord string // the language's name, inside a sentence ("français" in French)
	ID       string // field id (anchor of an error); that of the title: ID + "-title"
	Name     string // field name; that of the title: Name + ":title"
	Kind     string
	// Title and Body are what the form shows (in service, or typed).
	Title     string
	Body      string
	Stored    bool
	UpdatedAt int64
	DefTitle  string
	DefBody   string
	DefHTML   template.HTML // the rendered default text (restricted Markdown)
	TitleErr  string
	BodyErr   string
	EditHref  string // the same text in "Page texts"
	// Draft reports that the form value is not the one in service.
	Draft bool

	curTitle, curBody string
}

// isDefault reports whether the form value is the default one.
func (c *cell) isDefault() bool { return c.Title == c.DefTitle && c.Body == c.DefBody }

// read reads the typed value. A field absent from the form keeps the value in service; a
// cleared line takes back the default value.
func (c *cell) read(form url.Values) {
	vals, ok := form[c.Name]
	if !ok || len(vals) == 0 {
		return
	}
	body, title := strings.ReplaceAll(vals[0], "\r\n", "\n"), ""
	if c.Kind == news.KindMarkdown {
		title = strings.TrimSpace(form.Get(c.Name + ":title"))
	} else {
		body = strings.TrimSpace(body)
		if c.Kind == news.KindLine && body == "" {
			body = c.DefBody
		}
	}
	c.Title, c.Body = title, body
	c.Draft = c.Title != c.curTitle || c.Body != c.curBody
}

// setting is a setting and its values by language.
type setting struct {
	news.TextKey
	Cells []*cell
	// Note is what the page specifies about this setting.
	Note string
	// Toggle is the question and the answers of a switch (yes-no kind).
	Toggle toggle
}

// FirstExpert reports whether the folded settings start here.
func (s setting) FirstExpert() bool { return s.Key == firstExpert }

// langName returns the name of the language l in the language lang, as a heading.
func langName(lang, l string) string {
	if l == "fr" {
		return tr.T(lang, "French")
	}
	return tr.T(lang, "English")
}

// langWord returns the name of the language l in the language lang, inside a sentence.
func langWord(lang, l string) string {
	if l == "fr" {
		return tr.T(lang, "French##in a sentence")
	}
	return tr.T(lang, "English##in a sentence")
}

var idReplacer = strings.NewReplacer(".", "-", "_", "-")

// settings returns the settings of the page, its texts in lang (the request language); form:
// the values of a form (nil: those in service).
func (m *module) settings(lang string, st storedSet, form url.Values) []setting {
	out := make([]setting, 0, len(settingKeys))
	running := m.site() != nil
	for _, key := range settingKeys {
		k, ok := news.LookupText(key)
		if !ok {
			continue
		}
		s := setting{TextKey: k}
		langs := news.Langs
		if single(key) {
			langs = []string{m.cfg.Lang}
			s.Toggle = toggles[key]
			s.Note = tr.T(lang, "A single value for the whole site: the one of its default language (%s).", m.cfg.Lang)
		}
		for _, l := range langs {
			c := &cell{Key: key, Lang: l, LangName: langName(lang, l), LangWord: langWord(lang, l), ID: idReplacer.Replace(key) + "-" + l,
				Name: key + "@" + l, Kind: k.Kind, EditHref: "/pages/" + url.PathEscape(key) + "?lang=" + l}
			c.curTitle, c.curBody, c.Stored, c.UpdatedAt = st.effective(key, l)
			c.Title, c.Body = c.curTitle, c.curBody
			c.DefTitle, c.DefBody, _ = news.DefaultText(key, l)
			if k.Kind == news.KindMarkdown {
				c.DefHTML = m.rendered(c.DefBody, l, running)
			}
			if form != nil {
				c.read(form)
			}
			s.Cells = append(s.Cells, c)
		}
		out = append(out, s)
	}
	return out
}

// isCell reports whether (key, lang) is a setting of the page.
func (m *module) isCell(key, lang string) bool {
	if !web.ValidLang(lang) || (single(key) && lang != m.cfg.Lang) {
		return false
	}
	for _, k := range settingKeys {
		if k == key {
			return true
		}
	}
	return false
}

// fieldErr is a form error, bound to its field.
type fieldErr struct {
	Field string // field id
	Msg   string
}

// validate applies the "Page texts" validation to each changed value; the rejection is
// noted on its field and returned for the error summary, written in lang.
func validate(lang string, settings []setting) []fieldErr {
	var errs []fieldErr
	for _, s := range settings {
		for _, c := range s.Cells {
			if !c.Draft {
				continue
			}
			field, m := news.CheckText(c.Key, c.Title, c.Body)
			if m.IsZero() {
				continue
			}
			msg := m.In(lang)
			id := c.ID
			if field == "title" {
				id, c.TitleErr = c.ID+"-title", msg
			} else {
				c.BodyErr = msg
			}
			label := s.Label.In(lang)
			if len(s.Cells) > 1 {
				label += " (" + c.LangWord + ")"
			}
			errs = append(errs, fieldErr{Field: id, Msg: tr.T(lang, "%s: %s", label, msg)})
		}
	}
	return errs
}
