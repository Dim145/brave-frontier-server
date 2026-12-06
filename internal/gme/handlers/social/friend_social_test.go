package social

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

func TestNamedIds(t *testing.T) {
	req := packets.FriendTargetReq{Nodes: []packets.FriendTargetNode{
		{UserID: "b", UserIdsCsv: "c,,a,b,"},
		{UserID: "", UserIdsCsv: "Z"},
	}}
	if got := namedIds(&req); !slices.Equal(got, []string{"Z", "a", "b", "c"}) {
		t.Errorf("namedIds = %q (std::set: byte order)", got)
	}
	var many []string
	for i := range 150 {
		many = append(many, fmt.Sprintf("id%03d", i))
	}
	req = packets.FriendTargetReq{Nodes: []packets.FriendTargetNode{{UserIdsCsv: strings.Join(many, ",")}}}
	if got := namedIds(&req); len(got) != 100 || got[0] != "id000" || got[99] != "id099" {
		t.Errorf("100 at most, the first ones: %d, %q…%q", len(got), got[0], got[len(got)-1])
	}
}

func TestTypedDigits(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{" 12 34 ", "1234"}, {"\t5\n\v\f\r", "5"}, {"", ""}, {"   ", ""}, {"12a", ""}, {"１２", ""},
		{"123456789012", "123456789012"}, {"1234567890123", ""},
	} {
		req := packets.FriendSearchReq{Nodes: []packets.FriendSearchNode{{FriendID: c.in}}}
		if got := typedDigits(&req); got != c.want {
			t.Errorf("typedDigits(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if typedDigits(&packets.FriendSearchReq{}) != "" {
		t.Error("without node: nothing")
	}
}

// social returns the tojMy68W rows of a response, (user_id, friend_type).
func social(t *testing.T, raw string) []string {
	t.Helper()
	var out []string
	for _, row := range list(decode(t, raw), "tojMy68W") {
		out = append(out, row["h7eY3sAK"].(string)+"/"+row["96Nxs2WQ"].(string))
	}
	return out
}

func TestFriendSocialFlow(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "FA", 10, "00000001")
	b := insertPlayer(t, d, "FB", 10, "00000002")
	c := insertPlayer(t, d, "FC", 10, "00000003")
	sb := insertPlayer(t, d, "FS", 10, "00000004")
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'FS';")

	search := func(p player, text string) string {
		return success(t, FriendSearch, p.body(`"BPz1e5tU":[{"98WfKiyA":"`+text+`"}]`))
	}
	// Empty list: the sentinel row; the search adds the type 4 row.
	if got := social(t, search(a, "abc")); !slices.Equal(got, []string{"0/0"}) {
		t.Errorf("sentinel = %q", got)
	}
	if got := social(t, search(a, " "+b.fid+" ")); !slices.Equal(got, []string{"FB/4"}) {
		t.Errorf("search of B = %q", got)
	}
	if got := social(t, search(a, sb.fid)); !slices.Equal(got, []string{"0/0"}) {
		t.Errorf("other pool = %q", got)
	}
	// The reset goes through this box.
	res, err := call(t, FriendSearch, a.body(`"BPz1e5tU":[{"98WfKiyA":"000000"}]`))
	if err != nil || !res.Retry || !strings.HasPrefix(res.ErrorMsg, "Reset name-FA (Lv 10, ID 900000001)? ") {
		t.Fatalf("reset = %+v, %v", res, err)
	}

	apply := func(p player, other string) string {
		return success(t, FriendApply, p.body(`"BPz1e5tU":[{"h7eY3sAK":"`+other+`"}]`))
	}
	resp := decode(t, apply(a, "FB"))
	if got := social(t, apply(a, "FB")); !slices.Equal(got, []string{"FB/2"}) || len(list(resp, "6e4b7sQt")) != 1 {
		t.Errorf("request sent = %q", got)
	}
	got := social(t, success(t, FriendGetAgree, b.body("")))
	if !slices.Equal(got, []string{"FA/3"}) {
		t.Errorf("request received = %q", got)
	}
	agree := func(p player, other string) string {
		return success(t, FriendAgree, p.body(`"BPz1e5tU":[{"h7eY3sAK":"`+other+`"}]`))
	}
	if got := social(t, agree(b, "FC")); !slices.Equal(got, []string{"FA/3"}) {
		t.Errorf("without request from C = %q", got)
	}
	if got := social(t, agree(b, "FA")); !slices.Equal(got, []string{"FA/1"}) {
		t.Errorf("accepted = %q", got)
	}

	// Rejection and cancellation: the comma-separated list, only pending pairs. Relations
	// are read most recent first.
	freezeClock(t, 1_800_000_010)
	apply(c, "FA")
	apply(a, "FC") // C had asked: friends right away (room on both sides)
	if got := social(t, success(t, FriendGetAgree, a.body(""))); !slices.Equal(got, []string{"FC/1", "FB/1"}) {
		t.Errorf("friends of A = %q", got)
	}
	insertPlayer(t, d, "FD", 10, "00000005")
	apply(a, "FD")
	refuse := success(t, FriendRefuse, a.body(`"BPz1e5tU":[{"h7eY3sAK":"","7f3WL6Mx":"FD,FB,,FD"}]`))
	if got := social(t, refuse); !slices.Equal(got, []string{"FC/1", "FB/1"}) {
		t.Errorf("after cancellation = %q (a friend is not affected)", got)
	}

	// Favorite: relation of a real friend; otherwise user_friends.
	exec(t, d, "INSERT INTO user_friends (user_id, friend_id, handle_name, base_unit_id) VALUES ('FA', 'DCF00001', 'x', 0);")
	success(t, FriendFavorite, a.body(`"BPz1e5tU":[{"h7eY3sAK":"FB","5JbjC3Pp":"1"},{"h7eY3sAK":"DCF00001","5JbjC3Pp":"1"}]`))
	if exec(t, d, "SELECT favorite FROM user_relations WHERE user_id = 'FA' AND other_id = 'FB';").At(0).Int32("favorite") != 1 ||
		exec(t, d, "SELECT favorite FROM user_relations WHERE user_id = 'FB' AND other_id = 'FA';").At(0).Int32("favorite") != 0 ||
		exec(t, d, "SELECT favorite FROM user_friends WHERE friend_id = 'DCF00001';").At(0).Int32("favorite") != 1 {
		t.Error("favorites")
	}

	// FriendDelete: a real friend on both sides; an NPC from the list.
	del := success(t, FriendDelete, a.body(`"BPz1e5tU":[{"h7eY3sAK":"FB"},{"h7eY3sAK":"DCF00001"},{"h7eY3sAK":""}]`))
	if got := social(t, del); !slices.Equal(got, []string{"FC/1"}) {
		t.Errorf("after FriendDelete = %q", got)
	}
	if exec(t, d, "SELECT COUNT(*) AS n FROM user_relations WHERE user_id IN ('FA','FB') AND other_id IN ('FA','FB');").At(0).Int32("n") != 0 {
		t.Error("removed on both sides")
	}

	// FriendRandomSearch: real players with no relation, from the same pool.
	rows := social(t, success(t, FriendRandomSearch, a.body("")))
	if !slices.Contains(rows, "FB/4") || slices.Contains(rows, "FS/4") || slices.Contains(rows, "FC/4") {
		t.Errorf("suggestions = %q", rows)
	}

	// Limit: 20 searches per 10 minutes (4 done).
	for range 16 {
		search(a, "1")
	}
	refused(t, FriendSearch, a.body(`"BPz1e5tU":[{"98WfKiyA":"1"}]`), "Too many searches. Try again in a few minutes.", true, false)
	freezeClock(t, 1_800_000_610)
	search(a, "1")
}

