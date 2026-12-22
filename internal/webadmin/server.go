// Package webadmin serves the web admin interface (Go extension, docs/web.md) on
// its own listener (BF_WEB_ADMIN_LISTEN), never on the game port nor on the operations
// listener (/metrics).
//
// Every route goes through the same chain: request id, panic recovery, safety headers
// (strict CSP, no inline script), secure context (HTTPS, or HTTP on loopback, or
// BF_WEB_ADMIN_ALLOW_HTTP), cookie session, forced password change, role permission,
// origin check (http.CrossOriginProtection) and the session's CSRF token for any write,
// re-authentication for sensitive actions. Rejections are audited.
//
// The domains (players, gates…) are modules (Module) registered by
// cmd/bfserver/web_<module>.go; those of upcoming batches have a "coming soon" page.
//
// Path prefix (BF_WEB_ADMIN_PREFIX, read from the engine: web.Engine.AdminPrefix): the whole
// admin is served under it (/admin/…). ServeHTTP strips it once, at the head of the chain;
// the routes, Ctx.Path, the module registry and the active menu stay without prefix. It
// comes back on output only: the url function of the templates, Location headers
// (statusWriter), stylesheets with relative addresses (internal/web/prefix.go). The prefix
// alone redirects to "prefix/" (308); any path outside it answers 404.
package webadmin

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Session cookies: __Host- prefix over HTTPS (Secure, Path=/, no domain).
const (
	cookieHTTPS = "__Host-bfadmin"
	cookieHTTP  = "bfadmin"
)

// maxForm is the maximum size of a form.
const maxForm = 1 << 20

// Setting is an environment variable shown by the Configuration page. Group and Help are texts
// of the package that lists the settings (cmd/bfserver), shown in the reader's language.
type Setting struct {
	Group  i18n.Msg
	Name   string
	Value  string // already masked if Secret
	Secret bool
	Help   i18n.Msg
	// ValueText is a value that is a text ("set (64 characters)" for a masked secret), shown
	// in the reader's language instead of Value; zero: Value.
	ValueText i18n.Msg
}

// Dashboard holds the dashboard figures, computed by the server.
type Dashboard struct {
	Players      int64 // registered players; -1: unknown
	GameSessions int   // live game sessions
	BalanceRoot  string
	Storage      string
	Database     string
	NextDaily    int64 // next daily rollover (midnight, server time zone)
	NextWeekly   int64 // next weekly rollover (Monday midnight, server time zone)
	Warnings     []i18n.Msg
	// Overlay is the state of the overlay (batch W3); nil: overlay disabled, module absent, or
	// state not read yet (OverlayLate).
	Overlay *OverlayDashboard
	// OverlayLate: the overlay state did not arrive within the dashboard's deadline;
	// its reading continues for the next display (batch 129).
	OverlayLate bool
	// Active24h is the number of players active over 24 h (guest login or game request); -1:
	// unknown (batch W2).
	Active24h int64
	// Week is the catalog's "This week", with images missing from the content removed (batch
	// W2); nil: catalog unavailable.
	Week *catalog.Week
	// TokenAPI: the token JSON API is active (BF_ADMIN_TOKEN, on the operations listener);
	// OpsListen: that listener (BF_ADMIN_LISTEN), "": closed (batch W14).
	TokenAPI  bool
	OpsListen string
}

// OverlayDashboard is the overlay on the dashboard: files present, pending for the
// next restart (read at startup, changed since), rejected, modified outside the
// admin; controlled restart allowed (BF_WEB_RESTART).
type OverlayDashboard struct {
	Files          int
	Pending        []string
	Refused        int
	External       int
	RestartEnabled bool
	// List holds each file present, deleted since startup or unreadable, with its
	// state, in path order (batch W14).
	List []OverlayFile
}

// OverlayFile is an overlay file on the dashboard. Label: its state ("applied", "waiting
// for a restart"…); Pill: the color of its badge (ok, warn, err, info, off); Detail: the
// sentence that explains it. Label and Detail are texts of internal/overlay, shown in the
// language of the page.
type OverlayFile struct {
	Path   string
	Label  i18n.Msg
	Pill   string
	Detail i18n.Msg
}

