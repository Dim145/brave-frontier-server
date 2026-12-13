package forge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// raidsTestSource: raid mission 7001 has boss 51800 (body 218301, side 218401); mission
// 7000 has boss 51700 (one part, 218002); items 10717 and 10600 exist; AI 999 and unit
// 99999 make the dry run fail.
func raidsTestSource() RaidsSource {
	return RaidsSource{
		MissionBosses: func(missionID int32) ([]int32, bool) {
			switch missionID {
			case 7001:
				return []int32{51800}, true
			case 7000:
				return []int32{51700}, true
			}
			return nil, false
		},
		BossParts: func(bossID int32) (map[uint32]bool, bool) {
			switch bossID {
			case 51800:
				return map[uint32]bool{218301: true, 218401: false}, true
			case 51700:
				return map[uint32]bool{218002: true}, true
			}
			return nil, false
		},
		Item: func(itemID int32) bool { return itemID == 10717 || itemID == 10600 },
		RouteProblem: func(missionID int32, group RaidGroup) string {
			for _, m := range group.Monsters {
				if m.AiID == 999 {
					return "dry run: ais"
				}
				if m.UnitID == 99999 {
					return "dry run: monsters"
				}
			}
			return ""
		},
		BossProblem: func(missionID, bossID int32, parts map[uint32]RaidMonster) string {
			for _, m := range parts {
				if m.AiID == 999 {
					return "dry run: ais"
				}
			}
			return ""
		},
	}
}

const (
	raidTestEnemy = `{"id": 44655, "name": "Ocypete", "unit_id": 40052, "position": "180:302", "hp": 15100, "atk": 1270, "def": 300, "ai_id": 20, "act_min": 2, "act_max": 2}`
	raidTestBody  = `{"id": 218301, "name": "Tech Armor Beiorg", "element": 4, "hp": 26000000, "atk": 4500, "def": 3000, "ai_id": 84600, "act_min": 3, "act_max": 3,
		"skills": [{"skill_id": 2000, "show_name": true}],
		"ailment_resists": {"poison": 100, "weak": 20, "sick": 100, "injury": 50, "curse": 100, "paralysis": 100}}`
	raidTestSide  = `{"id": 218401, "name": "Beiorg - Lower Body", "element": 4, "hp": 22000000, "atk": 5500, "def": 1200, "ai_id": 84601, "act_min": 3, "act_max": 3}`
	raidTestQuest = `{"mission_id": 7001, "name": "Electric Menace",
		"route": [{"name": "groupe 1", "monsters": [` + raidTestEnemy + `]}],
		"bosses": [{"boss_id": 51800, "parts": [` + raidTestBody + `, ` + raidTestSide + `]}]}`
	raidTestDrops = `{"boss_id": 51800, "parts": [{"monster_id": 218301,
		"guaranteed": [{"item_id": 10717, "count": 2}],
		"random": [{"item_id": 10600, "rate": 5000, "count": 1}]}]}`
)

