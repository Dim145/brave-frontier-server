package raid

import (
	"reflect"
	"testing"

	"bfserver/internal/forge"
)

// TestOriginEditInfo (batch AT8a) checks what the raids.json forms read from the game: the
// bosses of a mission and their parts in z_order order, and the code's values for a boss, at
// the mission's class, equal to what the code serves without a file.
func TestOriginEditInfo(t *testing.T) {
	testCache(t)
	t.Cleanup(forge.SetRaidsForTest(nil))
	bosses := MissionBosses(2000)
	want := []OriginBossInfo{{ID: 10, Name: "Edelma", Parts: []OriginPartInfo{{9001, true}, {9002, false}}}}
	if !reflect.DeepEqual(bosses, want) {
		t.Fatalf("boss of 2000: %+v", bosses)
	}
	if MissionBosses(2001) != nil || MissionBosses(4242) != nil {
		t.Fatal("a mission without a boss has one")
	}
	parts := CodeBossParts(2000, 10)
	if len(parts) != 2 {
		t.Fatalf("code values: %+v", parts)
	}
	// What the code serves without a file, part by part.
	served := InitialBossParts(10, 1)
	for i, row := range partsOf(10) {
		code := partMonster(row, "Edelma", 1, served[i].MaxHp, nil)
		p := parts[i]
		if p.ID != uint32(row.MonsterID) || p.Name != "Edelma" || p.Element != 1 || int64(p.Hp) != served[i].MaxHp ||
			p.Atk != uint32(code.Atk) || p.Def != uint32(code.Def) || p.AiID != uint32(code.AiID) || p.ActMin != uint32(code.ActMin) ||
			p.ActMax != uint32(code.ActMax) || p.Skills != nil || p.Resists != nil || p.UnitID != 0 || p.Position != "" {
			t.Errorf("part %d: %+v, the code serves %+v", row.MonsterID, p, code)
		}
	}
	// Written in the file, they serve the same HP.
	forge.SetRaidsForTest(&forge.Raids{Bosses: map[int32]map[uint32]forge.RaidMonster{10: {9001: parts[0], 9002: parts[1]}},
		Routes: map[int32][]forge.RaidGroup{}, BossMission: map[int32]int32{10: 2000}, Drops: map[int32]map[uint32]forge.RaidPartDrops{}})
	if again := InitialBossParts(10, 1); !reflect.DeepEqual(again, served) {
		t.Fatalf("HP of the written code values: %+v, without a file %+v", again, served)
	}
	if CodeBossParts(4242, 10) != nil || CodeBossParts(2000, 11) != nil {
		t.Fatal("unknown mission or boss")
	}
	// With no archive loaded, no wave of the code can be read: no group.
	if g := CodeRouteGroups(2000); len(g) != 0 || CodeRouteGroups(4242) != nil {
		t.Fatalf("code groups without an archive: %+v", g)
	}
	if clipName("abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklmno") != "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijkl" ||
		len(clipName("ああああああああああああああああああああああああ")) != 63 {
		t.Fatal("clipName")
	}
	if !editPosition("180:302") || editPosition("180") || editPosition(":3") || editPosition("1:") || editPosition("1:2:3") {
		t.Fatal("editPosition")
	}
}
