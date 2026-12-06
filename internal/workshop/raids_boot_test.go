package workshop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/overlay"
)

// TestRaidsLikeBoot (batch AT8b): on the oracle's data and the original raids batch (X8:
// raids.json and its AIs, as in bf-dev), a raid map, a boss and two raid quests created by the
// workshop as on its pages:
//   - map 8900, copy of Moize Plains Lv. 1 (map 1), points renamed;
//   - boss 890000, copy of Tech Armor Beiorg (51800, described in raids.json: its figures come
//     from there), body HP changed; its parts under monsters 89000001 and 89000002;
//   - quest 89000, copy of Electric Menace (7001: its route groups from raids.json, its boss
//     and its boss routes) in class 1, which places the workshop boss;
//   - quest 89010, copy of Fire Eater (2000) on the workshop map, with Edelma (10000) and
//     one more condition (three enemies defeated).
//
// Form rejections (one boss too many, points missing from a map), each one validated as ready,
// preview (client raid tables, their size, the warning; raids.json validated with the quests and
// the boss that the same write adds, X8 on the proposed state; alone, it would be rejected),
// publication at once. Then a real startup: X21 taken, X8 taken with the two new quests, the
// tables announced by MstVersions under the name of server/client_raids.json and their parts
// decrypted, the quests permitted to class 1, the original route battle and the battle of the
// new boss with the workshop's figures. Skips without the data.
func TestRaidsLikeBoot(t *testing.T) {
	batch, err := os.ReadFile(cachetest.Layer("raids-origine-2026-11-12/server/raids.json"))
	if err != nil {
		t.Skip(err)
	}
	ais, err := os.ReadFile(cachetest.Layer("raids-origine-2026-11-12/server/archive/ai.json"))
	if err != nil {
		t.Skip(err)
	}
	o := newOracleWorkshop(t, func(balance string) {
		writeFile(t, filepath.Join(balance, "server", "raids.json"), batch)
		writeFile(t, filepath.Join(balance, "server", "archive", "ai.json"), ais)
	})
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetRaidsForTest(nil)
		cache.SetInstance(prev)
		gmeboot.SetDirs("", "")
	})
	forge.SetClientArchiveRoot(filepath.Join(o.dir, "archive"))
	bootPlaces(t, o)
	if forge.LoadRaidsAtBoot(gmeraid.OriginSource()) == nil {
		t.Fatalf("raids batch rejected: %+v", forge.GetRaidsStatus())
	}
	s := o.s

	// The map.
	cf, err := s.NewForm(ctx, raidMapKindID, "1")
	if err != nil || cf.Get("id") != "8900" || cf.Get("name") != "Moize Plains Lv. 1" ||
		cf.Get("points") != "Camp | Gentle River Bank | Sunlit Woods | Luminous Forest" {
		t.Fatalf("new map: %v %v", cf, err)
	}
	cf["name"], cf["points"] = "Atelier Map", "Atelier Camp | River | Woods"
	if _, err := s.Create(ctx, o.actor, raidMapKindID, cf); !strings.Contains(inputField(err, "points"), "The template map has 4 point(s)") {
		t.Fatalf("missing points: %v", err)
	}
	cf["points"] = "Atelier Camp | Atelier River | Atelier Woods | Atelier Forest"
	raidMap, err := s.Create(ctx, o.actor, raidMapKindID, cf)
	if err != nil {
		t.Fatal(err)
	}

	// The boss: Beiorg's figures in raids.json.
	bf, err := s.NewForm(ctx, bossRaidKindID, "51800")
	if err != nil || bf.Get("id") != "890000" || bf.Get("name") != "Tech Armor Beiorg" || bf.Get("hp") != "26000000" || bf.Get("element") != "4" {
		t.Fatalf("new boss: %v %v", bf, err)
	}
	var parts []overlay.RaidsMonsterDoc
	if json.Unmarshal([]byte(bf.Get("parts")), &parts) != nil || len(parts) != 2 || len(parts[1].Skills) == 0 {
		t.Fatalf("parts: %s", bf.Get("parts"))
	}
	bf["name"], bf["hp"], bf["act_min"], bf["act_max"] = "Atelier Boss", "123456", "3", "2"
	if _, err := s.Create(ctx, o.actor, bossRaidKindID, bf); !strings.Contains(inputField(err, "act_min"), "do not exceed") {
		t.Fatalf("actions: %v", err)
	}
	bf["act_min"] = "1"
	boss, err := s.Create(ctx, o.actor, bossRaidKindID, bf)
	if err != nil {
		t.Fatal(err)
	}

	// The quest copied from Electric Menace, in class 1, with the workshop boss.
	qf, err := s.NewForm(ctx, raidQuestKindID, "7001")
	if err != nil || qf.Get("id") != "89000" || qf.Get("boss") != "51800" || qf.Get("victory") != "boss:1" || qf.Get("map") != "14" {
		t.Fatalf("new quest: %v %v", qf, err)
	}
	var route []overlay.RaidsGroupDoc
	if json.Unmarshal([]byte(qf.Get("route")), &route) != nil || len(route) != 20 {
		t.Fatalf("route groups copied from raids.json: %d", len(route))
	}
	qf["name"], qf["class"], qf["boss"] = "Atelier Raid", "1", "890000,10000"
	if _, err := s.Create(ctx, o.actor, raidQuestKindID, qf); !strings.Contains(inputField(err, "boss"), "The template quest places 1 boss(es)") {
		t.Fatalf("boss too many: %v", err)
	}
	qf["boss"] = "890000"
	q1, err := s.Create(ctx, o.actor, raidQuestKindID, qf)
	if err != nil {
		t.Fatal(err)
	}
	// The quest copied from Fire Eater, on the workshop map; a map without the template's points
	// is rejected.
	qf2, err := s.NewForm(ctx, raidQuestKindID, "2000")
	if err != nil || qf2.Get("id") != "89010" || qf2.Get("boss") != "10000" {
		t.Fatalf("second quest: %v %v", qf2, err)
	}
	qf2["name"], qf2["map"] = "Atelier Raid Two", "102"
	if _, err := s.Create(ctx, o.actor, raidQuestKindID, qf2); !strings.Contains(inputField(err, "map"), "does not have the points") {
		t.Fatalf("map without the points: %v", err)
	}
	qf2["map"], qf2["victory"], qf2["cost"] = "8900", "boss:1;monster:0:3", "2"
	q2, err := s.Create(ctx, o.actor, raidQuestKindID, qf2)
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range []*Draft{raidMap, boss, q1, q2} {
		cur, err := s.Get(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		j, err := s.Judge(ctx, cur)
		if err != nil || j.Status != VerdictReady {
			t.Fatalf("%s %s: %+v %v", cur.Kind, cur.Ident, j, err)
		}
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || plan.Kept.AnyRaid() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	var paths []string
	for _, c := range plan.Changes {
		paths = append(paths, c.Path)
	}
	slices.Sort(paths)
	want := []string{overlay.PathClientRaids, "server/mst/raid_boss_mst.json", "server/mst/raid_boss_parts_mst.json",
		"server/mst/raid_boss_route_mst.json", "server/mst/raid_map_mst.json", "server/mst/raid_mission_boss_mst.json",
		"server/mst/raid_mission_clear_cnd_mst.json", "server/mst/raid_mission_mst.json", "server/mst/raid_mission_point_mst.json",
		"server/mst/raid_point_mst.json", "server/mst/raid_user_route_mst.json", overlay.PathRaids}
	if !slices.Equal(paths, want) {
		t.Fatalf("changes: %v", paths)
	}
	var tables []string
	for _, tb := range plan.Tables {
		if !tb.Raid || tb.Bytes <= 0 {
			t.Fatalf("table: %+v", tb)
		}
		tables = append(tables, tb.ID)
	}
	if len(tables) != 10 || slices.Contains(tables, "F_RAID_BATTLE_GROUP_MST") || !strings.Contains(en(plan.RaidsWarning()), "MB") {
		t.Fatalf("tables: %v %q", tables, plan.RaidsWarning())
	}
	// X8 on the proposed state: raids.json is validated with the quests and the boss the write
	// adds; alone, it would be rejected.
	for _, f := range plan.Report.Files {
		if f.Spec.Path == overlay.PathRaids && (f.After.Refused() || !strings.Contains(f.After.Summary.String(), "8 raid quests")) {
			t.Fatalf("raids.json with the quests: %+v", f.After)
		}
	}
	for _, c := range plan.Changes {
		if c.Path != overlay.PathRaids {
			continue
		}
		rep, err := o.ov.Validate(ctx, []overlay.Change{c})
		if err != nil || !rep.Blocked || !strings.Contains(rep.Files[0].After.Error, "is not a raid mission") {
			t.Fatalf("raids.json alone: %+v %v", rep, err)
		}
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	bootPlaces(t, o)
	st := forge.GetClientRaidsStatus()
	if !st.Applied || !slices.Equal(st.Quests, []string{"89000", "89010"}) || !slices.Equal(st.Bosses, []string{"890000"}) ||
		!slices.Equal(st.Maps, []string{"8900"}) || len(st.Tables) != 10 {
		t.Fatalf("X21: %+v", st)
	}
	if forge.LoadRaidsAtBoot(gmeraid.OriginSource()) == nil {
		t.Fatalf("X8 at startup: %+v", forge.GetRaidsStatus())
	}
	if rs := forge.GetRaidsStatus(); rs.Quests != 8 || rs.Bosses != 8 || rs.DropBosses != 98 {
		t.Fatalf("X8: %+v", rs)
	}
	gmeboot.SetDirs(filepath.Join(o.dir, "game_content"), o.dir)
	announced := 0
	for _, r := range gmeboot.MstVersions() {
		for _, tb := range st.Tables {
			if r.ID == tb.ID && int32(r.Version) == tb.Version && tb.Source == forge.PathClientRaids {
				announced++
			}
		}
	}
	if announced != 10 {
		t.Fatalf("MstVersions: %d", announced)
	}
	if r := clientRow(t, "F_RAID_MISSION_MST", "4WbIjfB3", "j28VNcUW", "89000"); r == nil || r["0iAIR2LP"] != "Atelier Raid" || r["7x3pPB2C"] != "1" ||
		r["H9sx5D08"] != "14" {
		t.Fatalf("F_RAID_MISSION_MST: %v", r)
	}
	if r := clientRow(t, "F_RAID_MISSION_BOSS_MST", "yu28TMIo", "SP29fLtH", "8900000"); r == nil || r["tA4T0GXB"] != "890000" || r["j28VNcUW"] != "89000" {
		t.Fatalf("placement: %v", r)
	}
	if r := clientRow(t, "F_RAID_BOSS_ROUTE_MST", "L4pBaT0q", "SP29fLtH", "8900000"); r == nil {
		t.Fatal("copied boss route missing")
	}
	if r := clientRow(t, "F_RAID_BOSS_PARTS_MST", "6de7rGsP", "o49dYfpH", "89000002"); r == nil || r["tA4T0GXB"] != "890000" {
		t.Fatalf("part: %v", r)
	}
	if r := clientRow(t, "F_RAID_POINT_MST", "76rVpcGL", "f3L8HeKn", "Atelier River"); r == nil || r["H9sx5D08"] != "8900" || r["PV3gH1Yf"] != "2" {
		t.Fatalf("point: %v", r)
	}
	if r := clientRow(t, "F_RAID_MISSION_CLEAR_CND_MST", "E81Hkv3g", "FcKX8O65", "8901001"); r == nil || r["3l52Vq2h"] != "2:0:3" || r["XuJL4pc5"] != "2" {
		t.Fatalf("second condition: %v", r)
	}
	if r := clientRow(t, "F_RAID_USER_ROUTE_MST", "Ny6rB7HV", "E0VbaLr7", "8901000"); r == nil || r["69vnphig"] != "2" || r["j28VNcUW"] != "89010" {
		t.Fatalf("route: %v", r)
	}

	// The quests permitted to class 1, served with their X8 battles.
	permitted := map[string]bool{}
	for _, p := range gmeraid.PermittedMissions(1) {
		permitted[p.MissionID] = true
	}
	if !permitted["89000"] || !permitted["89010"] {
		t.Fatal("new quests not allowed to class 1")
	}
	if b := gmeraid.BossBattle(89000, 890000, 1, gmeraid.InitialBossParts(890000, 1)); b == nil || len(b.Monsters) == 0 {
		t.Fatal("new boss battle")
	} else {
		var hp, names []string
		for _, m := range b.Monsters {
			names = append(names, m.BaseName)
		}
		for _, p := range *b.BossParts {
			hp = append(hp, p.MonsterID+":"+strconv.FormatInt(int64(p.NowHp), 10))
		}
		if !slices.Contains(hp, "89000001:123456") && !slices.Contains(hp, "89000002:123456") {
			t.Fatalf("body HP: %v", hp)
		}
		if !slices.Contains(names, "Atelier Boss") {
			t.Fatalf("names: %v", names)
		}
	}
	if b := gmeraid.RouteBattle(89000, 14, 2, 1, 7); b == nil || len(b.Monsters) == 0 {
		t.Fatal("route battle of 89000")
	}
}
