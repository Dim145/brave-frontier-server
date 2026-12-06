package social

import (
	"context"
	"testing"

	"bfserver/internal/gme/handlers"
)

// Intended deviation E26: GuildRaidInfo (Ie01B83k) rejects with the client text
// CHALLENG_CHECK_TIME and returns to the game; the other GuildUnimplemented requests
// keep the empty body.
func TestGuildRaidInfoClosed(t *testing.T) {
	res, err := GuildRaidInfoClosed(context.Background(), nil, "")
	if err != nil || res.ErrorMsg != "No events currently being held." || !res.ReturnHome || res.SuccessJSON != "" {
		t.Fatalf("GuildRaidInfoClosed: %+v, %v", res, err)
	}
	if e, ok := handlers.Lookup(guildRaidInfoID); !ok || e.Name != "GuildUnimplemented" {
		t.Fatalf("Lookup(%s) = %+v, %v", guildRaidInfoID, e, ok)
	}
	res, err = GuildUnimplemented(context.Background(), nil, "")
	if err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("GuildUnimplemented: %+v, %v", res, err)
	}
}
