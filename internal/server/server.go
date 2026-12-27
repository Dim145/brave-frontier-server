// Package server holds the HTTP controllers of the C++ server (gimuserver/controller) and what
// drogon 1.9.12 does around them: route dispatch (ADD_METHOD_TO, ADD_METHOD_VIA_REGEX), 405/403
// for a rejected method, 404 page, sessions (JSESSIONID), gzip compression, server header. The
// startup of the GimuServer plugin is in gimu_server.go. The intended deviations from the oracle
// are listed in README.md.
package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/content"
	"bfserver/internal/db"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
	"bfserver/internal/shop"
	"bfserver/internal/storage"
)

// Deps is what the controllers read from the server. In the C++ server, everything goes through
// theServer()->cache() (drogon/ServerCache, batch C), theDb() and app().getDocumentRoot().
type Deps struct {
	Log *slog.Logger
	// DB is theDb(), for AccountController.
	DB *db.DB
	// Content serves the game files (internal/content, kept as is).
	Content *content.Store
	// ContentRoots are the roots of Content (BF_ASSETS_DIRS), in order.
	ContentRoots []string
	// DocumentRoot is app.document_root, the root that holds content/ and mst/ (the first of
	// BF_ASSETS_DIRS).
	DocumentRoot string
	// BalanceRoot is serverConfig().balanceRoot ("": disabled).
	BalanceRoot string

	// Dls is cache().dls(), the body of /dls ({"SREE":"…"}). It receives the request for the Go
	// extension that announces the requested host (see NewDls).
	Dls func(r *http.Request) ([]byte, error)
	// Feature is cache().feature(), the response of featureCheck.php.
	Feature func() *packets.FeatureCheck
	// FpsCap is serverConfig().fpsCap.
	FpsCap func() uint32

	// Pages outside the client (Discord bot, forge tools), ported by batch G.
	// nil: not ported yet, the route responds like a missing route (404).
	SummonRotationJSON func(unixNow int64) string // gme::summonRotationJson
	SummonUnitsJSON    func(unixNow int64) string // gme::summonUnitsJson
	EventScheduleJSON  func(unixNow int64) string // gme::eventScheduleJson
	ForgeStatusJSON    func() string              // forge::rules(), forge::starterPack(), forge::statusJson()
	ForgeClearsJSON    func() string              // forge::clears::aggregatesJson()

	// SessionTimeout is app.session_timeout (1,200 s for the oracle; 0: never).
	SessionTimeout time.Duration
	// KeepAlive is the wait for a next request on a kept-alive connection
	// (BF_HTTP_IDLE_TIMEOUT, intended deviation E45), announced to the up-to-date client by
	// getServerTimeZone.php (X-BF-Keep-Alive); 0: no announcement.
	KeepAlive time.Duration
	// Health is the /healthz check (Go extension for the Docker HEALTHCHECK).
	Health func(ctx context.Context) error

	// AccountIterations is the PBKDF2 iterations of the Account page passwords (Go extension,
	// docs/accounts.md), those of the transfer codes (transfer_pbkdf2_iterations); nil: 600,000.
	// The page needs DB (without it: 404).
	AccountIterations func() uint32

	// Web interface (Go extension, docs/web.md): the pages opened by the game's WebView
	// (X3, BF_WEB_GAME_PAGES) and the public site (X4, BF_WEB_PUBLIC). nil: disabled, the game
	// port responds byte for byte like the C++ server.
	GamePages  WebPages
	PublicSite WebPages

	// Languages are the languages of /bf/gme/languageCheck.php (extension X12, BF_LANGUAGES),
	// offered by the language screen of the patched client (--language). nil: no route, 404 like
	// the C++ server; empty: English only.
	Languages []string

	// Shop is the shop (Go extension, batch B3, BF_SHOP): the /bf/web/shop page and its link on
	// the Account page (shop_page.go). nil: disabled, /bf/web/shop responds like the C++ server.
	// The page also needs DB.
	Shop *shop.Service

	// TrustedProxies is BF_WEB_TRUSTED_PROXIES, the proxies whose X-Forwarded-For is read for
	// the client address of a game request (internal/server/account). Empty: the address of
	// the connection.
	TrustedProxies []netip.Prefix

	// Realtime is the Pusher-compatible real-time hub of the guild raids (Go extension,
	// BF_GUILD_RAID, internal/realtime): the WebSocket /app/<key> and the authentication
	// /bf/pusher/pres-auth.php, served before everything else. nil: disabled, these paths
	// respond like the C++ server.
	Realtime WebPages

	// Push is the /bf/push/config route of the push notifications (Go extension, BF_PUSH,
	// internal/push), served before the C++ routing. nil: disabled, 404 like the C++ server.
	Push WebPages
}

