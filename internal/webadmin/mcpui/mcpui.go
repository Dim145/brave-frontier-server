// Package mcpui is the "MCP keys" module of the web admin (batch 131, docs/web/mcp.md):
// the keys of the admin MCP server, their scopes, their creation (secret shown only
// once), their modification and their revocation.
//
//	GET  /mcp-keys                the list, the MCP server state, the creation form
//	POST /mcp-keys                creation (sensitive mode): the secret, only once
//	GET  /mcp-keys/{id}           a key: scopes, dates, last use
//	POST /mcp-keys/{id}           change of name and scopes (sensitive mode)
//	POST /mcp-keys/{id}/revoke  revocation (sensitive mode)
//
// Permission: mcp.cles (only the owner by default). Each write is audited
// (mcp.key.create, .modification, .revocation).
package mcpui

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	Keys   *mcpkeys.Store
	// Enabled: BF_MCP; Endpoint: the address to give to the client ("http://127.0.0.1:9091/mcp"),
	// "": the path alone.
	Enabled bool
	Path    string // the path of /mcp, prefix included
	Log     *slog.Logger
}

type module struct {
	cfg Config
	log *slog.Logger
}

// Module is the "MCP keys" module, registered by cmd/bfserver/web_mcp.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, log: cfg.Log}
	if m.log == nil {
		m.log = slog.Default()
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/mcpui/templates"); err != nil {
			panic("MCP keys module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "mcp-keys", Group: webadmin.GroupSystem, Label: tr.N("MCP keys"), Icon: "key-round",
		Path: "/mcp-keys", Order: 22, Perm: adminauth.PermMCPKeys, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskServer, Order: 80}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	mux.Page("/mcp-keys", adminauth.PermMCPKeys, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.list(mux, w, r, c)
	})
	mux.Page("/mcp-keys/new", adminauth.PermMCPKeys, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if mux.Reauth(w, r, c) { // the form only in sensitive mode, like an admin account
			m.newForm(mux, w, r, c, http.StatusOK, form{Days: mcpkeys.DefaultDays}, nil)
		}
	})
	mux.Sensitive("/mcp-keys/new", adminauth.PermMCPKeys, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.create(mux, w, r, c)
	})
	mux.Page("/mcp-keys/{id}", adminauth.PermMCPKeys, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.show(mux, w, r, c, http.StatusOK, nil, "")
	})
	mux.Sensitive("/mcp-keys/{id}", adminauth.PermMCPKeys, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.update(mux, w, r, c)
	})
	mux.Sensitive("/mcp-keys/{id}/revoke", adminauth.PermMCPKeys, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.revoke(mux, w, r, c)
	})
}

// scopeRow is a scope in a form.
type scopeRow struct {
	mcpkeys.Scope
	Checked bool
	Allowed bool // the logged-in account can grant it
}

// form is the creation or modification form.
type form struct {
	Name   string
	Scopes []string
	Days   int
}

type keyRow struct {
	mcpkeys.Key
	State   i18n.Msg
	Pill    string
	Can     []i18n.Msg // what the key can do, in words; Writes: it can change something
	Writes  bool
	Forever bool // never used
	Labels  []string
	Expired bool
}

type listView struct {
	Enabled bool
	Path    string
	Keys    []keyRow
	Form    form
	Scopes  []scopeRow
	Days    []int
	Errors  map[string]string
	// Created: the key just created, and its secret (shown only once).
	Created *keyRow
	Secret  string
	// Endpoint: the full address of /mcp as seen by this browser
	// ("http://127.0.0.1:9091/mcp").
	Endpoint string
}

func (m *module) row(k mcpkeys.Key, now int64) keyRow {
	r := keyRow{Key: k, State: k.State(now)}
	switch {
	case k.RevokedAt != 0:
		r.Pill = "off"
	case now >= k.ExpiresAt:
		r.Pill, r.Expired = "warn", true
	default:
		r.Pill = "ok"
	}
	r.Labels, r.Forever = append(r.Labels, k.Scopes...), k.LastUsedAt == 0
	for _, id := range k.Scopes {
		if s, ok := mcpkeys.LookupScope(id); ok {
			r.Can, r.Writes = append(r.Can, s.Label), r.Writes || s.Write
		}
	}
	return r
}

