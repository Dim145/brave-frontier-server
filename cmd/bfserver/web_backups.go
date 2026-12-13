package main

// Backups (docs/web/backups.md): the "Backups" module of the web admin (settings, requests and
// history of the bfbackup agent), and the monitor of the backup tables behind the bf_backup_*
// metrics and the dashboard warnings. The monitor starts whenever the server has its database
// (startBackups, called by serve), with or without the web admin.

import (
	"context"
	"log/slog"
	"time"

	"bfserver/internal/backup"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/backups"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		return backups.Module(backups.Config{Engine: d.Engine, Store: backup.NewStore(d.DB, nil), Monitor: backup.Current,
			SQLite: d.Cfg.DBDriver != "postgres", Log: d.Log})
	})
}

// startBackups starts the monitor of the backup tables (read again every 30 s until ctx ends)
// and registers its metrics.
func startBackups(ctx context.Context, d *db.DB, log *slog.Logger) {
	m := backup.NewMonitor(backup.NewStore(d, nil), log)
	m.Register(nil)
	backup.SetCurrent(m)
	go m.Run(ctx)
}

// backupWarnings returns the dashboard warnings of the backups (none before the first reading).
func backupWarnings() []i18n.Msg {
	return backup.Current().Snapshot().Warnings(time.Now().Unix())
}
