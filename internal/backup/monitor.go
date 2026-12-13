package backup

// The state of the backups, read again from the tables every 30 seconds by a goroutine
// (Monitor): the metrics (bf_backup_*) and the dashboard read this copy, never the database
// at scrape time.

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/i18n"
	"bfserver/internal/metrics"
)

// RefreshEvery is the time between two readings of the tables.
const RefreshEvery = 30 * time.Second

// AgentStaleAfter is the time after which an agent that wrote no heartbeat is "not seen".
const AgentStaleAfter = 10 * 60

// Snapshot is the state of the backups at one instant.
type Snapshot struct {
	// Read: the state was read (false before the first reading, or if it failed).
	Read   bool
	ReadAt int64
	// Settings: without their secrets (Redacted).
	Settings Settings
	Agent    Agent
	// The latest finished runs (ID 0: none).
	LastBackup         Run
	LastBackupFailure  Run
	LastRestore        Run
	LastRestoreFailure Run
	// From the details of LastBackup and LastRestore: the size of the database, the players
	// found by the restore test.
	LastDatabaseBytes int64
	LastRestoreUsers  int64
	Pending           []Request
}

// Read reads the state of the backups.
func (s *Store) Read(ctx context.Context) (Snapshot, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{Read: true, ReadAt: s.now().Unix(), Settings: st.Redacted()}
	if out.Agent, err = s.Agent(ctx); err != nil {
		return Snapshot{}, err
	}
	for _, q := range []struct {
		kind, status string
		dst          *Run
	}{
		{KindBackup, StatusOK, &out.LastBackup}, {KindBackup, StatusError, &out.LastBackupFailure},
		{KindRestoreTest, StatusOK, &out.LastRestore}, {KindRestoreTest, StatusError, &out.LastRestoreFailure},
	} {
		if *q.dst, _, err = s.LastRun(ctx, q.kind, q.status); err != nil {
			return Snapshot{}, err
		}
	}
	if it, ok := out.LastBackup.Parsed().Item("database"); ok {
		out.LastDatabaseBytes = it.Bytes
	}
	if d := out.LastRestore.Parsed().Database; d != nil {
		out.LastRestoreUsers = d.Users
	}
	if out.Pending, err = s.Pending(ctx); err != nil {
		return Snapshot{}, err
	}
	return out, nil
}

// AgentSeen reports whether the agent wrote its heartbeat less than AgentStaleAfter ago.
func (s Snapshot) AgentSeen(now int64) bool {
	return s.Agent.Seen && s.Agent.LastSeen > 0 && now-s.Agent.LastSeen < AgentStaleAfter
}

// BackupLate reports whether backups are enabled and the last successful backup (or, without
// one, the save that enabled them) is older than twice the interval.
func (s Snapshot) BackupLate(now int64) bool {
	if !s.Settings.Enabled || s.Settings.IntervalS <= 0 {
		return false
	}
	ref := s.LastBackup.FinishedAt
	if ref == 0 {
		ref = s.Settings.UpdatedAt
	}
	return now-ref > 2*s.Settings.IntervalS
}

// Warnings returns the warnings of the dashboard: backups enabled, and the last successful
// backup too old, or the agent not seen for 10 minutes.
func (s Snapshot) Warnings(now int64) []i18n.Msg {
	if !s.Read || !s.Settings.Enabled {
		return nil
	}
	var out []i18n.Msg
	switch {
	case !s.Agent.Seen || s.Agent.LastSeen == 0:
		out = append(out, tr.N("Backups are enabled, but no bfbackup agent has ever connected: deploy the bfbackup service (docs/operations.md)."))
	case !s.AgentSeen(now):
		out = append(out, tr.M("Backups: the bfbackup agent has not been seen for %d minutes.", (now-s.Agent.LastSeen)/60))
	}
	if s.BackupLate(now) {
		if s.LastBackup.ID == 0 {
			out = append(out, tr.M("Backups: no successful backup yet, %d hours after they were enabled.", (now-s.Settings.UpdatedAt)/3600))
		} else {
			out = append(out, tr.M("Backups: the last successful backup is %d hours old (interval: %d hours).",
				(now-s.LastBackup.FinishedAt)/3600, s.Settings.IntervalS/3600))
		}
	}
	return out
}

