package forge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Extension X21 (batch AT8b): server/client_raids.json. Reduced raid tables, with the columns
// of the real ones (found on the AT8b proof, a working file outside the repository): the quest 2000
// "Fire Eater" on map 1, the boss 10000 Edelma.

func crQuest(id, name, rc, mapID string) map[string]string {
	return map[string]string{"j28VNcUW": id, "0iAIR2LP": name, "7x3pPB2C": rc, "H9sx5D08": mapID, "qY49LBjw": "1800", "KR6JacN8": "4",
		"HSRhkf70": "", "UJTR1h5r": "0", "Najhr8m6": "8000", "HTVh8a65": "2000", "b5yeVr61": "1:0", "qp37xTDh": name + ".",
		"WDUyI85C": "<color=242:215:145>Target:</color> Edelma", "21VKZo0E": "raid_room_shadow_boss_01", "yTPw0BD7": "raid_room_quest_flame.png",
		"2ty57Bcv": "bf050_raid02_fld.mp3", "N4XVE1uA": "0,0"}
}

func crPlacement(id, quest, boss, init, rest string) map[string]string {
	return map[string]string{"SP29fLtH": id, "j28VNcUW": quest, "tA4T0GXB": boss, "i5r7Vjkq": init, "E0yfb8eK": rest, "g9EcMPR6": "1",
		"P6uVAa3m": "1:0:0,1:0:0,1:0:0"}
}

func crClear(id, quest, targets string) map[string]string {
	return map[string]string{"FcKX8O65": id, "j28VNcUW": quest, "XuJL4pc5": "1", "JRqU2bS6": "1", "3l52Vq2h": targets}
}

func crHarvest(id, quest, point string) map[string]string {
	return map[string]string{"yx4YL1Ua": id, "j28VNcUW": quest, "PV3gH1Yf": point, "H6k1LIxC": "3", "8fjZN6Mx": "5000:10610:1"}
}

func crRoute(id, quest, from, to string) map[string]string {
	return map[string]string{"E0VbaLr7": id, "j28VNcUW": quest, "4vSjr6zw": from, "Qf67k1ut": to, "69vnphig": "1"}
}

func crBossRoute(id, placement, from, to string) map[string]string {
	return map[string]string{"WB6bsRX9": id, "SP29fLtH": placement, "4vSjr6zw": from, "Qf67k1ut": to, "gW70zeZ5": ""}
}

func crBoss(id, name string) map[string]string {
	return map[string]string{"tA4T0GXB": id, "K1sM9FtZ": name, "Qzhp8B40": "20000000", "SsNg4d6o": "aaa.jpg", "Uh3Te4AI": "AAA.jpg",
		"nDf28LtU": "bf049_raid_boss.mp3", "8Pbr70Wv": "0", "iSgK67Du": "5", "w46VY1zm": "480", "ogFx8s2Y": "20", "S8NI2xZk": "1"}
}

func crPart(boss, monster, body string) map[string]string {
	return map[string]string{"tA4T0GXB": boss, "o49dYfpH": monster, "7Hf3DnVj": body, "2gZIRQ7D": "1", "2EF0d6ue": "monster_anime_raid02.png",
		"QqfI9mM4": "monster_cgg_raid02.csv", "0QxL2is7": "monster_idle_cgs_raid02.csv", "8GNxt1XE": "90,70,100,150"}
}

func crMap(id, name string) map[string]string {
	return map[string]string{"H9sx5D08": id, "0QyCU1dR": name, "b5VveUd8": "raid_map000_01.jpg:0:0,raid_map000_02.jpg:0:960", "d54Z3hUc": "0:0",
		"sdE1oku7": "1280:1440", "U0s6Wkoq": "540:380", "W4QdZ6pE": "1280:1440"}
}

func crPoint(mapID, point, camp, name string) map[string]string {
	return map[string]string{"H9sx5D08": mapID, "PV3gH1Yf": point, "AZFM14In": camp, "f3L8HeKn": name, "SnNtTh51": "950", "M6C1aXfR": "1230",
		"X7g8cNAI": "4", "L8iA9M6c": "dungeon_battle_10100.jpg", "8f4NYKxb": "3:10100,1:10101", "3sRN9BPS": "bf051_boss02_vari02.mp3"}
}

