package admin

import (
	"strings"
	"testing"

	"bfserver/internal/playeraccount"
)

// Go extension (accounts, docs/accounts.md): admin of username accounts.

func accountOf(t *testing.T, e *env, id string) *playeraccount.Account {
	t.Helper()
	acc, err := playeraccount.Get(ctx, e.d, id)
	if err != nil {
		t.Fatal(err)
	}
	return acc
}

func TestAccountRead(t *testing.T) {
	e := newEnv(t)
	if code, body := e.do("GET", "/admin/players/P1/account", ""); code != 404 || body["error"] != "no_account" {
		t.Errorf("without an account: %d %v", code, body)
	}
	if code, body := e.do("GET", "/admin/players/P9/account", ""); code != 404 || body["error"] != "player_not_found" {
		t.Errorf("unknown player: %d %v", code, body)
	}
	hash, _ := playeraccount.HashPassword("password1", 1000)
	if err := playeraccount.Create(ctx, e.d, "P1", "Hero", "hero", hash, 1000); err != nil {
		t.Fatal(err)
	}
	code, body := e.do("GET", "/admin/players/P1/account", "")
	if code != 200 || body["username"] != "Hero" || body["player"] != "P1" || body["locked"] != false ||
		body["failed_attempts"].(float64) != 0 {
		t.Fatalf("account: %d %v", code, body)
	}
	for k := range body {
		if strings.Contains(k, "hash") || strings.Contains(k, "password") {
			t.Errorf("field %s exposed", k)
		}
	}
	if code, body := e.do("GET", "/admin/accounts/HERO", ""); code != 200 || body["player"] != "P1" {
		t.Errorf("by username: %d %v", code, body)
	}
	if code, body := e.do("GET", "/admin/accounts/nobody", ""); code != 404 || body["error"] != "no_account" {
		t.Errorf("unknown username: %d %v", code, body)
	}
	if code, body := e.do("GET", "/admin/accounts/12345", ""); code != 400 || body["error"] != "bad_username" {
		t.Errorf("invalid username: %d %v", code, body)
	}
}

func TestAccountPasswordReset(t *testing.T) {
	e := newEnv(t)
	if code, body := e.do("POST", "/admin/players/P1/account/password", `{"password":"newpassword"}`); code != 404 ||
		body["error"] != "no_account" {
		t.Errorf("without an account: %d %v", code, body)
	}
	hash, _ := playeraccount.HashPassword("password1", 1000)
	if err := playeraccount.Create(ctx, e.d, "P1", "Hero", "hero", hash, 1000); err != nil {
		t.Fatal(err)
	}
	must(t, e.d, "UPDATE player_accounts SET failed_attempts = 10, locked_until = 9999999999 WHERE user_id = 'P1';")

	// Rejections: neither one nor the other, both, password breaking the rules.
	for _, bad := range []string{`{}`, `{"password":"newpassword","generate":true}`, `{"password":"short"}`,
		`{"password":"has space in it"}`, `{"generate":false}`} {
		if code, _ := e.do("POST", "/admin/players/P1/account/password", bad); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if acc := accountOf(t, e, "P1"); acc.PasswordHash != hash {
		t.Fatal("password changed by a rejection")
	}

	// Given: it replaces the old one and lifts the lock.
	code, body := e.do("POST", "/admin/players/P1/account/password", `{"password":"Given-Pass1","reason":"ticket 12"}`)
	if code != 200 || body["username"] != "Hero" || body["password"] != nil {
		t.Fatalf("given: %d %v", code, body)
	}
	acc := accountOf(t, e, "P1")
	if ok, _ := playeraccount.VerifyPassword("Given-Pass1", acc.PasswordHash); !ok || acc.LockedUntil != 0 || acc.FailedAttempts != 0 {
		t.Errorf("after reset: %+v", acc)
	}

	// Generated: returned only once, never logged.
	code, body = e.do("POST", "/admin/players/P1/account/password", `{"generate":true}`)
	generated, _ := body["password"].(string)
	if code != 200 || len(generated) != 12 || !playeraccount.ValidPassword(generated) {
		t.Fatalf("generated: %d %v", code, body)
	}
	if ok, _ := playeraccount.VerifyPassword(generated, accountOf(t, e, "P1").PasswordHash); !ok {
		t.Error("the generated password does not verify")
	}
	logs := e.logs.String()
	if strings.Contains(logs, generated) || strings.Contains(logs, "Given-Pass1") {
		t.Error("password in the log")
	}
	if strings.Count(logs, "action=players.account.password.reset") < 3 || !strings.Contains(logs, "ticket 12") ||
		!strings.Contains(logs, "write rejected") {
		t.Errorf("log:\n%s", logs)
	}
}

func TestAccountRenameAndDelete(t *testing.T) {
	e := newEnv(t)
	hash, _ := playeraccount.HashPassword("password1", 1000)
	for _, a := range [][3]string{{"P1", "Hero", "hero"}, {"P2", "Bob", "bob"}} {
		if err := playeraccount.Create(ctx, e.d, a[0], a[1], a[2], hash, 1000); err != nil {
			t.Fatal(err)
		}
	}
	if code, body := e.do("POST", "/admin/players/P1/account/username", `{"username":"BOB"}`); code != 409 ||
		body["error"] != "username_taken" {
		t.Errorf("taken: %d %v", code, body)
	}
	if code, body := e.do("POST", "/admin/players/P1/account/username", `{"username":"<b>"}`); code != 400 ||
		body["error"] != "bad_username" {
		t.Errorf("invalid: %d %v", code, body)
	}
	code, body := e.do("POST", "/admin/players/P1/account/username", `{"username":" Knight_7 ","reason":"request"}`)
	if code != 200 || body["before"] != "Hero" || body["after"] != "Knight_7" {
		t.Fatalf("rename: %d %v", code, body)
	}
	if acc := accountOf(t, e, "P1"); acc.Username != "Knight_7" || acc.UsernameKey != "knight_7" || acc.PasswordHash != hash {
		t.Errorf("renamed: %+v", acc)
	}
	if !strings.Contains(e.logs.String(), `action=players.account.rename`) {
		t.Error("rename not logged")
	}

	if code, body := e.do("DELETE", "/admin/players/P1/account", ""); code != 200 || body["deleted"] != "Knight_7" {
		t.Fatalf("deletion: %d %v", code, body)
	}
	if acc := accountOf(t, e, "P1"); acc != nil {
		t.Error("account still there")
	}
	if must(t, e.d, "SELECT 1 FROM user_info WHERE id = 'P1';").Empty() {
		t.Error("the player disappeared with their account")
	}
	if code, body := e.do("DELETE", "/admin/players/P1/account", ""); code != 404 || body["error"] != "no_account" {
		t.Errorf("second deletion: %d %v", code, body)
	}
	if code, _ := e.do("DELETE", "/admin/players/P9/account", ""); code != 404 {
		t.Errorf("unknown player: %d", code)
	}
	if !strings.Contains(e.logs.String(), `action=players.account.delete`) {
		t.Error("deletion not logged")
	}
}