// Previewer renders the in-game pages for the preview (/preview/game/<page>).
type Previewer interface {
	// PreviewPages returns the available pages (key, title).
	PreviewPages() [][2]string
	// RenderPreview writes the page key; false if it does not exist.
	RenderPreview(w http.ResponseWriter, r *http.Request, key string) bool
}

// Config is what the admin server reads from the server.
type Config struct {
	Auth   *adminauth.Service
	Engine *web.Engine
	// Content serves the game files (internal/content), under /content/ behind the
	// session; nil: 404.
	Content http.Handler
	// Origin is BF_WEB_ADMIN_ORIGIN, the public origin (https://admin.example.com): origin
	// check, Secure cookie, HSTS. Empty: the requested host.
	Origin string
	// AllowHTTP is BF_WEB_ADMIN_ALLOW_HTTP, sign-in allowed over HTTP outside loopback.
	AllowHTTP bool
	// TrustedProxies is BF_WEB_TRUSTED_PROXIES, the proxies whose X-Forwarded-For and
	// X-Forwarded-Proto are read.
	TrustedProxies []netip.Prefix
	// RequireTOTP is BF_WEB_ADMIN_REQUIRE_TOTP: an account without two-factor authentication
	// must enable it before any other page (admin exposed on the Internet).
	RequireTOTP bool
	// Settings returns the displayed configuration (secrets masked).
	Settings func() []Setting
	// Dashboard returns the dashboard figures.
	Dashboard func(ctx context.Context) Dashboard
	// Preview renders the in-game pages (nil: no preview).
	Preview Previewer
	// Pending returns the overlay changes that wait for a restart (top bar of every page,
	// pending.go); nil: no indicator.
	Pending func(ctx context.Context) Pending
	// Todo is the queue "what needs an action now" (internal/diag): the "To do" list of the home
	// page and the numbers of the menu, kept a few seconds (todo.go); nil: neither.
	Todo func(ctx context.Context, o diag.TodoOptions) diag.Todo
	// Setup checks the first steps of an install (internal/diag), shown to the owners on the home
	// page (setup.go); nil: no block.
	Setup func(ctx context.Context) diag.Setup
	// Badges gives the menu its numbers; nil: those of Todo, and the pending restart.
	Badges BadgeSource
	// Home returns what the home page shows beyond the figures (home.go); nil: nothing more.
	Home func(ctx context.Context, now time.Time) Home
	// Modules lists the registered domains (cmd/bfserver/web_<module>.go).
	Modules []Module
	Log     *slog.Logger
	// StartedAt is the server startup time (dashboard).
	StartedAt time.Time
	// MCP is the admin MCP server (batch 131, BF_MCP), served at /mcp outside the session
	// chain: bearer token only (mcp.go); nil: /mcp answers 404.
	MCP http.Handler
	// Lang is BF_WEB_ADMIN_LANG, the language of the admin ("en", "fr"); "": DefaultLang. The
	// language cookie of a browser (POST /lang, lang.go) wins over it.
	Lang string
}

// Server is the admin interface.
type Server struct {
	cfg  Config
	auth *adminauth.Service
	eng  *web.Engine
	log  *slog.Logger
	mux  *http.ServeMux
	// patterns are those registered, in order (Patterns).
	patterns   []string
	perms      map[string]adminauth.Permission // of each pattern (Ctx.Opens)
	cop        *http.CrossOriginProtection
	modules    []Module
	origin     *url.URL
	prefix     string // BF_WEB_ADMIN_PREFIX ("/admin"); "": none
	lang       string // Config.Lang, or DefaultLang
	pending    *lastRead[Pending]
	todo       todoQueue             // todo.go
	kept       keptPosts             // kept_post.go
	firstSteps *lastRead[diag.Setup] // setup.go
	// The answers of the search by task, listed once (finder.go).
	placesOnce sync.Once
	found      []Found
}