// WebPages are web pages served before the C++ routing, without the drogon emulation
// (no JSESSIONID cookie, no server header). Match recognizes an exact path (decoded as
// drogon sees it); ServeWeb responds.
type WebPages interface {
	Match(path string) bool
	ServeWeb(w http.ResponseWriter, r *http.Request, path string)
}

// Server is the drogon application and its controllers.
type Server struct {
	d        Deps
	log      *slog.Logger
	sessions *sessionManager
	exact    map[string]map[string]func(*reqCtx) // lowercase path -> method -> controller
	paths    []string                            // the paths of exact, as declared (Routes)
	now      func() time.Time                    // clock of the Account page (tests)
	shopArt  shopArt                             // shop thumbnails found (shop_page.go)
	summon   pageCache                           // summonUnits.php (gme_controller.go)
}

// reqCtx is a request in progress (HttpRequestPtr and its session).
type reqCtx struct {
	w         http.ResponseWriter
	r         *http.Request
	path      string // req->path(): decoded, original case
	query     string // raw query string
	head      bool   // HEAD, served as GET without a body
	session   *handlers.Session
	setCookie bool
	body      []byte
}

// clientMaxBodySize is drogon's client_max_body_size (1 MiB by default).
const clientMaxBodySize = 1 << 20

// New assembles the server. The routes are those of the METHOD_LIST of the C++ controllers.
func New(d Deps) *Server {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Server{d: d, log: d.Log, sessions: newSessionManager(d.SessionTimeout),
		exact: map[string]map[string]func(*reqCtx){}, now: time.Now}

	// GmeController
	s.route("/bf/gme/action.php", http.MethodPost, s.handleGame)
	s.route("/bf/gme/featureCheck.php", http.MethodGet, s.handleFeatureCheck)
	s.route("/bf/gme/action/getServerTime.php", http.MethodGet, s.handleServerTime)
	// Go extension (intended deviation E44): the server's time zone, for the up-to-date client.
	s.route("/bf/gme/action/getServerTimeZone.php", http.MethodGet, s.handleServerTimeZone)
	s.route("/bf/gme/action/Daily_login.php", http.MethodPost, s.handleDailyLogin)
	s.route("/bf/gme/maintenanceClient.php", http.MethodGet, s.handleMaintenanceClient)
	s.route("/bf/gme/summonRotation.php", http.MethodGet, s.handleSummonRotation)
	s.route("/bf/gme/summonUnits.php", http.MethodGet, s.handleSummonUnits)
	s.route("/bf/gme/eventRotation.php", http.MethodGet, s.handleEventRotation)
	s.route("/bf/gme/forgeStatus.php", http.MethodGet, s.handleForgeStatus)
	s.route("/bf/gme/forgeClears.php", http.MethodGet, s.handleForgeClears)
	// AccountController: the final '/' is part of the path.
	s.route("/accounts/guest/login/", http.MethodGet, s.handleGuest)
	s.route("/accounts/game_user/update/", http.MethodGet, s.handleGameUserUpdate)
	s.route("/accounts/guest/get/", http.MethodGet, s.handleGuestGet)
	// Go extension (accounts, docs/intended-deviations.md X5): 404 in the C++ server.
	s.route("/accounts/facebook/login/", http.MethodGet, s.handleFacebookLogin)
	// DlsController, OfflineModController
	s.route("/dls", http.MethodGet, s.handleDls)
	s.route("/offline_mod/fps_cap", http.MethodGet, s.handleFpsCap)
	// Account page (Go extension, docs/accounts.md): exact route, so before those of
	// BfWebController.
	s.route(playeraccount.PagePath, http.MethodGet, s.handleAccountPage)
	s.route(playeraccount.PagePath, http.MethodPost, s.handleAccountPagePost)
	// Go extension (patched client languages, X12): 404 in the C++ server.
	s.routeLanguageCheck()
	// Go extension (quest dialogues by language, X41): 404 in the C++ server.
	s.routeScriptDigests()
	// Shop (Go extension, batch B3, BF_SHOP): exact routes, in the simple form and the "//"
	// form of the in-game pages; disabled, none (C++ 404). Its thumbnails: ServeHTTP.
	if d.Shop != nil {
		for _, p := range []string{ShopPagePath, "/" + ShopPagePath} {
			s.route(p, http.MethodGet, s.handleShopPage)
			s.route(p+"/confirm", http.MethodPost, s.handleShopConfirm)
			s.route(p+"/buy", http.MethodPost, s.handleShopBuy)
		}
	}
	// BfWebController: routes by regular expression, see webPagePath.
	return s
}

