package db

import (
	"context"
	"reflect"
	"testing"

	"bfserver/internal/packets"
)

// The PacketInterfaceSchemas schemas bind to the generated packets
// (cmd/genpackets): each member exists under its kdl tag, with a type of
// the same kind as the C++ member.
func TestPacketSchemasBindGeneratedPackets(t *testing.T) {
	types := []reflect.Type{
		reflect.TypeFor[packets.LoginInfoResp](),
		reflect.TypeFor[packets.UserTeamInfo](),
		reflect.TypeFor[packets.UserUnitInfo](),
		reflect.TypeFor[packets.UserUnitDictionary](),
		reflect.TypeFor[packets.UserWarehouseInfo](),
		reflect.TypeFor[packets.UserPartyDeckInfo](),
		reflect.TypeFor[packets.UserDungeonKeyInfo](),
	}
	if len(types) != len(packetSchemas) {
		t.Fatalf("%d schemas, %d types checked", len(packetSchemas), len(types))
	}
	kinds := map[string]map[string]reflect.Kind{}
	for _, typ := range types {
		fields, err := bindSchema(typ)
		if err != nil {
			t.Error(err)
			continue
		}
		kinds[typ.Name()] = map[string]reflect.Kind{}
		for _, f := range fields {
			kinds[typ.Name()][f.Member] = f.kind
		}
	}
	// C++ types that change the binding or the read.
	want := []struct {
		typ, member string
		kind        reflect.Kind
	}{
		{"UserTeamInfo", "zel", reflect.Uint64},       // uint64_t
		{"UserTeamInfo", "level", reflect.Uint32},     // uint32_t
		{"UserTeamInfo", "brave_coin", reflect.Int32}, // int32_t
		{"UserUnitInfo", "unit_id", reflect.Uint32},   // uint32_t
		{"UserUnitInfo", "is_new", reflect.Bool},      // bool
		{"UserUnitInfo", "element", reflect.String},   // std::string
		{"LoginInfoResp", "tutorial_end_flag", reflect.Bool},
		{"UserPartyDeckInfo", "user_unit_id", reflect.Int64}, // int64_t
	}
	for _, w := range want {
		if got := kinds[w.typ][w.member]; got != w.kind {
			t.Errorf("%s.%s: %s, expected %s", w.typ, w.member, got, w.kind)
		}
	}
}

// Round trip of a generated unit through user_units, on a migrated database.
func TestPacketInterfaceGeneratedUserUnitInfo(t *testing.T) {
	d := migratedTest(t)
	ctx := context.Background()
	pi := PacketInterfaceFor[packets.UserUnitInfo]{}
	unit := packets.UserUnitInfo{
		UserID: "u1", UnitID: 10011, UnitTypeID: 2, UnitLvl: 7,
		BaseHp: 4294967295, BaseAtk: 2, BaseDef: 3, BaseRec: 4,
		BbID: "bb", Element: "water", IsNew: true, ExtCount: 1,
		AddExtraPassiveSkillID: 1012700,
	}
	if _, err := pi.Insert(ctx, d, "user_units", unit); err != nil {
		t.Fatal(err)
	}
	rd, err := pi.Read(ctx, d, "user_units", Lookup("user_id", "u1"))
	if err != nil || len(rd.Data) != 1 {
		t.Fatalf("Read: %v %+v", err, rd)
	}
	got := rd.Data[0]
	// user_unit_id starts at 1000 (sqlite_sequence set to 999) and
	// received_order reads the same column.
	if got.UserUnitID != 1000 || got.ReceivedOrder != 1000 {
		t.Errorf("ids: %d %d", got.UserUnitID, got.ReceivedOrder)
	}
	// Read-only columns: default values of the table.
	if got.FeBp != 10 || got.FeUsedBp != 0 || got.FeMaxUsableBp != 100 {
		t.Errorf("SP: %d %d %d", got.FeBp, got.FeUsedBp, got.FeMaxUsableBp)
	}
	if got.BaseHp != 4294967295 || got.UnitLvl != 7 || got.BbID != "bb" || got.Element != "water" ||
		!got.IsNew || got.ExtCount != 1 || got.AddExtraPassiveSkillID != 1012700 {
		t.Errorf("unit read back: %+v", got)
	}
}
