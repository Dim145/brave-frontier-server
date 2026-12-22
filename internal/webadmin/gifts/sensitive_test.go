package gifts

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Sensitive mode (batch W14, plan § 3.4): cancelling a campaign and starting a campaign to
// everyone (or to filters) ask for the password again after 10 minutes; a campaign
// limited to named players goes out without re-entry.
func TestCampaignSensitive(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	b.draft(gemsOf("Outage", "3"), url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})                          // campaign 1: all players
	b.draft(gemsOf("Outage", "3"), url.Values{"audience": {"list"}, "ids": {"271 828 182"}}, url.Values{"rhythm": {"now"}}) // campaign 2: one named player
	stale := func() {
		if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = 0;"); err != nil {
			t.Fatal(err)
		}
	}
	reauth := func(r resp) bool { return r.code == http.StatusSeeOther && strings.HasPrefix(r.loc, "/reauth") }

	stale()
	for _, action := range []string{"launch", "schedule"} {
		if r := b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/"+action, url.Values{}); !reauth(r) {
			t.Fatalf("%s to all without re-entry: %d %s", action, r.code, r.loc)
		}
	}
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents;"); n != 0 {
		t.Fatalf("%d gift(s) went out without re-entering the password", n)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE state = 'draft';"); n != 2 {
		t.Fatalf("a campaign changed state without re-entry (%d drafts)", n)
	}
	// Named players: no re-entry.
	if r := b.post("/gifts/campaigns/2/check", "/gifts/campaigns/2/launch", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/gifts/campaigns/2/next" {
		t.Fatalf("send to a named player: %d %s", r.code, r.loc)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents;"); n == 0 {
		t.Fatal("the campaign to a named player did not go out")
	}
	// Cancellation, always.
	stale()
	if r := b.post("/gifts/campaigns/2", "/gifts/campaigns/2/cancel", url.Values{}); !reauth(r) {
		t.Fatalf("cancellation without re-entry: %d %s", r.code, r.loc)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE state = 'cancelled';"); n != 0 {
		t.Fatal("campaign cancelled without re-entering the password")
	}
}