func scopeRows(acc *adminauth.Account, checked []string) []scopeRow {
	var out []scopeRow
	for _, s := range mcpkeys.Scopes {
		out = append(out, scopeRow{Scope: s, Allowed: acc.Can(s.Perm), Checked: contains(checked, s.ID)})
	}
	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (m *module) list(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	keys, err := m.cfg.Keys.List(r.Context())
	if err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	now := m.cfg.Keys.Now().Unix()
	v := listView{Enabled: m.cfg.Enabled, Path: m.cfg.Path}
	for _, k := range keys {
		v.Keys = append(v.Keys, m.row(k, now))
	}
	p := mux.NewPage(r, c, c.T("MCP keys"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("MCP keys")})
	p.Lead = c.T("A key lets an AI (Claude Code, any MCP client) read this server and, if you allow it, change it for you.")
	webadmin.Guide(p, c.T("Give each AI its own key, with only what it needs: you can then stop one without the others."), web.MoodNeutral)
	p.Data = v
	mux.Render(w, r, http.StatusOK, "mcp/list", p)
}

// newForm renders the creation form.
func (m *module) newForm(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f form, errs map[string]string) {
	v := listView{Enabled: m.cfg.Enabled, Path: m.cfg.Path, Form: f, Scopes: scopeRows(c.Account, f.Scopes),
		Days: []int{7, 30, 90, 365}, Errors: errs}
	p := mux.NewPage(r, c, c.T("New MCP key"), web.Crumb{Label: c.T("MCP keys"), Href: "/mcp-keys"}, web.Crumb{Label: c.T("New key")})
	p.Lead = c.T("Choose what the AI may do. Its secret is shown once, at the end.")
	p.Data = v
	mux.Render(w, r, status, "mcp/new", p)
}

// readForm reads the submitted form.
func readForm(r *http.Request) form {
	f := form{Name: strings.TrimSpace(r.PostFormValue("name")), Scopes: r.PostForm["scopes"]}
	f.Days, _ = strconv.Atoi(r.PostFormValue("duration"))
	return f
}

func (m *module) create(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if err := r.ParseForm(); err != nil {
		m.newForm(mux, w, r, c, http.StatusBadRequest, form{Days: mcpkeys.DefaultDays}, map[string]string{"name": c.T("Unreadable form.")})
		return
	}
	f := readForm(r)
	key, secret, err := m.cfg.Keys.Create(r.Context(), c.Account, c.IP, mcpkeys.Input{Name: f.Name, Scopes: f.Scopes, Days: f.Days})
	var ie *mcpkeys.InputError
	if errors.As(err, &ie) {
		field := ie.Field
		if field == "" {
			field = "name"
		}
		m.newForm(mux, w, r, c, http.StatusUnprocessableEntity, f, map[string]string{field: c.Text(ie.Msg)})
		return
	}
	if err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	// The secret is shown only here, in the response itself (never in a URL or a cookie);
	// the page is not cached (the admin's Cache-Control: no-store).
	row := m.row(key, m.cfg.Keys.Now().Unix())
	p := mux.NewPage(r, c, c.T("Key created"), web.Crumb{Label: c.T("MCP keys"), Href: "/mcp-keys"}, web.Crumb{Label: c.T("Key created")})
	scheme := "http://"
	if c.HTTPS {
		scheme = "https://"
	}
	p.Data = listView{Enabled: m.cfg.Enabled, Path: m.cfg.Path, Created: &row, Secret: secret, Endpoint: scheme + r.Host + m.cfg.Path}
	mux.Render(w, r, http.StatusOK, "mcp/created", p)
}

type showView struct {
	Key    keyRow
	Scopes []scopeRow
	Name   string
	Active bool
	Errors map[string]string
	Notice string
}

func (m *module) key(r *http.Request) (mcpkeys.Key, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return mcpkeys.Key{}, false, nil
	}
	k, err := m.cfg.Keys.Get(r.Context(), id)
	if errors.Is(err, mcpkeys.ErrNotFound) {
		return mcpkeys.Key{}, false, nil
	}
	return k, err == nil, err
}

