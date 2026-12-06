package admincore

import (
	"testing"

	"bfserver/internal/playeraccount"
)

// Review ACC-2: ending the session, resetting the password and deleting the username account
// revoke the player's Account page tokens; another player's token stays valid.
func TestAdminWritesRevokePageTokens(t *testing.T) {
	s, d := newService(t)
	now := s.now().Unix()
	for _, c := range []struct {
		name string
		run  func() error
	}{
		{"EndSession", func() error { _, err := s.EndSession(ctx, admin, "P1", ""); return err }},
		{"SetAccountPassword", func() error {
			_, _, err := s.SetAccountPassword(ctx, admin, "P1", "", true, "")
			return err
		}},
		{"DeleteAccount", func() error { _, err := s.DeleteAccount(ctx, admin, "P1", ""); return err }},
	} {
		mine, err := playeraccount.NewPageToken(ctx, d, "P1", now)
		if err != nil {
			t.Fatal(err)
		}
		other, err := playeraccount.NewPageToken(ctx, d, "P2", now)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.run(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if u, err := playeraccount.PageUser(ctx, d, mine, now); err != nil || u != "" {
			t.Errorf("%s: P1's token still valid (%q, %v)", c.name, u, err)
		}
		if u, err := playeraccount.PageUser(ctx, d, other, now); err != nil || u != "P2" {
			t.Errorf("%s: P2's token revoked (%q, %v)", c.name, u, err)
		}
	}
}
