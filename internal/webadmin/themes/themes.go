// Package themes is the "Themes" module of the web admin (batches T2 and T3,
// docs/web/themes.md): the state the server serves, the seasonal themes and their twelve-month
// timeline, the switch log, the manual switch and the forced reload; a theme's page (activation
// rule, file of each slot, previews). All the business logic is in internal/themes (extension
// X19): this package only calls it.
//
//	GET  /themes                              served state, themes, timeline, log, manual switch
//	     /themes/dress…                       "Dress the game for an occasion" (dress.go)
//	GET  /themes/new                      new theme form (content.write)
//	POST /themes/new                      create (content.write)
//	POST /themes/preset                   create from an archive theme (content.write)
//	POST /themes/import                       import an export zip (content.write, 40 MiB)
//	POST /themes/switch                      manual switch (content.write, sensitive mode)
//	POST /themes/reload                    force a reload (content.write, sensitive mode)
//	GET  /themes/{id}                         a theme: form, slots, previews
//	POST /themes/{id}                         save (content.write)
//	POST /themes/{id}/file                 upload a slot's file (content.write, 5 MiB)
//	POST /themes/{id}/game                     take a game file for a slot (content.write)
//	POST /themes/{id}/remove                 remove a slot's file (content.write)
//	POST /themes/{id}/delete               delete the theme (content.write, sensitive mode)
//	GET  /themes/{id}/export                  the theme as a zip
//	GET  /themes/{id}/preview                  home screen composed with the theme's files (JPEG)
//	GET  /themes/{id}/file/{slot}   the theme's file (PNG or JPEG)
//	GET  /themes/game/file/{slot}    the slot's original file (PNG or JPEG)
package themes

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	core "bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// DB is the database, for the account names of the switch log (nil: their number).
	DB db.Database
	// Service is the themes service; nil: themes.Current(), read on each request (the
	// service is set at startup by cmd/bfserver/themes.go, after the modules).
	Service func() *core.Service
	// GameHas reports whether the game file content/<rel> exists (content.Store.Has); nil:
	// yes.
	GameHas func(rel string) bool
	// Wallpaper is the server's title screen background, as /dls names it (BF_WALLPAPER,
	// "/wallpaper/…"); "": no original preview for this slot.
	Wallpaper string
	Log       *slog.Logger
}

type module struct {
	cfg Config
	log *slog.Logger
	mux *webadmin.Mux
}

// Module is the "Themes" module, registered by cmd/bfserver/web_themes.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, log: cfg.Log}
	if m.log == nil {
		m.log = slog.Default()
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/themes/templates"); err != nil {
			panic("themes module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "themes", Group: webadmin.GroupGame, Label: tr.N("Themes"), Icon: "palette", Path: "/themes",
		Order: 95, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskCreate, Order: 20}}}
}

// Upload limits: a file (4 MiB) plus the form envelope; an export zip (seven files of 4 MiB at
// most and theme.json).
const (
	maxUpload = core.MaxFileBytes + 1<<20
	maxImport = 40 << 20
)

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/themes", adminauth.PermView, m.list)
	m.mountDress(mux)
	mux.Page("/themes/new", adminauth.PermContentWrite, m.newForm)
	mux.Action("/themes/new", adminauth.PermContentWrite, m.create)
	mux.Action("/themes/preset", adminauth.PermContentWrite, m.fromPreset)
	mux.Upload("/themes/import", adminauth.PermContentWrite, maxImport, false, m.importZip)
	// The manual switch and the reload affect every player: sensitive mode.
	mux.Sensitive("/themes/switch", adminauth.PermContentWrite, m.force)
	mux.Sensitive("/themes/reload", adminauth.PermContentWrite, m.reload)
	mux.Page("/themes/{id}", adminauth.PermView, m.theme)
	mux.Action("/themes/{id}", adminauth.PermContentWrite, m.save)
	mux.Upload("/themes/{id}/file", adminauth.PermContentWrite, maxUpload, false, m.upload)
	mux.Action("/themes/{id}/game", adminauth.PermContentWrite, m.useGameFile)
	mux.Action("/themes/{id}/remove", adminauth.PermContentWrite, m.clearFile)
	mux.Sensitive("/themes/{id}/delete", adminauth.PermContentWrite, m.remove)
	mux.Page("/themes/{id}/export", adminauth.PermView, m.export)
	mux.Page("/themes/{id}/preview", adminauth.PermView, m.homePreview)
	mux.Page("/themes/{id}/file/{slot}", adminauth.PermView, m.themeFile)
	mux.Page("/themes/game/file/{slot}", adminauth.PermView, m.gameFile)
}