// route is ADD_METHOD_TO, path compared case-insensitively.
func (s *Server) route(path, method string, h func(*reqCtx)) {
	key := lowerASCII(path)
	if s.exact[key] == nil {
		s.exact[key] = map[string]func(*reqCtx){}
		s.paths = append(s.paths, path)
	}
	s.exact[key][method] = h
}

// webPrefixes are the ADD_METHOD_VIA_REGEX of BfWebController (GET, regex_match with icase).
var webPrefixes = []string{"/bf/web/", "/content/", "//content/", "/mst/", "//mst/"}

// webPagePath reports whether the path matches one of the expressions "<prefix>(.*)".
// The '.' of std::regex takes neither '\n' nor '\r'.
func webPagePath(path string) bool {
	lp := lowerASCII(path)
	for _, p := range webPrefixes {
		if strings.HasPrefix(lp, p) {
			return !strings.ContainsAny(path[len(p):], "\n\r")
		}
	}
	return false
}

// ServeHTTP is HttpServer::onHttpRequest then httpRequestRouting.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	defer func() { s.logRequest(r, rec.status, time.Since(start)) }()

	if r.URL.Path == "/healthz" && r.Method == http.MethodGet { // Go extension
		s.health(rec, r)
		return
	}

	path, query := requestPath(r)
	// Go extension (guild raids, BF_GUILD_RAID): the real-time hub. The WebSocket hijacks
	// the connection: the log shows it as 101, with its lifetime.
	if s.d.Realtime != nil && s.d.Realtime.Match(path) {
		s.d.Realtime.ServeWeb(rec, r, path)
		if rec.status == http.StatusOK && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			rec.status = http.StatusSwitchingProtocols
		}
		return
	}
	// Go extension (push notifications, BF_PUSH): the VAPID key of the patched client.
	if s.d.Push != nil && s.d.Push.Match(path) {
		s.d.Push.ServeWeb(rec, r, path)
		return
	}
	// Go extension (docs/web.md): in-game pages, then public site, after the exact routes
	// (including the Account page) and before the rest of the C++ routing.
	if wp := s.webPages(path); wp != nil {
		wp.ServeWeb(rec, r, path)
		return
	}
	rc := &reqCtx{w: rec, r: r, path: path, query: query, head: r.Method == http.MethodHead}
	method := r.Method
	if rc.head {
		method = http.MethodGet // drogon serves HEAD as GET, without a body
	}
	rc.session, rc.setCookie = s.sessions.findSession(r)

	// The whole body is read before dispatch; beyond client_max_body_size, 413.
	if r.ContentLength > clientMaxBodySize {
		rc.send(statusResponse(http.StatusRequestEntityTooLarge))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, clientMaxBodySize+1))
	if err != nil {
		rc.send(statusResponse(http.StatusBadRequest))
		return
	}
	if len(body) > clientMaxBodySize {
		rc.send(statusResponse(http.StatusRequestEntityTooLarge))
		return
	}
	rc.body = body

	if routes, ok := s.exact[lowerASCII(path)]; ok {
		if h := routes[method]; h != nil {
			h(rc)
			return
		}
		// handleInvalidHttpMethod: 403 for OPTIONS, 405 otherwise, empty body.
		if method == http.MethodOptions {
			rc.send(statusResponse(http.StatusForbidden))
		} else {
			rc.send(statusResponse(http.StatusMethodNotAllowed))
		}
		return
	}
	// Shop thumbnails (Go extension, batch B3): before the BfWebController routes.
	if s.d.Shop != nil && method == http.MethodGet {
		if kind, id, ok := shopImage(path); ok {
			s.handleShopImage(rc, kind, id)
			return
		}
	}
	// A regular-expression route is only kept for a method it serves.
	if method == http.MethodGet && webPagePath(path) {
		s.handleWebPage(rc)
		return
	}
	// Intended deviation (E42): "/content" glued to the name of a content file.
	if method == http.MethodGet && s.serveGluedContent(rc) {
		return
	}
	s.staticFileRouter(rc, method)
}

