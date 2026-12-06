package archive

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// oracleArchiveLogs is what the oracle logged while preparing the archivers
// (GimuServer::initAndStart, same data).
var oracleArchiveLogs = []string{
	"Setting up unit archiver cache. If you see this after initialization, it is a bug.",
	"Loaded 2260 unit archive records from ./archive/unit.json",
	"Setting up mission archiver cache. If you see this after initialization, it is a bug.",
	"Loaded 3386 mission archive records and 470 AI archive records from ./archive",
	"Mission variants: 21012 alternative enemies in 320 missions",
	"Boss drops: 2120 units can drop their base form; 4741 archive boss slots; chance by line top rarity 1:20% 2:20% 3:20% 4:20% 5:15% 6:8% 7:4% 8:2%; dropped copies trade in at 25% Merit",
	"balance: 0 mission record(s) from ./balance/server/missions (0 replace archive records, 0 new), 0 rejected",
	"Setting up gacha archiver cache. If you see this after initialization, it is a bug.",
	"Loaded 44 gacha archive records from ./archive/gacha.json",
}

var (
	setupOnce sync.Once
	setupLogs []string
)

// loadArchivers prepares the three archivers like GimuServer::initAndStart, on the
// oracle data.
func loadArchivers(t *testing.T) *cache.ServerCache {
	t.Helper()
	l := cachetest.Load(t)
	setupOnce.Do(func() {
		var logs cachetest.Logs
		opts := Options{BaseDir: l.File.Dir, Log: logs.Logger()}
		server := l.File.Server()
		UnitArchiverInstance().Setup(server, opts)
		UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		MissionArchiverInstance().Setup(context.Background(), server, l.Cache, opts)
		GachaArchiverInstance().Setup(server, l.Cache, opts)
		setupLogs = logs.Messages()
	})
	return l.Cache
}

// TestArchiversAgainstOracleLogs checks the same counts as the oracle at startup.
func TestArchiversAgainstOracleLogs(t *testing.T) {
	loadArchivers(t)
	if !slices.Equal(setupLogs, oracleArchiveLogs) {
		t.Errorf("logs differ from the oracle:\n go:  %q\n c++: %q", setupLogs, oracleArchiveLogs)
	}
}

func TestUnitArchiver(t *testing.T) {
	loadArchivers(t)
	a := UnitArchiverInstance()
	rec, ok := a.Lookup(10011)
	if !ok || rec.Name != "Fencer Vargas" || rec.Rarity != 2 || len(rec.Stats) != 2 || rec.Stats[0].Hp != 1030 {
		t.Fatalf("10011: %+v", rec)
	}
	unit, ok := FromArchivedUnit(10011, 3)
	if !ok {
		t.Fatal("FromArchivedUnit(10011)")
	}
	want := packets.UserUnitInfo{UnitID: 10011, UnitLvl: 1, UnitTypeID: 3, BbID: "10011", BbLvl: 1,
		BaseHp: 1030, BaseAtk: 500, BaseDef: 410, BaseRec: 320}
	if !reflect.DeepEqual(unit, want) {
		t.Errorf("FromArchivedUnit:\n go:   %+v\n want: %+v", unit, want)
	}
	// A copy: editing it does not touch the archive.
	rec.Stats[0].Hp = 1
	if again, _ := a.Lookup(10011); again.Stats[0].Hp != 1030 {
		t.Error("Lookup must return a copy")
	}
	if _, ok := a.Lookup(1); ok || a.Contains(1) {
		t.Error("unit 1 does not exist")
	}
	for i := 0; i < 200; i++ {
		if ty := a.GetRandomType(); ty < 1 || ty > 5 {
			t.Fatalf("GetRandomType = %d", ty)
		}
	}
	if n := len(a.All()); n != 2260 {
		t.Errorf("All: %d units", n)
	}
}

func TestApplyBalanceStats(t *testing.T) {
	loadArchivers(t)
	a := UnitArchiverInstance()
	before, _ := a.Lookup(10011)
	defer func() { a.cache[10011] = before }()
	a.ApplyBalanceStats([]packets.UnitMst{{ID: 10011, MinHp: -5, MinAtk: 2, MinDef: 3, MinRec: 4, MaxHp: 10, MaxAtk: 20, MaxDef: 30, MaxRec: 40}})
	got, _ := a.Lookup(10011)
	if got.Stats[0] != (packets.UnitRecordStats{Hp: 0, Atk: 2, Def: 3, Rec: 4}) ||
		got.Stats[1] != (packets.UnitRecordStats{Hp: 10, Atk: 20, Def: 30, Rec: 40}) {
		t.Errorf("stats: %+v", got.Stats)
	}
}

