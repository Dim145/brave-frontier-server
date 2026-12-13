// Package catalog is the game's read model for the web interface (Go extension, batch W2,
// docs/web/catalog.md): units, items, missions (areas and dungeons), gates with their
// pools and rates, rail tiles, rotation events, and what is active at a given date
// (Snapshot.At, Snapshot.Week).
//
// A snapshot (Snapshot) is immutable. It is built on the first read (Current), from the
// data the server loaded at startup (MST cache, archives, rotations), then replaced in one
// piece (Refresh, Set): a reader keeps the one it has. What changes live (rules.json,
// news/posts.json) is reread at the time of the question, by the game's functions (Live).
// The catalog writes nothing and changes no game response: it calls the same pure
// functions as the handlers.
//
// Images are given as paths relative to the content/ directory ("gacha/x.png"); the caller
// only uses them if the file exists (internal/content, Store.Has).
//
// Later batches add their files to this package (missions_*.go, summon_*.go, events_*.go,
// units_sources.go) without modifying these ones.
package catalog

import (
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Snapshot is a snapshot of the catalog.
type Snapshot struct {
	built time.Time

	units   []Unit
	unitIdx map[int32]int

	items   []Item
	itemIdx map[int32]int

	areas      []Area
	areaIdx    map[int32]int
	dungeons   []Dungeon
	dungeonIdx map[int32]int
	missions   []Mission
	missionIdx map[int32]int

	gates   []Gate
	gateIdx map[int32]int
	tiles   []Tile
	// tutorialGate is the tutorial gate, hidden as the game hides it (0: none).
	tutorialGate int32

	rotation Rotation

	events    []Event
	eventInfo EventRotation
	tokens    map[int32]string

	loginCampaign LoginCampaign

	altArts map[int32][]AltArtOffer // by species (alt_arts.go)

	live Live
}

// Counts is the size of the catalog.
type Counts struct {
	Units, Items, Areas, Dungeons, Missions, Gates, Tiles, Events int
}

// Counts returns how many entities of each kind.
func (s *Snapshot) Counts() Counts {
	return Counts{Units: len(s.units), Items: len(s.items), Areas: len(s.areas), Dungeons: len(s.dungeons),
		Missions: len(s.missions), Gates: len(s.gates), Tiles: len(s.tiles), Events: len(s.events)}
}

// Built returns the build time.
func (s *Snapshot) Built() time.Time { return s.built }

// Build builds a snapshot from src.
func Build(src Sources) *Snapshot {
	now := time.Now
	if src.Now != nil {
		now = src.Now
	}
	s := &Snapshot{built: now(), live: src.Live}
	s.live.fill()
	s.buildUnits(src)
	s.buildItems(src)
	s.buildMissions(src)
	s.buildGates(src)
	s.buildEvents(src)
	s.buildAltArts(src)
	s.loginCampaign = src.LoginCampaign
	return s
}

var (
	current atomic.Pointer[Snapshot]
	buildMu sync.Mutex
	// sourceFunc is where Current's snapshot comes from (ServerSources outside tests).
	sourceFunc atomic.Pointer[func() Sources]
)

// Current returns the snapshot in service, built on the first read from the server's data
// (ServerSources).
func Current() *Snapshot {
	if s := current.Load(); s != nil {
		return s
	}
	buildMu.Lock()
	defer buildMu.Unlock()
	if s := current.Load(); s != nil {
		return s
	}
	s := Build(sources())
	current.Store(s)
	return s
}

// Refresh rebuilds the snapshot from the server's data and puts it in service in one piece.
// log (optional) receives a summary line.
func Refresh(log *slog.Logger) *Snapshot {
	buildMu.Lock()
	defer buildMu.Unlock()
	start := time.Now()
	s := Build(sources())
	current.Store(s)
	if log != nil {
		c := s.Counts()
		log.Info("catalog", "units", c.Units, "items", c.Items, "missions", c.Missions, "gates", c.Gates,
			"tiles", c.Tiles, "events", c.Events, "duration", time.Since(start).Round(time.Millisecond))
	}
	return s
}

// Set puts s in service (tests, or a snapshot built elsewhere).
func Set(s *Snapshot) { current.Store(s) }

// Ready reports whether a snapshot is in service (without building it, unlike Current).
func Ready() bool { return current.Load() != nil }

// SetSources sets where Current and Refresh take their data from (nil: ServerSources).
func SetSources(f func() Sources) {
	if f == nil {
		sourceFunc.Store(nil)
		return
	}
	sourceFunc.Store(&f)
}

func sources() Sources {
	if f := sourceFunc.Load(); f != nil {
		return (*f)()
	}
	return ServerSources()
}

// sortedKeys returns the keys of a map, sorted (stable iteration).
func sortedKeys[V any](m map[int32]V) []int32 {
	keys := make([]int32, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}
