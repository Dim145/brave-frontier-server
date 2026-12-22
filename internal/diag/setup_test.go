package diag

import (
	"context"
	"errors"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/backup"
)

func (e *fixture) steps(o SetupOptions) (Setup, map[string]SetupStep) {
	out := New(e.cfg).Setup(ctx, now, o)
	by := map[string]SetupStep{}
	for _, s := range out.Steps {
		by[s.Code] = s
	}
	return out, by
}

func TestSetup(t *testing.T) {
	e := newFixture(t)
	addr := Address{WebSite: true}
	e.cfg.Address = func() Address { return addr }
	e.cfg.PushHealth = func(context.Context) (bool, error) { return e.push() }
	e.cfg.Backup = func() backup.Snapshot { return e.back }
	e.back = backup.Snapshot{Read: true}
	auth := adminauth.New(adminauth.Options{DB: e.d, Iterations: func() uint32 { return 1000 }, Now: func() time.Time { return now }, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	if _, _, err := auth.EnsureDefaultAdmin(ctx, ""); err != nil {
		t.Fatal(err)
	}
	// Day one: the tables are read, everything else is to do.
	out, by := e.steps(SetupOptions{})
	for code, done := range map[string]bool{"setup.password": false, "setup.owner": false, "setup.initial_account": false, "setup.two_factor": false,
		"setup.tables": true, "setup.files": false, "setup.backups": false, "setup.address": false, "setup.push": true} {
		if s, ok := by[code]; !ok || s.Done != done || s.Text == "" || s.Why == "" || s.Action == nil {
			t.Errorf("%s: %+v (known %v)", code, s, ok)
		}
	}
	if out.Ready || out.Done != 2 || by["setup.initial_account"].Facts.Reason != "owner_first" || by["setup.address"].Facts.Reason != "both" ||
		by["setup.files"].Facts.Count != 3 || by["setup.backups"].Facts.Reason != "backup.no_destination" {
		t.Errorf("day one: %+v", out)
	}
	// The pictures, the address, a relay that fails.
	for _, u := range []string{"10", "20", "30"} {
		e.files["unit/img/unit_ills_thum_"+u+".png"] = true
	}
	addr = Address{Host: "game.example.org"}
	e.push = func() (bool, error) { return true, errors.New("down") }
	if _, by = e.steps(SetupOptions{}); !by["setup.files"].Done || !by["setup.address"].Done || by["setup.push"].Done {
		t.Errorf("files, address, push: %+v", by)
	}
	addr.WebSite = true
	if _, by = e.steps(SetupOptions{}); by["setup.address"].Facts.Reason != "web" {
		t.Errorf("a site without its address: %+v", by["setup.address"])
	}
	// Notifications off: nothing to do about them.
	e.push = func() (bool, error) { return false, nil }
	if _, by = e.steps(SetupOptions{}); by["setup.push"].Code != "" {
		t.Error("push is off, yet a step speaks of it")
	}
	// A personal owner, the first account disabled.
	e.exec("UPDATE admin_accounts SET disabled = 1 WHERE login_key = $1;", adminauth.DefaultLogin)
	if _, by = e.steps(SetupOptions{}); !by["setup.password"].Done || !by["setup.initial_account"].Done || by["setup.owner"].Done || by["setup.two_factor"].Done {
		t.Errorf("first account disabled: %+v", by)
	}
	// Without the accounts: said, not guessed.
	out, by = e.steps(SetupOptions{WithoutAccounts: true})
	if _, ok := by["setup.password"]; ok || out.Ready || len(out.Unchecked) != 1 || out.Unchecked[0].Check != "accounts" {
		t.Errorf("without accounts: %+v", out)
	}
}