// Monitor keeps the latest Snapshot, read again every RefreshEvery.
type Monitor struct {
	store *Store
	log   *slog.Logger
	snap  atomic.Pointer[Snapshot]
	kick  chan struct{}
	once  sync.Once
}

// NewMonitor returns the monitor of a store; log nil: slog.Default.
func NewMonitor(store *Store, log *slog.Logger) *Monitor {
	if log == nil {
		log = slog.Default()
	}
	return &Monitor{store: store, log: log, kick: make(chan struct{}, 1)}
}

// Snapshot returns the latest state read (Read false: none yet).
func (m *Monitor) Snapshot() Snapshot {
	if m == nil {
		return Snapshot{}
	}
	if s := m.snap.Load(); s != nil {
		return *s
	}
	return Snapshot{}
}

// Refresh reads the state now. On an error, the previous state is kept.
func (m *Monitor) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s, err := m.store.Read(ctx)
	if err != nil {
		return err
	}
	m.snap.Store(&s)
	return nil
}

// Kick asks for a reading without waiting for the next tick (after a save or a request).
func (m *Monitor) Kick() {
	if m == nil {
		return
	}
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// Run reads the state at once, then every RefreshEvery and on each Kick, until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	failing := false
	read := func() {
		if err := m.Refresh(ctx); err != nil {
			if !failing && ctx.Err() == nil {
				m.log.Warn("backups: reading the backup tables", "error", err)
			}
			failing = true
			return
		}
		failing = false
	}
	read()
	t := time.NewTicker(RefreshEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			read()
		case <-m.kick:
			read()
		}
	}
}

// Register registers the bf_backup_* gauges with a registry (nil: metrics.Default). They
// read the latest state; 0 when there is none.
func (m *Monitor) Register(reg *metrics.Registry) {
	if reg == nil {
		reg = metrics.Default
	}
	m.once.Do(func() {
		gauge := func(name, help string, fn func(Snapshot) int64) {
			reg.RegisterGauge(name, help, func() float64 { return float64(fn(m.Snapshot())) })
		}
		gauge("bf_backup_enabled", "Backups: 1 if enabled in the admin.",
			func(s Snapshot) int64 { return b2i(s.Settings.Enabled) })
		gauge("bf_backup_interval_seconds", "Backups: time between two scheduled backups.",
			func(s Snapshot) int64 { return s.Settings.IntervalS })
		gauge("bf_backup_restore_test_interval_seconds", "Backups: time between two scheduled restore tests.",
			func(s Snapshot) int64 { return s.Settings.RestoreIntervalS })
		gauge("bf_backup_agent_last_seen_timestamp_seconds", "Backups: last heartbeat of the bfbackup agent (0: never).",
			func(s Snapshot) int64 { return s.Agent.LastSeen })
		gauge("bf_backup_last_success_timestamp_seconds", "Backups: end of the latest successful backup (0: none).",
			func(s Snapshot) int64 { return s.LastBackup.FinishedAt })
		gauge("bf_backup_last_failure_timestamp_seconds", "Backups: end of the latest failed backup (0: none).",
			func(s Snapshot) int64 { return s.LastBackupFailure.FinishedAt })
		gauge("bf_backup_last_database_bytes", "Backups: size of the database in the latest successful backup.",
			func(s Snapshot) int64 { return s.LastDatabaseBytes })
		gauge("bf_backup_restore_test_last_success_timestamp_seconds", "Backups: end of the latest successful restore test (0: none).",
			func(s Snapshot) int64 { return s.LastRestore.FinishedAt })
		gauge("bf_backup_restore_test_last_failure_timestamp_seconds", "Backups: end of the latest failed restore test (0: none).",
			func(s Snapshot) int64 { return s.LastRestoreFailure.FinishedAt })
		gauge("bf_backup_restore_test_last_users", "Backups: players found in the database of the latest successful restore test.",
			func(s Snapshot) int64 { return s.LastRestoreUsers })
	})
}

// current is the monitor of the server (SetCurrent), read by the admin module and the
// dashboard.
var current atomic.Pointer[Monitor]

// SetCurrent sets the monitor of the server.
func SetCurrent(m *Monitor) { current.Store(m) }

// Current returns the monitor of the server, nil if none.
func Current() *Monitor { return current.Load() }
