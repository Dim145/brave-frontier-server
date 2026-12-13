package server

// Regression test of review 127 (2-04): the Account page rejects a NEW password from the
// list of the most common ones, with its own message; an account whose current password is
// on it is not blocked.

import (
	"context"
	"strings"
	"testing"

	"bfserver/internal/playeraccount"
)

func TestAccountPageCurrentPassword(t *testing.T) {
	s, tok := accountPageServer(t)
	ctx := context.Background()

	// Creation: a common password is rejected, with its message (English by default),
	// whatever its case: from the list of 12 characters or more, from SecLists'
	// 10k-most-common.txt (8 to 32 characters: "password", "iloveyou"…) and from
	// extraCommon (bravefrontier…).
	for _, pw := range []string{"password1234", "ILoveYou1234", "q1w2e3r4t5y6", "BraveFrontier",
		"password", "PassWord", "iloveyou", "12345678", "Trustno1"} {
		r := postAccount(s, form(tok, "create", "username", "Alice", "password", pw, "confirm", pw))
		if body := string(r.body); !strings.Contains(body, en(pageMsgCommonPassword)) || strings.Contains(body, en(pageMsgBadPassword)) {
			t.Errorf("%q: %s", pw, body)
		}
	}
	if acc, _ := playeraccount.Get(ctx, s.d.DB, "u1"); acc != nil {
		t.Fatal("account created with a common password")
	}
	// Outside the rule: always the rule's message.
	if r := postAccount(s, form(tok, "create", "username", "Alice", "password", "short", "confirm", "short")); !strings.Contains(string(r.body), en(pageMsgBadPassword)) {
		t.Errorf("rule: %s", r.body)
	}

	// An account with a common password (from before the list): it can be changed, no blocking.
	hash, ok := playeraccount.HashPassword("password1234", 1000)
	if !ok {
		t.Fatal("KDF")
	}
	if err := playeraccount.Create(ctx, s.d.DB, "u1", "Alice", "alice", hash, pageNow); err != nil {
		t.Fatal(err)
	}
	r := postAccount(s, form(tok, "password", "old_password", "password1234", "password", "123456789012", "confirm", "123456789012"))
	if !strings.Contains(string(r.body), en(pageMsgCommonPassword)) {
		t.Errorf("new common password: %s", r.body)
	}
	r = postAccount(s, form(tok, "rename", "username", "Alicia", "old_password", "password1234"))
	if !strings.Contains(string(r.body), en(pageMsgRenamed)) {
		t.Errorf("rename with the current common password: %s", r.body)
	}
	r = postAccount(s, form(tok, "password", "old_password", "password1234", "password", "lune-Quartz9", "confirm", "lune-Quartz9"))
	if !strings.Contains(string(r.body), en(pageMsgPasswordSet)) {
		t.Fatalf("change from the current common password: %s", r.body)
	}
}