// gluedPrefix is the prefix the client glues to a file name, without "/" (E42).
const gluedPrefix = "/content"

// serveGluedContent handles intended deviation E42 (docs/intended-deviations.md): the client requests
// the labels of the event Bazaar at a malformed address, "/content" glued to the file name
// (GET /contentevent_exchange_0001_label1.png); the C++ server passes it to its static file
// router, which does not find it under document_root: 404, and the Bazaar screen stays stuck
// on a download error. Here, when document_root does not have this file (the C++ path, kept)
// and the rest is a content file (path under content/, or a name the content index knows,
// like the by-name lookup of /content/), it is served as /content/<rest>. True: the response
// is done.
func (s *Server) serveGluedContent(rc *reqCtx) bool {
	p := rc.path
	if s.d.Content == nil || s.d.DocumentRoot == "" || len(p) <= len(gluedPrefix) || len(p) > kMaxWebPagePath ||
		lowerASCII(p[:len(gluedPrefix)]) != gluedPrefix || p[len(gluedPrefix)] == '/' {
		return false
	}
	rest := p[len(gluedPrefix):]
	if strings.Contains(rest, "..") || strings.ContainsAny(rest, "\\\x00\r\n") {
		return false
	}
	if st, err := storage.Stat(s.d.DocumentRoot + p); err == nil && !st.IsDir() {
		return false // the C++ server's file: served by the static router, as before
	}
	if !s.d.Content.Has(rest) && (strings.Contains(rest, "/") || !s.d.Content.HasName(rest)) {
		return false
	}
	s.log.Info("content: " + shownPath(p) + " served as /content/" + shownPath(rest) + " (E42)")
	s.serveContent(rc, "/content/"+rest)
	return true
}

// webPages returns the web pages that recognize this path, nil otherwise (or if it is an
// exact route of the C++ server: that keeps priority).
func (s *Server) webPages(path string) WebPages {
	if s.d.GamePages == nil && s.d.PublicSite == nil {
		return nil
	}
	if _, exact := s.exact[lowerASCII(path)]; exact {
		return nil
	}
	if s.d.GamePages != nil && s.d.GamePages.Match(path) {
		return s.d.GamePages
	}
	if s.d.PublicSite != nil && s.d.PublicSite.Match(path) {
		return s.d.PublicSite
	}
	return nil
}

