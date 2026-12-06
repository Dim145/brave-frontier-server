package main

// import-sqlite: copies a SQLite database (the oracle's or a Go server's) into the
// PostgreSQL database of DATABASE_URL (docs/postgresql.md).
//
//	bfserver import-sqlite [-replace] file.sqlite
//
// The PostgreSQL schema is migrated first, then all tables are copied (rowid
// included) and the sequences realigned (AUTOINCREMENT counters of sqlite_sequence). An
// already initialized PostgreSQL database is replaced only with -replace. The server must
// not run on the database during the import.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"bfserver/internal/db"
)

func importSQLite() error {
	fs := flag.NewFlagSet("import-sqlite", flag.ContinueOnError)
	replace := fs.Bool("replace", false, "replaces the data of an already initialized PostgreSQL database")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: bfserver import-sqlite [-replace] file.sqlite   (DATABASE_URL: the PostgreSQL database)")
		fs.PrintDefaults()
	}
	if err := fs.Parse(os.Args[2:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("import-sqlite: expected a SQLite file")
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("import-sqlite: DATABASE_URL (PostgreSQL database) required")
	}
	path := fs.Arg(0)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("import-sqlite: %w", err)
	}
	log := newLogger(settings{LogFormat: env("BF_LOG_FORMAT", "text"), LogLevel: env("BF_LOG_LEVEL", "info")})
	d, err := db.OpenPostgres(url, db.WithLogger(log))
	if err != nil {
		return err
	}
	defer d.Close()
	rep, err := db.ImportSQLite(context.Background(), path, d, db.ImportOptions{Replace: *replace, Log: log})
	if err != nil {
		return fmt.Errorf("import-sqlite: %w", err)
	}
	log.Info(fmt.Sprintf("import-sqlite: %s copied into %s: %d table(s), %d row(s)", path, redactURL(url), rep.Tables, rep.Rows))
	return nil
}