// New builds the server and its routes; a template error stops startup.
func New(cfg Config) (*Server, error) {
	if cfg.Auth == nil || cfg.Engine == nil {
		return nil, errors.New("webadmin: Auth and Engine are required")
	}
	s := &Server{cfg: cfg, auth: cfg.Auth, eng: cfg.Engine, log: cfg.Log, mux: http.NewServeMux(),
		cop: http.NewCrossOriginProtection(), prefix: cfg.Engine.AdminPrefix()}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.pending = &lastRead[Pending]{read: cfg.Pending, what: "pending changes", log: s.log}
	s.todo = newTodoQueue(cfg.Todo, s.log)
	s.firstSteps = &lastRead[diag.Setup]{read: cfg.Setup, what: "first steps", log: s.log}
	if s.cfg.Badges == nil && cfg.Todo != nil {
		s.cfg.Badges = s.todoBadges
	}
	if s.lang = cfg.Lang; s.lang == "" {
		s.lang = DefaultLang
	}
	if !i18n.Valid(s.lang) {
		return nil, fmt.Errorf("webadmin: unknown language %q (en or fr)", s.lang)
	}
	if cfg.Origin != "" {
		u, err := url.Parse(cfg.Origin)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("BF_WEB_ADMIN_ORIGIN: an origin is expected, for example https://admin.example.com")
		}
		s.origin = u
		if err := s.cop.AddTrustedOrigin(u.Scheme + "://" + u.Host); err != nil {
			return nil, err
		}
	}
	sub, _ := fs.Sub(templatesFS, "templates")
	if err := s.eng.AddPages(string(tr), sub, "internal/webadmin/templates"); err != nil {
		return nil, err
	}
	s.modules = mergeModules(cfg.Modules)
	s.routes()
	return s, nil
}

// Handler returns the http.Handler of the admin listener.
func (s *Server) Handler() http.Handler { return s }

// ServeHTTP handles the request id, panic recovery, prefix stripping, then the
// router.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rid := web.NewRequestID()
	w.Header().Set("X-Request-Id", rid)
	r = r.WithContext(context.WithValue(r.Context(), ridKey{}, rid))
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
	full := r.URL.Path // the requested path, prefix included (log)
	defer func() {
		if rec := recover(); rec != nil {
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			s.log.Error("admin web: panic", "request", rid, "path", full, "panic", rec)
			if !sw.wrote {
				_, https, _ := s.clientInfo(r)
				web.WriteMinimalError(sw, http.StatusInternalServerError, s.requestLang(r, https), rid)
			}
		}
		level := slog.LevelInfo
		if strings.HasPrefix(r.URL.Path, "/static/") || strings.HasPrefix(r.URL.Path, "/content/") {
			level = slog.LevelDebug
		}
		if sw.code >= 400 {
			level = slog.LevelWarn
		}
		s.log.Log(r.Context(), level, "admin web", "method", r.Method, "path", full, "status", sw.code,
			"duration", time.Since(start).Round(time.Microsecond), "request", rid)
	}()
	if s.prefix != "" {
		inner, ok := s.stripPrefix(sw, r, rid)
		if !ok {
			return
		}
		r, sw.prefix = inner, s.prefix
	}
	if s.redirectLegacy(sw, r) {
		return
	}
	s.mux.ServeHTTP(sw, r)
}

// stripPrefix returns the request without the prefix, marked for output
// (web.UnderAdminPrefix). False, response written, outside the prefix: the prefix alone
// redirects to "prefix/" (308), any other path answers 404. The proxy forwards the path as
// is: a path without the prefix is never served.
func (s *Server) stripPrefix(w http.ResponseWriter, r *http.Request, rid string) (*http.Request, bool) {
	p, raw, under := r.URL.Path, r.URL.RawPath, s.prefix+"/"
	if strings.HasPrefix(p, under) && (raw == "" || strings.HasPrefix(raw, under)) {
		r2 := new(http.Request)
		*r2 = *r
		u := *r.URL
		u.Path = p[len(s.prefix):]
		if raw != "" {
			u.RawPath = raw[len(s.prefix):]
		}
		r2.URL = &u
		r2.RequestURI = u.RequestURI()
		return web.UnderAdminPrefix(r2), true
	}
	_, https, _ := s.clientInfo(r)
	web.SetSecurityHeaders(w.Header(), web.SpaceAdmin, web.HeaderOptions{HTTPS: https})
	if p == s.prefix && (raw == "" || raw == s.prefix) {
		http.Redirect(w, r, under, http.StatusPermanentRedirect)
		return nil, false
	}
	web.WriteMinimalError(w, http.StatusNotFound, s.requestLang(r, https), rid)
	return nil, false
}

