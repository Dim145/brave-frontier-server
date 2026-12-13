package challenge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

// useArenaBots writes server/arena_bots.json in a fresh overlay root and returns the settings
// the server reads from it.
func useArenaBots(t *testing.T, text string) forge.ArenaBots {
	t.Helper()
	prev := forge.BalanceRoot()
	root := t.TempDir()
	path := filepath.Join(root, "server", "arena_bots.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	forge.SetBalanceRoot(root)
	t.Cleanup(func() {
		_ = os.Remove(path)
		forge.GetArenaBots() // the file is gone: the next test starts without settings
		forge.SetBalanceRoot(prev)
	})
	bots, ok := forge.GetArenaBots()
	if !ok {
		t.Fatalf("arena_bots.json not taken: %+v", forge.GetArenaBotsStatus())
	}
	return bots
}

func botUnits(t *testing.T, snap *ArenaSnapshot) ([]map[string]string, []map[string]string) {
	t.Helper()
	if snap == nil {
		t.Fatal("bot nil")
	}
	var units, party []map[string]string
	if err := json.Unmarshal([]byte(snap.Units), &units); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(snap.Party), &party); err != nil {
		t.Fatal(err)
	}
	return units, party
}

// Extension X27: a generated bot is five different units of the pool, at the player's level,
// with a leader; the same id gives the same squad; the settings change the level, the stats,
// the rarities, the element, the style and the name.
func TestArenaGeneratedBotOracle(t *testing.T) {
	useOracle(t)
	bots := useArenaBots(t, `{"format": 1, "enabled": true}`)

	id := Arena.GeneratedBotID(bots, "")
	if !strings.HasPrefix(id, "ARENABOTX") || len(id) != 18 || id[17] != '0' || !Arena.IsBotID(id) || !Arena.IsGeneratedBotID(id) {
		t.Fatalf("id %q", id)
	}
	snap := Arena.BotSnapshot(id, 30, 1000)
	units, party := botUnits(t, snap)
	if len(units) != 5 || len(party) != 5 || !snap.IsBot || snap.Level != 30 || snap.Points < 900 || snap.Points > 1100 ||
		snap.RankID != Arena.RankForPoints(snap.Points) || snap.Name == "" || snap.LeaderLv != 30 {
		t.Fatalf("bot %+v", snap)
	}
	if again := Arena.BotSnapshot(id, 30, 1000); again.Units != snap.Units || again.Party != snap.Party ||
		again.Name != snap.Name || again.Points != snap.Points {
		t.Fatal("the same id must give the same squad")
	}
	seen := map[string]bool{}
	for i, u := range units {
		mst := findUnitMst(Atoi(u["P_UNIT_ID"]))
		if mst == nil || seen[u["P_UNIT_ID"]] || int32(mst.Kind) != 0 || int32(mst.Rarity) < 5 || int32(mst.AiID) <= 0 {
			t.Fatalf("unit %d: %v", i, u)
		}
		seen[u["P_UNIT_ID"]] = true
		if lv := Atoi(u["P_LV"]); lv != min(30, int32(mst.MaxLv)) || u["P_SKILL_ID"] == "" || u["P_SKILL_ID"] == "0" {
			t.Fatalf("unit %d: %v", i, u)
		}
		if typ := Atoi(u["P_UNIT_TYPE_ID"]); typ < 1 || typ > 5 {
			t.Fatalf("type %v", u)
		}
		if want := statAt(mst, 30, int32(mst.MinAtk), int32(mst.MaxAtk)); Atoi(u["P_ATK"]) != want {
			t.Fatalf("ATK %v, want %d", u, want)
		}
		if party[i]["P_USER_UNIT_ID"] != u["P_USER_UNIT_ID"] || party[i]["P_DISPORDER"] != itoa(int32(i)) ||
			(party[i]["P_MEMBER_TYPE"] == "0") != (i == 0) {
			t.Fatalf("party %v", party)
		}
	}
	if snap.LeaderUnitID != units[0]["P_UNIT_ID"] {
		t.Fatalf("leader %q", snap.LeaderUnitID)
	}
	if !strings.Contains(snap.Team, `"P_LV":"30","P_USER_ID":"`+id+`"`) {
		t.Fatalf("team %s", snap.Team)
	}
	if Arena.BotSnapshot("ARENABOTXzz", 30, 0) != nil || Arena.BotSnapshot("ARENABOTX0000000a7", 30, 0) != nil {
		t.Fatal("malformed generated id: nil expected")
	}

	// Level and stats: 150% of the level (capped by max_lv), 200% of the stats.
	useArenaBots(t, `{"format": 1, "enabled": true, "level_pct": 150, "stats_pct": 200, "names": ["Ignis"]}`)
	strong := Arena.BotSnapshot(id, 30, 1000)
	strongUnits, _ := botUnits(t, strong)
	if strong.Name != "Ignis" || strong.Level != 30 {
		t.Fatalf("named bot %+v", strong)
	}
	for i, u := range strongUnits {
		mst := findUnitMst(Atoi(u["P_UNIT_ID"]))
		lv := min(45, int32(mst.MaxLv))
		if u["P_UNIT_ID"] != units[i]["P_UNIT_ID"] || Atoi(u["P_LV"]) != lv ||
			Atoi(u["P_HP"]) != 2*statAt(mst, lv, int32(mst.MinHp), int32(mst.MaxHp)) {
			t.Fatalf("unit %d at 150%%/200%%: %v", i, u)
		}
	}

	// Rarities and style: Omni only, the strongest attackers.
	bots = useArenaBots(t, `{"format": 1, "enabled": true, "rarity_min": 8, "rarity_max": 8, "style": "offensive"}`)
	all := arenaBotPool(forge.ArenaBots{RarityMin: 8, RarityMax: 8}, 0)
	top := arenaBotPool(bots, 0)
	if len(all) < 15 || len(top) != max(5, len(all)/3) {
		t.Fatalf("pool %d, offensive %d", len(all), len(top))
	}
	floor := int32(top[len(top)-1].MaxAtk)
	for _, u := range all {
		if int32(u.MaxAtk) > floor {
			found := false
			for _, v := range top {
				found = found || v == u
			}
			if !found {
				t.Fatalf("unit %d (ATK %d) left out of the offensive pool (floor %d)", int32(u.ID), int32(u.MaxAtk), floor)
			}
		}
	}
	omni, _ := botUnits(t, Arena.BotSnapshot(Arena.GeneratedBotID(bots, ""), 80, 0))
	for _, u := range omni {
		if mst := findUnitMst(Atoi(u["P_UNIT_ID"])); int32(mst.Rarity) != 8 || int32(mst.MaxAtk) < floor {
			t.Fatalf("offensive Omni bot: %v", u)
		}
	}

	// Elements: "counter" answers a fire leader with water; "mono" shares one element.
	bots = useArenaBots(t, `{"format": 1, "enabled": true, "elements": "counter"}`)
	fire := ""
	for _, u := range arenaBotPool(bots, 1) {
		fire = itoa(int32(u.ID))
		break
	}
	counter := Arena.GeneratedBotID(bots, fire)
	if fire == "" || counter[17] != '2' {
		t.Fatalf("counter to fire leader %q: %q", fire, counter)
	}
	for _, u := range botUnitsOf(t, Arena.BotSnapshot(counter, 50, 0)) {
		if int32(findUnitMst(Atoi(u["P_UNIT_ID"])).Element) != 2 {
			t.Fatalf("counter bot: %v", u)
		}
	}
	if id := Arena.GeneratedBotID(bots, ""); id[17] != '0' {
		t.Fatalf("counter without a leader: any element, %q", id)
	}
	bots = useArenaBots(t, `{"format": 1, "enabled": true, "elements": "mono"}`)
	mono := Arena.GeneratedBotID(bots, "")
	element := int32(mono[17] - '0')
	if element < 1 || element > 6 {
		t.Fatalf("mono %q", mono)
	}
	for _, u := range botUnitsOf(t, Arena.BotSnapshot(mono, 50, 0)) {
		if int32(findUnitMst(Atoi(u["P_UNIT_ID"])).Element) != element {
			t.Fatalf("mono bot: %v", u)
		}
	}

	// A pool of fewer than five units: no generated bot.
	bots = useArenaBots(t, `{"format": 1, "enabled": true, "rarity_min": 1, "rarity_max": 1}`)
	if len(arenaBotPool(bots, 0)) < 5 && Arena.GeneratedBotID(bots, "") != "" {
		t.Fatal("small pool: no id expected")
	}
}

func botUnitsOf(t *testing.T, snap *ArenaSnapshot) []map[string]string {
	t.Helper()
	units, _ := botUnits(t, snap)
	return units
}
