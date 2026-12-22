package db

// Restart requests of the web admin (docs/web/overlay.md § "Going live"): an account that cannot
// restart the server asks an owner to put its changes live. state: 'pending', 'done' (the server
// was restarted), 'declined' or 'withdrawn'.

// createRestartRequests runs 22122026_RestartRequests.
func createRestartRequests(p *migrationClient) {
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS admin_restart_requests(" +
			"id INTEGER PRIMARY KEY," +
			"created_at INTEGER NOT NULL," +
			"created_by INTEGER NOT NULL DEFAULT 0," +
			"created_login TEXT NOT NULL DEFAULT ''," +
			"note TEXT NOT NULL DEFAULT ''," +
			"state TEXT NOT NULL DEFAULT 'pending'," +
			"decided_at INTEGER NOT NULL DEFAULT 0," +
			"decided_login TEXT NOT NULL DEFAULT ''," +
			"reason TEXT NOT NULL DEFAULT '');",
	)
	p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_restart_requests_state ON admin_restart_requests(state, created_at);")
}
