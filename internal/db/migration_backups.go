package db

// Backups (12122026_Backups, docs/web/backups.md): the four tables through which the web admin
// and the bfbackup agent (a separate container: pg_dump, restic) talk. The admin writes the
// settings and the requests; the agent takes the requests, writes the runs and its heartbeat.
// The agent reads and writes them with plain SQL through psql: every column has a default, no
// text is NULL, times are Unix seconds and booleans 0/1.
//   - backup_settings: one row (id 1), written by the admin; dest_secret and repo_password are
//     secrets, never shown back by the admin;
//   - backup_requests: "back up now", "test a restore now", "check the destination"; taken_at 0
//     while pending;
//   - backup_runs: the history of the agent's runs (details: a JSON object);
//   - backup_agent: one row (id 1), the agent's heartbeat and the state of the repository.
//
// The ids of backup_requests and backup_runs are INTEGER PRIMARY KEY AUTOINCREMENT: on
// PostgreSQL the translation gives them a BEFORE INSERT trigger (bf_rowid), so an INSERT
// without id, sent as is by psql, gets the next id, and RETURNING id reads it.

// createBackupTables is the 12122026_Backups migration.
func createBackupTables(p *migrationClient) {
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS backup_settings(" +
			"id INTEGER PRIMARY KEY," +
			"enabled INTEGER NOT NULL DEFAULT 0," +
			"dest_kind TEXT NOT NULL DEFAULT ''," +
			"dest_url TEXT NOT NULL DEFAULT ''," +
			"dest_bucket TEXT NOT NULL DEFAULT ''," +
			"dest_path TEXT NOT NULL DEFAULT ''," +
			"dest_region TEXT NOT NULL DEFAULT 'us-east-1'," +
			"dest_bucket_lookup TEXT NOT NULL DEFAULT 'auto'," +
			"dest_user TEXT NOT NULL DEFAULT ''," +
			"dest_secret TEXT NOT NULL DEFAULT ''," +
			"repo_password TEXT NOT NULL DEFAULT ''," +
			"item_database INTEGER NOT NULL DEFAULT 1," +
			"item_overlay INTEGER NOT NULL DEFAULT 1," +
			"item_files INTEGER NOT NULL DEFAULT 0," +
			"interval_s INTEGER NOT NULL DEFAULT 21600," +
			"keep_last INTEGER NOT NULL DEFAULT 8," +
			"keep_daily INTEGER NOT NULL DEFAULT 14," +
			"keep_weekly INTEGER NOT NULL DEFAULT 8," +
			"keep_monthly INTEGER NOT NULL DEFAULT 12," +
			"restore_interval_s INTEGER NOT NULL DEFAULT 604800," +
			"check_percent INTEGER NOT NULL DEFAULT 5," +
			"revision INTEGER NOT NULL DEFAULT 0," +
			"updated_at INTEGER NOT NULL DEFAULT 0," +
			"updated_by INTEGER NOT NULL DEFAULT 0);",
	)
	p.execSqlSync("INSERT INTO backup_settings(id) VALUES (1) ON CONFLICT(id) DO NOTHING;")
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS backup_requests(" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT," +
			"kind TEXT NOT NULL DEFAULT ''," +
			"requested_at INTEGER NOT NULL DEFAULT 0," +
			"requested_by INTEGER NOT NULL DEFAULT 0," +
			"taken_at INTEGER NOT NULL DEFAULT 0," +
			"run_id INTEGER NOT NULL DEFAULT 0);",
	)
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS backup_runs(" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT," +
			"kind TEXT NOT NULL DEFAULT ''," +
			"cause TEXT NOT NULL DEFAULT ''," +
			"started_at INTEGER NOT NULL DEFAULT 0," +
			"finished_at INTEGER NOT NULL DEFAULT 0," +
			"status TEXT NOT NULL DEFAULT ''," +
			"summary TEXT NOT NULL DEFAULT ''," +
			"details TEXT NOT NULL DEFAULT ''," +
			"error TEXT NOT NULL DEFAULT '');",
	)
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS backup_agent(" +
			"id INTEGER PRIMARY KEY," +
			"last_seen INTEGER NOT NULL DEFAULT 0," +
			"version TEXT NOT NULL DEFAULT ''," +
			"tools TEXT NOT NULL DEFAULT ''," +
			"sources TEXT NOT NULL DEFAULT ''," +
			"settings_revision INTEGER NOT NULL DEFAULT 0," +
			"repo_status TEXT NOT NULL DEFAULT 'unknown'," +
			"repo_error TEXT NOT NULL DEFAULT ''," +
			"repo_checked_at INTEGER NOT NULL DEFAULT 0);",
	)
}