type ridKey struct{}

// statusWriter records the response code; under a prefix, it adds it to the Location
// header of a redirect to a site path (http.Redirect, everywhere), and to the link of the
// small HTML body that http.Redirect then writes for a GET.
type statusWriter struct {
	http.ResponseWriter
	code   int
	wrote  bool
	prefix string
	link   [2][]byte // link of the redirect body: without the prefix, with
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.code, w.wrote = code, true
		if loc := w.Header().Get("Location"); w.prefix != "" && loc != "" {
			if to := web.Prefixed(w.prefix, loc); to != loc {
				w.Header().Set("Location", to)
				w.link = [2][]byte{[]byte(`href="` + html.EscapeString(loc) + `"`), []byte(`href="` + html.EscapeString(to) + `"`)}
			}
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.code, w.wrote = http.StatusOK, true
	}
	if w.link[0] != nil && bytes.Contains(b, w.link[0]) {
		_, err := w.ResponseWriter.Write(bytes.Replace(b, w.link[0], w.link[1], 1))
		return len(b), err
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Serve opens the admin listener; "": disabled. Returns when the context stops.
func Serve(ctx context.Context, addr string, h http.Handler, log *slog.Logger) error {
	if addr == "" {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("web admin listening", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}

// ---- Request context --------------------------------------------------------------------

// Ctx is an admin request, once the chain has been passed.
type Ctx struct {
	s         *Server
	RequestID string
	IP        string
	HTTPS     bool // direct HTTPS, or a trusted proxy that says so
	Loopback  bool // the requested host is loopback (SSH tunnel)
	Account   *adminauth.Account
	Session   *adminauth.Session
	Path      string
	// Lang is the language of the request ("en", "fr"): the language cookie of the browser,
	// otherwise BF_WEB_ADMIN_LANG (lang.go).
	Lang string
	// domain is the i18n domain of the module that owns the route ("": the core, admin).
	domain i18n.Domain
}

// Secure reports whether the connection can carry a password.
func (c *Ctx) Secure() bool { return c.HTTPS || c.Loopback || c.s.cfg.AllowHTTP }

// T returns an English text (an internal/i18n msgid) in the language of the request,
// formatted with args; an i18n.Msg or an error among args is put in the same language. The
// msgid is looked up in the domain of the module that owns the route (Module.Domain; the core:
// admin), then admin, then web.
func (c *Ctx) T(msgid string, args ...any) string { return c.Domain().T(c.lang(), msgid, args...) }

// Text returns a text made outside the request (an i18n.Msg of a package: labels, tables) in
// the language of the request, in its own domain.
func (c *Ctx) Text(m i18n.Msg) string { return m.In(c.lang()) }

// Decode returns a text stored with i18n.Encode (audit summary…) in the language of the
// request; a string not written by Encode (older rows) as it is.
func (c *Ctx) Decode(stored string) string { return i18n.Decode(c.lang(), stored) }

// Domain returns the i18n domain of the request: the one of the module that owns the route,
// admin for the core's routes.
func (c *Ctx) Domain() i18n.Domain {
	if c == nil || c.domain == "" {
		return tr
	}
	return c.domain
}

// Localize returns the text of an error for the reader: an *i18n.Error in its chain in the
// language of the request, otherwise err.Error() (i18n.Localize).
func (c *Ctx) Localize(err error) string { return i18n.Localize(c.lang(), err) }

// lang returns Lang, or DefaultLang for a Ctx built without the chain.
func (c *Ctx) lang() string {
	if c == nil || c.Lang == "" {
		return DefaultLang
	}
	return c.Lang
}

// HandlerFunc is an admin handler.
type HandlerFunc func(w http.ResponseWriter, r *http.Request, c *Ctx)

// route holds the requirements of a route.
type route struct {
	domain     i18n.Domain          // i18n domain of the module that owns the route ("": admin)
	anon       bool                 // without session (sign-in, resources)
	perm       adminauth.Permission // required permission ("": session only)
	sensitive  bool                 // re-authentication less than 10 minutes old
	mustChange bool                 // allowed during the forced password change
	enroll     bool                 // allowed while the required two-factor authentication is not enabled
	static     bool                 // resource (/static/, /content/): own cache
	maxBody    int64                // size of a POST body (0: maxForm); Mux.Upload
	csrf       bool                 // anon route that still checks the CSRF token of an open session (POST /lang)
}

// clientInfo returns the address, HTTPS and loopback, with the trusted proxies. Review 127
// (2-05): a request relayed by a proxy (web.Relayed) is never from loopback, even if the
// proxy rewrites Host to the upstream address (nginx without "proxy_set_header Host
// $host"): otherwise a proxy serving the public over HTTP let the password and the cookie
// through in clear, without a banner.
func (s *Server) clientInfo(r *http.Request) (ip string, https, loopback bool) {
	ip, https = web.ClientAddr(r, s.cfg.TrustedProxies)
	loopback = isLoopbackHost(r.Host) && !web.Relayed(r) && !foreignBrowserOrigin(r)
	if s.origin != nil && s.origin.Scheme == "https" && https {
		loopback = false
	}
	return ip, https, loopback
}

// foreignBrowserOrigin reports whether the browser's own Origin header, or Referer when there
// is no Origin, names a host that is not loopback. A reverse proxy rewrites Host but not
// these (ADMAUTH-1: nginx with a bare proxy_pass sends Host 127.0.0.1 and no forwarding
// header), so the public page the browser is on still shows. An absent or opaque ("null")
// value gives no signal.
func foreignBrowserOrigin(r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Referer()
	}
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return false
	}
	return !isLoopbackHost(u.Host)
}

// isLoopbackHost reports whether the requested host (Host header) designates loopback. It
// is what the operator's browser typed: localhost, 127.x, [::1] or *.localhost (SSH tunnel,
// Docker publishing on 127.0.0.1). A page of another site targeting this address (DNS
// rebinding) carries its own host name and is therefore not "local".
func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap().IsLoopback()
	}
	return false
}