func TestFriendAgreeFull(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	a := insertPlayer(t, d, "XA", 1, "10")
	b := insertPlayer(t, d, "XB", 1, "11")
	z := insertPlayer(t, d, "XZ", 1, "12")
	capacity, err := gme.FriendCapacity(ctx, d, "XZ")
	if err != nil || capacity <= 0 || capacity > 100 {
		t.Fatalf("capacity = %d, %v", capacity, err)
	}
	for i := range capacity {
		exec(t, d, "INSERT INTO user_friends (user_id, friend_id, handle_name, base_unit_id) VALUES ('XZ', $1, 'f', 0);",
			fmt.Sprintf("FILL%d", i))
	}
	success(t, FriendApply, a.body(`"BPz1e5tU":[{"h7eY3sAK":"XZ"}]`))
	refused(t, FriendAgree, z.body(`"BPz1e5tU":[{"h7eY3sAK":"XA"}]`), "Your friend list is full.", true, false)
	success(t, FriendApply, z.body(`"BPz1e5tU":[{"h7eY3sAK":"XB"}]`))
	refused(t, FriendAgree, b.body(`"BPz1e5tU":[{"h7eY3sAK":"XZ"}]`), "That Summoner's friend list is full.", true, false)
	// Asking back when the other one is full: stays pending.
	success(t, FriendApply, b.body(`"BPz1e5tU":[{"h7eY3sAK":"XZ"}]`))
	if exec(t, d, "SELECT state FROM user_relations WHERE user_id = 'XB' AND other_id = 'XZ';").At(0).Int32("state") != gme.KRelReceived {
		t.Error("still pending")
	}
}

func TestFriendHandlersDbError(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	a := insertPlayer(t, d, "EA", 10, "20")
	exec(t, d, "DROP TABLE user_relations;")
	// A DrogonDbException answers "{}" as a success: an error would close the session.
	for name, fn := range map[string]func() (string, error){
		"FriendApply": func() (string, error) {
			r, err := call(t, FriendApply, a.body(`"BPz1e5tU":[{"h7eY3sAK":"EA2"}]`))
			return r.SuccessJSON, err
		},
		"FriendDelete": func() (string, error) {
			r, err := call(t, FriendDelete, a.body(`"BPz1e5tU":[{"h7eY3sAK":"EA"}]`))
			return r.SuccessJSON, err
		},
		"FriendGetAgree": func() (string, error) { r, err := call(t, FriendGetAgree, a.body("")); return r.SuccessJSON, err },
		"FriendFavorite": func() (string, error) {
			r, err := call(t, FriendFavorite, a.body(`"BPz1e5tU":[{"h7eY3sAK":"x","5JbjC3Pp":"1"}]`))
			return r.SuccessJSON, err
		},
	} {
		if got, err := fn(); err != nil || got != "{}" {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}
}
