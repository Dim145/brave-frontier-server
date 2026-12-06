package archive

import (
	"reflect"
	"testing"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
)

// addedRecord returns a record like those of server/client_units.json (extension X10).
func addedRecord(id uint32, name string) packets.UnitRecord {
	return packets.UnitRecord{ID: packets.U32Int(id), Name: name, Rarity: 6, Element: 2, BbID: "720012", SbbID: "",
		EffectFrame: "1:1:1", DamageFrame: "1:100:2:2", DropCheckCount: 3, MoveSpeed: 3, AttackMoveType: 1, BackMoveType: 1,
		AfterImage: 1, SkillMoveType: 1, CursorDispPos: "0,0",
		Stats: []packets.UnitRecordStats{{Hp: 4000, Atk: 1500, Def: 1400, Rec: 1300}}}
}

// TestUnitArchiverAddRecords (extension X10) checks that added records are given like the
// others (Lookup, Contains, PopulatePacket, balance stats), but do not enter All, which
// feeds the pools the game composes on its own. Without records, All is the archive itself.
func TestUnitArchiverAddRecords(t *testing.T) {
	var logs cachetest.Logs
	a := &UnitArchiver{log: logs.Logger()}
	a.cache = map[UnitID]packets.UnitRecord{10011: addedRecord(10011, "from the image")}
	if reflect.ValueOf(a.All()).Pointer() != reflect.ValueOf(a.Givable()).Pointer() || a.AddedCount() != 0 {
		t.Fatal("without an added record, All must be the archive itself")
	}
	if n := a.AddRecords(nil); n != 0 || a.base != nil || len(logs.Messages()) != 0 {
		t.Fatalf("no record: %d added, log %q", n, logs.Messages())
	}

	noStats := addedRecord(720013, "without stats")
	noStats.Stats = nil
	n := a.AddRecords([]packets.UnitRecord{addedRecord(720012, "added"), addedRecord(10011, "does not replace"), noStats})
	if n != 1 || a.AddedCount() != 1 || !a.Added(720012) || a.Added(10011) {
		t.Fatalf("%d record(s) added, %d noted", n, a.AddedCount())
	}
	if rec, ok := a.Lookup(10011); !ok || rec.Name != "from the image" {
		t.Fatalf("the image record was replaced: %+v", rec)
	}
	if a.Contains(720013) {
		t.Fatal("a record without stats was taken")
	}
	rec, ok := a.Lookup(720012)
	if !ok || !a.Contains(720012) || rec.Name != "added" {
		t.Fatalf("720012: %v %+v", ok, rec)
	}
	if _, in := a.All()[720012]; in || len(a.All()) != 1 || len(a.Givable()) != 2 {
		t.Fatalf("All: %d unit(s), Givable: %d", len(a.All()), len(a.Givable()))
	}
	var unit packets.UserUnitInfo
	if !a.PopulatePacket(&rec, 3, &unit) || unit.UnitID != 720012 || unit.BbID != "720012" || unit.BbLvl != 1 ||
		unit.SbbLvl != 0 || unit.BaseHp != 4000 || unit.BaseRec != 1300 {
		t.Fatalf("given unit: %+v", unit)
	}

	// Balancing adjusts an added record like any other, and All follows those of the image.
	a.ApplyBalanceStats([]packets.UnitMst{{ID: 720012, MinHp: 4100, MinAtk: 1, MinDef: 2, MinRec: 3},
		{ID: 10011, MinHp: 9, MinAtk: 8, MinDef: 7, MinRec: 6}})
	if rec, _ := a.Lookup(720012); rec.Stats[0].Hp != 4100 {
		t.Fatalf("stats of the added record: %+v", rec.Stats)
	}
	if got := a.All()[10011].Stats[0].Hp; got != 9 || len(a.All()) != 1 {
		t.Fatalf("All after balancing: hp %d, %d unit(s)", got, len(a.All()))
	}
}

// TestUnitArchiverSetupWithRecords (extension X10) checks startup on the oracle archive,
// with the forge hook: records are added after unit.json; without a hook or without
// records, the archive and its log are as before.
func TestUnitArchiverSetupWithRecords(t *testing.T) {
	l := cachetest.Load(t)
	setup := func(hook func() []packets.UnitRecord) (*UnitArchiver, []string) {
		var logs cachetest.Logs
		a := &UnitArchiver{}
		a.Setup(l.File.Server(), Options{BaseDir: l.File.Dir, Log: logs.Logger(), Forge: ForgeHooks{ExtraUnitRecords: hook}})
		return a, logs.Messages()
	}
	plain, plainLogs := setup(nil)
	empty, emptyLogs := setup(func() []packets.UnitRecord { return nil })
	if len(plain.All()) != 2260 || len(empty.All()) != 2260 || empty.AddedCount() != 0 || !reflect.DeepEqual(plainLogs, emptyLogs) {
		t.Fatalf("without records: %d and %d units, logs %q and %q", len(plain.All()), len(empty.All()), plainLogs, emptyLogs)
	}
	with, withLogs := setup(func() []packets.UnitRecord {
		return []packets.UnitRecord{addedRecord(720012, "added"), addedRecord(10011, "does not replace")}
	})
	if len(with.All()) != 2260 || len(with.Givable()) != 2261 || !with.Contains(720012) || with.AddedCount() != 1 {
		t.Fatalf("with a record: All %d, Givable %d", len(with.All()), len(with.Givable()))
	}
	if rec, _ := with.Lookup(10011); rec.Name != "Fencer Vargas" {
		t.Fatalf("the image record was replaced: %q", rec.Name)
	}
	if len(withLogs) != len(plainLogs)+2 {
		t.Fatalf("log with a record: %q", withLogs)
	}
	// A second Setup starts again from the image: the previous records do not remain.
	with.Setup(l.File.Server(), Options{BaseDir: l.File.Dir, Log: (&cachetest.Logs{}).Logger()})
	if with.Contains(720012) || with.AddedCount() != 0 || len(with.All()) != 2260 {
		t.Fatal("a second startup keeps added records")
	}
}
