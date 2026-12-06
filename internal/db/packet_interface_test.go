package db

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// Test structures with the names and tags of the generated packets (internal/packets):
// the schema is found by the type name, the fields by the kdl tag.

type testUnitID uint32 // named type: follows its underlying type

type UserUnitDictionary struct {
	UserID      string     `json:"h7eY3sAK" kdl:"user_id"`
	UnitID      testUnitID `json:"pn16CNah" kdl:"unit_id"`
	ImgTypeFlag int32      `json:"2pAyFjmZ" kdl:"img_type_flag"`
	Extra       string     `json:"-"` // outside the schema: ignored
}

type LoginInfoResp struct {
	UserID           string `kdl:"user_id"`
	HandleName       string `kdl:"handle_name"`
	GumiLiveUserID   string `kdl:"gumi_live_userid"`
	TutorialStatus   int32  `kdl:"tutorial_status"`
	TutorialEndFlag  bool   `kdl:"tutorial_end_flag"`
	ModelChangeCount int32  `kdl:"model_change_count"`
	DeviceName       string `kdl:"device_name"`
}

type UserWarehouseInfo struct {
	InstanceID uint32 `kdl:"instance_id"`
	ItemID     uint32 `kdl:"item_id"`
	ItemNum    uint32 `kdl:"item_num"`
	NewFlg     int32  `kdl:"new_flg"`
	DispOrder  int32  `kdl:"disp_order"`
}

// disp_order is missing: the schema does not bind.
type UserPartyDeckInfo struct {
	UserUnitID int64  `kdl:"user_unit_id"`
	DeckType   uint32 `kdl:"deck_type"`
}

type noSchema struct {
	X int32 `kdl:"x"`
}

func TestPacketInterfaceRoundTrip(t *testing.T) {
	d := migratedTest(t)
	ctx := context.Background()
	var last string
	d.onExec = func(q string) { last = q }
	pi := PacketInterfaceFor[UserUnitDictionary]{}

	// uint32 4294967295 is stored as -1 (bound as int32), then read back
	// as 4294967295 (stoul("-1") truncated to unsigned int).
	ins, err := pi.Insert(ctx, d, "user_unit_dictionary", UserUnitDictionary{UserID: "u1", UnitID: 4294967295, ImgTypeFlag: 3, Extra: "x"})
	if err != nil || ins.Affected != 1 {
		t.Fatalf("Insert: %v %+v", err, ins)
	}
	if last != "INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id, img_type_flag) VALUES ($1, $2, $3) RETURNING *;" {
		t.Errorf("SQL: %s", last)
	}
	if v := mustExec(t, d, "SELECT unit_id FROM user_unit_dictionary;").Front().String("unit_id"); v != "-1" {
		t.Errorf("unit_id stored %q, expected \"-1\"", v)
	}
	if _, err := pi.Insert(ctx, d, "user_unit_dictionary", UserUnitDictionary{UserID: "u1", UnitID: 10011}); err != nil {
		t.Fatal(err)
	}

	up, err := pi.Update(ctx, d, "user_unit_dictionary", UserUnitDictionary{UserID: "ignored", ImgTypeFlag: 5},
		Lookup("user_id", "u1"), Lookup("unit_id", uint32(4294967295)))
	if err != nil || up.Affected != 1 {
		t.Fatalf("Update: %v %+v", err, up)
	}
	if last != "UPDATE user_unit_dictionary SET img_type_flag = $1 WHERE user_id = $2 AND unit_id = $3;" {
		t.Errorf("SQL: %s", last)
	}

	rd, err := pi.Read(ctx, d, "user_unit_dictionary", Lookup("user_id", "u1"))
	if err != nil || rd.Affected != 2 {
		t.Fatalf("Read: %v %+v", err, rd)
	}
	if last != "SELECT user_id, unit_id, img_type_flag FROM user_unit_dictionary WHERE user_id = $1;" {
		t.Errorf("SQL: %s", last)
	}
	byUnit := map[testUnitID]UserUnitDictionary{}
	for _, p := range rd.Data {
		byUnit[p.UnitID] = p
	}
	if p := byUnit[4294967295]; p.UserID != "u1" || p.ImgTypeFlag != 5 || p.Extra != "" {
		t.Errorf("packet read back: %+v", p)
	}
	if p, ok := byUnit[10011]; !ok || p.ImgTypeFlag != 0 {
		t.Errorf("packet read back: %+v", p)
	}
}

func TestPacketInterfaceBoolAndExtraCells(t *testing.T) {
	d := migratedTest(t)
	ctx := context.Background()
	pi := PacketInterfaceFor[LoginInfoResp]{}
	// device_id is not in the schema: the C++ passes it as an extra cell.
	login := LoginInfoResp{UserID: "u1", HandleName: "Neo", GumiLiveUserID: "g1", TutorialStatus: 12, TutorialEndFlag: true}
	if _, err := pi.Insert(ctx, d, "user_info", login, Data("device_id", "dev")); err != nil {
		t.Fatal(err)
	}
	mustExec(t, d, "UPDATE user_info SET model_change_count = 2;")
	rd, err := pi.Read(ctx, d, "user_info", Lookup("id", "u1"))
	if err != nil || rd.Affected != 1 {
		t.Fatalf("Read: %v %+v", err, rd)
	}
	got := rd.Data[0]
	login.ModelChangeCount = 2
	if got != login {
		t.Errorf("read back %+v, expected %+v", got, login)
	}
	// as<bool>: only "1" (or "t") gives true.
	mustExec(t, d, "UPDATE user_info SET tutorial_end_flag = 2;")
	if rd, _ := pi.Read(ctx, d, "user_info", Lookup("id", "u1")); rd.Data[0].TutorialEndFlag {
		t.Error("tutorial_end_flag = 2 read as true")
	}
}

func TestPacketInterfaceReadHookAndErrors(t *testing.T) {
	d := migratedTest(t)
	ctx := context.Background()
	mustExec(t, d, "INSERT INTO user_items (user_id, item_id, item_num, favorite_flg, disp_order) VALUES ('u1', 20, 4, 1, 7);")
	RegisterPacketReadHook(func(p *UserWarehouseInfo) { p.NewFlg += 100 })
	defer readHooks.Delete(reflect.TypeFor[UserWarehouseInfo]())
	rd, err := PacketInterfaceFor[UserWarehouseInfo]{}.Read(ctx, d, "user_items", Lookup("user_id", "u1"))
	if err != nil || len(rd.Data) != 1 {
		t.Fatalf("Read: %v %+v", err, rd)
	}
	if p := rd.Data[0]; p.ItemID != 20 || p.ItemNum != 4 || p.NewFlg != 101 || p.DispOrder != 7 || p.InstanceID == 0 {
		t.Errorf("packet: %+v", p)
	}

	if _, err := (PacketInterfaceFor[noSchema]{}).Read(ctx, d, "t"); err == nil || !strings.Contains(err.Error(), "no schema") {
		t.Errorf("type without schema: %v", err)
	}
	if _, err := (PacketInterfaceFor[UserPartyDeckInfo]{}).Read(ctx, d, "user_decks"); err == nil || !strings.Contains(err.Error(), `"deck_num"`) {
		t.Errorf("missing member: %v", err)
	}

	// An impossible conversion surfaces as an error, like the as<T> exception.
	mustExec(t, d, "UPDATE user_items SET item_num = 'beaucoup';")
	if _, err := (PacketInterfaceFor[UserWarehouseInfo]{}).Read(ctx, d, "user_items"); err == nil || err.Error() != "stoul" {
		t.Errorf("conversion impossible: %v", err)
	}
}