func crMapPoints(mapID, prefix string) cuRows {
	return cuRows{crPoint(mapID, "1", "1", prefix+"Camp"), crPoint(mapID, "2", "0", prefix+"Gentle River Bank"),
		crPoint(mapID, "3", "0", prefix+"Sunlit Woods"), crPoint(mapID, "4", "0", prefix+"Luminous Forest")}
}

// crGame returns the game's raid tables (server and client, the same rows).
func crGame() map[string]cuRows {
	return map[string]cuRows{
		"raid_map_mst.json":               {crMap("1", "Moize Plains Lv. 1")},
		"raid_point_mst.json":             crMapPoints("1", ""),
		"raid_boss_mst.json":              {crBoss("10000", "Edelma")},
		"raid_boss_parts_mst.json":        {crPart("10000", "210001", "1")},
		"raid_mission_mst.json":           {crQuest("2000", "Fire Eater", "1", "1")},
		"raid_mission_boss_mst.json":      {crPlacement("1", "2000", "10000", "4", "4")},
		"raid_boss_route_mst.json":        {crBossRoute("1000", "1", "4", "3")},
		"raid_mission_clear_cnd_mst.json": {crClear("1", "2000", "1:1:0")},
		"raid_mission_point_mst.json":     {crHarvest("20100", "2000", "1"), crHarvest("20101", "2000", "2")},
		"raid_user_route_mst.json":        {crRoute("20100", "2000", "1", "2"), crRoute("20101", "2000", "2", "4")},
	}
}

// newCRFixture is the X9 fixture, plus the game's raid tables, on the server side and the
// client side (F_RAID_ELEMENTAL_LOCK_MST, which the server does not have: the quest 87100).
func newCRFixture(t *testing.T) *cuFixture {
	t.Helper()
	f := newCUFixture(t)
	game := crGame()
	b, err := os.ReadFile(filepath.Join(f.mst, "version_info_mst.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vi map[string]cuRows
	if err := json.Unmarshal(b, &vi); err != nil {
		t.Fatal(err)
	}
	for n, spec := range clientRaidSpecs {
		rows := game[spec.File]
		if spec.File != "" {
			f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: rows})
		} else {
			rows = cuRows{{"j28VNcUW": "87100", "c6fVJ9qR": "2"}}
		}
		version := int32(50 + n)
		f.write(filepath.Join(f.assets, "mst", mstPartFileName(version, spec.FileKey, 1, 1)), cuEncryptPart(cuRaw(rows), spec.aesKey))
		vi["w"] = append(vi["w"], map[string]string{"moWQ30GH": spec.ID, "e3QNsuZ8": "", "d2RFtP8T": itoaTest(int(version)),
			"H6k1LIxC": "1", "5kbnkTp0": itoaTest(len(rows))})
	}
	f.write(filepath.Join(f.mst, "version_info_mst.json"), vi)
	return f
}

// crOverlays returns the overrides of the AT8b proof: P1 (89990, copy of 2000), P2 (89970 and
// its new boss 899970, with a boss route and a countdown condition), P3 (89960 on the new map
// 8996).
func crOverlays() map[string]cuRows {
	return map[string]cuRows{
		"raid_mission_mst.json": {crQuest("89990", "Atelier Raid P1", "1", "1"), crQuest("89970", "Atelier Raid P2", "2", "1"),
			crQuest("89960", "Atelier Raid P3", "1", "8996")},
		"raid_mission_boss_mst.json": {crPlacement("8999000", "89990", "10000", "4", "4"), crPlacement("8997000", "89970", "899970", "4", "3"),
			crPlacement("8996000", "89960", "10000", "4", "4")},
		"raid_boss_route_mst.json": {crBossRoute("8997000", "8997000", "4", "3")},
		"raid_mission_clear_cnd_mst.json": {crClear("8999000", "89990", "1:8999000:0"), crClear("8997000", "89970", "1:8997000:0,2:0:3"),
			crClear("8996000", "89960", "1:8996000:0")},
		"raid_mission_point_mst.json": {crHarvest("8999000", "89990", "1"), crHarvest("8997000", "89970", "2"), crHarvest("8996000", "89960", "3")},
		"raid_user_route_mst.json": {crRoute("8999000", "89990", "1", "2"), crRoute("8999001", "89990", "2", "4"),
			crRoute("8997000", "89970", "1", "3"), crRoute("8996000", "89960", "1", "4")},
		"raid_boss_mst.json":       {crBoss("899970", "Atelier Boss P2")},
		"raid_boss_parts_mst.json": {crPart("899970", "89997001", "1")},
		"raid_map_mst.json":        {crMap("8996", "Atelier Map P3")},
		"raid_point_mst.json":      crMapPoints("8996", "P3 "),
	}
}