// cookieName returns the cookie name for the transport. Over HTTPS, only __Host-bfadmin is
// read: a cookie set over HTTP (same host, other port) cannot replace it.
func cookieName(https bool) string {
	if https {
		return cookieHTTPS
	}
	return cookieHTTP
}

func (s *Server) setSessionCookie(w http.ResponseWriter, c *Ctx, token string) {
	http.SetCookie(w, &http.Cookie{Name: cookieName(c.HTTPS), Value: token, Path: "/", HttpOnly: true,
		Secure: c.HTTPS, SameSite: http.SameSiteStrictMode})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, c *Ctx) {
	http.SetCookie(w, &http.Cookie{Name: cookieName(c.HTTPS), Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: c.HTTPS, SameSite: http.SameSiteStrictMode})
}

func isUnsafe(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// wrap builds the common chain around a handler.
func (s *Server) wrap(rt route, h HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := &Ctx{s: s, Path: r.URL.Path, domain: rt.domain}
		c.RequestID, _ = r.Context().Value(ridKey{}).(string)
		c.IP, c.HTTPS, c.Loopback = s.clientInfo(r)
		c.Lang = s.requestLang(r, c.HTTPS)
		web.SetSecurityHeaders(w.Header(), web.SpaceAdmin, web.HeaderOptions{HTTPS: c.HTTPS, Static: rt.static})
		if isUnsafe(r.Method) {
			limit := int64(maxForm)
			if rt.maxBody > 0 {
				limit = rt.maxBody
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}

		// Session (the cookie of this transport only).
		if ck, err := r.Cookie(cookieName(c.HTTPS)); err == nil && ck.Value != "" {
			sess, acc, err := s.auth.Session(r.Context(), ck.Value)
			if err != nil {
				s.fail(w, r, c, err)
				return
			}
			if sess == nil {
				s.clearSessionCookie(w, c)
			}
			c.Session, c.Account = sess, acc
		}

		if !rt.anon {
			if !c.Secure() {
				s.renderError(w, r, c, http.StatusForbidden, c.T("Unencrypted connection"),
					c.T("The admin refuses HTTP outside the local loopback. Go through an SSH tunnel (http://127.0.0.1:…), through HTTPS, or set BF_WEB_ADMIN_ALLOW_HTTP=true on a trusted local network."))
				return
			}
			if c.Account == nil {
				// To the site's sign-in page only; "next" is a site path, checked again
				// (safeNext) before serving.
				to := "/login?ok=expire"
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					to = "/login"
					if next := safeNext(r.URL.RequestURI()); next != "" && next != "/" {
						to += "?next=" + url.QueryEscape(next)
					}
				}
				http.Redirect(w, r, to, http.StatusSeeOther)
				return
			}
			if c.Account.MustChange && !rt.mustChange {
				http.Redirect(w, r, "/password", http.StatusSeeOther)
				return
			}
			// BF_WEB_ADMIN_REQUIRE_TOTP: no page before two-factor authentication is
			// enabled (after the forced password change, which comes first).
			if s.cfg.RequireTOTP && !c.Account.MustChange && !c.Account.HasTOTP() && !rt.enroll {
				http.Redirect(w, r, "/two-factor", http.StatusSeeOther)
				return
			}
			if rt.perm != "" && !c.Account.Can(rt.perm) {
				s.auth.WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "auth.permission.reject", Result: audit.ResultRefused,
					TargetKind: "route", TargetID: r.Method + " " + r.URL.Path, Error: i18n.Encode(tr.M("permission %s required", string(rt.perm)))})
				s.renderError(w, r, c, http.StatusForbidden, c.T("Access denied"),
					c.T("Your role (%s) does not allow this page.", c.Account.Role.Label()))
				return
			}
		}

		if isUnsafe(r.Method) {
			if err := s.cop.Check(r); err != nil {
				// Without a session (sign-in page), at most a few rejections recorded per
				// address: a loop of anonymous requests does not write a row each.
				if c.Account != nil || s.auth.AllowAnonymousAudit(c.IP) {
					s.auth.WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "auth.csrf.reject", Result: audit.ResultRefused,
						TargetKind: "route", TargetID: r.Method + " " + r.URL.Path, Error: i18n.Encode(tr.M("origin rejected: %s", err.Error()))})
				}
				s.renderError(w, r, c, http.StatusForbidden, c.T("Request rejected"),
					c.T("This request comes from another site (origin check). Reload the page and try again."))
				return
			}
			// The session token protects the session routes; sign-in (without a
			// session) has only the origin check above.
			if c.Session != nil && (!rt.anon || rt.csrf) {
				token := r.Header.Get("X-CSRF-Token")
				if token == "" {
					// An upload larger than the route's limit: say so, rather than a missing
					// CSRF token.
					var tooBig *http.MaxBytesError
					if err := r.ParseMultipartForm(32 << 20); errors.As(err, &tooBig) {
						s.renderError(w, r, c, http.StatusRequestEntityTooLarge, c.T("Upload too large"),
							c.T("The form exceeds %d MiB: nothing was saved.", tooBig.Limit>>20))
						return
					}
					token = r.PostFormValue("csrf")
				}
				if !c.Session.CheckCSRF(token) {
					s.auth.WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "auth.csrf.reject", Result: audit.ResultRefused,
						TargetKind: "route", TargetID: r.Method + " " + r.URL.Path, Error: i18n.Encode(tr.N("CSRF token missing or wrong"))})
					s.renderError(w, r, c, http.StatusForbidden, c.T("Form expired"),
						c.T("The security token of the form is missing or stale. Reload the page and try again."))
					return
				}
			}
		}

		if rt.sensitive && !s.requireFresh(w, r, c) {
			return
		}
		h(w, r, c)
		if isUnsafe(r.Method) {
			s.dropStates() // the next page counts the change just saved
		}
	})
}

