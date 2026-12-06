package challenge

import (
	"strings"
	"testing"
)

// The full Arena cycle, checked by hand against Arena.cpp: a single opponent in the points
// bracket, a win 1150 -> 1269 (+119) that crosses ranks 2 (1 gem) and 3 (item 35200),
// karma 300; resend, forfeit, no more orbs.
func TestArenaCycle(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	a, unitA := insertPlayer(t, d, "A", 30)
	b, _ := insertPlayer(t, d, "B", 20)
	exec(t, d, "INSERT INTO user_arena (user_id, points) VALUES ('A', 1150);")
	exec(t, d, "INSERT INTO user_arena (user_id, points) VALUES ('B', 2100);")
	_ = b

	raw, info := success(t, ArenaInfo, a.body(""))
	for _, key := range []string{`{"8jBJ7uKR":[`, `"HgYvs3am":[`, `"FfBebG0R":[`, `"Q5jXpri7":[`, `"dSC5DzuN":[]`, `"fEi17cnx":[`} {
		if !strings.Contains(raw, key) {
			t.Fatalf("hub without %s: %s", key, raw)
		}
	}
	if first(t, info, "fEi17cnx")["lKuj3Ier"] != "10" {
		t.Fatal("tickets of the day")
	}
	raw, _ = success(t, ArenaStart, a.body(""))
	if !strings.HasPrefix(raw, `{"8jBJ7uKR":[{"h7eY3sAK":"A","JmFn3g9t":"1","U4pMNjy0":"1150"`) {
		t.Fatalf("ArenaStart %s", raw)
	}

	// No offer yet: rejection.
	refused(t, ArenaBattleStart, a.body(`"9NX83YVe":[{"h7eY3sAK":"B"}]`), "That opponent is no longer available. Please search again.")

	raw, _ = success(t, ArenaMatching, a.body(""))
	want := `{"fQ3XImM2":[{"h7eY3sAK":"B","B5JQyV8j":"name-B","D9wXQI2V":"20","JmFn3g9t":"1","pn16CNah":"10011",` +
		`"69vnphig":"0","8CEu9Kcm":"0","20iEWRCV":"0","0rAkzg7L":"0","U4pMNjy0":"2100","98WfKiyA":"","2pAyFjmZ":"0"}]}`
	if raw != want {
		t.Fatalf("Matching\n%s\nexpected\n%s", raw, want)
	}

	raw, start := success(t, ArenaBattleStart, a.body(`"9NX83YVe":[{"h7eY3sAK":"B"}],"fq2C03jh":[{"ciDqCjAF":"bt","59b1eE6N":"bp"}]`))
	enemy := first(t, start, "9NX83YVe")
	if enemy["h7eY3sAK"] != "B" || enemy["xL0p2MkY"] != "1" || enemy["IvuccUuD"] != "0" ||
		enemy["INT1K9Pf"] != `{"P_FRIEND_MESSAGE":"","P_GUILD_ID":"","P_LV":"20","P_USER_ID":"B"}` {
		t.Fatalf("adversaire %v", enemy)
	}
	team := first(t, start, "fEi17cnx")
	if team["YS2JG9no"] != "2" || team["jp9s8IyY"] != "3600" || strings.Contains(raw, "5K5wsBoL") || !strings.Contains(raw, `"89ausgc4":[]`) {
		t.Fatalf("start %s", raw)
	}
	_, restart := success(t, ArenaBattleRestart, a.body(""))
	if mine := first(t, restart, "5K5wsBoL"); !strings.Contains(mine["nZc1Ip3N"].(string), itoa(unitA)) {
		t.Fatalf("restart %v", mine)
	}

	end := `"yTEvm85f":[{"xL0p2MkY":"1","3pAQY5KW":"1","hoG2ieT5":"12","6PLsn8xo":"99999","5NRJQ1LU":"5000","XP06YWdT":"7","mFID53JZ":"9"}]`
	raw, result := success(t, ArenaBattleEnd, a.body(end))
	wantResult := `{"yTEvm85f":[{"xL0p2MkY":"1","3pAQY5KW":"1","s07yWuZR":"1","C1w4H62i":"3","jPoM1UV8":"1150","TJ9cQ8AY":"1269",` +
		`"HTVh8a65":"300","Sx5H0Ikn":"0","tvWWL9wI":"0","ciDqCjAF":"bt","59b1eE6N":"bp","69vnphig":"1"}],` +
		`"okd0y3Ir":[{"1ef7JNSC":"1","4T0Q2Bh5":"","ZBwx5ct3":"1"},{"1ef7JNSC":"0","4T0Q2Bh5":"35200:1","ZBwx5ct3":"1"}],` +
		`"8jBJ7uKR":[{"h7eY3sAK":"A","JmFn3g9t":"3","U4pMNjy0":"1269","69vnphig":"1","8CEu9Kcm":"1","20iEWRCV":"0","0rAkzg7L":"0","8uJ1XGwx":"3","2rqxaZ6K":"2","xL0p2MkY":""}],` +
		`"PQ56vbkI":[{"h7eY3sAK":"A","mFID53JZ":"6","7sXWfE8j":"1","KuZ6k5Vp":"1","72sMkn1N":"0","0p8BtREA":"5000","R7eJ1Tfv":"7","8bAdgn37":"12","I5Uin24C":"9999"`
	if !strings.HasPrefix(raw, wantResult) {
		t.Fatalf("BattleEnd\n%s\nexpected at the start\n%s", raw, wantResult)
	}
	if first(t, result, "fEi17cnx")["03UGMHxF"] == nil {
		t.Fatal("HUD")
	}
	if g := queryInt(t, d, "SELECT gems FROM user_info WHERE id = 'A';"); g != 1 {
		t.Fatalf("gems %d", g)
	}
	if k := queryInt(t, d, "SELECT karma FROM user_info WHERE id = 'A';"); k != 300 {
		t.Fatalf("karma %d", k)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'A' AND present_type = 4 AND target_id = '35200';"); n != 1 {
		t.Fatal("rank item")
	}
	if n := queryInt(t, d, "SELECT battle_cnt_accept FROM user_arena WHERE user_id = 'B';"); n != 1 {
		t.Fatal("defender")
	}
	// Resend: the same response, nothing paid twice.
	again, _ := success(t, ArenaBattleEnd, a.body(end))
	if again != raw {
		t.Fatalf("resend\n%s\n%s", again, raw)
	}
	if k := queryInt(t, d, "SELECT karma FROM user_info WHERE id = 'A';"); k != 300 {
		t.Fatalf("karma after resend %d", k)
	}
	refused(t, ArenaBattleEnd, a.body(`"yTEvm85f":[{"xL0p2MkY":"77"}]`), "This Arena battle could not be found.")
	refused(t, ArenaBattleRestart, a.body(""), "This Arena battle has already ended.")

	// Two starts: the second forfeits the first; then the second is forfeited.
	success(t, ArenaMatching, a.body(""))
	success(t, ArenaBattleStart, a.body(`"9NX83YVe":[{"h7eY3sAK":"B"}]`))
	success(t, ArenaMatching, a.body(""))
	success(t, ArenaBattleStart, a.body(`"9NX83YVe":[{"h7eY3sAK":"B"}]`))
	if s := queryInt(t, d, "SELECT status FROM arena_battle WHERE battle_id = 2;"); s != 3 {
		t.Fatalf("combat 2: %d", s)
	}
	raw, _ = success(t, ArenaRetire, a.body(`"yTEvm85f":[{"xL0p2MkY":"3"}]`))
	if s := queryInt(t, d, "SELECT status FROM arena_battle WHERE battle_id = 3;"); s != 3 || !strings.HasPrefix(raw, `{"8jBJ7uKR":[`) {
		t.Fatalf("abandon: %d %s", s, raw)
	}
	b2 := exec(t, d, "SELECT * FROM user_arena WHERE user_id = 'B';").At(0)
	if b2.Int32("battle_cnt_accept") != 3 || b2.Int32("win_cnt_accept") != 2 || b2.Int32("max_def_series_win") != 2 {
		t.Fatal("defenses counted")
	}
	if a2 := exec(t, d, "SELECT * FROM user_arena WHERE user_id = 'A';").At(0); a2.Int32("battle_cnt") != 3 ||
		a2.Int32("atk_series_win") != 0 || a2.Int32("max_atk_series_win") != 1 || a2.Int32("points") != 1269 {
		t.Fatal("attacker after two defeats")
	}
	// ArenaRetire never fails: an unreadable body still returns the standing.
	if raw, _ := success(t, ArenaRetire, a.body(`"yTEvm85f":"x"`)); !strings.HasPrefix(raw, `{"8jBJ7uKR":[`) {
		t.Fatalf("abandon without a battle %s", raw)
	}

	// No more arena orbs.
	success(t, ArenaMatching, a.body(""))
	refused(t, ArenaBattleStart, a.body(`"9NX83YVe":[{"h7eY3sAK":"B"}]`), "You have no Arena Orbs left.")

	raw, _ = success(t, ArenaFriendList, a.body(""))
	if !strings.HasPrefix(raw, `{"BYaF62TE":[{"h7eY3sAK":"B","B5JQyV8j":"name-B","2Fh3J7ng":"20","pn16CNah":"10011","4A6LzBxr":"9",`+
		`"JmFn3g9t":"1","U4pMNjy0":"2100","69vnphig":"0","8CEu9Kcm":"0","20iEWRCV":"3","0rAkzg7L":"2","NH65Wj0f":"0","2pAyFjmZ":"0","2rqxaZ6K":"1"}]}`) {
		t.Fatalf("ranking %s", raw)
	}
}