func crValidFile() map[string]any {
	return map[string]any{"format": 1, "quests": []string{"89990", "89970", "89960"}, "bosses": []string{"899970"}, "maps": []string{"8996"},
		"elemental_locks": []map[string]string{{"j28VNcUW": "89970", "c6fVJ9qR": "1"}}}
}

func crIDs(rows []map[string]string, col string) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r[col])
	}
	return out
}

// TestClientRaidsTaken (extension X21) checks the file accepted on the first load of a raid
// table by the cache: the eleven tables published (never F_RAID_BATTLE_GROUP_MST), after those
// of X9, with the server rows (overrides included) at the end of their part; parts served;
// versions of the dry-run verdict; the proposed state wins over the disk.
func TestClientRaidsTaken(t *testing.T) {
	f := newCRFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	f.writeOverlays(crOverlays())
	f.write(filepath.Join(f.balance, "server", "client_units.json"), cuValidFile())
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientRaids)), crValidFile())

	h := CacheHooks()
	h.MergedMstText(f.mst, "mission_mst.json")
	if GetClientRaidsStatus().Present {
		t.Fatal("read when loading mission_mst")
	}
	h.MergedMstText(f.mst, "raid_world_mst.json")
	LoadClientUnitsAtBoot(f.mst)
	st := GetClientRaidsStatus()
	if !st.Present || !st.Applied || st.Error != "" || st.Sha256 == "" || !slices.Equal(st.Quests, []string{"89990", "89970", "89960"}) ||
		!slices.Equal(st.Bosses, []string{"899970"}) || !slices.Equal(st.Maps, []string{"8996"}) || st.Locks != 1 || len(st.Tables) != 11 {
		t.Fatalf("status: %+v", st)
	}
	all := ClientUnitTables()
	if len(all) != 21 || all[0].ID != "F_UNIT_MST" || all[10].ID != "F_RAID_MAP_MST" || all[20].ID != "F_RAID_ELEMENTAL_LOCK_MST" {
		t.Fatalf("published tables (X9 then X21): %+v", all)
	}
	byID := map[string]ClientTableInfo{}
	for _, info := range all[10:] {
		if info.Source != PathClientRaids || ClientPartSource(info.PartName(1)) != PathClientRaids || info.Version < 1000000 {
			t.Fatalf("source or version: %+v", info)
		}
		byID[info.ID] = info
	}
	if _, ok := byID["F_RAID_BATTLE_GROUP_MST"]; ok {
		t.Fatal("F_RAID_BATTLE_GROUP_MST is never published")
	}
	want := map[string]struct {
		added int
		col   string
		ids   []string
	}{
		"F_RAID_MAP_MST":               {1, "H9sx5D08", []string{"1", "8996"}},
		"F_RAID_POINT_MST":             {4, "f3L8HeKn", []string{"Camp", "Gentle River Bank", "Sunlit Woods", "Luminous Forest", "P3 Camp", "P3 Gentle River Bank", "P3 Sunlit Woods", "P3 Luminous Forest"}},
		"F_RAID_BOSS_MST":              {1, "K1sM9FtZ", []string{"Edelma", "Atelier Boss P2"}},
		"F_RAID_BOSS_PARTS_MST":        {1, "o49dYfpH", []string{"210001", "89997001"}},
		"F_RAID_MISSION_MST":           {3, "0iAIR2LP", []string{"Fire Eater", "Atelier Raid P1", "Atelier Raid P2", "Atelier Raid P3"}},
		"F_RAID_MISSION_BOSS_MST":      {3, "SP29fLtH", []string{"1", "8999000", "8997000", "8996000"}},
		"F_RAID_BOSS_ROUTE_MST":        {1, "WB6bsRX9", []string{"1000", "8997000"}},
		"F_RAID_MISSION_CLEAR_CND_MST": {3, "3l52Vq2h", []string{"1:1:0", "1:8999000:0", "1:8997000:0,2:0:3", "1:8996000:0"}},
		"F_RAID_MISSION_POINT_MST":     {3, "yx4YL1Ua", []string{"20100", "20101", "8999000", "8997000", "8996000"}},
		"F_RAID_USER_ROUTE_MST":        {4, "E0VbaLr7", []string{"20100", "20101", "8999000", "8999001", "8997000", "8996000"}},
		"F_RAID_ELEMENTAL_LOCK_MST":    {1, "j28VNcUW", []string{"87100", "89970"}},
	}
	for _, spec := range clientRaidSpecs {
		info, w := byID[spec.ID], want[spec.ID]
		if info.Added != w.added || info.FileCount != 1 || info.RecordNum != int32(len(w.ids)) || info.FileKey != spec.FileKey {
			t.Fatalf("%s: %+v", spec.ID, info)
		}
		data, file, ok := ClientUnitPart(info.PartName(1))
		if !ok || file != "" {
			t.Fatalf("part of %s: %v %q", spec.ID, ok, file)
		}
		if got := crIDs(cpRowsOf(t, data, spec.aesKey), w.col); !slices.Equal(got, w.ids) {
			t.Fatalf("%s published: %v", spec.ID, got)
		}
	}
	// X9 still serves its parts; a dump version does not answer here.
	if _, _, ok := ClientUnitPart(all[0].PartName(2)); !ok {
		t.Error("part of F_UNIT_MST")
	}
	if _, _, ok := ClientUnitPart(mstPartFileName(54, "f9eHCSc8", 1, 1)); ok {
		t.Error("the dump version must not answer")
	}

	// The dry-run verdict says the same as startup.
	v := ValidateClientRaids(cuJSON(t, crValidFile()), f.placesSrc())
	if v.Error != "" || len(v.Tables) != 11 || v.Tables[4] != byID["F_RAID_MISSION_MST"] || v.Locks != 1 {
		t.Fatalf("dry run: %+v", v)
	}
	// The proposed state (Overlay) wins: without an override on disk, the quest comes from the
	// given bytes.
	for table := range crOverlays() {
		if err := os.Remove(filepath.Join(f.balance, "server", "mst", table)); err != nil {
			t.Fatal(err)
		}
	}
	src := f.placesSrc()
	if v := ValidateClientRaids(cuJSON(t, crValidFile()), src); !strings.Contains(v.Error, "Raid map 8996 is not in the server's raid_map_mst") {
		t.Fatalf("without override: %+v", v)
	}
	proposed := map[string][]byte{}
	for table, rows := range crOverlays() {
		proposed[table] = cuJSON(t, map[string]any{"format": 1, "table": table, "rows": rows})
	}
	src.Overlay = func(file string) ([]byte, bool, error) { b, ok := proposed[file]; return b, ok, nil }
	if v := ValidateClientRaids(cuJSON(t, crValidFile()), src); v.Error != "" || v.Tables[4] != byID["F_RAID_MISSION_MST"] {
		t.Fatalf("proposed state: %+v", v)
	}

	// The ids taken on the client side (the workshop): the raid tables of the dump.
	keys, err := ClientTableKeys(f.src(), "raid_mission_mst.json")
	if err != nil || len(keys) != 1 || !keys["2000"] {
		t.Fatalf("F_RAID_MISSION_MST keys: %v %v", keys, err)
	}
	if keys, err = ClientTableKeys(f.src(), "raid_point_mst.json"); err != nil || len(keys) != 4 || !keys["1\x1f4"] {
		t.Fatalf("F_RAID_POINT_MST keys: %v %v", keys, err)
	}
	if _, err := ClientTableKeys(f.src(), "raid_battle_group_mst.json"); err == nil {
		t.Error("raid_battle_group_mst has no published client table")
	}
}

