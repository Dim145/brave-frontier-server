package diag

// Whether the server can be rebuilt from its backups, in one sentence.

import (
	"strings"
	"time"

	"bfserver/internal/backup"
)

// BackupState is the verdict on the backups.
type BackupState struct {
	At Time `json:"at"`
	// Verdict is the finding that decides: backup.ok, backup.disabled, backup.no_destination,
	// backup.failed, backup.agent_missing, backup.agent_silent, backup.late, backup.none_yet or
	// backup.unknown. Healthy: nothing to do.
	Verdict Finding `json:"verdict"`
	Healthy bool    `json:"healthy"`
	// Last is the end of the last good backup, Next when the agent starts the next one (0:
	// unknown, or none will run), LastTest the last successful restore test.
	Last     Time `json:"last"`
	Next     Time `json:"next"`
	LastTest Time `json:"last_restore_test"`
	// Contains are the items of the last good backup: database, overlay, files. Missing are the
	// ones the settings leave out.
	Contains []string `json:"contains"`
	Missing  []string `json:"left_out,omitempty"`
}

// backupRetry is how soon the agent tries again after a failure (BF_BACKUP_RETRY, its default).
const backupRetry = 900

// backupItems are the items a backup can hold.
var backupItems = []string{"database", "overlay", "files"}

// BackupState returns the verdict at instant at.
func (s *Service) BackupState(at time.Time) BackupState {
	return BackupStateOf(s.cfg.Backup(), at.Unix())
}

// BackupStateOf returns the verdict on a state of the backups.
func BackupStateOf(b backup.Snapshot, now int64) BackupState {
	out := BackupState{At: Time(now), Last: Time(b.LastBackup.FinishedAt), LastTest: Time(b.LastRestore.FinishedAt), Contains: []string{}}
	settings, do := &Action{"open_backup_settings", "Set the backups", "/backups/settings"}, &Action{"open_backups", "Back up now", "/backups"}
	f := Finding{Severity: Info, Module: "backups", Facts: Facts{Since: out.Last}}
	for _, it := range b.LastBackup.Parsed().Items {
		out.Contains = append(out.Contains, it.Name)
	}
	if b.LastBackup.ID != 0 && len(out.Contains) == 0 {
		out.Contains = append(out.Contains, b.Settings.Items()...)
	}
	for _, it := range backupItems {
		if !strings.Contains(" "+strings.Join(b.Settings.Items(), " ")+" ", " "+it+" ") {
			out.Missing = append(out.Missing, it)
		}
	}
	failed := b.LastBackupFailure.ID != 0 && b.LastBackupFailure.FinishedAt > b.LastBackup.FinishedAt
	old := "There is no backup of this server."
	if out.Last != 0 {
		old = "The last good backup is " + span(now-int64(out.Last)) + " old."
	}
	switch {
	case !b.Read:
		f.Code, f.Severity, f.Text = "backup.unknown", Soon, "The state of the backups could not be read."
	case !b.Settings.Configured():
		f.Code, f.Severity, f.Text, f.Action = "backup.no_destination", Soon, "Nothing is backed up: no destination is chosen.", settings
	case !b.Settings.Enabled:
		f.Code, f.Severity, f.Text, f.Action = "backup.disabled", Soon, "Backups are switched off. "+old, settings
	case !b.Agent.Seen || b.Agent.LastSeen == 0:
		f.Code, f.Severity, f.Text = "backup.agent_missing", Soon, "Backups are on, but the backup agent has never connected: nothing is saved. Start the bfbackup service (docs/operations.md)."
	case failed:
		f.Code, f.Severity, f.Action = "backup.failed", Urgent, do
		// The error text stays on the "Backups" page (configuration permission): it can name the
		// destination, and this verdict is read with less (home page, MCP scope server.read).
		f.Facts.At, f.Facts.ID = Time(b.LastBackupFailure.FinishedAt), itoa(b.LastBackupFailure.ID)
		f.Text = "The last backup failed on " + stamp(b.LastBackupFailure.FinishedAt) + ". " + old + " The \"Backups\" page of the admin gives the error."
	case !b.AgentSeen(now):
		f.Code, f.Severity, f.Facts.At = "backup.agent_silent", Soon, Time(b.Agent.LastSeen)
		f.Text = "The backup agent has not answered since " + stamp(b.Agent.LastSeen) + ": no backup will run. " + old
	case b.BackupLate(now):
		f.Code, f.Severity, f.Text, f.Action = "backup.late", Soon, "Backups are late. "+old, do
	case out.Last == 0:
		f.Code, f.Severity, f.Text, f.Action = "backup.none_yet", Soon, "Backups are on; the first one has not finished yet.", do
	default:
		f.Code, out.Healthy = "backup.ok", true
		f.Text = "The last backup is from " + stamp(int64(out.Last)) + " and contains: " + strings.Join(out.Contains, ", ") + "."
	}
	if b.Settings.Enabled && b.Settings.Configured() && b.AgentSeen(now) && b.Settings.IntervalS > 0 {
		// The agent counts from the start of the latest run, and tries again sooner after a failure.
		started, wait := b.LastBackup.StartedAt, b.Settings.IntervalS
		if failed {
			started, wait = b.LastBackupFailure.StartedAt, min(wait, backupRetry)
		}
		out.Next = Time(max(started+wait, now))
	}
	out.Verdict = f
	return out
}
