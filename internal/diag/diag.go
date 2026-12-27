// Package diag holds the diagnostics of the admin (docs/web/diagnostics.md): what needs an
// action now, what happened to a player, why a mission or a gate is open, whether a gate or a
// gift campaign is ready, when a change reaches the players. The web admin and the MCP server
// (internal/mcpadmin) call the same functions.
//
// It is a package of its own, not a part of internal/admincore: it reads the overlay, the
// catalog, the rules, the backups and the push relay as well as the database, and admincore is
// imported by some of them.
//
// Every diagnostic only reads. It depends on the state of the server and on the time it is
// given. A result is made of findings: a stable code, a severity, the facts as fields, an
// English sentence and one suggested action. A page translates from the code and the facts;
// the sentence is for the MCP server and the logs.
package diag

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/backup"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/metrics"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/push"
	"bfserver/internal/themes"
	"bfserver/internal/workshop"
)

// Severity is how much a finding presses.
type Severity string

const (
	Urgent Severity = "urgent" // something is broken, or will be at a known date
	Soon   Severity = "soon"   // to do in the coming days
	Info   Severity = "info"   // good to know
)

func (s Severity) rank() int { return slices.Index([]Severity{Urgent, Soon, Info}, s) }

// Time is an instant in Unix seconds, 0 for none. In JSON: RFC 3339, server time zone.
type Time int64

// MarshalJSON writes the instant in the server's time zone.
func (t Time) MarshalJSON() ([]byte, error) {
	if t == 0 {
		return []byte("null"), nil
	}
	return json.Marshal(gme.GameTime(int64(t)).Format(time.RFC3339))
}

// Time returns the instant in the server's time zone.
func (t Time) Time() time.Time { return gme.GameTime(int64(t)) }