// TestClientRaidsAbsent (extension X21) checks that without a root or without a file, nothing
// is read or published.
func TestClientRaidsAbsent(t *testing.T) {
	f := newCRFixture(t)
	f.writeOverlays(crOverlays())
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	for _, root := range []string{"", f.balance} {
		resetForge(t, root)
		ResetClientUnitsForTest()
		CacheHooks().MergedMstText(f.mst, "raid_mission_mst.json")
		if st := GetClientRaidsStatus(); st.Present || st.Applied || ClientUnitTables() != nil {
			t.Fatalf("root %q: %+v", root, st)
		}
	}
	ResetClientUnitsForTest()
}

// TestClientRaidsOverlayKeys (batch AT8b) checks that the forge knows the key of the raid
// tables: an override without "key" is merged; a wrong key is rejected; the groups mode too.
func TestClientRaidsOverlayKeys(t *testing.T) {
	f := newCRFixture(t)
	resetForge(t, f.balance)
	f.writeOverlays(crOverlays())
	text, ok := MergedMstText(f.mst, "raid_boss_parts_mst.json")
	if !ok || !strings.Contains(text, "89997001") || !strings.Contains(text, "210001") {
		t.Fatalf("merged parts: %v %s", ok, text)
	}
	f.write(filepath.Join(f.balance, "server", "mst", "raid_mission_mst.json"),
		map[string]any{"format": 1, "key": []string{"0iAIR2LP"}, "rows": cuRows{crQuest("89990", "x", "1", "1")}})
	resetForge(t, f.balance)
	if _, ok := MergedMstText(f.mst, "raid_mission_mst.json"); ok {
		t.Fatal("a wrong key must be rejected")
	}
}

