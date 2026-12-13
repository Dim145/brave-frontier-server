package db

// The contract of the backup tables with the bfbackup agent (migration_backups.go,
// docs/web/backups.md): the agent sends its statements as is, through psql on PostgreSQL
// (no translation) or to SQLite. The same statements must work on both, ids included.

import (
	"context"
	"testing"
)

// agentStatements are statements of the agent, in order; want: the first column of the first
// row ("" when the statement returns no row).
var agentStatements = []struct{ sql, want string }{
	{"SELECT enabled, dest_kind, dest_url, dest_bucket, dest_path, dest_region, dest_bucket_lookup, dest_user, dest_secret," +
		" repo_password, item_database, item_overlay, item_files, interval_s, keep_last, keep_daily, keep_weekly," +
		" keep_monthly, restore_interval_s, check_percent, revision FROM backup_settings WHERE id = 1;", "0"},
	{"SELECT dest_region || '/' || dest_bucket_lookup || '/' || interval_s || '/' || restore_interval_s FROM backup_settings WHERE id = 1;",
		"us-east-1/auto/21600/604800"},
	// The admin's request, as the server writes it.
	{"INSERT INTO backup_requests (kind, requested_at, requested_by) VALUES ('backup', 100, 1);", ""},
	{"UPDATE backup_requests SET taken_at = 200 WHERE taken_at = 0 RETURNING id, kind;", "1"},
	{"UPDATE backup_requests SET taken_at = 201 WHERE taken_at = 0 RETURNING id, kind;", ""},
	{"INSERT INTO backup_runs (kind, cause, started_at, status) VALUES ('backup', 'manual', 200, 'running') RETURNING id;", "1"},
	{"UPDATE backup_requests SET run_id = 1 WHERE id = 1;", ""},
	{"INSERT INTO backup_runs (kind, cause, started_at, status) VALUES ('restore_test', 'schedule', 210, 'running') RETURNING id;", "2"},
	{"UPDATE backup_runs SET finished_at = 230, status = 'ok', summary = 'database 12.3 MB', details = '{\"items\": {}}' WHERE id = 1;", ""},
	// At startup: its own running rows are interrupted.
	{"UPDATE backup_runs SET status = 'error', error = 'interrupted (agent restarted)', finished_at = 300 WHERE status = 'running';", ""},
	{"SELECT status || ':' || error FROM backup_runs WHERE id = 2;", "error:interrupted (agent restarted)"},
	{"SELECT cause FROM backup_runs WHERE id = 1;", "manual"},
	// The 1000 most recent rows are kept; the ids never go back.
	{"DELETE FROM backup_runs WHERE id NOT IN (SELECT id FROM backup_runs ORDER BY id DESC LIMIT 1000);", ""},
	{"DELETE FROM backup_runs;", ""},
	{"INSERT INTO backup_runs (kind, cause, started_at, status) VALUES ('repo_check', 'manual', 400, 'running') RETURNING id;", "3"},
	// The heartbeat, twice.
	{"INSERT INTO backup_agent (id, last_seen, version, tools, sources, settings_revision, repo_status, repo_error, repo_checked_at)" +
		" VALUES (1, 300, '1', 'restic 0.18.1', 'database: postgres', 0, 'unknown', '', 0) ON CONFLICT (id) DO UPDATE SET" +
		" last_seen = excluded.last_seen, version = excluded.version, tools = excluded.tools, sources = excluded.sources," +
		" settings_revision = excluded.settings_revision, repo_status = excluded.repo_status, repo_error = excluded.repo_error," +
		" repo_checked_at = excluded.repo_checked_at;", ""},
	{"INSERT INTO backup_agent (id, last_seen, version, tools, sources, settings_revision, repo_status, repo_error, repo_checked_at)" +
		" VALUES (1, 330, '1', 'restic 0.18.1', 'database: postgres', 1, 'ok', '', 330) ON CONFLICT (id) DO UPDATE SET" +
		" last_seen = excluded.last_seen, version = excluded.version, tools = excluded.tools, sources = excluded.sources," +
		" settings_revision = excluded.settings_revision, repo_status = excluded.repo_status, repo_error = excluded.repo_error," +
		" repo_checked_at = excluded.repo_checked_at;", ""},
	{"SELECT last_seen || '/' || repo_status || '/' || settings_revision FROM backup_agent WHERE id = 1;", "330/ok/1"},
	{"SELECT COUNT(*) FROM backup_agent;", "1"},
}

func checkAgentStatements(t *testing.T, run func(sql string) (string, error)) {
	t.Helper()
	for _, s := range agentStatements {
		got, err := run(s.sql)
		if err != nil {
			t.Fatalf("%s: %v", s.sql, err)
		}
		if got != s.want {
			t.Errorf("%s: %q, want %q", s.sql, got, s.want)
		}
	}
}

// TestBackupContract: the statements of the agent on SQLite.
func TestBackupContract(t *testing.T) {
	d := migratedTest(t)
	checkAgentStatements(t, func(sql string) (string, error) {
		res, err := d.Exec(context.Background(), sql)
		if err != nil || res.Empty() {
			return "", err
		}
		return res.At(0).At(0).String(), nil
	})
}

// TestPostgresBackupContract: the same statements sent as is to PostgreSQL, as psql does.
func TestPostgresBackupContract(t *testing.T) {
	d := migratedPgTest(t)
	pc := pgConn(d)
	checkAgentStatements(t, func(sql string) (string, error) {
		res, err := pc.run(sql)
		if err != nil || len(res) == 0 || len(res[0].rows) == 0 {
			return "", err
		}
		return string(res[0].rows[0][0]), nil
	})
}
