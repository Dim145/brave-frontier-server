package admincore

// Regression test for review 127 (2-04): the admin's list of common passwords also applies
// to the password of a username account set by the admin, with its own message.

import (
	"errors"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/playeraccount"
)

func TestSetAccountPasswordCurrent(t *testing.T) {
	s, d := newService(t)
	actor := Actor{Kind: audit.ActorAdmin, ID: "1", Name: "admin", IP: "127.0.0.1"}
	for _, c := range []struct {
		password, code string
	}{
		{"password1234", "common_password"}, // in the list, case-insensitive
		{"PassWord1234", "common_password"},
		{"iloveyou", "common_password"}, // SecLists' 10k-most-common.txt (8 to 32 characters)
		{"Password", "common_password"},
		{"bravefrontier", "common_password"}, // extraCommon
		{"short", "bad_password"},            // outside the rule: the rule's message
		{"pass word123", "bad_password"},     // space
	} {
		_, _, err := s.SetAccountPassword(ctx, actor, "P1", c.password, false, "test run")
		var e *Error
		if !errors.As(err, &e) || e.Code != c.code {
			t.Errorf("%q: %v, want code %s", c.password, err, c.code)
		}
	}
	if _, _, err := s.SetAccountPassword(ctx, actor, "P1", "Kx7-quartz-Moon", false, "test run"); err != nil {
		t.Fatalf("uncommon password: %v", err)
	}
	acc, _ := playeraccount.Get(ctx, d, "P1")
	if ok, _ := playeraccount.VerifyPassword("Kx7-quartz-Moon", acc.PasswordHash); !ok {
		t.Fatal("password not set")
	}
}