// requireFresh enforces the sensitive mode. False, with the redirect to /reauth done,
// if the password has not been re-entered within ReauthWindow.
func (s *Server) requireFresh(w http.ResponseWriter, r *http.Request, c *Ctx) bool {
	if c.Session == nil || c.Session.Fresh(s.auth.Now()) {
		return true
	}
	// After re-authentication, back to the page (GET), or to the form the write came
	// from; always a site path (safeNext).
	next := safeNext(r.URL.RequestURI())
	if r.Method != http.MethodGet {
		next = safeNext(r.URL.Path)
		if ref := s.sameOriginReferer(r); ref != "" {
			next = ref
		}
	}
	q := ""
	if next != "" {
		q = "?next=" + url.QueryEscape(next)
	}
	if r.Method != http.MethodGet {
		// The form is kept when it can be (kept_post.go); the page says whether it is.
		id := s.keepPost(r, c, next)
		if q == "" {
			q = "?posted=1"
		} else {
			q += "&posted=1"
		}
		if id != "" {
			q += "&kept=" + id
		}
	}
	to := "/reauth" + q
	http.Redirect(w, r, to, http.StatusSeeOther)
	return false
}

// sameOriginReferer returns the path of the page a form comes from (same origin), without
// the prefix, or ""; a page outside the prefix is not part of the admin.
func (s *Server) sameOriginReferer(r *http.Request) string {
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host != r.Host {
		return ""
	}
	p := ref.RequestURI()
	if s.prefix != "" {
		rest, ok := strings.CutPrefix(p, s.prefix+"/")
		if !ok {
			return ""
		}
		p = "/" + rest
	}
	return safeNext(p)
}