// TestParseRaids checks the strict reading of server/raids.json (extension X8), each
// rejection.
func TestParseRaids(t *testing.T) {
	src := raidsTestSource()
	p := ParseRaids([]byte(`{"format": 1, "quests": [`+raidTestQuest+`], "drops": [`+raidTestDrops+`]}`), src)
	if p.Raids == nil || p.Error != "" {
		t.Fatalf("valid file rejected: %q", p.Error)
	}
	r := p.Raids
	if len(r.Quests) != 1 || r.Quests[0].MissionID != 7001 || r.Quests[0].RouteGroups != 1 ||
		len(r.Quests[0].Bosses) != 1 || r.Quests[0].Bosses[0] != 51800 || r.BossMission[51800] != 7001 {
		t.Fatalf("quests: %+v", r.Quests)
	}
	enemy := r.Routes[7001][0].Monsters[0]
	if len(r.Routes[7001]) != 1 || enemy.ID != 44655 || enemy.UnitID != 40052 || enemy.Position != "180:302" ||
		enemy.Hp != 15100 || enemy.Atk != 1270 || enemy.Def != 300 || enemy.AiID != 20 || enemy.ActMin != 2 ||
		enemy.ActMax != 2 || enemy.Element != 0 || enemy.Resists != nil || len(enemy.Skills) != 0 {
		t.Fatalf("route enemy: %+v", enemy)
	}
	body := r.Bosses[51800][218301]
	if len(r.Bosses[51800]) != 2 || body.Hp != 26000000 || body.Element != 4 || body.UnitID != 0 || body.Position != "" ||
		len(body.Skills) != 1 || body.Skills[0].SkillID != 2000 || !body.Skills[0].ShowName ||
		body.Resists == nil || body.Resists.Weak != 20 || body.Resists.Injury != 50 {
		t.Fatalf("boss body: %+v", body)
	}
	drops := r.Drops[51800][218301]
	if len(drops.Guaranteed) != 1 || drops.Guaranteed[0] != (RaidDropLine{ItemID: 10717, Count: 2}) ||
		len(drops.Random) != 1 || drops.Random[0] != (RaidRandomLine{ItemID: 10600, Rate: 5000, Count: 1}) {
		t.Fatalf("drops: %+v", drops)
	}
	// Loot alone, or quests alone, make a valid file.
	if p := ParseRaids([]byte(`{"format": 1, "drops": [`+raidTestDrops+`]}`), src); p.Raids == nil || len(p.Raids.Quests) != 0 {
		t.Errorf("loot only: %q", p.Error)
	}
	if p := ParseRaids([]byte(`{"format": 1, "quests": [`+raidTestQuest+`]}`), src); p.Raids == nil || len(p.Raids.Drops) != 0 {
		t.Errorf("quests only: %q", p.Error)
	}
	// Without a source (nil fields), only the shape counts.
	if p := ParseRaids([]byte(`{"format": 1, "quests": [{"mission_id": 1, "route": [{"name": "", "monsters": [`+
		raidTestEnemy+`]}]}]}`), RaidsSource{}); p.Raids == nil {
		t.Errorf("empty source: %q", p.Error)
	}

	quest := func(body string) string { return `{"format": 1, "quests": [` + body + `]}` }
	route := func(monsters string) string {
		return quest(`{"mission_id": 7001, "route": [{"name": "g", "monsters": [` + monsters + `]}]}`)
	}
	boss := func(parts string) string {
		return quest(`{"mission_id": 7001, "bosses": [{"boss_id": 51800, "parts": [` + parts + `]}]}`)
	}
	drop := func(body string) string { return `{"format": 1, "drops": [` + body + `]}` }
	part := func(lines string) string {
		return drop(`{"boss_id": 51800, "parts": [{"monster_id": 218301, ` + lines + `}]}`)
	}
	enemyWith := func(old, new string) string { return strings.Replace(raidTestEnemy, old, new, 1) }
	sideWith := func(old, new string) string { return strings.Replace(raidTestSide, old, new, 1) }
	for _, c := range []struct{ text, want string }{
		// The shape of the file.
		{`[]`, "does not read"},
		{`{"format": 1, "drops": [` + raidTestDrops + `]} {}`, "must be a single JSON object"},
		{`{"format": 2, "drops": [` + raidTestDrops + `]}`, "format must be 1."},
		{`{"drops": [` + raidTestDrops + `]}`, "format must be 1."},
		{`{"format": 1}`, "names no quest and no drop"},
		{`{"format": 1, "quests": [], "drops": []}`, "names no quest and no drop"},
		{`{"format": 1, "nope": 1}`, "unknown field"},
		{quest(`{"mission_id": 7001, "nope": 1}`), "unknown field"},
		// The quests.
		{quest(`{"name": "x"}`), "a quest needs a mission_id above 0."},
		{quest(`{"mission_id": 0}`), "a quest needs a mission_id above 0."},
		{quest(`{"mission_id": 1.5}`), "does not read"},
		{quest(raidTestQuest + `, ` + raidTestQuest), "Quest 7001 is listed twice."},
		{quest(`{"mission_id": 4242, "route": [{"name": "g", "monsters": [` + raidTestEnemy + `]}]}`), "Quest 4242 is not a raid mission"},
		{quest(`{"mission_id": 7001}`), "Quest 7001 has no route group and no boss."},
		{quest(`{"mission_id": 7001, "name": "` + strings.Repeat("x", 65) + `", "route": []}`), "name is longer than 64 bytes"},
		// The route groups.
		{quest(`{"mission_id": 7001, "route": [{"monsters": [` + raidTestEnemy + `]}]}`), "route group 1 needs a name"},
		{route(``), "route group 1 has 0 monsters (1 to 6)."},
		{route(strings.Repeat(raidTestEnemy+`, `, 6) + raidTestEnemy), "route group 1 has 7 monsters (1 to 6)."},
		{route(raidTestEnemy + `, ` + raidTestEnemy), "route group 1 lists monster 44655 twice."},
		{route(enemyWith(`"id": 44655, `, ``)), "a monster needs an id above 0."},
		{route(enemyWith(`"id": 44655`, `"id": 0`)), "a monster needs an id above 0."},
		{route(enemyWith(`"name": "Ocypete", `, ``)), "Monster 44655 needs a name"},
		{route(enemyWith(`"name": "Ocypete"`, `"name": ""`)), "Monster 44655 needs a name"},
		{route(enemyWith(`"hp": 15100, `, ``)), "Monster 44655 has no hp."},
		{route(enemyWith(`"atk": 1270, `, ``)), "Monster 44655 has no atk."},
		{route(enemyWith(`"def": 300, `, ``)), "Monster 44655 has no def."},
		{route(enemyWith(`"ai_id": 20, `, ``)), "Monster 44655 has no ai_id."},
		{route(enemyWith(`"act_min": 2, `, ``)), "Monster 44655 has no act_min."},
		{route(enemyWith(`, "act_max": 2`, ``)), "Monster 44655 has no act_max."},
		{route(enemyWith(`"hp": 15100`, `"hp": 0`)), "Monster 44655: hp must be at least 1."},
		{route(enemyWith(`"hp": 15100`, `"hp": 2147483648`)), "Monster 44655: hp is above 2147483647."},
		{route(enemyWith(`"hp": 15100`, `"hp": -1`)), "does not read"},
		{route(enemyWith(`"ai_id": 20`, `"ai_id": 0`)), "Monster 44655: ai_id must be above 0."},
		{route(enemyWith(`"act_min": 2`, `"act_min": 3`)), "act_min 3 and act_max 2"},
		{route(enemyWith(`"act_max": 2`, `"act_max": 0`)), "act_min 2 and act_max 0"},
		{route(enemyWith(`"unit_id": 40052, `, ``)), "is a route enemy: it needs a unit_id."},
		{route(enemyWith(`"unit_id": 40052`, `"unit_id": 0`)), "is a route enemy: it needs a unit_id."},
		{route(enemyWith(`"position": "180:302", `, ``)), "is a route enemy: it needs a position"},
		{route(enemyWith(`"180:302"`, `"180"`)), "is a route enemy: it needs a position"},
		{route(enemyWith(`"180:302"`, `"a:b"`)), "is a route enemy: it needs a position"},
		{route(enemyWith(`"180:302"`, `":302"`)), "is a route enemy: it needs a position"},
		{route(enemyWith(`"act_max": 2`, `"act_max": 2, "element": 4`)), "is a route enemy: its element is its unit's"},
		{route(enemyWith(`"act_max": 2`, `"act_max": 2, "skills": [{"skill_id": 0, "show_name": true}]`)), "a skill needs a skill_id above 0 and show_name."},
		{route(enemyWith(`"act_max": 2`, `"act_max": 2, "skills": [{"skill_id": 5}]`)), "a skill needs a skill_id above 0 and show_name."},
		{route(enemyWith(`"act_max": 2`, `"act_max": 2, "ailment_resists": {"poison": 100}`)), "ailment_resists needs poison, weak, sick, injury, curse and paralysis"},
		{route(enemyWith(`"act_max": 2`, `"act_max": 2, "ailment_resists": {"poison": 101, "weak": 0, "sick": 0, "injury": 0, "curse": 0, "paralysis": 0}`)), "each from 0 to 100"},
		{route(enemyWith(`"ai_id": 20`, `"ai_id": 999`)), "route group 1 would not start: dry run: ais"},
		{route(enemyWith(`"unit_id": 40052`, `"unit_id": 99999`)), "route group 1 would not start: dry run: monsters"},
		// The bosses.
		{quest(`{"mission_id": 7001, "bosses": [{"parts": [` + raidTestBody + `]}]}`), "a boss needs a boss_id above 0."},
		{quest(`{"mission_id": 7001, "bosses": [{"boss_id": 51700, "parts": [` + raidTestBody + `]}]}`), "boss 51700 is not a boss of this mission"},
		{quest(`{"mission_id": 7001, "bosses": [{"boss_id": 51800, "parts": []}]}`), "boss 51800 has 0 parts (1 to 8)."},
		{quest(`{"mission_id": 7001, "bosses": [{"boss_id": 51800, "parts": [` + raidTestBody + `, ` + raidTestSide + `]},
			{"boss_id": 51800, "parts": [` + raidTestBody + `, ` + raidTestSide + `]}]}`), "Boss 51800 is described twice."},
		{boss(raidTestBody + `, ` + raidTestBody), "boss 51800 lists part 218301 twice."},
		{boss(raidTestBody), "boss 51800 names 1 of its 2 parts: every part is needed."},
		{boss(raidTestBody + `, ` + sideWith(`"id": 218401`, `"id": 218402`)), "monster 218402 is not one of its parts"},
		{boss(raidTestBody + `, ` + sideWith(`"element": 4, `, ``)), "is a boss part: it needs an element from 1 to 6."},
		{boss(raidTestBody + `, ` + sideWith(`"element": 4`, `"element": 7`)), "is a boss part: it needs an element from 1 to 6."},
		{boss(raidTestBody + `, ` + sideWith(`"element": 4`, `"element": 4, "unit_id": 10011`)), "is a boss part: it takes no unit_id and no position"},
		{boss(raidTestBody + `, ` + sideWith(`"element": 4`, `"element": 4, "position": "1:1"`)), "is a boss part: it takes no unit_id and no position"},
		{boss(raidTestBody + `, ` + sideWith(`"ai_id": 84601`, `"ai_id": 999`)), "boss 51800 would not start: dry run: ais"},
		// The loot.
		{drop(`{"parts": []}`), "drops: an entry needs a boss_id above 0."},
		{drop(raidTestDrops + `, ` + raidTestDrops), "Drops of boss 51800 are listed twice."},
		{drop(`{"boss_id": 4242, "parts": [{"monster_id": 1, "guaranteed": [{"item_id": 10717, "count": 1}]}]}`), "Drops of boss 4242: the boss has no parts in RaidBossPartsMst."},
		{drop(`{"boss_id": 51800, "parts": []}`), "Drops of boss 51800 name 0 parts (1 to 8)."},
		{drop(`{"boss_id": 51800, "parts": [{"guaranteed": [{"item_id": 10717, "count": 1}]}]}`), "a part needs a monster_id above 0."},
		{drop(`{"boss_id": 51800, "parts": [{"monster_id": 9, "guaranteed": [{"item_id": 10717, "count": 1}]}]}`), "part 9 is not one of the boss's parts"},
		{drop(`{"boss_id": 51800, "parts": [{"monster_id": 218301, "guaranteed": [{"item_id": 10717, "count": 1}]},
			{"monster_id": 218301, "guaranteed": [{"item_id": 10717, "count": 1}]}]}`), "part 218301 is listed twice."},
		{part(`"guaranteed": [], "random": []`), "part 218301 names no drop."},
		{part(`"guaranteed": [{"count": 1}]`), "a drop needs an item_id above 0 and a count."},
		{part(`"guaranteed": [{"item_id": 10717}]`), "a drop needs an item_id above 0 and a count."},
		{part(`"guaranteed": [{"item_id": 10717, "count": 0}]`), "count 0 of item 10717 (1 to 99)."},
		{part(`"guaranteed": [{"item_id": 10717, "count": 100}]`), "count 100 of item 10717 (1 to 99)."},
		{part(`"guaranteed": [{"item_id": 4242, "count": 1}]`), "item 4242 is not in item_mst."},
		{part(`"guaranteed": [{"item_id": 10717, "count": 1, "rate": 5000}]`), "a guaranteed drop takes no rate."},
		{part(`"random": [{"item_id": 10600, "count": 1}]`), "a random drop needs a rate from 1 to 10000."},
		{part(`"random": [{"item_id": 10600, "count": 1, "rate": 0}]`), "a random drop needs a rate from 1 to 10000."},
		{part(`"random": [{"item_id": 10600, "count": 1, "rate": 10001}]`), "a random drop needs a rate from 1 to 10000."},
		{part(`"random": [{"item_id": 4242, "count": 1, "rate": 10}]`), "item 4242 is not in item_mst."},
		{part(`"random": [` + strings.Repeat(`{"item_id": 10600, "count": 1, "rate": 10}, `, 16) + `{"item_id": 10600, "count": 1, "rate": 10}]`), "more than 16 guaranteed or random drops"},
		{part(`"random": [{"item_id": 10600, "count": 1, "rate": 10, "param": 24}]`), "unknown field"},
	} {
		p := ParseRaids([]byte(c.text), src)
		if p.Raids != nil || !strings.Contains(p.Error, c.want) {
			t.Errorf("%s: %q, want %q (taken: %v)", c.text, p.Error, c.want, p.Raids != nil)
		}
	}
	big := `{"format": 1, "drops": [` + raidTestDrops + `]` + strings.Repeat(" ", 4<<20) + `}`
	if p := ValidateRaids([]byte(big), src); p.Raids != nil || !strings.Contains(p.Error, "at most 4 MiB") {
		t.Errorf("file too large: %q", p.Error)
	}
}