// TestClientRaidsRefused (extension X21) checks each rejection, at startup and as a dry run,
// the same; a rejected file publishes nothing.
func TestClientRaidsRefused(t *testing.T) {
	file := func(edit func(m map[string]any)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			m := crValidFile()
			edit(m)
			return cuJSON(f.t, m)
		}
	}
	overlay := func(edit func(over map[string]cuRows)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			over := crOverlays()
			edit(over)
			f.writeOverlays(over)
			return cuJSON(f.t, crValidFile())
		}
	}
	raw := func(text string) func(*cuFixture) []byte { return func(*cuFixture) []byte { return []byte(text) } }
	cases := []struct {
		name  string
		build func(*cuFixture) []byte
		want  string
	}{
		{"not an object", raw(`[1]`), "The file is not a JSON object"},
		{"format", file(func(m map[string]any) { m["format"] = 2 }), "format must be 1."},
		{"unknown key", file(func(m map[string]any) { m["battle_groups"] = []string{"1"} }), `Unknown top-level key "battle_groups"`},
		{"empty", raw(`{"format": 1}`), "The file lists no quest, no boss and no map"},
		{"id", file(func(m map[string]any) { m["quests"] = []string{"089990"} }), `"089990" is not a raid quest id`},
		{"twice", file(func(m map[string]any) { m["bosses"] = []string{"899970", "899970"} }), "Raid boss 899970 is listed twice."},
		{"quest missing from the server", file(func(m map[string]any) { m["quests"] = []string{"89990", "89950"} }),
			"Raid quest 89950 is not in the server's raid_mission_mst; server/mst/raid_mission_mst.json must add it first."},
		{"known quest", file(func(m map[string]any) { m["quests"] = []string{"2000"} }), "The client already knows raid quest 2000"},
		{"known boss", file(func(m map[string]any) { m["bosses"] = []string{"10000"} }), "The client already knows raid boss 10000"},
		{"known map", file(func(m map[string]any) { m["maps"] = []string{"1"} }), "The client already knows raid map 1"},
		{"unpublished map", file(func(m map[string]any) { delete(m, "maps") }),
			"Raid quest 89960 is on raid map 8996, which the client does not know (F_RAID_MAP_MST) and maps does not publish."},
		{"unpublished boss", file(func(m map[string]any) { delete(m, "bosses") }),
			"Boss placement 8997000 of raid quest 89970 places raid boss 899970, which the client does not know (F_RAID_BOSS_MST) and bosses does not publish."},
		{"map without a point", overlay(func(over map[string]cuRows) { over["raid_point_mst.json"] = cuRows{crPoint("1", "9", "0", "x")} }),
			"Raid map 8996 has no point in the server's raid_point_mst"},
		{"boss without a body", overlay(func(over map[string]cuRows) { over["raid_boss_parts_mst.json"][0]["7Hf3DnVj"] = "0" }),
			"Raid boss 899970 needs its parts in the server's raid_boss_parts_mst, one of them its body"},
		{"classe", overlay(func(over map[string]cuRows) { over["raid_mission_mst.json"][0]["7x3pPB2C"] = "8" }),
			"Raid quest 89990 has the class 7x3pPB2C \"8\"; a raid class goes from 1 to 7."},
		{"point outside the map", overlay(func(over map[string]cuRows) { over["raid_user_route_mst.json"][3]["Qf67k1ut"] = "9" }),
			"Route 8996000 of raid quest 89960 names point 9, which raid map 8996 does not have (raid_point_mst)."},
		{"target of another placement", overlay(func(over map[string]cuRows) { over["raid_mission_clear_cnd_mst.json"][0]["3l52Vq2h"] = "1:1:0" }),
			"Clear condition 8999000 of raid quest 89990 has the target \"1:1:0\""},
		{"no condition", overlay(func(over map[string]cuRows) {
			over["raid_mission_clear_cnd_mst.json"] = over["raid_mission_clear_cnd_mst.json"][1:]
		}),
			"Raid quest 89990 has no clear condition"},
		{"no route", overlay(func(over map[string]cuRows) { over["raid_user_route_mst.json"] = over["raid_user_route_mst.json"][2:] }),
			"Raid quest 89990 has no route"},
		{"placement of a game id", overlay(func(over map[string]cuRows) {
			over["raid_mission_boss_mst.json"][0]["SP29fLtH"] = "1"
			over["raid_mission_clear_cnd_mst.json"][0]["3l52Vq2h"] = "1:1:0"
		}), "the client's F_RAID_MISSION_BOSS_MST already has the row 1"},
		{"lock of an unpublished quest", file(func(m map[string]any) {
			m["elemental_locks"] = []map[string]string{{"j28VNcUW": "87100", "c6fVJ9qR": "2"}}
		}), "Row #1 of elemental_locks is for raid quest \"87100\", which quests does not publish."},
		{"lock without a column", file(func(m map[string]any) { m["elemental_locks"] = []map[string]string{{"j28VNcUW": "89970"}} }),
			"Row #1 of elemental_locks does not carry the columns of F_RAID_ELEMENTAL_LOCK_MST; missing: c6fVJ9qR."},
		{"table published by hand", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.balance, "content", "F_RAID_USER_ROUTE_MST", "manifest.json"), map[string]any{"table": "F_RAID_USER_ROUTE_MST"})
			return cuJSON(f.t, crValidFile())
		}, "content/F_RAID_USER_ROUTE_MST/manifest.json already publishes F_RAID_USER_ROUTE_MST by hand"},
		{"too big", raw(`{"format": 1, "quests": ["` + strings.Repeat("1", kMaxClientRaidsBytes) + `"]}`), "at most 1 MiB is read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCRFixture(t)
			resetForge(t, f.balance)
			ResetClientUnitsForTest()
			t.Cleanup(ResetClientUnitsForTest)
			SetClientAssetRoots([]string{f.assets})
			t.Cleanup(func() { SetClientAssetRoots(nil) })
			f.writeOverlays(crOverlays())
			b := c.build(f)
			v := ValidateClientRaids(b, f.placesSrc())
			if !strings.Contains(v.Error, c.want) || v.Tables != nil {
				t.Fatalf("dry run: %+v; want %q", v, c.want)
			}
			f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientRaids)), b)
			LoadClientRaidsAtBoot(f.mst)
			st := GetClientRaidsStatus()
			if !st.Present || st.Applied || st.Error != v.Error || ClientUnitTables() != nil {
				t.Fatalf("startup: %+v; dry run %q", st, v.Error)
			}
		})
	}
}

// TestClientRaidsKeys (extension X21) checks that BF_CLIENT_MST_KEYS accepts the raid tables.
func TestClientRaidsKeys(t *testing.T) {
	keys, err := ParseClientTableKeys("F_RAID_MISSION_MST=a,F_RAID_ELEMENTAL_LOCK_MST=b")
	if err != nil || len(keys) != 2 {
		t.Fatalf("%v %v", keys, err)
	}
	if _, err := ParseClientTableKeys("F_RAID_BATTLE_GROUP_MST=a"); err == nil {
		t.Fatal("F_RAID_BATTLE_GROUP_MST is not an X21 table")
	}
}
