// Package overlay is the balance overlay (BF_BALANCE_ROOT) as seen by the web admin (Go
// extension, batch W3, docs/web/overlay.md): registry of files (plan, appendix C), state of
// each (present, applied, pending restart, rejected, modified outside the admin), dry-run
// validation on the complete proposed state, diffs, atomic write with optimistic concurrency,
// versions (admin_overlay_versions) and revert to a version, import and export, "waiting for a
// restart" state and controlled restart.
//
// Files go through internal/storage (disk or S3 bucket), checks through the dry-run validators
// of the game packages, with the same verdict as their loaders. The server reloads the files
// live itself; nothing here changes a game response.
package overlay

import (
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/storage"
)

// Config is what the overlay reads from the server.
type Config struct {
	// Root: BF_BALANCE_ROOT resolved ("": overlay disabled, nothing is read or written).
	Root string
	// MstRoot, ArchiveRoot: mst_root and archive_root resolved (tables and archives of the
	// image, under the overlay).
	MstRoot     string
	ArchiveRoot string
	DB          *db.DB
	Log         *slog.Logger
	// Now: the clock (tests); nil: time.Now.
	Now func() time.Time
	// Restart: shuts the server down cleanly so that it is restarted (BF_WEB_RESTART); nil:
	// restart disabled.
	Restart func() error
	// Sessions: the live game sessions (shown before a restart).
	Sessions func() int
	// Commit: the server's commit (export envelope).
	Commit string
}

// Service is the overlay.
type Service struct {
	cfg Config
	log *slog.Logger

	// write: one write (or one import) at a time.
	write sync.Mutex

	// boot: the hash at startup of each file read at startup ("": absent), taken when the
	// service is created, just after startup.
	bootMu sync.Mutex
	boot   map[string]string

	bases baseCache

	// list: the hashes and verdicts of List, kept per file (listcache.go).
	list listCache

	sectionsMu sync.RWMutex
	sections   map[string]RecordSection

	restarting sync.Once

	// drafts: the dry runs that can still be scheduled (extension X31, schedule.go).
	drafts draftStore
}

// New prepares the overlay and takes the hashes of the files read at startup.
func New(cfg Config) *Service {
	s := &Service{cfg: cfg, log: cfg.Log, sections: map[string]RecordSection{}}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.boot = s.scanBoot()
	return s
}

// Enabled reports whether the overlay is defined (BF_BALANCE_ROOT).
func (s *Service) Enabled() bool { return s != nil && s.cfg.Root != "" }

// Root returns BF_BALANCE_ROOT resolved.
func (s *Service) Root() string { return s.cfg.Root }

// MstRoot, ArchiveRoot return the tables and archives of the image (mst_root, archive_root).
func (s *Service) MstRoot() string     { return s.cfg.MstRoot }
func (s *Service) ArchiveRoot() string { return s.cfg.ArchiveRoot }

// RestartEnabled reports whether the controlled restart is allowed (BF_WEB_RESTART).
func (s *Service) RestartEnabled() bool { return s != nil && s.cfg.Restart != nil }

// GameSessions returns the live game sessions.
func (s *Service) GameSessions() int {
	if s.cfg.Sessions == nil {
		return 0
	}
	return s.cfg.Sessions()
}

func (s *Service) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now()
	}
	return time.Now()
}

// abs returns the path of the file p (relative, clean) under the overlay.
func (s *Service) abs(p string) string { return filepath.Join(s.cfg.Root, filepath.FromSlash(p)) }

// readFile returns the content of p, or false if it does not exist.
func (s *Service) readFile(p string) ([]byte, bool, error) {
	if !s.Enabled() {
		return nil, false, nil
	}
	b, err := storage.ReadFile(s.abs(p))
	if old, ok := legacyPath(p); ok && errors.Is(err, fs.ErrNotExist) {
		b, err = storage.ReadFile(s.abs(old)) // written under its old name, before 2026-12-06
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

// removeFile removes the overlay file p and, if its name changed, the file under its old name
// (legacyPaths): a deletion removes the file where it is. fs.ErrNotExist if neither was there.
func (s *Service) removeFile(p string) error {
	err := storage.Remove(s.abs(p))
	old, ok := legacyPath(p)
	if !ok {
		return err
	}
	errOld := storage.Remove(s.abs(old))
	if errOld != nil && !errors.Is(errOld, fs.ErrNotExist) {
		return errOld
	}
	if errors.Is(err, fs.ErrNotExist) {
		return errOld // nil if the old one was removed
	}
	return err
}

// ReadFile returns the current content of the overlay file p; false if it does not exist.
func (s *Service) ReadFile(p string) ([]byte, bool, error) {
	clean, err := CleanPath(p)
	if err != nil {
		return nil, false, err
	}
	return s.readFile(clean)
}

// files returns the files present under the overlay (relative paths, sorted), excluding hidden
// files and directories.
func (s *Service) files() ([]string, error) {
	ls, err := s.scan()
	return ls.paths, err
}

// scanBoot returns the hashes of the files read at startup that are present now.
func (s *Service) scanBoot() map[string]string {
	out := map[string]string{}
	paths, err := s.files()
	if err != nil {
		s.log.Warn("overlay: list impossible at startup", "error", err)
		return out
	}
	for _, p := range paths {
		spec, ok := Lookup(p)
		if !ok || spec.Kind.Apply != ApplyBoot {
			continue
		}
		if b, present, err := s.readFile(p); err == nil && present {
			out[p] = sha(b)
		}
	}
	return out
}

// bootSHA returns the hash of p at startup ("": absent then).
func (s *Service) bootSHA(p string) string {
	s.bootMu.Lock()
	defer s.bootMu.Unlock()
	return s.boot[p]
}