// Ref names something of the game or of the admin.
type Ref struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Facts are the facts of a finding, as fields; docs/web/diagnostics.md says which ones each
// code fills. Name and Message can hold text written by players or administrators: data.
type Facts struct {
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name,omitempty"`
	Reason  string   `json:"reason,omitempty"` // a stable word that details the code
	Count   int64    `json:"count,omitempty"`
	Total   int64    `json:"total,omitempty"`
	Factor  float64  `json:"factor,omitempty"`
	Since   Time     `json:"since,omitempty"`
	At      Time     `json:"at,omitempty"`
	Until   Time     `json:"until,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Items   []Ref    `json:"items,omitempty"`
	Message string   `json:"message,omitempty"`
}

// Action is what a finding suggests: a stable id, its English label (a verb first) and the
// admin path that does it, without the admin prefix.
type Action struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

// Finding is a fact worth telling.
type Finding struct {
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Module   string   `json:"module"` // id of the admin module (webadmin.Module.ID)
	Text     string   `json:"text"`
	Facts    Facts    `json:"facts"`
	Action   *Action  `json:"action,omitempty"`
}

// Unchecked is a check that could not run.
type Unchecked struct {
	Check  string `json:"check"`
	Reason string `json:"reason"`
}

// ErrNotFound: the mission, gate, campaign… does not exist. ErrInput: a request that says
// nothing usable. Their text can be shown.
var (
	ErrNotFound = errors.New("not found")
	ErrInput    = errors.New("invalid request")
)

// Config is what the diagnostics read. A nil field takes the server's own source, or, for
// those that say so, leaves the check out.
type Config struct {
	DB   *db.DB
	Core *admincore.Service
	// Overlay: nil, or returning nil: the overlay checks are left out.
	Overlay func() *overlay.Service
	Catalog func() *catalog.Snapshot
	Rules   func() *forge.RulesSnapshot
	Mission func() catalog.MissionLive
	Keys    func() []packets.DungeonKeyMst
	// Featured: the dungeons of the event featured at an instant, open whatever the windows of
	// their dungeon and area (extension X35).
	Featured func(now int64) ([]int32, int64)
	// StandIns is the number of files the server serves with a stand-in, their original still
	// wanted (extension X42). nil: unknown.
	StandIns func() int
	// HasFile reports whether content/<rel> exists; MissingFiles is the number of game files
	// asked for and missing. nil: unknown.
	HasFile      func(rel string) bool
	MissingFiles func() int
	Backup       func() backup.Snapshot
	// PushHealth: whether the notifications are on, and the error of their relay.
	PushHealth func(ctx context.Context) (enabled bool, err error)
	// ClientLacksUnit: the game on the phones does not know this unit.
	ClientLacksUnit func(unit uint32) bool
	// Themes: nil, or returning nil: the weeks carry no seasonal theme.
	Themes func() *themes.Service
	// Workshop: nil, or returning nil: the drafts of the content workshop are left out.
	Workshop func() *workshop.Service
	// Metrics writes the figures of the server (health.go); nil: metrics.Default.Write.
	Metrics func(b *bytes.Buffer)
	// Address: how the players reach the server (setup.go); nil: unknown, the check is left out.
	Address func() Address
	// Started: when the server started (Unix seconds), what is published later waits; 0: unknown.
	Started int64
	Log     *slog.Logger
}

// Service runs the diagnostics.
type Service struct {
	cfg Config

	pushMu sync.Mutex
	pushAt time.Time
	pushOn bool
	pushEr error

	contentMu  sync.Mutex // the dry runs of the drafts (create.go)
	contentKey string
	contentAt  time.Time
	contents   []ContentCheck
}

// New prepares the diagnostics.
func New(cfg Config) *Service {
	if cfg.Core == nil {
		cfg.Core = admincore.New(admincore.Options{DB: cfg.DB, Log: cfg.Log})
	}
	if cfg.Overlay == nil {
		cfg.Overlay = func() *overlay.Service { return nil }
	}
	if cfg.Catalog == nil {
		cfg.Catalog = catalog.Current
	}
	if cfg.Rules == nil {
		cfg.Rules = forge.Rules
	}
	if cfg.Mission == nil {
		cfg.Mission = catalog.ServerMissionLive
	}
	if cfg.Keys == nil {
		cfg.Keys = func() []packets.DungeonKeyMst {
			if c := cache.Instance(); c != nil {
				return c.DungeonKeyMst()
			}
			return nil
		}
	}
	if cfg.Featured == nil {
		cfg.Featured = events.FeaturedDungeons
	}
	if cfg.Backup == nil {
		cfg.Backup = func() backup.Snapshot { return backup.Current().Snapshot() }
	}
	if cfg.PushHealth == nil {
		cfg.PushHealth = func(ctx context.Context) (bool, error) {
			p := push.Current()
			if p == nil {
				return false, nil
			}
			return true, p.Health(ctx)
		}
	}
	if cfg.Themes == nil {
		cfg.Themes = themes.Current
	}
	if cfg.Metrics == nil {
		cfg.Metrics = metrics.Default.Write
	}
	if cfg.ClientLacksUnit == nil {
		cfg.ClientLacksUnit = forge.ClientLacksUnit
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{cfg: cfg}
}

// overlay returns the overlay, nil when it is absent or disabled.
func (s *Service) overlay() *overlay.Service {
	if o := s.cfg.Overlay(); o.Enabled() {
		return o
	}
	return nil
}

// stamp writes an instant in a sentence, server time.
func stamp(t int64) string { return gme.GameTime(t).Format("Mon 2 Jan 2006 15:04 (MST)") }

// span writes a duration in a sentence, in its largest unit.
func span(seconds int64) string {
	switch {
	case seconds >= 2*86400:
		return strconv.FormatInt(seconds/86400, 10) + " days"
	case seconds >= 2*3600:
		return strconv.FormatInt(seconds/3600, 10) + " hours"
	default:
		return count(max(seconds/60, 0), "minute")
	}
}

// count writes a number and its noun: "1 player", "3 players".
func count(n int64, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return strconv.FormatInt(n, 10) + " " + noun
}

func itoa[T ~int | ~int32 | ~int64 | ~uint32](n T) string { return strconv.FormatInt(int64(n), 10) }

// quoted writes a name in a sentence with its id: `"Name" (12)`.
func quoted(name, id string) string {
	if name == "" {
		return id
	}
	return fmt.Sprintf("%q (%s)", name, id)
}

// listed writes at most three names in a sentence.
func listed(names []string) string {
	if len(names) > 3 {
		return strings.Join(names[:3], ", ") + " and " + strconv.Itoa(len(names)-3) + " more"
	}
	return strings.Join(names, ", ")
}

// sortFindings orders by severity, then by date (undated last), then by code and id.
func sortFindings(list []Finding) {
	when := func(f Finding) int64 {
		if f.Facts.At == 0 {
			return 1 << 62
		}
		return int64(f.Facts.At)
	}
	slices.SortStableFunc(list, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Severity.rank(), b.Severity.rank()), cmp.Compare(when(a), when(b)),
			cmp.Compare(a.Code, b.Code), cmp.Compare(a.Facts.ID, b.Facts.ID))
	})
}