// safeNext returns a safe return address (site path, not "//", no control characters),
// or "".
func safeNext(next string) string {
	if next == "" || len(next) > 512 || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.HasPrefix(next, "/\\") || strings.ContainsAny(next, "\r\n\t\\") {
		return ""
	}
	if p := strings.SplitN(next, "?", 2)[0]; p == "/login" || p == "/logout" || p == "/reauth" || p == "/reauth/resume" {
		return ""
	}
	return next
}

// handle registers a route (http.ServeMux pattern, with its method).
func (s *Server) handle(pattern string, rt route, h HandlerFunc) {
	s.mux.Handle(pattern, s.wrap(rt, h))
	s.patterns = append(s.patterns, pattern)
	if s.perms == nil {
		s.perms = map[string]adminauth.Permission{}
	}
	s.perms[pattern] = rt.perm
}

// Opens tells whether the account may open a page of the admin (path without the prefix, with or
// without a query): a link that would only answer "forbidden" is not shown.
func (c *Ctx) Opens(href string) bool {
	if c.s == nil || c.Account == nil {
		return true
	}
	r, err := http.NewRequest(http.MethodGet, href, nil)
	if err != nil {
		return false
	}
	_, pattern := c.s.mux.Handler(r)
	perm, known := c.s.perms[pattern]
	return !known || perm == "" || c.Account.Can(perm)
}

// Patterns returns the patterns registered by the core and the modules ("GET /players/{id}"…),
// in their order (tests: the former addresses must not hide one).
func (s *Server) Patterns() []string { return slices.Clone(s.patterns) }

// Routed tells whether a pattern of the router serves method and path (without the prefix).
func (s *Server) Routed(method, path string) bool {
	r, err := http.NewRequest(method, path, nil)
	if err != nil {
		return false
	}
	_, pattern := s.mux.Handler(r)
	return pattern != ""
}

// ---- Rendering ------------------------------------------------------------------------

// flashes holds the success messages announced by ?ok=<code> after a redirect.
var flashes = map[string]i18n.Msg{
	"signed-out":      tr.N("You are signed out."),
	"expire":          tr.N("Your session has expired: sign in again."),
	"password":        tr.N("Password changed. The other sessions of this account are closed."),
	"role":            tr.N("Role changed."),
	"deactivated":     tr.N("Account disabled; its sessions are closed."),
	"reactive":        tr.N("Account enabled again."),
	"unlocked":        tr.N("Lock lifted."),
	"session-closed":  tr.N("Session closed."),
	"sessions-closed": tr.N("Sessions closed."),
	"purge":           tr.N("The old log entries are deleted."),
	"two-factor":      tr.N("Two-factor authentication removed."),
}

