package main

// export-content and import-content: the admin contents that live in the database
// (page texts, bounties, gift campaigns, shop), without any player or user data, to
// carry them over to a new database (internal/contentexport, docs/operations.md § 8).
//
//	docker compose exec -T bfserver /bfserver export-content - > content.json
//	docker compose exec -T bfserver /bfserver import-content - < content.json
//
// "-": standard output or input (the image has neither a shell nor a safe writable folder).
// The export only reads; it refuses to overwrite an existing file. The import requires a
// migrated database (the server started once) whose content tables are empty, and writes
// everything in one transaction, with one line in the audit log (actor_kind=cli). The
// database is the one of the server's variables (BF_DB_DRIVER, BF_DB_PATH, DATABASE_URL).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/contentexport"
	"bfserver/internal/db"
	"bfserver/internal/forge"
)

// contentsArgs returns the command's file, the server's database and its name (without
// password). The log goes to standard error: standard output may carry the file.
func contentsArgs(name, dash string) (path, label string, d *db.DB, err error) {
	if len(os.Args) != 3 || strings.TrimSpace(os.Args[2]) == "" {
		return "", "", nil, fmt.Errorf("usage: bfserver %s <file>   (\"-\": %s)", name, dash)
	}
	cfg, err := loadSettings()
	if err != nil {
		return "", "", nil, err
	}
	// SQLite creates a missing file: a database not found is an error, not a new database.
	if cfg.DBDriver == "sqlite" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			return "", "", nil, fmt.Errorf("%s: SQLite database not found (%s): check BF_DB_PATH, or start the server once", name, cfg.DBPath)
		}
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	audit.SetLogger(log)
	d, err = openDatabase(cfg, log)
	if err != nil {
		return "", "", nil, err
	}
	return os.Args[2], databaseLabel(cfg), d, nil
}

func exportContents() error {
	path, label, d, err := contentsArgs("export-content", "standard output")
	if err != nil {
		return err
	}
	defer d.Close()
	// An existing file is never overwritten: checked before reading the database.
	if path != "-" {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("export-content: %s already exists; choose another name", path)
		}
	}
	doc, rep, err := contentexport.Export(context.Background(), d, contentexport.Options{Commit: forge.ServerCommit()})
	if err != nil {
		return fmt.Errorf("export-content: %w", err)
	}
	data, err := contentexport.Encode(doc)
	if err != nil {
		return fmt.Errorf("export-content: %w", err)
	}
	out := io.Writer(os.Stdout)
	if path == "-" {
		if _, err := os.Stdout.Write(data); err != nil {
			return err
		}
		out = os.Stderr
	} else if err := writeNew(path, data); err != nil {
		return fmt.Errorf("export-content: %w", err)
	}
	fmt.Fprintf(out, "Contents exported from %s: %s.\n", label, rep.Summary())
	for _, n := range rep.Notes {
		fmt.Fprintln(out, "  - "+n)
	}
	if path != "-" {
		fmt.Fprintf(out, "File: %s (%d bytes).\n", path, len(data))
	}
	return nil
}

// writeNew writes a new file (never an existing one); it is deleted if the write fails.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func importContents() error {
	path, label, d, err := contentsArgs("import-content", "standard input")
	if err != nil {
		return err
	}
	defer d.Close()
	in := io.Reader(os.Stdin)
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("import-content: %w", err)
		}
		defer f.Close()
		in = f
	}
	// MaxSize + 1 bytes at most: Decode rejects a bigger file.
	data, err := io.ReadAll(io.LimitReader(in, contentexport.MaxSize+1))
	if err != nil {
		return fmt.Errorf("import-content: %w", err)
	}
	rep, err := contentexport.Import(context.Background(), d, data, contentexport.Options{})
	var refused *contentexport.Error
	switch {
	case errors.As(err, &refused):
		return fmt.Errorf("import-content: rejected: %s", refused.Msg)
	case err != nil:
		return fmt.Errorf("import-content: %w (nothing was written)", err)
	}
	fmt.Printf("Contents imported into %s: %s.\n", label, rep.Summary())
	fmt.Println("Restart the server: it clears the caches of the public site and of the in-game pages.")
	return nil
}
