package admin

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/admincore"
	"bfserver/internal/db"
	"bfserver/internal/metrics"
)

// Config is what is needed to build the operations listener.
type Config struct {
	// Token is BF_ADMIN_TOKEN. Empty: /admin/ is disabled (404). A short token is
	// rejected by Validate.
	Token string
	// DB is the game database (the one of handlers.SetDb). Required for /admin/ and /healthz.
	DB *db.DB
	// Metrics is the registry exposed on /metrics; nil: metrics.Default.
	Metrics *metrics.Registry
	// Logger is the log of writes; nil: slog.Default().
	Logger *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// PasswordIterations is the PBKDF2 iteration count of account passwords (Go extension,
	// docs/accounts.md); nil: the cache's (transfer_pbkdf2_iterations), 600 000 without a
	// cache.
	PasswordIterations func() uint32
}

// MinTokenLength is the minimum length of a token. 32 characters: "openssl rand -hex 32".
const MinTokenLength = 32

// Validate rejects a token that is set but too short. Call it at startup: the server must
// stop rather than expose an admin with a weak token.
func (c Config) Validate() error {
	if c.Token != "" && len(c.Token) < MinTokenLength {
		return fmt.Errorf("BF_ADMIN_TOKEN: at least %d characters (openssl rand -hex 32), %d received", MinTokenLength, len(c.Token))
	}
	return nil
}

type api struct {
	cfg   Config
	log   *slog.Logger
	tok   [sha256.Size]byte
	has   bool
	print string // token fingerprint for the log
	// core holds the operations shared with the web interface (internal/admincore), which
	// also write the audit line in the database (actor "token").
	core *admincore.Service
}

func (a *api) now() time.Time {
	if a.cfg.Now != nil {
		return a.cfg.Now()
	}
	return time.Now()
}

// Handler is the http.Handler of the operations listener.
func Handler(cfg Config) http.Handler {
	a := &api{cfg: cfg, log: cfg.Logger}
	if a.log == nil {
		a.log = slog.Default()
	}
	a.core = admincore.New(admincore.Options{DB: cfg.DB, Now: cfg.Now, PasswordIterations: cfg.PasswordIterations, Log: a.log})
	if cfg.Token != "" {
		a.has = true
		a.tok = sha256.Sum256([]byte(cfg.Token))
		a.print = fmt.Sprintf("%x", a.tok[:4])
	}
	reg := cfg.Metrics
	if reg == nil {
		reg = metrics.Default
	}

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", reg.Handler())
	mux.HandleFunc("GET /healthz", a.healthz)

	admin := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, a.auth(h))
	}
	admin("GET /admin/{$}", a.index)
	admin("GET /admin/players", a.listPlayers)
	admin("GET /admin/players/{id}", a.getPlayer)
	admin("POST /admin/players/{id}/currency", a.postCurrency)
	admin("GET /admin/players/{id}/gifts", a.listGifts)
	admin("POST /admin/players/{id}/gifts", a.postGift)
	admin("DELETE /admin/players/{id}/gifts/{present}", a.deleteGift)
	admin("GET /admin/banners", a.getBanners)
	// Player accounts (Go extension, docs/accounts.md).
	admin("GET /admin/players/{id}/account", a.getAccount)
	admin("POST /admin/players/{id}/account/password", a.postAccountPassword)
	admin("POST /admin/players/{id}/account/username", a.postAccountUsername)
	admin("DELETE /admin/players/{id}/account", a.deleteAccount)
	admin("GET /admin/accounts/{username}", a.findAccount)
	// Everything else under /admin/: JSON 404 (after authentication, to reveal nothing).
	admin("/admin/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "unknown route: "+r.Method+" "+r.URL.Path)
	})
	return mux
}

