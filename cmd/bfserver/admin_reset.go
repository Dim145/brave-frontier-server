package main

// admin-reset-password: the recovery for the web admin (docs/web.md), when no
// owner can sign in any more.
//
//	docker compose exec bfserver /bfserver admin-reset-password admin
//
// A new temporary password (20 characters), shown once on standard output,
// change forced at the next login; lock lifted, account reactivated, sessions
// closed; audit entry in the command's name (actor_kind=cli). The command creates
// no account: an unknown username is rejected.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/config"
)

func adminResetPassword() error {
	if len(os.Args) != 3 || strings.TrimSpace(os.Args[2]) == "" {
		return errors.New("usage: bfserver admin-reset-password <username>")
	}
	login := strings.TrimSpace(os.Args[2])
	cfg, err := loadSettings()
	if err != nil {
		return err
	}
	// The log goes to standard error: standard output carries only the result.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	audit.SetLogger(log)
	d, err := openDatabase(cfg, log)
	if err != nil {
		return err
	}
	defer d.Close()
	iterations := uint32(adminauth.DefaultIterations)
	if it := cfg.Rules.TransferPbkdf2Iterations; it != nil && *it >= config.MinTransferPbkdf2Iterations {
		iterations = *it
	}
	svc := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return iterations }, Log: log})
	password, err := svc.EmergencyReset(context.Background(), login)
	switch {
	case errors.Is(err, adminauth.ErrNoAccount):
		return fmt.Errorf("admin-reset-password: no admin account %q (the command creates no account)", login)
	case err != nil && strings.Contains(err.Error(), "admin_accounts"):
		return fmt.Errorf("admin-reset-password: admin tables missing: start the server once (migrations): %w", err)
	case err != nil:
		return fmt.Errorf("admin-reset-password: %w", err)
	}
	fmt.Printf("Temporary password of account %s: %s\n", login, password)
	fmt.Println("Must be changed at the first login. The account is reactivated, its lock lifted and its sessions closed.")
	return nil
}