// TestLoadRaidsAtBoot checks that without a root or without a file there is nothing (no
// status report, no raids taken); a rejected file applies nothing and says why; a taken
// file is returned; once removed, the next startup applies nothing.
func TestLoadRaidsAtBoot(t *testing.T) {
	prev := BalanceRoot()
	t.Cleanup(func() {
		SetBalanceRoot(prev)
		SetRaidsForTest(nil)
		raidsState.Lock()
		raidsState.status = RaidsStatus{}
		raidsState.Unlock()
	})
	src := raidsTestSource()

	SetBalanceRoot("")
	if got := LoadRaidsAtBoot(src); got != nil || GetRaidsStatus() != (RaidsStatus{}) || RaidsApplied() != nil {
		t.Fatalf("no root: %v %+v", got, GetRaidsStatus())
	}
	root := t.TempDir()
	SetBalanceRoot(root)
	if got := LoadRaidsAtBoot(src); got != nil || GetRaidsStatus() != (RaidsStatus{}) || RaidsApplied() != nil {
		t.Fatalf("no file: %v %+v", got, GetRaidsStatus())
	}
	path := filepath.Join(root, "server", "raids.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"format": 1, "quests": [{"mission_id": 4242, "route": [{"name": "g", "monsters": [` + raidTestEnemy + `]}]}]}`)
	if got := LoadRaidsAtBoot(src); got != nil {
		t.Fatal("a rejected file was taken")
	}
	if st := GetRaidsStatus(); !st.Present || st.Applied || st.Sha256 == "" ||
		st.Error != "Quest 4242 is not a raid mission (RaidMissionMst)." || RaidsApplied() != nil {
		t.Fatalf("rejection summary: %+v", st)
	}
	write(`{"format": 1, "quests": [` + raidTestQuest + `], "drops": [` + raidTestDrops + `]}`)
	got := LoadRaidsAtBoot(src)
	if got == nil || RaidsApplied() != got || len(got.Routes[7001]) != 1 || len(got.Bosses[51800]) != 2 || len(got.Drops) != 1 {
		t.Fatalf("valid file: %+v", got)
	}
	if st := GetRaidsStatus(); !st.Present || !st.Applied || st.Error != "" || st.Quests != 1 || st.RouteGroups != 1 ||
		st.Bosses != 1 || st.DropBosses != 1 || st.Sha256 == "" {
		t.Fatalf("status: %+v", st)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := LoadRaidsAtBoot(src); got != nil || GetRaidsStatus() != (RaidsStatus{}) || RaidsApplied() != nil {
		t.Fatalf("file removed: %v %+v", got, GetRaidsStatus())
	}
}

// TestCheckRaids checks the reload of raids.json while the server runs (extension X23): an
// unchanged file reads nothing; a new file is taken; a rejected file leaves the raids in
// service (Kept, the error said); force re-reads an unchanged file (the AIs changed); a
// removed file gives back the server's own raids, as a restart would.
func TestCheckRaids(t *testing.T) {
	prev := BalanceRoot()
	t.Cleanup(func() {
		SetBalanceRoot(prev)
		SetRaidsForTest(nil)
		raidsState.Lock()
		raidsState.status, raidsState.known = RaidsStatus{}, false
		raidsState.Unlock()
	})
	src := raidsTestSource()
	SetBalanceRoot("")
	if CheckRaids(src, true) {
		t.Fatal("no root: changed")
	}
	root := t.TempDir()
	SetBalanceRoot(root)
	path := filepath.Join(root, "server", "raids.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if LoadRaidsAtBoot(src) != nil || CheckRaids(src, false) || CheckRaids(src, true) || RaidsApplied() != nil {
		t.Fatal("no file: something taken")
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		// The identity includes the modification date: move it so that two writes in the
		// same clock tick still differ.
		at := time.Now().Add(time.Duration(len(text)) * time.Second)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	valid := `{"format": 1, "quests": [` + raidTestQuest + `], "drops": [` + raidTestDrops + `]}`
	write(valid)
	if !CheckRaids(src, false) {
		t.Fatal("new file not taken")
	}
	first := RaidsApplied()
	if st := GetRaidsStatus(); first == nil || !st.Applied || !st.Reloaded || st.Quests != 1 || st.Kept {
		t.Fatalf("new file: %+v", st)
	}
	if CheckRaids(src, false) || RaidsApplied() != first {
		t.Fatal("unchanged file read again")
	}
	write(`{"format": 1, "quests": [{"mission_id": 4242, "route": [{"name": "g", "monsters": [` + raidTestEnemy + `]}]}]}`)
	if CheckRaids(src, false) || RaidsApplied() != first {
		t.Fatal("a rejected file replaced the raids in service")
	}
	if st := GetRaidsStatus(); !st.Present || st.Applied || !st.Kept || st.Quests != 1 ||
		st.Error != "Quest 4242 is not a raid mission (RaidMissionMst)." {
		t.Fatalf("rejected file: %+v", st)
	}
	write(valid + " ")
	if !CheckRaids(src, false) || RaidsApplied() == first || GetRaidsStatus().Kept {
		t.Fatalf("fixed file not taken: %+v", GetRaidsStatus())
	}
	second := RaidsApplied()
	if !CheckRaids(src, true) || RaidsApplied() == second {
		t.Fatal("force did not read the file again")
	}
	// The AIs changed and the battles no longer pass: the raids in service stay.
	broken := src
	broken.BossProblem = func(int32, int32, map[uint32]RaidMonster) string { return "dry run: ais" }
	third := RaidsApplied()
	if CheckRaids(broken, true) || RaidsApplied() != third || !GetRaidsStatus().Kept {
		t.Fatalf("force with failing AIs: %+v", GetRaidsStatus())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !CheckRaids(src, false) || RaidsApplied() != nil || GetRaidsStatus().Present {
		t.Fatalf("file removed: %+v", GetRaidsStatus())
	}
	if CheckRaids(src, false) {
		t.Fatal("absent file: changed again")
	}
}
