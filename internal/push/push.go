// Package push sends the game's push notifications through UnifiedPush, with a self-hosted ntfy
// server as distributor (Go extension, docs/push-notifications.md).
//
// The patched client adds its registration (send address and keys) to the Initialize request;
// the server keeps it in push_endpoints, encrypts each message for the phone (RFC 8291) and
// sends it to ntfy through its internal address. Without BF_PUSH, the package does nothing: no
// route, no write, no outgoing request.
package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/db"
)

// Category is a notification category, an Android channel on the client side (bf_push_<name>).
// The Go names are the English ones; an endpoint registered with contract 1 ("up1|…") receives
// the words of that contract instead (contract.go).
type Category string

// The categories (decision D2) and their bit in the client's mask.
const (
	Raid   Category = "raid"
	Event  Category = "event"
	Gift   Category = "gift"
	Friend Category = "friend"
	Server Category = "server"
)

// AllCategories is the mask of all the categories.
const AllCategories = 31

// Categories lists all the categories, in the order of their bits.
var Categories = []Category{Raid, Event, Gift, Friend, Server}

// Bit returns the category's bit in the client's mask; 0 for an unknown one. A contract 1 word
// (ParseCategory) has the bit of its category.
func (c Category) Bit() int {
	c = c.Canonical()
	for i, k := range Categories {
		if k == c {
			return 1 << i
		}
	}
	return 0
}

// TTL returns the lifetime of a message at ntfy, depending on the category.
func (c Category) TTL() time.Duration {
	switch c.Canonical() {
	case Raid:
		return 15 * time.Minute
	case Event:
		return 6 * time.Hour
	case Server:
		return time.Hour
	default:
		return 24 * time.Hour
	}
}

// Config holds the settings (BF_PUSH_*, cmd/bfserver/settings.go).
type Config struct {
	PublicURL    string // BF_PUSH_NTFY_URL: public origin of ntfy
	InternalURL  string // BF_PUSH_NTFY_INTERNAL_URL: origin for sending; empty: PublicURL
	VAPIDPublic  string // BF_PUSH_VAPID_PUBLIC_KEY
	VAPIDPrivate string // BF_PUSH_VAPID_PRIVATE_KEY
	Subject      string // BF_PUSH_VAPID_SUBJECT
	PlayerHourly int    // BF_PUSH_PLAYER_HOURLY: per player and per hour, except the server category
}

// origin returns an http(s) origin without path, query or user.
func origin(name, s string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(s, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s: http(s) origin without a path expected, not %q", name, s)
	}
	return u, nil
}

// Service is the active module.
type Service struct {
	cfg      Config
	public   *url.URL
	internal *url.URL
	vapid    *VAPID
	db       db.Database
	log      *slog.Logger
	client   *http.Client
	now      func() time.Time
	queue    *queue
	stats    *stats
	inflight atomic.Int64 // sends in progress (Drain)

	mu     sync.Mutex
	hourly map[string][]int64 // recent sends per player (Unix seconds), except server
	paused time.Time          // 429: no send before
}

// New prepares the module; Start launches its workers.
func New(cfg Config, d db.Database, log *slog.Logger) (*Service, error) {
	public, err := origin("BF_PUSH_NTFY_URL", cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	internal := public
	if cfg.InternalURL != "" {
		if internal, err = origin("BF_PUSH_NTFY_INTERNAL_URL", cfg.InternalURL); err != nil {
			return nil, err
		}
	}
	if cfg.VAPIDPublic == "" || cfg.VAPIDPrivate == "" {
		return nil, errors.New("BF_PUSH_VAPID_PUBLIC_KEY and BF_PUSH_VAPID_PRIVATE_KEY: required (bfserver push-keys)")
	}
	vapid, err := NewVAPID(cfg.VAPIDPublic, cfg.VAPIDPrivate, cfg.Subject)
	if err != nil {
		return nil, err
	}
	if cfg.PlayerHourly <= 0 {
		cfg.PlayerHourly = 6
	}
	if log == nil {
		log = slog.Default()
	}
	s := &Service{cfg: cfg, public: public, internal: internal, vapid: vapid, db: d, log: log,
		now: time.Now, queue: newQueue(queueSize), stats: newStats(), hourly: map[string][]int64{}}
	s.client = newClient(internal)
	return s, nil
}

// PublicURL returns the public origin of ntfy.
func (s *Service) PublicURL() *url.URL { return s.public }

// InternalURL returns the origin for sending.
func (s *Service) InternalURL() *url.URL { return s.internal }

// VAPIDPublicKey returns the public key given to the client.
func (s *Service) VAPIDPublicKey() string { return s.vapid.PublicKey() }

// ---------------------------------------------------------------------------------------
// Current module (the game handlers have no injected dependencies).

var (
	currentMu sync.RWMutex
	current   *Service
	inGame    func(userID string) bool
)

// SetService installs the module (nil: disabled).
func SetService(s *Service) {
	currentMu.Lock()
	current = s
	currentMu.Unlock()
}

// Current returns the active module, nil without BF_PUSH.
func Current() *Service {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return current
}

// Enabled reports whether BF_PUSH is active.
func Enabled() bool { return Current() != nil }

// SetInGame sets the check "did the player get a request served less than 2 min ago?"
// (gme.LastActivity, set by main to avoid an import cycle).
func SetInGame(fn func(userID string) bool) {
	currentMu.Lock()
	inGame = fn
	currentMu.Unlock()
}

func isInGame(userID string) bool {
	currentMu.RLock()
	fn := inGame
	currentMu.RUnlock()
	return fn != nil && fn(userID)
}

// RegisterFromInitialize handles the registration carried by an Initialize request of an
// existing player. Does nothing without a module or without a key; an error is logged, never
// returned (Initialize must not fail because of it).
func RegisterFromInitialize(ctx context.Context, d db.Database, userID, body string) {
	s := Current()
	if s == nil || userID == "" {
		return
	}
	raw := TokenFromInitialize(body)
	if raw == "" {
		return
	}
	out, err := Register(ctx, d, userID, raw, s.public, s.now().Unix())
	switch {
	case err != nil:
		s.log.Warn("push: registration rejected", "player", userID, "reason", err.Error())
	case out == Registered:
		s.log.Info("push: player registered", "player", userID)
	case out == Unregistered:
		s.log.Info("push: player unregistered", "player", userID)
	}
}

// ForgetUser erases a player's registration (account transfer); without a module, nothing.
func ForgetUser(ctx context.Context, d db.Database, userID string) {
	if s := Current(); s != nil {
		if err := Forget(ctx, d, userID); err != nil {
			s.log.Warn("push: erasing the registration", "player", userID, "error", err.Error())
		}
	}
}

// ---------------------------------------------------------------------------------------
// Public route /bf/push/config (the patched client reads the VAPID key there before registering).

// ConfigPath is the route of the public key.
const ConfigPath = "/bf/push/config"

// Match implements WebPages.Match.
func (s *Service) Match(path string) bool { return path == ConfigPath }

// ServeWeb implements WebPages.ServeWeb, a stateless response.
func (s *Service) ServeWeb(w http.ResponseWriter, r *http.Request, _ string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// version: the format of this response (1); contract: the newest registration contract the
	// server understands (contract.go), so that a client of contract 2 can fall back to "up1"
	// with a server that does not announce it.
	body, _ := json.Marshal(map[string]any{"vapid": s.vapid.PublicKey(), "version": 1, "contract": LatestContract})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}