// corpusMissionStarts returns the captured MissionStart calls: request (start_info) and
// body of the oracle response.
func corpusMissionStarts(t *testing.T) []map[string]json.RawMessage {
	t.Helper()
	path := filepath.Join(cachetest.Root(), "data/corpus/session-20261105-185025.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("corpus missing: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<28)
	var out []map[string]json.RawMessage
	for sc.Scan() {
		line := sc.Bytes()
		if !strings.Contains(string(line[:min(len(line), 400)]), "MissionStartRequest") {
			continue
		}
		var rec struct {
			Kind     string `json:"kind"`
			ReqClass string `json:"req_class"`
			Request  struct {
				Body map[string]json.RawMessage `json:"a3vSYuq2"`
			} `json:"request"`
			Response struct {
				Body map[string]json.RawMessage `json:"a3vSYuq2"`
			} `json:"response"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Kind != "game" || !strings.HasPrefix(rec.ReqClass, "MissionStartRequest") {
			continue
		}
		body := rec.Response.Body
		body["__start_info"] = rec.Request.Body["9Q1Lq5FS"]
		body["__frontier"] = rec.Request.Body["Mg8K8Y1a"]
		out = append(out, body)
	}
	if len(out) == 0 {
		t.Skip("no MissionStart in the corpus")
	}
	return out
}

func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatalf("%v: %.200s", err, a)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatalf("%v: %.200s", err, b)
	}
	return reflect.DeepEqual(va, vb)
}

// replayVariants applies to record the variants the oracle rolled: for each slot with
// variants, the one whose monster is at that place in the captured response (75t0sx9z).
func replayVariants(t *testing.T, a *MissionArchiver, record *packets.MissionRecord, groups []packets.BattleMonsterGroupMst) {
	for _, v := range a.variants[MissionID(record.ID)] {
		for _, g := range groups {
			if uint32(g.BattleMonsterGroupID) == v.Stage+1 && uint32(g.GroupOrder) == v.Slot && uint32(g.MonsterID) == uint32(v.Monster.ID) {
				record.Stages[v.Stage].BattleMonsters[v.Slot] = util.DeepCopy(v.Monster)
			}
		}
	}
}

// TestMissionStartAgainstOracle replays the MissionStart sequence (Lookup, variants,
// capture floor, boss captures, seven blocks) for each battle of the corpus: the
// deterministic blocks are the oracle's, and the rolled loot has the oracle's shape.
func TestMissionStartAgainstOracle(t *testing.T) {
	loadArchivers(t)
	a := MissionArchiverInstance()
	dropInfo := regexp.MustCompile(`^(\d+\|[^|@]*\|[^|@]*)(@\d+\|[^|@]*\|[^|@]*)*$`)
	for _, body := range corpusMissionStarts(t) {
		var startInfo []packets.MissionStartInfo
		if err := json.Unmarshal(body["__start_info"], &startInfo); err != nil || len(startInfo) != 1 {
			t.Fatalf("start_info: %v", err)
		}
		missionID := uint32(startInfo[0].MissionID)
		t.Run(fmt.Sprint(missionID), func(t *testing.T) {
			var oracle packets.MissionStartResp
			raw, _ := json.Marshal(body)
			if err := packets.Unmarshal(raw, &oracle); err != nil {
				t.Fatal(err)
			}
			record, ok := a.Lookup(missionID)
			if !ok {
				t.Skipf("mission %d without archive (template 10)", missionID)
			}
			replayVariants(t, a, &record, oracle.BattleMonsterGroups)
			a.ApplyCaptureFloor(&record, DefaultTuning().CaptureFloorPct)
			if len(body["__frontier"]) == 0 || string(body["__frontier"]) == "null" {
				a.ApplyBossDrops(&record)
			}

			var resp packets.MissionStartResp
			if !a.PopulatePacketMissionNumInfo(&record, &resp.MissionNum) ||
				!a.PopulatePacketAIMst(&record, &resp.Ais) ||
				!a.PopulatePacketMonsterMst(&record, &resp.Monsters) ||
				!a.PopulatePacketMonsterCgsMst(&record, &resp.MonsterCgs) ||
				!a.PopulatePacketSkillMst(&record, &resp.BattleSkills) ||
				!a.PopulatePacketBattleMonsterGroupMst(&record, &resp.BattleMonsterGroups) ||
				!a.PopulatePacketBattleGroupMst(&record, &resp.BattleGroups) {
				t.Fatal("populatePacket failed")
			}
			var ours map[string]json.RawMessage
			_ = json.Unmarshal(packets.Marshal(&resp), &ours)
			for _, k := range []string{"pj41dy9g", "75t0sx9z", "U0v5IeJo", "89ausgc4", "8hoyIF9Q", "8aiBoHg5"} {
				want, inOracle := body[k]
				got, inOurs := ours[k]
				if inOracle != inOurs {
					t.Errorf("%s: present in the oracle %v, in ours %v", k, inOracle, inOurs)
					continue
				}
				if inOracle && !sameJSON(t, got, want) {
					t.Errorf("%s differs from the oracle:\n go:  %.400s\n c++: %.400s", k, got, want)
				}
			}
			if !dropInfo.MatchString(resp.MissionNum.DropInfo) || !dropInfo.MatchString(oracle.MissionNum.DropInfo) {
				t.Errorf("drop_info: go %q, c++ %q", resp.MissionNum.DropInfo, oracle.MissionNum.DropInfo)
			}
			if strings.Count(resp.MissionNum.DropInfo, "@") != strings.Count(oracle.MissionNum.DropInfo, "@") {
				t.Errorf("drop_info: %d waves, the oracle %d", strings.Count(resp.MissionNum.DropInfo, "@")+1,
					strings.Count(oracle.MissionNum.DropInfo, "@")+1)
			}
		})
	}
}

// TestEncoders checks cases computed by hand from the C++ code.
func TestEncoders(t *testing.T) {
	action := packets.AiAction{
		PartyConditions: []packets.PartyCondition{{TargetID: 2, TargetParameter: "hp", Type: "", Parameters: "50"}},
		SelfConditions:  []packets.SelfCondition{{Type: "", Parameter: "3"}, {Type: "turn", Parameter: "1"}},
	}
	if got, want := encodeAIConditions(&action),
		"2:hp:non:50@0:non:non:non@0:non:non:non@0:non:non:non@#non:3@turn:1@non:0@non:0@non:0@"; got != want {
		t.Errorf("encodeAIConditions = %q, want %q", got, want)
	}
	cmd := packets.Action{Type: "skill", FlagChanges: []packets.I32Int{1, -2}, CountsAsAction: true, MoveWaitFrames: 5, EndWaitFrames: -1}
	if got, want := encodeAIAction(&cmd), "skill@1,-2,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,@1@5@-1"; got != want {
		t.Errorf("encodeAIAction = %q, want %q", got, want)
	}
	m := packets.BattleMonster{Skills: &[]packets.MonsterSkill{{SkillID: 7}, {SkillID: 9, ShowName: true}},
		AilmentResists: &packets.AilmentResists{Poison: 1, Weak: 2, Sick: 3, Injury: 4, Curse: 5, Paralysis: 6}}
	if got := monsterSkillList(&m); got != "7@9:1" {
		t.Errorf("monsterSkillList = %q", got)
	}
	if got := monsterAilmentResists(&m); got != "1:2:3:4:5:6" {
		t.Errorf("monsterAilmentResists = %q", got)
	}
	if got := monsterAilmentResists(&packets.BattleMonster{}); got != "0:0:0:0:0:0" {
		t.Errorf("monsterAilmentResists empty = %q", got)
	}
	for in, want := range map[string]string{"  Natalamé ": "natalame", "ÀÉÎÕÜ×÷": "aeiou*/", "Ÿ": "Ÿ", "\tMix\x0b": "mix"} {
		if got := lowerTrimmed(in); got != want {
			t.Errorf("lowerTrimmed(%q) = %q, want %q", in, got, want)
		}
	}
	for name, want := range map[string]uint32{"10.json": 10, "0.json": 0, "4294967295.json": 4294967295} {
		if got, ok := overlayID(name); !ok || got != want {
			t.Errorf("overlayID(%q) = %d, %v", name, got, ok)
		}
	}
	for _, name := range []string{"010.json", "+1.json", ".json", "1.JSON", "4294967296.json", "1a.json"} {
		if _, ok := overlayID(name); ok {
			t.Errorf("overlayID(%q) should reject", name)
		}
	}
	if !validPosition("12:345") || validPosition("12:") || validPosition("a:1") || validPosition("1-2") {
		t.Error("validPosition")
	}
}

// TestRollUnitType checks that the rolled types follow 23/23/22/22/10/0 (Rex never).
func TestRollUnitType(t *testing.T) {
	loadArchivers(t)
	util.SeedRandomEngine(42)
	counts := map[uint32]int{}
	for i := 0; i < 20000; i++ {
		counts[MissionArchiverInstance().RollUnitType()]++
	}
	if counts[6] != 0 || counts[1] < 4200 || counts[5] < 1700 || counts[5] > 2300 {
		t.Errorf("distribution: %v", counts)
	}
}

// TestGachaArchiver checks that the GachaInfoMst rows take from GachaMst, in the reverse
// order of gacha.json, and that pulls end with the rarest.
func TestGachaArchiver(t *testing.T) {
	c := loadArchivers(t)
	a := GachaArchiverInstance()
	all := a.PopulateAllPackets()
	if len(all) != 44 {
		t.Fatalf("%d portails", len(all))
	}
	if all[len(all)-1].ID != 1000 {
		t.Errorf("the first record of gacha.json (1000) must end the list, got %d", all[len(all)-1].ID)
	}
	var mst packets.GachaMst
	for _, g := range c.InitializeResp().Gachas {
		if g.ID == 1000 {
			mst = g
		}
	}
	if got := all[len(all)-1]; got.Gems != mst.NeedGems || got.Name != mst.Name || got.Type != mst.Type || got.GroupID != mst.GachaGroupID {
		t.Errorf("1000: %+v", got)
	}
	rec, ok := a.Lookup(1000)
	if !ok {
		t.Fatal("Lookup(1000)")
	}
	util.SeedRandomEngine(7)
	units := a.SummonFrom(&rec, 11)
	if len(units) != 11 {
		t.Fatalf("SummonFrom: %v", units)
	}
	ua := UnitArchiverInstance()
	for i := 1; i < len(units); i++ {
		p, _ := ua.Lookup(units[i-1])
		q, _ := ua.Lookup(units[i])
		if p.Rarity > q.Rarity {
			t.Fatalf("not sorted by rarity: %v", units)
		}
	}
	if got := a.SummonFrom(&packets.GachaRecord{ID: 9}, 3); got != nil {
		t.Errorf("empty pool: %v", got)
	}
}

// TestMergeRecords checks merging by forge records (replacement in place, addition,
// deletion, rejection).
func TestMergeRecords(t *testing.T) {
	type rec struct {
		ID  int
		Val string
	}
	var statusSeen ArchiveStatus
	h := &ForgeHooks{
		ReadRecordsOverlay: func(file string, allowDelete bool) (RecordsFile, bool) {
			return RecordsFile{Sha256: "x",
				Records:   []string{"2:b2", "4:d", "2:dup", "5:bad"},
				RecordIDs: []string{"2", "4", "2", "5"},
				Deletes:   []string{"3", "9"}}, true
		},
		SetArchiveStatus: func(file string, s ArchiveStatus) { statusSeen = s },
	}
	var logs cachetest.Logs
	base := []rec{{1, "a"}, {2, "b"}, {3, "c"}}
	got := MergeRecords(h, logs.Logger(), "t.json", base,
		func(r *rec) string { return fmt.Sprint(r.ID) },
		func(text string, out *rec) *string {
			id, val, _ := strings.Cut(text, ":")
			fmt.Sscan(id, &out.ID)
			out.Val = val
			return nil
		},
		func(r *rec) *string {
			if r.Val == "bad" {
				s := "invalid"
				return &s
			}
			return nil
		}, true)
	want := []rec{{1, "a"}, {2, "b2"}, {4, "d"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merge: %v, want %v", got, want)
	}
	if statusSeen.RecordsReplaced != 1 || statusSeen.RecordsAdded != 1 || statusSeen.RecordsDeleted != 1 || len(statusSeen.Rejected) != 3 {
		t.Errorf("status: %+v", statusSeen)
	}
}
