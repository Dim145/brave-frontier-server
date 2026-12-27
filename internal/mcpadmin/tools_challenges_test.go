package mcpadmin

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/diag"
	"bfserver/internal/packets"
)

// TestChallengesState: 60 open raid rooms and 120 prizes; the glance stays short, the lists give
// everything, page after page.
func TestChallengesState(t *testing.T) {
	c := cache.New()
	init := c.InitializeResp()
	for i := range 120 {
		p := packets.DailyTaskPrizeMst{ID: packets.I32Str(1 + i), Title: fmt.Sprintf("Prize %d", 1+i), PresentType: 7, RewardID: 20001, RewardCount: 5, BravePointsCost: packets.I32Str(10 * i), MaxClaimCount: 1}
		if i == 0 {
			p.MaxClaimCount = 1<<32 - 1
		}
		init.DailyTaskPrizes = append(init.DailyTaskPrizes, p)
	}
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })

	e := newEnv(t, nil, false)
	now := time.Now().Unix()
	for i := range 60 {
		master := "P1"
		if i%2 == 1 {
			master = "P2"
		}
		exec(t, e.d, "INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status, created_at, updated_at) VALUES ('1', $1, $2, 0, 0, $3, $3);", master, itoa(int64(1000+i)), now)
		exec(t, e.d, "INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen) VALUES ($1, $2, 1, $3, $3);", i+1, master, now)
	}
	_, secret := e.key("game.read")
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	call := func(args map[string]any, v any) map[string]any {
		t.Helper()
		out, refused := callTool(t, cs, "challenges_state", args)
		if refused != "" {
			t.Fatalf("%v: %s", args, refused)
		}
		if n := size(t, out); n > 16_000 {
			t.Errorf("%v: %d characters", args, n)
		}
		decode(t, out, v)
		return out
	}
	type page struct { // a roomsPage, with its times as text
		listPage
		Rooms []struct {
			Room     int64    `json:"room"`
			State    string   `json:"state"`
			Master   diag.Ref `json:"master"`
			Members  int      `json:"members"`
			LastSeen string   `json:"last_seen"`
		} `json:"rooms"`
	}
	var glance struct {
		Raids        page             `json:"raids"`
		Day          map[string]any   `json:"day"`
		FrontierGate map[string]int64 `json:"frontier_gate"`
		Colosseum    map[string]int64 `json:"colosseum"`
	}
	out := call(nil, &glance)
	if n := size(t, out); n > 4_000 {
		t.Errorf("the glance has %d characters", n)
	}
	if r := glance.Raids; r.Total != 60 || r.Shown != glanceRooms || len(r.Rooms) != glanceRooms || r.NextOffset != 0 || r.Note != "55 more open rooms: call again with list=rooms" ||
		r.Rooms[0].Room != 60 || r.Rooms[0].State != "lobby" || r.Rooms[0].Members != 1 || r.Rooms[0].LastSeen == "" || r.Rooms[1].Master.Name != "Alice" {
		t.Errorf("rooms: %+v", r)
	}
	if glance.Day["prizes"] != float64(120) || glance.Day["day"] == "" || glance.Colosseum["players"] != 0 || glance.FrontierGate == nil {
		t.Errorf("glance: %v", out)
	}
	if strings.Contains(fmt.Sprint(out), "Prize 7") {
		t.Error("the glance lists the prizes")
	}

	rooms := map[int64]bool{}
	for offset := 0; ; {
		var got page
		call(map[string]any{"list": "rooms", "offset": offset}, &got)
		for _, r := range got.Rooms {
			rooms[r.Room] = true
		}
		if offset = got.NextOffset; offset == 0 {
			break
		}
	}
	if len(rooms) != 60 {
		t.Errorf("%d rooms over the pages", len(rooms))
	}
	var got page
	if call(map[string]any{"list": "rooms", "query": "alice"}, &got); got.Total != 30 {
		t.Errorf("rooms of Alice: %+v", got.listPage)
	}
	if out := call(map[string]any{"room": 7}, &struct{}{}); !strings.Contains(fmt.Sprint(out), "MissionID:1006") {
		t.Errorf("room 7: %v", out)
	}

	var prizes prizesAnswer
	call(map[string]any{"list": "prizes", "limit": 200}, &prizes)
	if prizes.Total != 120 || len(prizes.Prizes) != 120 || prizes.Prizes[0].MaxClaims != 0 || prizes.Prizes[3] != (prizeLine{ID: 4, Title: "Prize 4", Count: 5, Cost: 30, MaxClaims: 1, PresentType: 7, Target: 20001}) {
		t.Errorf("prizes: %+v %+v", prizes.listPage, prizes.Prizes[:4])
	}
	if call(map[string]any{"list": "prizes", "query": "prize 119"}, &prizes); prizes.Total != 1 || prizes.Prizes[0].ID != 119 {
		t.Errorf("prize by its title: %+v", prizes)
	}
	for want, args := range map[string]map[string]any{
		"not both": {"room": 1, "list": "rooms"}, "unknown list": {"list": "raids"}, "go with list": {"offset": 10}, "room_not_found": {"room": 999}, "expected": {"room": -1},
	} {
		if _, refused := callTool(t, cs, "challenges_state", args); !strings.Contains(refused, want) {
			t.Errorf("%v: %q, expected %q", args, refused, want)
		}
	}
}
