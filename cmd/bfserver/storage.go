package main

// Storage of the game files (content, MST, archives, system, balance) according to
// BF_STORAGE: local disk (default) or S3 (internal/storage, docs/s3.md).
//
// In s3, BF_BASE_DIR (/data) designates the bucket root (BF_S3_PREFIX included): any server
// path under /data is a bucket key (/data/mst/x.json: mst/x.json), the others stay on the
// container's disk. The SQLite database (BF_DB_PATH) never goes through it: SQLite opens
// its file itself.

import (
	"context"
	"fmt"
	"log/slog"

	"bfserver/internal/storage"
)

// setupStorage prepares the storage before any file is read.
func setupStorage(cfg settings, log *slog.Logger) error {
	switch cfg.Storage {
	case "local":
		storage.Use(storage.Local{})
		return nil
	case "s3":
		opts := cfg.S3
		opts.Mount = cfg.BaseDir
		opts.Log = log
		// The balance overlay is hot-reloaded (forge, announcements, handmade missions,
		// published MST tables): relisted every BF_S3_POLL.
		if cfg.BalanceRoot != "" {
			opts.Live = []string{resolveDir(cfg.BaseDir, cfg.BalanceRoot)}
		}
		e, err := storage.NewS3(context.Background(), opts)
		if err != nil {
			return err
		}
		storage.Use(e)
		return nil
	}
	return fmt.Errorf("BF_STORAGE: local or s3, not %q", cfg.Storage)
}

// closeStorage sends the pending writes (S3) at shutdown.
func closeStorage(log *slog.Logger) {
	if err := storage.Close(); err != nil {
		log.Warn("storage: pending writes not sent", "error", err)
	}
}
