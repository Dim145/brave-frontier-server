package main

// Opening the database according to BF_DB_DRIVER: SQLite (default, like the C++) or
// PostgreSQL (Go extension: the same SQL, translated by internal/db).

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	"bfserver/internal/db"
)

// openDatabase opens the database of registerBeginningAdvice with its settings.
func openDatabase(cfg settings, log *slog.Logger) (*db.DB, error) {
	switch cfg.DBDriver {
	case "sqlite":
		if dir := filepath.Dir(cfg.DBPath); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, err
			}
		}
		return db.Open(cfg.DBPath, db.WithLogger(log))
	case "postgres":
		return db.OpenPostgres(cfg.DatabaseURL, db.WithLogger(log))
	}
	return nil, fmt.Errorf("BF_DB_DRIVER: sqlite or postgres, not %q", cfg.DBDriver)
}

// databaseLabel names the database, for logs, without password.
func databaseLabel(cfg settings) string {
	if cfg.DBDriver == "postgres" {
		return redactURL(cfg.DatabaseURL)
	}
	return cfg.DBPath
}

// redactURL returns the PostgreSQL URL without its password (nor its parameters).
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "postgres"
	}
	user := ""
	if u.User != nil {
		user = u.User.Username() + "@"
	}
	return u.Scheme + "://" + user + u.Host + u.Path
}