// page returns an admin page, layout included.
func (s *Server) page(r *http.Request, c *Ctx, title string, crumbs ...web.Crumb) *web.Page {
	p := &web.Page{Space: web.SpaceAdmin, Lang: c.lang(), Title: title, Path: r.URL.Path, RequestID: c.RequestID,
		Crumbs: crumbs}
	if msg, ok := flashes[r.URL.Query().Get("ok")]; ok {
		p.Notice = c.Text(msg)
	}
	if c.Session != nil {
		p.CSRF = c.Session.CSRFToken
	}
	if c.Account != nil {
		perms := map[string]bool{}
		for _, perm := range allPerms {
			perms[string(perm)] = c.Account.Can(perm)
		}
		sh := &web.AdminShell{Login: c.Account.Login, Name: c.Account.Name(),
			Role: string(c.Account.Role), RoleLabel: c.Text(c.Account.Role.Label()), Perms: perms,
			Advanced: prefers(r, c.HTTPS, "menu"), GuideFolded: prefers(r, c.HTTPS, "guide")}
		p.Lead = s.fillShell(r, c, sh)
		p.Shell = sh
		if !c.HTTPS && !c.Loopback {
			p.Banners = append(p.Banners, web.Banner{Kind: "warn",
				Text: c.T("Unencrypted connection outside the local loopback (BF_WEB_ADMIN_ALLOW_HTTP): passwords and cookies travel in clear.")})
		}
	}
	return p
}

// fillShell sets the menu, the place, the guide and the pending changes of a page, and returns
// the sentence of its menu entry: the header of a page that says nothing better.
func (s *Server) fillShell(r *http.Request, c *Ctx, sh *web.AdminShell) (lead string) {
	if isUnsafe(r.Method) {
		s.dropStates() // a page rendered by the write itself shows its effect
	}
	pending := s.pending.get(r.Context())
	sh.CanRestart = pending.CanRestart
	for _, f := range pending.Files {
		sh.Pending = append(sh.Pending, web.PendingChange{Label: c.Text(f.Label), Path: f.Path, Href: "/overlay/file/" + f.Path})
	}
	tasks, badges := s.tasks(), s.badges(r, c, len(pending.Files))
	menu := menuPath(r)
	_, guide := place(tasks, r.URL.Path)
	sh.Place, _ = place(tasks, menu)
	sh.Guide = guideOf(c, guide)
	sh.Help = helpOf(tasks, r.URL.Path)
	if sh.Advanced {
		sh.Nav = s.nav(c, menu, badges)
	} else {
		sh.Nav = s.taskNav(c, tasks, menu, badges)
	}
	if menu != r.URL.Path { // the entry is the place of the page, not the page
		for _, g := range sh.Nav {
			for i := range g.Items {
				if g.Items[i].Current {
					g.Items[i].Aria = "true"
				}
			}
		}
	}
	for _, e := range tasks {
		if e.Path == r.URL.Path && e.Text.ID != "" {
			return c.Text(e.Text)
		}
	}
	return ""
}

var allPerms = []adminauth.Permission{adminauth.PermView, adminauth.PermConfig, adminauth.PermAudit,
	adminauth.PermAuditPurge, adminauth.PermPlayersWrite, adminauth.PermPlayersExport, adminauth.PermPlayersDelete,
	adminauth.PermContentWrite, adminauth.PermImport, adminauth.PermRestart, adminauth.PermAccounts, adminauth.PermMCPKeys,
	adminauth.PermBackups, adminauth.PermImageGen, adminauth.PermWorkshopGenerate}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	_ = s.eng.Render(w, r, status, "admin/"+name, p)
}

// errorView holds the data of the error page.
type errorView struct {
	Status  int
	Heading string
	Text    string
	Bare    bool
}

// renderError renders an error page, in the admin layout if a session is open,
// otherwise without menu.
func (s *Server) renderError(w http.ResponseWriter, r *http.Request, c *Ctx, status int, heading, text string) {
	p := s.page(r, c, heading)
	p.Notice, p.Lead = "", ""
	NoGuide(p)
	p.Data = errorView{Status: status, Heading: heading, Text: text, Bare: c.Account == nil || c.Account.MustChange}
	s.render(w, r, status, "error", p)
}

// fail reports an internal error (database unavailable…), logged with the request id.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, c *Ctx, err error) {
	s.log.Error("admin web: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	s.renderError(w, r, c, http.StatusInternalServerError, c.T("Server error"),
		c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID))
}

// redirect does POST then redirect (303).
func redirect(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// idParam returns the integer of the pattern {name}, or false.
func idParam(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}