// staticFileRouter is StaticFileRouter::route, reduced to what can happen here:
// escaping the root 403; directory (index.html) or file of a served type
// (fileTypeSet_): 405 for a method other than GET, otherwise the file; the rest 404.
func (s *Server) staticFileRouter(rc *reqCtx, method string) {
	if strings.Contains(rc.path, "..") {
		depth := 0
		for _, dir := range strings.Split(rc.path, "/") {
			switch dir {
			case "", ".": // splitString skips empty pieces
				continue
			case "..":
				depth--
			default:
				depth++
			}
			if depth < 0 {
				rc.send(statusResponse(http.StatusForbidden))
				return
			}
		}
	}
	if s.d.DocumentRoot == "" {
		rc.send(notFound())
		return
	}
	full := s.d.DocumentRoot + rc.path
	st, err := storage.Stat(full)
	if err != nil {
		rc.send(notFound())
		return
	}
	if st.IsDir() {
		full += "/index.html" // implicit_page
	} else {
		dot := strings.LastIndexByte(rc.path, '.')
		if dot < 0 {
			rc.send(statusResponse(http.StatusForbidden))
			return
		}
		if !staticFileTypes[lowerASCII(rc.path[dot+1:])] {
			rc.send(notFound())
			return
		}
	}
	if method != http.MethodGet {
		rc.send(statusResponse(http.StatusMethodNotAllowed))
		return
	}
	// A single range, like drogon's static router: for several, the whole file.
	// Review 127 (1-09): on S3, each range cost a request to the service (200
	// for an anonymous GET).
	if strings.Contains(rc.r.Header.Get("Range"), ",") {
		rc.r.Header.Del("Range")
	}
	f, err := storage.Open(full)
	if err != nil {
		rc.send(notFound())
		return
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || st.IsDir() {
		rc.send(notFound())
		return
	}
	rc.commonHeaders(rc.w.Header())
	rc.w.Header().Set("Content-Type", fileMime(full))
	http.ServeContent(rc.w, rc.r, st.Name(), st.ModTime(), f)
}

// staticFileTypes is the fileTypeSet_ of StaticFileRouter (types served by default).
var staticFileTypes = map[string]bool{"html": true, "js": true, "css": true, "xml": true,
	"xsl": true, "txt": true, "svg": true, "ttf": true, "otf": true, "woff2": true,
	"woff": true, "eot": true, "png": true, "jpg": true, "jpeg": true, "gif": true,
	"bmp": true, "ico": true, "icns": true}

// SessionCount returns the live HTTP sessions (bf_sessions_active gauge). Go extension.
func (s *Server) SessionCount() int { return s.sessions.count(time.Now()) }

// health is /healthz, a request to the database.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if s.d.Health != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.d.Health(ctx); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	_, _ = w.Write([]byte("ok"))
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

// Unwrap lets http.ResponseController (Hijack of the hub's WebSocket) reach the original
// writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// ReadFrom keeps the fast path (sendfile) of http.ServeContent.
func (s *statusRecorder) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := s.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(src)
	}
	return io.Copy(s.ResponseWriter, src)
}

// logRequest logs each call (Go extension); game files at debug level.
func (s *Server) logRequest(r *http.Request, status int, d time.Duration) {
	level := slog.LevelInfo
	if p := lowerASCII(r.URL.Path); strings.HasPrefix(p, "/content/") || strings.HasPrefix(p, "/mst/") ||
		strings.HasPrefix(p, "//content/") || strings.HasPrefix(p, "//mst/") || p == "/healthz" ||
		strings.HasPrefix(p, "/static/") {
		level = slog.LevelDebug
	}
	if status >= 400 {
		level = slog.LevelWarn
	}
	s.log.Log(r.Context(), level, "http", "method", r.Method, "path", shownPath(r.URL.Path), "status", status,
		"duration", d.Round(time.Microsecond))
}

// kMaxLoggedPath is the length of a logged path (the game's are under 200 bytes).
const kMaxLoggedPath = 256

// shownPath returns a requested path as it is logged, cut to kMaxLoggedPath bytes (on a
// character boundary) with the removed length. Review 127 (1-08, 6-01): a client could
// write a one-MiB line per request.
func shownPath(p string) string {
	if len(p) <= kMaxLoggedPath {
		return p
	}
	n := kMaxLoggedPath
	for n > 0 && !utf8.RuneStart(p[n]) {
		n--
	}
	return p[:n] + "…(+" + strconv.Itoa(len(p)-n) + " bytes)"
}

// Routes returns the exact routes of the game port, as declared, and /healthz: labels that
// made-up paths do not take (metrics.ReserveRoutes). Go extension.
func (s *Server) Routes() []string { return append([]string{"/healthz"}, s.paths...) }
