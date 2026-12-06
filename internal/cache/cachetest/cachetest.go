// Package cachetest prepares, for tests, the cache as the oracle loads it: same file layout as
// /src/deploy in docker/phase0/compose.yaml (mst, archive, system, game_content), same config.json
// (data/oracle/config.phase0.json), same startup time.
// The data of data/ and upstream/ are not in git: without them, the tests are skipped.
package cachetest

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/config"
)

// OracleBoot is the startup time of the oracle whose logs and corpus
// (data/corpus/session-20261105-185025.jsonl) serve as reference.
var OracleBoot = time.Date(2026, 11, 5, 18, 48, 53, 0, time.UTC)

// Root returns the root of the repository.
func Root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// Sources of the links of the oracle layout, relative to the root.
var layout = map[string]string{
	"mst":          "data/game/mst-json",
	"archive":      "data/sources/bf-private-server-data/archive",
	"system":       "upstream/bf-private-server/server/deploy/system",
	"game_content": "data/game/assets",
}

// OracleLayout returns a directory (created once per process, kept until the end) that reproduces
// the oracle's /src/deploy, with config.phase0.json copied, and the file read. Skips the test if a
// source is missing.
func OracleLayout(t testing.TB) *config.File {
	t.Helper()
	layoutOnce.Do(func() { layoutFile, layoutSkip, layoutErr = makeLayout() })
	if layoutSkip != "" {
		t.Skip(layoutSkip)
	}
	if layoutErr != nil {
		t.Fatal(layoutErr)
	}
	return layoutFile
}

var (
	layoutOnce sync.Once
	layoutFile *config.File
	layoutSkip string
	layoutErr  error
)

func makeLayout() (*config.File, string, error) {
	root := Root()
	for _, src := range layout {
		if _, err := os.Stat(filepath.Join(root, src)); err != nil {
			return nil, "data missing (" + src + ")", nil
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "data/oracle/config.phase0.json"))
	if err != nil {
		return nil, "oracle config missing (data/oracle/config.phase0.json)", nil
	}
	dir, err := os.MkdirTemp("", "bf-oracle-deploy-")
	if err != nil {
		return nil, "", err
	}
	for name, src := range layout {
		if err := os.Symlink(filepath.Join(root, src), filepath.Join(dir, name)); err != nil {
			return nil, "", err
		}
	}
	path := filepath.Join(dir, "config.phase0.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return nil, "", err
	}
	f, err := config.LoadFile(path)
	return f, "", err
}

// Logs keeps the messages of a slog.Logger, in order.
type Logs struct {
	mu   sync.Mutex
	msgs []string
}

// Logger returns a logger that writes into l.
func (l *Logs) Logger() *slog.Logger { return slog.New(&logsHandler{l: l}) }

// Messages returns the messages received.
func (l *Logs) Messages() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.msgs...)
}

type logsHandler struct{ l *Logs }

func (h *logsHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *logsHandler) Handle(_ context.Context, r slog.Record) error {
	h.l.mu.Lock()
	defer h.l.mu.Unlock()
	h.l.msgs = append(h.l.msgs, r.Message)
	return nil
}
func (h *logsHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logsHandler) WithGroup(string) slog.Handler      { return h }

// Loaded is a cache loaded like the oracle.
type Loaded struct {
	Cache *cache.ServerCache
	File  *config.File
	Logs  []string
}

var (
	once   sync.Once
	loaded *Loaded
	failed error
)

// Load loads (once per test process) the cache on the oracle's data. Skips the test if they are
// missing.
func Load(t testing.TB) *Loaded {
	t.Helper()
	f := OracleLayout(t) // skips without data
	once.Do(func() {
		var logs Logs
		c := cache.New()
		err := c.Setup(f.Server(), cache.Options{
			BaseDir:      f.Dir,
			BindHostname: f.BindHostname(),
			Log:          logs.Logger(),
			Now:          func() time.Time { return OracleBoot },
		})
		if err != nil {
			failed = err
			return
		}
		loaded = &Loaded{Cache: c, File: f, Logs: logs.Messages()}
	})
	if failed != nil {
		t.Fatalf("ServerCache.Setup: %v", failed)
	}
	return loaded
}
