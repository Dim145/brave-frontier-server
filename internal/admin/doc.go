// Package admin is the operations listener of the server (BF_ADMIN_LISTEN), separate from
// the game port. It serves:
//
//	GET /metrics   Prometheus metrics (no token: internal network only)
//	GET /healthz   200 "ok" if the database responds
//	/admin/...     JSON admin API, token "Authorization: Bearer …"
//	               (BF_ADMIN_TOKEN); with no token configured, /admin/ returns 404
//
// Self-contained: the package only imports the game libraries (db, admincore, gme, summon,
// metrics, playeraccount), never the game's HTTP server nor cmd/bfserver.
//
// The operations themselves live in internal/admincore (batch W2), shared with the web
// interface: this package decodes the requests, hands them to admincore and returns its
// JSON responses, routes and responses unchanged. All SQL is in the SQLite dialect, through
// the internal/db API (translated for PostgreSQL at runtime).
//
// Every write goes through a transaction (db.RunInTx) that starts by taking the write lock
// like a game request (gme.KTakeWriteLock) and writes its audit line in the database
// (admin_audit_log, actor "token": token fingerprint, X-Admin-Actor header, address) in the
// same transaction; a rejection is audited too. The log line "admin: write" (slog)
// remains, for log collectors: who, what, which player, which values.
package admin
