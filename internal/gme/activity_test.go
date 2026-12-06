package gme

import (
	"strconv"
	"testing"

	"bfserver/internal/packets"
	"bfserver/internal/server/account"
)

// Activity tracking (batch W2): recorded by GetUserIdentity once the identity is checked,
// only for an existing player, never for a rejected request; the response does not change.
func TestActivityNotedByIdentity(t *testing.T) {
	useCache(t, nil)
	ResetActivity()
	t.Cleanup(ResetActivity)
	d := newTestDB(t)
	insertUser(t, d, "U1", "G1", 1)
	exec(t, d, "UPDATE gumi_live_users SET token_hash = $1 WHERE id = 'G1';", account.Sha256Hex("tok"))
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ('G2', $1);", account.Sha256Hex("tok2"))
	req := func(gumi, token, user string) packets.LoginInfoReq {
		return packets.LoginInfoReq{GumiLiveUserid: gumi, GumiLiveToken: token, UserID: user}
	}

	freezeClock(t, 1_800_000_000)
	if _, err := GetUserIdentity(ctx, d, req("G1", "bad", "U1"), false, false); err == nil {
		t.Fatal("forged token accepted")
	}
	if _, ok := LastActivity("U1"); ok || ActivityTrackedSince() != 0 {
		t.Fatal("a rejected request must not be noted")
	}
	// Device without a player (creation in progress): nothing to track.
	if res, err := GetUserIdentity(ctx, d, req("G2", "tok2", ""), true, false); err != nil || res.Data.UserID != "" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	if got := RecentActivity(0, 0); len(got) != 0 {
		t.Fatalf("player not yet created is tracked: %+v", got)
	}

	res, err := GetUserIdentity(ctx, d, req("G1", "tok", "U1"), false, false)
	if err != nil || res.Data != (UserIdentity{"G1", "U1"}) || res.Affected != 1 {
		t.Fatalf("identity = %+v, %v", res, err)
	}
	freezeClock(t, 1_800_000_090)
	if _, err := GetUserIdentity(ctx, d, req("G1", "tok", "U1"), false, false); err != nil {
		t.Fatal(err)
	}
	a, ok := LastActivity("U1")
	if !ok || a.First != 1_800_000_000 || a.Last != 1_800_000_090 || a.Requests != 2 || a.GumiUserID != "G1" {
		t.Fatalf("activity = %+v %v", a, ok)
	}
	if ActivityTrackedSince() != 1_800_000_000 {
		t.Errorf("tracked since %d", ActivityTrackedSince())
	}
	if got := RecentActivity(1_800_000_091, 0); len(got) != 0 {
		t.Errorf("since is after the last request: %+v", got)
	}
	if got := RecentActivity(1_800_000_090, 0); len(got) != 1 || got[0].UserID != "U1" {
		t.Errorf("recent: %+v", got)
	}
}

// The table is bounded: the least recently seen player goes first.
func TestActivityBounded(t *testing.T) {
	ResetActivity()
	t.Cleanup(ResetActivity)
	for i := 0; i < MaxTrackedPlayers; i++ {
		freezeClock(t, int64(1_000_000+i))
		noteActivity(UserIdentity{GumiUserID: "G", UserID: "U" + strconv.Itoa(i)})
	}
	freezeClock(t, 5_000_000)
	noteActivity(UserIdentity{GumiUserID: "G", UserID: "newcomer"})
	if _, ok := LastActivity("U0"); ok {
		t.Error("the oldest should have been dropped")
	}
	if _, ok := LastActivity("U1"); !ok {
		t.Error("the second must remain")
	}
	if a, ok := LastActivity("newcomer"); !ok || a.Last != 5_000_000 {
		t.Errorf("new: %+v %v", a, ok)
	}
	if got := RecentActivity(0, 3); len(got) != 3 || got[0].UserID != "newcomer" || got[1].Last < got[2].Last {
		t.Errorf("order: %+v", got)
	}
}