func (m *module) show(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, errs map[string]string, notice string) {
	k, ok, err := m.key(r)
	if err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	if !ok {
		m.notFound(mux, w, r, c)
		return
	}
	now := m.cfg.Keys.Now().Unix()
	v := showView{Key: m.row(k, now), Scopes: scopeRows(c.Account, k.Scopes), Name: k.Name, Active: k.Active(now), Errors: errs, Notice: notice}
	if r.Method == http.MethodPost && errs != nil {
		f := readForm(r)
		v.Name, v.Scopes = f.Name, scopeRows(c.Account, f.Scopes)
	}
	p := mux.NewPage(r, c, c.T("Key \"%s\"", k.Name), web.Crumb{Label: c.T("MCP keys"), Href: "/mcp-keys"}, web.Crumb{Label: k.Name})
	if q := r.URL.Query().Get("done"); q == "modified" {
		p.Notice = c.T("Key updated.")
	} else if q == "revoked" {
		p.Notice = c.T("Key revoked: it no longer works.")
	}
	p.Data = v
	mux.Render(w, r, status, "mcp/key", p)
}

func (m *module) update(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	k, ok, err := m.key(r)
	if err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	if !ok {
		m.notFound(mux, w, r, c)
		return
	}
	if err := r.ParseForm(); err != nil {
		m.show(mux, w, r, c, http.StatusBadRequest, map[string]string{"name": c.T("Unreadable form.")}, "")
		return
	}
	f := readForm(r)
	_, err = m.cfg.Keys.Update(r.Context(), c.Account, c.IP, k.ID, mcpkeys.Input{Name: f.Name, Scopes: f.Scopes})
	var ie *mcpkeys.InputError
	if errors.As(err, &ie) {
		field := ie.Field
		if field == "" {
			field = "name"
		}
		m.show(mux, w, r, c, http.StatusUnprocessableEntity, map[string]string{field: c.Text(ie.Msg)}, "")
		return
	}
	if err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	http.Redirect(w, r, "/mcp-keys/"+strconv.FormatInt(k.ID, 10)+"?done=modified", http.StatusSeeOther)
}

func (m *module) revoke(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	k, ok, err := m.key(r)
	if err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	if !ok {
		m.notFound(mux, w, r, c)
		return
	}
	if _, err := m.cfg.Keys.Revoke(r.Context(), c.Account, c.IP, k.ID); err != nil {
		m.fail(mux, w, r, c, err)
		return
	}
	http.Redirect(w, r, "/mcp-keys/"+strconv.FormatInt(k.ID, 10)+"?done=revoked", http.StatusSeeOther)
}

type messageView struct {
	Icon, Title, Text, Href, Link string
}

func (m *module) notFound(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	p := mux.NewPage(r, c, c.T("Key not found"), web.Crumb{Label: c.T("MCP keys"), Href: "/mcp-keys"})
	p.Data = messageView{Icon: "circle-x", Title: c.T("Key not found"), Text: c.T("This key does not exist."), Href: "/mcp-keys", Link: c.T("All keys")}
	mux.Render(w, r, http.StatusNotFound, "mcp/message", p)
}

func (m *module) fail(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	m.log.Error("MCP keys: error", "request", c.RequestID, "error", err)
	p := mux.NewPage(r, c, c.T("Server error"), web.Crumb{Label: c.T("MCP keys"), Href: "/mcp-keys"})
	p.Data = messageView{Icon: "octagon-alert", Title: c.T("Server error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID), Href: "/mcp-keys", Link: c.T("All keys")}
	mux.Render(w, r, http.StatusInternalServerError, "mcp/message", p)
}