// svc returns the themes service (nil: absent).
func (m *module) svc() *core.Service {
	if m.cfg.Service != nil {
		return m.cfg.Service()
	}
	return core.Current()
}

// actorOf returns the signed-in account, the audit in its name (like the overlay writes).
func actorOf(c *webadmin.Ctx) core.Actor {
	a := overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
	return core.Actor{ID: a.ID, Entry: a.AuditEntry}
}

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"created":           tr.N("Theme created. It serves nothing as long as it has neither a file nor a title screen background."),
	"saved":             tr.N("Theme saved. If it is served and its files changed, a switch is recorded."),
	"preset":            tr.N("Theme created from the archived theme, disabled: review it, then enable it."),
	"preset-incomplete": tr.N("Theme created from the archived theme, disabled. Files of the archived theme are missing from the game content: their slot stays empty."),
	"import":            tr.N("Theme imported, disabled: review it, then enable it."),
	"file":              tr.N("File saved for this slot."),
	"removed":           tr.N("File removed: the original game file will be served in this slot."),
	"deleted":           tr.N("Theme deleted. If it was served, a switch gave back the original files (or the next theme)."),
	"switch":            tr.N("Done: players see it at their next launch of the game."),
	"reloaded":          tr.N("Reload recorded: each phone will download the files of the slots again at its next login."),
}

// page returns a page of the section, with the "Themes" menu active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Themes"), Href: "/themes"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/themes"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "themes/"+name, p)
}

// messageView is a message page.
type messageView struct {
	Icon, Title, Text, Href, Link string
}

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v messageView) {
	p := m.page(r, c, v.Title)
	p.Data = v
	m.render(w, r, status, "message", p)
}

// absent handles a service that is not started (page says so, nothing else); a page is read
// (200), a write is rejected (503).
func (m *module) absent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	status := http.StatusOK
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		status = http.StatusServiceUnavailable
	}
	m.message(w, r, c, status, messageView{Icon: "power", Title: c.T("Themes service missing"),
		Text: c.T("The themes service did not start (see the server log at startup): no theme is served, the game receives the original files.")})
}

