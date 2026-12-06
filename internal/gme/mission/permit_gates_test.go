package mission

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// permitGateRow matches a gate row of the PermitPlace snapshot.
var permitGateRow = regexp.MustCompile(`\{"0Cq2AlXW":"(\d+)"\}`)

// normalGates returns the gates of the normal channel (yXNM8kL3), in snapshot order.
func normalGates(t *testing.T, permit string) []string {
	t.Helper()
	end := strings.Index(permit, `],"Y73tHKS8":[`)
	if !strings.HasPrefix(permit, `"yXNM8kL3":[`) || end < 0 {
		t.Fatalf("snapshot: %s", permit)
	}
	var out []string
	for _, m := range permitGateRow.FindAllStringSubmatch(permit[:end], -1) {
		out = append(out, m[1])
	}
	return out
}

// TestPermitPlaceGatedGates (intended deviation E27) checks that a gate of gate_mst that
// has a required mission (gate 2, Ishgria, mission 1577) is permitted only after that
// mission; a Sandbox account has it; BF_LOCK_FIXES=false: the 100 gates of the C++, in
// its order, byte for byte.
func TestPermitPlaceGatedGates(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "gateMst", []packets.GateMst{
		{GateID: 1, Name: "Grand Gaia", GateType: 0, NeedMissionID: 0},
		{GateID: 2, Name: "Ishgria", GateType: 0, NeedMissionID: 1577},
		{GateID: 99, Name: "Vortex", GateType: 1},
		{GateID: 100, Name: "Otherworld", GateType: 2},
		// Outside the 1..100 loop: never permitted, required mission or not.
		{GateID: 999, Name: "Summoning Arts Lab", GateType: 3, NeedMissionID: 1577},
	})
	setCacheField(t, c, "missionMst", []packets.MissionMst{{ID: 1}, {ID: 1577}})
	d := newTestDB(t)
	alice := gme.UserIdentity{GumiUserID: "ga", UserID: "alice"}
	bob := gme.UserIdentity{GumiUserID: "gb", UserID: "bob"}
	insertUser(t, d, alice)
	insertUser(t, d, bob)
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(1_800_000_000, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })

	var all, withoutIshgria []string
	for i := 1; i <= 100; i++ {
		all = append(all, itoa(int32(i)))
		if i != 2 {
			withoutIshgria = append(withoutIshgria, itoa(int32(i)))
		}
	}
	build := func(id gme.UserIdentity) string {
		t.Helper()
		permit, err := BuildPermitPlace(ctx, d, id)
		if err != nil {
			t.Fatal(err)
		}
		return permit
	}

	// Active by default. Before 1577: no gate 2, only one type-0 gate permitted (the
	// client opens the Grand Gaia map directly).
	if !gme.LockFixes() {
		t.Fatal("BF_LOCK_FIXES: enabled by default")
	}
	if got := normalGates(t, build(alice)); !slices.Equal(got, withoutIshgria) {
		t.Fatalf("before 1577: %v", got)
	}
	// Another mission is not enough.
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES ('alice', '1', 2);")
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES ('alice', '1577', 1);")
	if got := normalGates(t, build(alice)); slices.Contains(got, "2") {
		t.Fatalf("1577 started, not finished: %v", got)
	}
	// 1577 cleared: gate 2, once (after the base, before the areas).
	exec(t, d, "UPDATE user_campaign_missions SET state = 2 WHERE user_id = 'alice' AND mission_id = '1577';")
	got := normalGates(t, build(alice))
	if len(got) != 100 || !slices.Equal(got[:99], withoutIshgria) || got[99] != "2" {
		t.Fatalf("after 1577: %v", got)
	}
	// Sandbox: all gates open, without any mission cleared.
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'bob';")
	if got := normalGates(t, build(bob)); len(got) != 100 || got[99] != "2" || slices.Contains(got, "999") {
		t.Fatalf("Sandbox: %v", got)
	}
	exec(t, d, "UPDATE user_info SET sandbox_at = 0 WHERE id = 'bob';")
	if got := normalGates(t, build(bob)); slices.Contains(got, "2") {
		t.Fatalf("bob outside Sandbox: %v", got)
	}

	// Disabled: the C++ 1..100 loop for everyone, gate 2 included, in its order.
	gme.SetLockFixes(false)
	t.Cleanup(func() { gme.SetLockFixes(true) })
	cxx := build(bob)
	if got := normalGates(t, cxx); !slices.Equal(got, all) {
		t.Fatalf("disabled, without 1577: %v", got)
	}
	if !strings.HasPrefix(cxx, `"yXNM8kL3":[{"0Cq2AlXW":"1"},{"0Cq2AlXW":"2"},{"0Cq2AlXW":"3"},`) ||
		!strings.HasSuffix(cxx, `{"0Cq2AlXW":"100"}],"Y73tHKS8":[],"Y73mHKS8":[]`) {
		t.Fatalf("disabled: %s", cxx)
	}
	if got := normalGates(t, build(alice)); !slices.Equal(got, all) {
		t.Fatalf("disabled, after 1577: %v", got)
	}
	// And active again: the base is rebuilt.
	gme.SetLockFixes(true)
	if got := normalGates(t, build(bob)); !slices.Equal(got, withoutIshgria) {
		t.Fatalf("re-enabled: %v", got)
	}
}