// Nobody in the bracket: an npc_mst bot (a single NPC here, hence deterministic).
func TestArenaBot(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	c, _ := insertPlayer(t, d, "C", 30)
	insertPlayer(t, d, "B", 20)
	exec(t, d, "INSERT INTO user_arena (user_id, points) VALUES ('C', 900000);")

	raw, _ := success(t, ArenaMatching, c.body(""))
	want := `{"fQ3XImM2":[{"h7eY3sAK":"ARENABOT2","B5JQyV8j":"Kevin","D9wXQI2V":"30","JmFn3g9t":"3","pn16CNah":"50083",` +
		`"69vnphig":"0","8CEu9Kcm":"0","20iEWRCV":"0","0rAkzg7L":"0","U4pMNjy0":"900000","98WfKiyA":"","2pAyFjmZ":"0"}]}`
	if raw != want {
		t.Fatalf("bot\n%s\nexpected\n%s", raw, want)
	}
	_, start := success(t, ArenaBattleStart, c.body(`"9NX83YVe":[{"h7eY3sAK":"ARENABOT2"}]`))
	if u := first(t, start, "9NX83YVe")["U42YcFNu"]; u != `[{"P_ATK":"1001","P_DEF":"1020","P_HEL":"574","P_HP":"2624","P_LV":"30","P_SKILL_ID":"","P_UNIT_ID":"50083","P_USER_UNIT_ID":"7"}]` {
		t.Fatalf("bot units %v", u)
	}
	raw, _ = success(t, ArenaBattleEnd, c.body(`"yTEvm85f":[{"xL0p2MkY":"1","3pAQY5KW":"1"}]`))
	if !strings.Contains(raw, `"jPoM1UV8":"900000","TJ9cQ8AY":"900100"`) {
		t.Fatalf("win against the bot %s", raw)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_arena WHERE user_id LIKE 'ARENABOT%';"); n != 0 {
		t.Fatal("a bot has no arena row")
	}
}