func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	if errors.Is(err, core.ErrNotFound) {
		m.message(w, r, c, http.StatusNotFound, messageView{Icon: "circle-x", Title: c.T("Not found"),
			Text: c.T("This theme does not exist (or no longer)."), Href: "/themes", Link: c.T("Back to the themes")})
		return
	}
	m.log.Error("themes: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

func pathID(r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n, err == nil && n > 0
}

// invalidMsg returns the message of an input rejected by the service ("": another error).
func invalidMsg(c *webadmin.Ctx, err error) string {
	var inv *core.InvalidError
	if errors.As(err, &inv) {
		return c.Text(inv.Msg)
	}
	return ""
}

// invalidID returns the msgid (English) of an input rejected by the service, for fieldOf.
func invalidID(err error) string {
	var inv *core.InvalidError
	if errors.As(err, &inv) {
		return inv.Msg.ID
	}
	return ""
}

// ---- home ------------------------------------------------------------------------------

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	v, err := m.listView(r.Context(), s, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.homePage(r, c, &v)
	m.render(w, r, http.StatusOK, "list", p)
}

// listPage renders the home page, with a rejection at the top (manual switch rejected…).
func (m *module) listPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, s *core.Service, status int, problem string, f forceForm) {
	v, err := m.listView(r.Context(), s, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Force = f
	v.Open = true
	p := m.homePage(r, c, &v)
	p.Problem = problem
	m.render(w, r, status, "list", p)
}

// ---- manual switch, reload -------------------------------------------------------------

// force applies the manual switch (calendar, one theme, no theme), until an optional date.
func (m *module) force(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	f := forceForm{Mode: core.CanonForce(r.PostFormValue("mode")), Theme: r.PostFormValue("theme"), Until: strings.TrimSpace(r.PostFormValue("until"))}
	var themeID int64
	// "Dress the game" (dress.go) may name an archived theme, created once the end is read.
	dress, key := r.PostFormValue("from") == "dress", r.PostFormValue("preset")
	if key != "" {
		if _, ok := core.PresetByKey(key); !ok || !dress || f.Mode != core.ForceTheme {
			m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Unknown preset."), f)
			return
		}
	} else if f.Mode == core.ForceTheme {
		id, err := strconv.ParseInt(f.Theme, 10, 64)
		if err != nil || id <= 0 {
			m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Switch rejected: choose the theme to serve."), f)
			return
		}
		themeID = id
	}
	var until time.Time
	if f.Until != "" && f.Mode != core.ForceAuto {
		t, err := time.ParseInLocation(localLayout, f.Until, s.Location())
		if err != nil {
			m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Switch rejected: enter the end as 2026-12-31T23:59."), f)
			return
		}
		until = t
	}
	was := url.Values{}
	if dress {
		st, err := s.State(r.Context())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if fo := st.Force; fo.Mode != "" && fo.Mode != core.ForceAuto && (fo.Until == 0 || fo.Until > s.Now().Unix()) {
			was.Set("mode", fo.Mode)
			was.Set("theme", strconv.FormatInt(fo.ThemeID, 10))
			if fo.Until != 0 {
				was.Set("until", time.Unix(fo.Until, 0).In(s.Location()).Format(localLayout))
			}
		}
	}
	if key != "" && (until.IsZero() || until.After(s.Now())) {
		t, err := m.createPreset(r.Context(), c, s, key)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		themeID = t.ID
	}
	err := s.SetForce(r.Context(), actorOf(c), f.Mode, themeID, until)
	if msg := invalidMsg(c, err); msg != "" {
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Switch rejected: %s", msg), f)
		return
	}
	if errors.Is(err, core.ErrNotFound) {
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Switch rejected: this theme no longer exists."), f)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if dress && themeID != 0 {
		old := was.Encode()
		http.Redirect(w, r, dressPath+"/done?"+url.Values{"theme": {strconv.FormatInt(themeID, 10)}, "now": {"1"}, "was": {old}, "seal": {c.Seal(old)}}.Encode(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/themes?done=switch#state", http.StatusSeeOther)
}

// reload makes a new switch without changing the theme ("Force a reload").
func (m *module) reload(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	err := s.Reload(r.Context(), actorOf(c))
	switch {
	case errors.Is(err, core.ErrDisabled):
		m.listPage(w, r, c, s, http.StatusConflict, c.T("Reload impossible: %s", s.Problem()), forceForm{})
		return
	case invalidMsg(c, err) != "":
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Reload rejected: %s", invalidMsg(c, err)), forceForm{})
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/themes?done=reloaded#state", http.StatusSeeOther)
}

// ---- creation --------------------------------------------------------------------------

func (m *module) newForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	m.themePage(w, r, c, s, http.StatusOK, nil, newThemeForm(), "", "")
}

func (m *module) create(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	f := formOf(r)
	in, field, bad := f.input(s.Location())
	msg := ""
	if !bad.IsZero() {
		msg = c.Text(bad)
	}
	if msg == "" {
		t, err := s.Create(r.Context(), actorOf(c), in)
		if msg = invalidMsg(c, err); msg == "" {
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			http.Redirect(w, r, "/themes/"+strconv.FormatInt(t.ID, 10)+"?done=created", http.StatusSeeOther)
			return
		}
		field = fieldOf(invalidID(err), f.Rule)
	}
	m.themePage(w, r, c, s, http.StatusUnprocessableEntity, nil, f, field, msg)
}

func (m *module) fromPreset(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	key := r.PostFormValue("key")
	t, missing, err := s.FromPreset(r.Context(), actorOf(c), key)
	if errors.Is(err, core.ErrNotFound) {
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Unknown preset."), forceForm{})
		return
	}
	if msg := invalidMsg(c, err); msg != "" {
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Creation rejected: %s", msg), forceForm{})
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if t, err = m.localizePreset(r.Context(), c, s, t, key); err != nil {
		m.fail(w, r, c, err)
		return
	}
	code := "preset"
	if len(missing) > 0 {
		code = "preset-incomplete"
		m.log.Warn("themes: preset files missing", "theme", t.ID, "missing", missing)
	}
	http.Redirect(w, r, "/themes/"+strconv.FormatInt(t.ID, 10)+"?done="+code, http.StatusSeeOther)
}

// localizePreset gives a theme just created from preset key the name and the description of
// the preset in the language of the admin who created it (the service stores the preset's
// French texts); once stored, they are data.
func (m *module) localizePreset(ctx context.Context, c *webadmin.Ctx, s *core.Service, t *core.Theme, key string) (*core.Theme, error) {
	name, desc, ok := presetTexts(c, key)
	if !ok || (t.Name == name && t.Description == desc) {
		return t, nil
	}
	in := core.Input{Name: name, Description: desc, Enabled: t.Enabled, Priority: t.Priority, Rule: t.Rule, Starts: t.Starts,
		Ends: t.Ends, Condition: t.Condition, Links: t.Links}
	return s.Update(ctx, actorOf(c), t.ID, t.Revision, in)
}

func (m *module) importZip(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	file, _, err := r.FormFile("zip")
	if err != nil {
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Import rejected: choose the zip of a theme export."), forceForm{})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxImport))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	t, _, err := s.Import(r.Context(), actorOf(c), data)
	if msg := invalidMsg(c, err); msg != "" {
		m.listPage(w, r, c, s, http.StatusUnprocessableEntity, c.T("Import rejected, nothing was created: %s", msg), forceForm{})
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/themes/"+strconv.FormatInt(t.ID, 10)+"?done=import", http.StatusSeeOther)
}

// ---- a theme ---------------------------------------------------------------------------

// loadTheme returns the service and the theme of the route; otherwise the error page is done.
func (m *module) loadTheme(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (*core.Service, *core.Theme, bool) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return nil, nil, false
	}
	id, ok := pathID(r)
	if !ok {
		m.fail(w, r, c, core.ErrNotFound)
		return nil, nil, false
	}
	t, err := s.Get(r.Context(), id)
	if err != nil {
		m.fail(w, r, c, err)
		return nil, nil, false
	}
	return s, t, true
}

func (m *module) theme(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	m.themePage(w, r, c, s, http.StatusOK, t, themeFormOf(t), "", "")
}

func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	f := formOf(r)
	rev, _ := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	in, field, bad := f.input(s.Location())
	msg := ""
	if !bad.IsZero() {
		msg = c.Text(bad)
	}
	if msg == "" {
		_, err := s.Update(r.Context(), actorOf(c), t.ID, rev, in)
		switch {
		case errors.Is(err, core.ErrConflict):
			cur, gerr := s.Get(r.Context(), t.ID)
			if gerr != nil {
				m.fail(w, r, c, gerr)
				return
			}
			m.themePage(w, r, c, s, http.StatusConflict, cur, themeFormOf(cur), "",
				c.T("Conflict: this theme was changed since this page was opened (another tab, another account). Nothing was saved: here is its current state."))
			return
		case invalidMsg(c, err) != "":
			msg = invalidMsg(c, err)
			field = fieldOf(invalidID(err), f.Rule)
		case err != nil:
			m.fail(w, r, c, err)
			return
		default:
			http.Redirect(w, r, "/themes/"+strconv.FormatInt(t.ID, 10)+"?done=saved", http.StatusSeeOther)
			return
		}
	}
	f.Revision = rev
	m.themePage(w, r, c, s, http.StatusUnprocessableEntity, t, f, field, msg)
}

// fileResult renders, after a file write, the theme's page (rejection shown at the top) or the
// redirect to the slot.
func (m *module) fileResult(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, s *core.Service, t *core.Theme, slot, code string, err error) {
	if msg := invalidMsg(c, err); msg != "" {
		m.themePage(w, r, c, s, http.StatusUnprocessableEntity, t, themeFormOf(t), "", c.T("File rejected (%s): %s", slotLabel(c, slot), msg))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	to := "/themes/" + strconv.FormatInt(t.ID, 10) + "?done=" + code
	if id, ok := knownSlot(slot); ok {
		to += "&slot=" + id + "#slot-" + id
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (m *module) upload(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	slot := core.CanonSlot(r.PostFormValue("slot")) // a former value ("fond") for one release
	file, _, err := r.FormFile("file")
	if err != nil {
		m.fileResult(w, r, c, s, t, slot, "", &core.InvalidError{Msg: tr.N("Choose a file to upload.")})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	_, err = s.Upload(r.Context(), actorOf(c), t.ID, slot, data)
	m.fileResult(w, r, c, s, t, slot, "file", err)
}

func (m *module) useGameFile(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	slot := core.CanonSlot(r.PostFormValue("slot")) // a former value ("fond") for one release
	_, err := s.UseGameFile(r.Context(), actorOf(c), t.ID, slot, r.PostFormValue("path"))
	m.fileResult(w, r, c, s, t, slot, "file", err)
}

func (m *module) clearFile(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	slot := core.CanonSlot(r.PostFormValue("slot")) // a former value ("fond") for one release
	err := s.ClearFile(r.Context(), actorOf(c), t.ID, slot)
	m.fileResult(w, r, c, s, t, slot, "removed", err)
}

func (m *module) remove(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	if err := s.Delete(r.Context(), actorOf(c), t.ID); err != nil {
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/themes?done=deleted", http.StatusSeeOther)
}

func (m *module) export(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s, t, ok := m.loadTheme(w, r, c)
	if !ok {
		return
	}
	data, name, err := s.Export(r.Context(), t.ID)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// ---- images ----------------------------------------------------------------------------

// serveImage serves PNG or JPEG bytes (anything else: 404), nosniff, revalidated on each
// display by their hash; with ?small=1, the reduced copy of a screen (small.go).
func serveImage(w http.ResponseWriter, r *http.Request, data []byte) {
	ctype := imageType(data)
	if ctype == "" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("small") == "1" {
		if s := small.of(data); s != nil {
			data, ctype = s, "image/jpeg"
		}
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", ctype)
	_, _ = w.Write(data)
}

// imageType returns the type of a PNG or JPEG image from its first bytes ("": other).
func imageType(b []byte) string {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	}
	return ""
}

// themeFile serves the file of a slot of the theme (or its title screen background).
func (m *module) themeFile(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	id, ok := pathID(r)
	if s == nil || !ok {
		http.NotFound(w, r)
		return
	}
	t, err := s.Get(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, ok := fileOf(t, r.PathValue("slot"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := s.ReadFile(f)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveImage(w, r, data)
}

// gameFile serves the original file of a slot (the game's, never a theme's: read by Find,
// without the /content substitution), or the server's title background.
func (m *module) gameFile(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	rel, ok := m.originPath(r.PathValue("slot"))
	if s == nil || !ok {
		http.NotFound(w, r)
		return
	}
	data, err := s.ReadGameFile(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveImage(w, r, data)
}

// homePreview serves the home screen composed with the theme's files (the game's otherwise).
func (m *module) homePreview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	id, ok := pathID(r)
	if s == nil || !ok {
		http.NotFound(w, r)
		return
	}
	t, err := s.Get(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	m.serveHome(w, r, s, func(slot string) (core.File, bool) { f, ok := t.Files[slot]; return f, ok })
}

// fileOf returns the file of slot slot of theme t (core.WallpaperSlot: its title background).
func fileOf(t *core.Theme, slot string) (core.File, bool) {
	slot = core.CanonSlot(slot)
	if slot == core.WallpaperSlot {
		return t.Wallpaper, !t.Wallpaper.Empty()
	}
	f, ok := t.Files[slot]
	return f, ok && !f.Empty()
}

// originPath returns the original file of slot slot, under content/.
func (m *module) originPath(slot string) (string, bool) {
	slot = core.CanonSlot(slot)
	if slot == core.WallpaperSlot {
		wp := strings.TrimPrefix(m.cfg.Wallpaper, "/")
		return wp, wp != ""
	}
	sl, ok := core.SlotByID(slot)
	return sl.Path, ok
}

// gameHas reports whether the game file content/<rel> exists.
func (m *module) gameHas(rel string) bool {
	if m.cfg.GameHas == nil {
		return true
	}
	return m.cfg.GameHas(rel)
}

// accountName returns the name of an admin account (0: the service itself).
func (m *module) accountName(ctx context.Context, c *webadmin.Ctx, cache map[int64]string, id int64) string {
	if id == 0 {
		return c.T("calendar (service)")
	}
	if n, ok := cache[id]; ok {
		return n
	}
	n := c.T("account no. %d", id)
	if m.cfg.DB != nil {
		if a, err := adminauth.AccountByID(ctx, m.cfg.DB, id); err == nil && a != nil {
			n = a.Login
		}
	}
	cache[id] = n
	return n
}