// auth checks the Bearer token in constant time (comparison of SHA-256 fingerprints: the
// length of the real token does not leak either).
func (a *api) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.has {
			writeError(w, http.StatusNotFound, "admin_disabled", "admin disabled (BF_ADMIN_TOKEN not set)")
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(sum[:], a.tok[:]) != 1 {
			a.log.Warn("admin: token rejected", "ip", remoteIP(r), "route", r.Method+" "+r.URL.Path)
			w.Header().Set("WWW-Authenticate", `Bearer realm="bfserver-admin"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "token missing or invalid")
			return
		}
		next(w, r)
	}
}

// remoteIP is the peer address (without the port). X-Forwarded-For is not read: the
// operations listener has no reason to be behind a proxy, and the header can be forged.
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// actorName is the optional X-Admin-Actor header (free name, 64 characters at most, no
// control character).
func actorName(r *http.Request) string {
	who := strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, r.Header.Get("X-Admin-Actor"))
	if utf8.RuneCountInString(who) > 64 {
		who = string([]rune(who)[:64])
	}
	return who
}

// actor is the "who" for the log: address, token fingerprint, and the optional
// X-Admin-Actor header.
func (a *api) actor(r *http.Request) []any {
	return []any{"ip", remoteIP(r), "token", a.print, "actor", actorName(r)}
}

// coreActor is the same "who" for the audit log in the database (actor "token").
func (a *api) coreActor(r *http.Request) admincore.Actor {
	return admincore.TokenActor(a.print, actorName(r), remoteIP(r))
}

// audit writes the log line (slog) of a successful or rejected write, kept for log
// collectors; the audit line in the database is written by admincore.
func (a *api) audit(r *http.Request, action, player string, values map[string]any, err error) {
	// The values as JSON: a single column of the log, readable by a tool.
	js, _ := json.Marshal(values)
	args := append(a.actor(r), "action", action, "player", player, "values", string(js))
	if err != nil {
		a.log.Warn("admin: write rejected", append(args, "error", err.Error())...)
		return
	}
	a.log.Info("admin: write", args...)
}

func (a *api) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if a.cfg.DB != nil {
		if _, err := a.cfg.DB.Exec(ctx, "SELECT 1;"); err != nil {
			// /healthz answers without a token: the driver's text (host, user…) stays in the log.
			a.log.Error("admin: health check failed", "error", err.Error())
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok\n")
}

func (a *api) index(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"routes": []string{
			"GET    /admin/players?q=&limit=&offset=",
			"GET    /admin/players/{id}",
			"POST   /admin/players/{id}/currency",
			"GET    /admin/players/{id}/gifts?limit=",
			"POST   /admin/players/{id}/gifts",
			"DELETE /admin/players/{id}/gifts/{present}",
			"GET    /admin/banners",
			"GET    /admin/players/{id}/account",
			"POST   /admin/players/{id}/account/password",
			"POST   /admin/players/{id}/account/username",
			"DELETE /admin/players/{id}/account",
			"GET    /admin/accounts/{username}",
		},
		"doc": "docs/operations.md",
	})
}

// --- JSON --------------------------------------------------------------------

type errorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, code int, kind, msg string) {
	writeJSON(w, code, errorBody{Error: kind, Message: msg})
}

// httpError is an error that carries its HTTP status code.
type httpError struct {
	code int
	kind string
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(kind, format string, args ...any) error {
	return &httpError{http.StatusBadRequest, kind, fmt.Sprintf(format, args...)}
}

// coreStatus is the HTTP status code of an admincore rejection.
var coreStatus = map[admincore.Status]int{
	admincore.StatusInvalid:     http.StatusBadRequest,
	admincore.StatusNotFound:    http.StatusNotFound,
	admincore.StatusConflict:    http.StatusConflict,
	admincore.StatusUnavailable: http.StatusServiceUnavailable,
}

// fail writes the error: those that carry a status code (from the API or from admincore) are
// returned as they are, the rest is an internal error (500) whose details go to the log, not
// to the client.
func (a *api) fail(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpError
	if errors.As(err, &he) {
		writeError(w, he.code, he.kind, he.msg)
		return
	}
	if ce := admincore.AsError(err); ce != nil {
		code, ok := coreStatus[ce.Status]
		if !ok {
			code = http.StatusBadRequest
		}
		writeError(w, code, ce.Code, ce.Error())
		return
	}
	a.log.Error("admin: internal error", "route", r.Method+" "+r.URL.Path, "error", err.Error())
	writeError(w, http.StatusInternalServerError, "internal", "internal error (see the server log)")
}

// decode reads a strict JSON body (unknown fields rejected, 64 KiB at most, a single object).
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest("bad_json", "invalid JSON body: %v", err)
	}
	if dec.More() {
		return badRequest("bad_json", "invalid JSON body: a single object expected")
	}
	return nil
}

// playerID is the id from the path, validated (requests are parameterised; this check only
// spares a query and unreadable logs).
func playerID(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !admincore.ValidPlayerID(id) {
		return "", badRequest("bad_player_id", "invalid player id")
	}
	return id, nil
}

// Serve listens on addr with h until ctx is cancelled, then shuts down gracefully. Run it
// in a goroutine; does nothing if addr is empty (listener disabled).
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
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("operations listener open (metrics, admin)", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}
