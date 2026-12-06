package raid

import (
	"reflect"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func TestDeriveAube(t *testing.T) {
	cases := []struct {
		stored        int32
		storedAt, now int64
		aube, rest    int32
	}{
		{3, 0, testNow, 3, 0},
		{5, testNow - 10, testNow, 3, 0},
		{1, testNow - 3700, testNow, 2, 3500},
		{0, testNow - 10, testNow, 0, 3590},
		{2, testNow - 7200, testNow, 3, 0},
		{0, testNow + 50, testNow, 0, 3600}, // clock moved back: nothing regained
	}
	for _, c := range cases {
		user := NewRaidUser()
		deriveAube(&user, c.stored, c.storedAt, c.now)
		if user.Aube != c.aube || user.RestTimer != c.rest {
			t.Errorf("deriveAube(%d, %d) = %d/%d, want %d/%d", c.stored, c.storedAt, user.Aube, user.RestTimer, c.aube, c.rest)
		}
	}
}

func TestSpendAube(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)

	if !must[bool](t)(SpendAube(ctx, d, "a")) {
		t.Fatal("first orb rejected")
	}
	if a, ts := queryInt(t, d, "SELECT aube FROM raid_user WHERE user_id = 'a';"), queryInt(t, d, "SELECT aube_ts FROM raid_user WHERE user_id = 'a';"); a != 2 || ts != testNow {
		t.Fatalf("after one orb: %d, %d", a, ts)
	}
	must[bool](t)(SpendAube(ctx, d, "a"))
	// One hour and five seconds later: one orb regained, the clock moves forward by a
	// whole hour (the five seconds stay earned).
	freezeClock(t, testNow+3605)
	must[bool](t)(SpendAube(ctx, d, "a"))
	if a, ts := queryInt(t, d, "SELECT aube FROM raid_user WHERE user_id = 'a';"), queryInt(t, d, "SELECT aube_ts FROM raid_user WHERE user_id = 'a';"); a != 1 || ts != testNow+3600 {
		t.Fatalf("after the recharge: %d, %d", a, ts)
	}
	user := must[RaidUser](t)(LoadRaidUser(ctx, d, "a"))
	if user.Aube != 1 || user.RestTimer != 3595 {
		t.Fatalf("LoadRaidUser: %+v", user)
	}
	must[bool](t)(SpendAube(ctx, d, "a"))
	if must[bool](t)(SpendAube(ctx, d, "a")) {
		t.Fatal("orb spent at zero")
	}
}

func TestSoloRoom(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)

	helper := `[{"h7eY3sAK":"F1","B5JQyV8j":"Friend","2Fh3J7ng":"55","pn16CNah":10011,"4A6LzBxr":12.9,"2pAyFjmZ":"1"}]`
	roomID := must[string](t)(CreateSoloRoom(ctx, d, "a", "2000", helper))
	if roomID != "1" {
		t.Fatalf("room %q", roomID)
	}
	user := must[RaidUser](t)(LoadRaidUser(ctx, d, "a"))
	if user.LoginRoomID != "1" || user.LoginWorldID != "1" {
		t.Fatalf("login ids: %+v", user)
	}
	resp := must[packets.RaidRoomResp](t)(RoomResp(ctx, d, "a", "1"))
	if len(resp.Rooms) != 1 || len(resp.Members) != 1 {
		t.Fatalf("ROOM: %+v", resp)
	}
	row := resp.Rooms[0]
	if row.QuickStartFlg != 1 || row.MemberNum != 1 || row.EnterableFlg != 0 || row.FriendUserID != "F1" ||
		row.FriendUserLv != 55 || row.FriendLeaderUnitID != "10011" || row.FriendLeaderUnitLv != 12 ||
		row.FriendUnitImgType != 1 || row.DissolveTime != 600 || row.MinLv != "1" || row.MasterUserName != "name-a" ||
		row.MasterUserLv != 30 || row.MasterLeaderUnitID != "10011" || row.MasterLeaderUnitLv != 9 {
		t.Fatalf("room row: %+v", row)
	}
	member := resp.Members[0]
	if member.Ready != 1 || member.Rc != 1 || member.Aube != 3 || member.CurrentRoomMissionID != 0 ||
		member.ActiveStatus != 1 || member.MissionID != "2000" {
		t.Fatalf("member: %+v", member)
	}
	// Nobody polls for more than kRoomIdleSec: the room closes on the next contact.
	freezeClock(t, testNow+601)
	user = must[RaidUser](t)(LoadRaidUser(ctx, d, "a"))
	if user.LoginRoomID != "" || queryInt(t, d, "SELECT status FROM raid_room WHERE room_id = 1;") != int64(KRoomClosed) {
		t.Fatalf("dead room not closed: %+v", user)
	}
}

func TestSharedRoomPrune(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	for _, id := range []string{"a", "b", "c"} {
		insertPlayer(t, d, id, 20)
	}
	exec(t, d, "INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status, created_at, updated_at)"+
		" VALUES ('1', 'a', '2000', 0, 0, $1, $2);", testNow, testNow)
	for i, id := range []string{"a", "b", "c"} {
		exec(t, d, "INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen) VALUES (1, $1, 1, $2, $3);",
			id, testNow+int64(i), testNow)
		exec(t, d, "INSERT INTO raid_user(user_id, login_world_id, login_room_id) VALUES ($1, '1', '1');", id)
	}
	freezeClock(t, testNow+200)
	exec(t, d, "UPDATE raid_room_member SET last_seen = $1 WHERE user_id = 'b';", testNow+200)
	noErr(t, PruneRoom(ctx, d, "1"))
	if master := queryText(t, d, "SELECT master_user_id FROM raid_room WHERE room_id = 1;"); master != "b" {
		t.Fatalf("master %q", master)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM raid_room_member WHERE room_id = 1;"); n != 1 {
		t.Fatalf("%d members", n)
	}
	if ready := queryInt(t, d, "SELECT ready FROM raid_room_member WHERE user_id = 'b';"); ready != 0 {
		t.Fatal("the new master is still ready")
	}
	if room := queryText(t, d, "SELECT login_room_id FROM raid_user WHERE user_id = 'a';"); room != "" {
		t.Fatal("ids of an absent member kept")
	}
	noErr(t, LeaveRoom(ctx, d, "b", "1"))
	if status := queryInt(t, d, "SELECT status FROM raid_room WHERE room_id = 1;"); status != int64(KRoomClosed) {
		t.Fatal("last one out: room not closed")
	}
}

// startTestRun creates a solo room of mission 2000 and its run, with the player entered.
func startTestRun(t *testing.T, userID string) RaidRun {
	t.Helper()
	d := gme.TheDb()
	roomID := must[string](t)(CreateSoloRoom(ctx, d, userID, "2000", ""))
	mission := FindMission("2000")
	run := must[RaidRun](t)(StartRun(ctx, d, roomID, *mission))
	party := []PartyRow{{UserUnitID: "5", UnitID: "10011", Hp: 1000, MemberType: 0, UnitLv: 9},
		{UserUnitID: "", UnitID: "10012", FriendID: "F1", Hp: 800, DispOrder: 5, MemberType: 2}}
	noErr(t, JoinRun(ctx, d, run, userID, party, *mission))
	return run
}

func TestFieldRun(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)
	run := startTestRun(t, "a")

	if parts := queryText(t, d, "SELECT parts_json FROM raid_mission_boss WHERE room_mission_id = $1;", run.ID); parts != "9001:40000:40000:1,9002:13333:13333:0" {
		t.Fatalf("parts: %s", parts)
	}
	member := must[*RunMember](t)(LoadMember(ctx, d, run.ID, "a"))
	if member == nil || member.NowPoint != 1 || member.Hearts != 3 {
		t.Fatalf("member: %+v", member)
	}
	// 1 → 3 in two steps: accepted (the move reported late).
	if !must[bool](t)(MoveTo(ctx, d, run, "a", 3)) {
		t.Fatal("move rejected")
	}
	// Point 4 does not exist on the map: rejected, even with a teleport armed.
	exec(t, d, "UPDATE raid_mission_user SET warp_pending = 1;")
	if must[bool](t)(MoveTo(ctx, d, run, "a", 4)) {
		t.Fatal("move off the map accepted")
	}

	// With no battle open, damage is acknowledged but not applied.
	acks := must[[]packets.RaidEventAck](t)(ApplyEvents(ctx, d, run, "a", []ClientEvent{{ID: 4, Type: 1, Params: "1:9001:5000"}}))
	if len(acks) != 1 || acks[0].EventID != "4" {
		t.Fatalf("acks: %+v", acks)
	}
	exec(t, d, "UPDATE raid_mission_user SET battle_serial = 1000000001, battle_boss = 1, battle_boss_id = '1';")
	events := []ClientEvent{{ID: 5, Type: 1, Params: "1:9002:100,1:9001:39999"}, {ID: 6, Type: 1, Params: "1:9001:7"}}
	must[[]packets.RaidEventAck](t)(ApplyEvents(ctx, d, run, "a", events))
	bosses := must[[]RunBoss](t)(LoadBosses(ctx, d, run.ID))
	if bosses[0].BodyHp() != 0 || bosses[0].Parts[1].NowHp != 13233 {
		t.Fatalf("boss: %+v", bosses)
	}
	if queryInt(t, d, "SELECT result FROM raid_room_mission WHERE room_mission_id = $1;", run.ID) != int64(KRunWon) {
		t.Fatal("boss down: run not won")
	}
	if queryInt(t, d, "SELECT mission_status FROM raid_room_member WHERE user_id = 'a';") != int64(KRunWon) {
		t.Fatal("member not in the result")
	}
	if queryInt(t, d, "SELECT value FROM raid_user_stat WHERE stat = $1;", StatBossFinishCnt) != 1 {
		t.Fatal("finishing blow not counted")
	}
	if queryInt(t, d, "SELECT last_event_id FROM raid_mission_user;") != 6 {
		t.Fatal("last event")
	}
	// The same event sent again: acknowledged, nothing more.
	must[[]packets.RaidEventAck](t)(ApplyEvents(ctx, d, run, "a", []ClientEvent{{ID: 5, Type: 1, Params: "1:9002:100"}}))
	bosses = must[[]RunBoss](t)(LoadBosses(ctx, d, run.ID))
	if bosses[0].Parts[1].NowHp != 13233 {
		t.Fatal("event applied twice")
	}

	field := must[packets.RaidFieldResp](t)(FieldResp(ctx, d, "a", run, true))
	if field.RoomMission.Result != 2 || field.RoomMission.RestTime != 1800 || len(field.MissionUsers) != 1 ||
		len(field.Bosses) != 1 || field.Bosses[0].VisibleFlg != 0 || len(field.Party) != 2 || field.Bag == nil ||
		(*field.Bag)[0].ItemID != "" || field.ItemSet != nil {
		t.Fatalf("field: %s", packets.Marshal(&field))
	}
	if field.Party[0].UserUnitID != "5" || field.Party[1].FriendID != "F1" {
		t.Fatalf("squad: %+v", field.Party)
	}
}

func TestTimeOutAndKills(t *testing.T) {
	c := testCache(t)
	setCacheField(t, c, "raidMissionClearCndMst", []packets.RaidMissionClearCndMst{
		{ID: 1, MissionID: 2000, ClearID: packets.StrCommaList{"2:213101:5"}},
	})
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)
	run := startTestRun(t, "a")

	// 213101 is not a boss part: the target counts every enemy ("*").
	if must[bool](t)(RecordKills(ctx, d, run, "a", "1001:3,abc:9,0:4,1002")) {
		t.Fatal("won at 3 enemies")
	}
	if !must[bool](t)(RecordKills(ctx, d, run, "a", "1002:99")) {
		t.Fatal("not won at 3 + 50 enemies")
	}
	if n := queryInt(t, d, "SELECT num FROM raid_mission_kill WHERE monster_id = '*';"); n != 53 {
		t.Fatalf("count %d", n)
	}

	// Another run, left to go past its limit: time over when read.
	exec(t, d, "UPDATE raid_room SET status = 3;")
	run = startTestRun(t, "a")
	freezeClock(t, testNow+1800)
	got := must[*RaidRun](t)(RoomRun(ctx, d, run.RoomID))
	if got.Result != KRunTimeUp || queryInt(t, d, "SELECT result FROM raid_room_mission WHERE room_mission_id = $1;", run.ID) != int64(KRunTimeUp) {
		t.Fatalf("run: %+v", got)
	}
}

func TestCampHeal(t *testing.T) {
	units := [][2]int64{{1000, 100}, {500, 0}, {300, 300}, {0, 5}}
	heal := GetCampHeal(units, testNow, testNow+9, 4)
	if heal.HealedUntil != testNow+8 || !reflect.DeepEqual(heal.NowHp, []int64{300, 100, 300, 5}) {
		t.Fatalf("heal: %+v", heal)
	}
	if h := GetCampHeal(units, 0, testNow, 4); h.HealedUntil != testNow || h.NowHp[0] != 100 {
		t.Fatalf("new clock: %+v", h)
	}
	if h := GetCampHeal(units, testNow+10, testNow, 4); h.HealedUntil != testNow+10 {
		t.Fatalf("future clock: %+v", h)
	}
	if h := GetCampHeal(units, testNow, testNow+1_000_000, 4); h.NowHp[0] != 1000 || h.NowHp[1] != 500 {
		t.Fatalf("long absence: %+v", h)
	}

	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)
	run := startTestRun(t, "a")
	exec(t, d, "UPDATE raid_mission_party SET now_hp = 100;")
	if !must[bool](t)(StartCamp(ctx, d, run.ID, "a", testNow)) || must[bool](t)(StartCamp(ctx, d, run.ID, "a", testNow+3)) {
		t.Fatal("start at camp")
	}
	noErr(t, EndCamp(ctx, d, run.ID, "a", testNow+8))
	// Two ticks: 100 + 2 x 100 and 100 + 2 x 80.
	if hp := queryText(t, d, "SELECT group_concat(now_hp) FROM (SELECT now_hp FROM raid_mission_party ORDER BY disp_order);"); hp != "300,260" {
		t.Fatalf("HP after the camp: %s", hp)
	}
	if queryInt(t, d, "SELECT camp_flg FROM raid_mission_user;") != 0 {
		t.Fatal("still at camp")
	}
}

func TestItemsPure(t *testing.T) {
	testCache(t)
	bag := BagAdd(nil, 20000, 25)
	want := []BagStack{{1, 20000, 10, 1}, {2, 20000, 10, 1}, {3, 20000, 5, 1}}
	if !reflect.DeepEqual(bag, want) {
		t.Fatalf("BagAdd: %+v", bag)
	}
	bag, ok := BagTake(bag, 20000, 7)
	if !ok || bag[0].Num != 8 || bag[1].Num != 10 || bag[2].Num != 0 {
		t.Fatalf("BagTake: %+v", bag)
	}
	if _, ok := BagTake(bag, 20000, 19); ok {
		t.Fatal("BagTake beyond the bag")
	}
	bag = BagAdd(bag, 20000, 3)
	if bag[0].Num != 10 || bag[2].Num != 1 || len(bag) != 3 {
		t.Fatalf("BagAdd on emptied stacks: %+v", bag)
	}
	if got := BagAdd(bag, 99999, 3); !reflect.DeepEqual(got, bag) {
		t.Fatal("unknown item added")
	}

	for _, c := range []struct {
		rows   []SetSlot
		reason string
	}{
		{[]SetSlot{{5, 20000, 1}}, "set slot 5 is outside 0..4"},
		{[]SetSlot{{1, 20000, 1}, {1, 20002, 1}}, "set slot 1 is repeated"},
		{[]SetSlot{{2, 4242, 1}}, "set slot 2 names unknown item 4242"},
		{[]SetSlot{{0, 20000, 6}}, "set slot 0 holds 6 of item 20000 (cap 5)"},
	} {
		if _, reason, ok := ValidateSetRows(c.rows, "set", SlotCapEquipped); ok || reason != c.reason {
			t.Errorf("ValidateSetRows(%+v) = %q, want %q", c.rows, reason, c.reason)
		}
	}
	kept, _, ok := ValidateSetRows([]SetSlot{{3, 20002, 2}, {1, 0, 4}, {0, 20000, 5}}, "set", SlotCapEquipped)
	if !ok || !reflect.DeepEqual(kept, []SetSlot{{0, 20000, 5}, {3, 20002, 2}}) {
		t.Fatalf("ValidateSetRows: %+v", kept)
	}

	edit, reason, ok := ApplySetEdit(nil, []SetSlot{{0, 20000, 3}}, bag)
	if !ok || edit.Bag[2].Num != 0 || edit.Bag[0].Num != 8 {
		t.Fatalf("ApplySetEdit: %+v %q", edit, reason)
	}
	edit, _, ok = ApplySetEdit([]SetSlot{{0, 20000, 3}}, nil, edit.Bag)
	if !ok || edit.Bag[0].Num != 10 || edit.Bag[2].Num != 1 || len(edit.Set) != 0 {
		t.Fatalf("ApplySetEdit return: %+v", edit)
	}

	ore := BagAdd(nil, 20001, 5)
	permitted := util.NewSortedSet[int32](500, 501)
	out := MixInBag([]inventory.MixOrder{{RecipeID: 500, Count: 2}, {RecipeID: 501, Count: 1}, {RecipeID: 777, Count: 1}}, &permitted, ore)
	if out.Crafted != 1 || BagCount(out.Bag, 20001) != 2 || BagCount(out.Bag, 20002) != 1 {
		t.Fatalf("MixInBag: %+v", out)
	}

	rows := BagRows("a", []BagStack{{1, 20000, 0, 0}, {2, -1, 3, 0}})
	if len(rows) != 1 || rows[0].ItemNum != 0 || rows[0].ItemID != "20000" {
		t.Fatalf("BagRows: %+v", rows)
	}
	if rows := BagRows("a", nil); len(rows) != 1 || rows[0].ItemID != "" || rows[0].UserID != "a" {
		t.Fatalf("empty bag: %+v", rows)
	}
}

func TestRoomItems(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	id := insertPlayer(t, d, "a", 30)
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('a', 20000, 4), ('a', 20002, 50);")

	if must[bool](t)(StoreRoomItems(ctx, d, id, []SetSlot{{0, 20000, 5}}, nil)) {
		t.Fatal("item storage too short accepted")
	}
	if !must[bool](t)(StoreRoomItems(ctx, d, id, []SetSlot{{0, 20000, 3}}, []SetSlot{{0, 20002, 40}})) {
		t.Fatal("edit rejected")
	}
	if n := queryInt(t, d, "SELECT item_num FROM user_items WHERE item_id = 20000;"); n != 1 {
		t.Fatalf("item storage %d", n)
	}
	// Return the set to item storage.
	if !must[bool](t)(StoreRoomItems(ctx, d, id, nil, []SetSlot{{0, 20002, 40}})) {
		t.Fatal("return rejected")
	}
	if n := queryInt(t, d, "SELECT item_num FROM user_items WHERE item_id = 20000;"); n != 4 {
		t.Fatalf("item storage after return %d", n)
	}
	noErr(t, StoreSet(ctx, d, "a", KItemSetKind, []SetSlot{{0, 20000, 2}, {1, 20002, 3}}))
	if n := must[int32](t)(SpendSetItems(ctx, d, "a", "0:20000:5,0:20002:1,junk,0:4242:1")); n != 3 {
		t.Fatalf("spent %d", n)
	}
	set := must[[]SetSlot](t)(LoadSet(ctx, d, "a", KItemSetKind))
	if !reflect.DeepEqual(set, []SetSlot{{0, 20000, 0}, {1, 20002, 2}}) {
		t.Fatalf("set: %+v", set)
	}
}

func TestChat(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)
	roomID := must[string](t)(CreateSoloRoom(ctx, d, "a", "2000", ""))

	for _, c := range []struct {
		content string
		ok      bool
	}{{"7", true}, {"07", false}, {"+7", false}, {" 7", false}, {"", false}, {"8003", true}} {
		if _, ok := stampOf(c.content); ok != c.ok {
			t.Errorf("stampOf(%q) = %v", c.content, ok)
		}
	}
	if IsStampID(49) || !IsStampID(101) || !IsStampID(8000) {
		t.Fatal("stamp ids")
	}

	post := func(kind, content string) ChatVerdict {
		return must[ChatVerdict](t)(PostStamp(ctx, d, roomID, "a", kind, content))
	}
	if post("2", "7") != ChatVerdictStored || post("2", "7") != ChatVerdictResend || post("5", "8") != ChatVerdictDropped {
		t.Fatal("stamp, resend, debit")
	}
	if post("1", "hello") != ChatVerdictDropped || post("2", "49") != ChatVerdictDropped {
		t.Fatal("text accepted")
	}
	freezeClock(t, testNow+2)
	if post("5", "8") != ChatVerdictStored {
		t.Fatal("second stamp")
	}
	rows := must[[]packets.RaidChatLog](t)(ChatDelta(ctx, d, roomID, 0))
	if len(rows) != 2 || rows[0].Content != "7" || rows[1].ChatType != "5" || rows[0].Date != "08:00" ||
		rows[0].UserName != "name-a" || rows[0].LeaderUnitID != "10011" || rows[0].UnitImgType != 1 {
		t.Fatalf("log: %+v", rows)
	}
	if rows := must[[]packets.RaidChatLog](t)(ChatDelta(ctx, d, roomID, int64(rows[0].LogID))); len(rows) != 1 {
		t.Fatalf("delta: %+v", rows)
	}
	if !must[bool](t)(IsChatMember(ctx, d, roomID, "a")) || must[bool](t)(IsChatMember(ctx, d, "x1", "a")) {
		t.Fatal("chat room member")
	}
	noErr(t, CloseRoom(ctx, d, roomID))
	if n := queryInt(t, d, "SELECT COUNT(*) FROM raid_chat;"); n != 0 {
		t.Fatalf("chat room of a closed room kept: %d", n)
	}
}

func TestBlackList(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	a := insertPlayer(t, d, "a", 30)
	insertPlayer(t, d, "b", 40)

	if r := must[BlackListResult](t)(UpdateBlackList(ctx, d, a, "b", KBlackListOpAdd)); r != BlackListOk {
		t.Fatalf("addition: %v", r)
	}
	if r := must[BlackListResult](t)(UpdateBlackList(ctx, d, a, "b", KBlackListOpAdd)); r != BlackListOk {
		t.Fatalf("repeated add: %v", r)
	}
	for _, target := range []string{"", "a", "ghost"} {
		if r := must[BlackListResult](t)(UpdateBlackList(ctx, d, a, target, KBlackListOpAdd)); r != BlackListInvalid {
			t.Fatalf("target %q: %v", target, r)
		}
	}
	if r := must[BlackListResult](t)(UpdateBlackList(ctx, d, a, "ghost", 2)); r != BlackListOk {
		t.Fatalf("op 2: %v", r)
	}
	rows := must[[]packets.FriendInfo](t)(BlackListRows(ctx, d, a))
	if len(rows) != 1 || rows[0].UserID != "b" || rows[0].FriendType != 0 || rows[0].TeamLv != 40 {
		t.Fatalf("list: %+v", rows)
	}
	links := must[*util.SortedSet[string]](t)(BlackListLinks(ctx, d, "b"))
	if !links.Contains("a") {
		t.Fatal("lien inverse")
	}
	must[BlackListResult](t)(UpdateBlackList(ctx, d, a, "b", KBlackListOpRemove))
	if rows := must[[]packets.FriendInfo](t)(BlackListRows(ctx, d, a)); len(rows) != 0 {
		t.Fatal("retrait")
	}
	req := gme.NewRaidRequest(`{"kKpAdqAu":[{"KpTZlmkh":"b","mnZ5K4Ii":"4294967297"}]}`)
	if edit := ReadBlackListEdit(req); edit.Op != 0 || edit.TargetUserID != "b" {
		t.Fatalf("op out of bounds: %+v", edit)
	}
}

func TestStats(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	noErr(t, BumpStat(ctx, d, "a", StatChallenge, 2))
	noErr(t, BumpStat(ctx, d, "a", StatChallenge, 1))
	noErr(t, BumpStat(ctx, d, "a", StatChallenge, -5))
	noErr(t, BumpStat(ctx, d, "a", "junk", 5))
	noErr(t, RaiseStat(ctx, d, "a", StatCrystalBMax, 10))
	noErr(t, RaiseStat(ctx, d, "a", StatCrystalBMax, 5))
	noErr(t, LowerStat(ctx, d, "a", StatFastestPlaytime, 100))
	noErr(t, LowerStat(ctx, d, "a", StatFastestPlaytime, 50))
	noErr(t, LowerStat(ctx, d, "a", StatFastestPlaytime, 0))
	noErr(t, BumpStat(ctx, d, "a", StatBattleDamage, 3_000_000_000))
	info := must[packets.RaidUserTeamArchiveInfo](t)(ArchiveInfo(ctx, d, "a"))
	if info.Challenge != 3 || info.CrystalBMax != 10 || info.FastestPlaytime != 50 || info.BattleDamage != 2147483647 || info.Win != 0 {
		t.Fatalf("archives: %+v", info)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM raid_user_stat WHERE stat = 'junk';"); n != 0 {
		t.Fatal("unknown key kept")
	}
	if key, ok := StatRcWin(6); !ok || key != StatRc6Win {
		t.Fatal("rcWin")
	}
	if _, ok := StatRcWin(7); ok {
		t.Fatal("rcWin 7")
	}
}

func TestPayRun(t *testing.T) {
	c := testCache(t)
	setCacheField(t, c, "raidMissionMst", []packets.RaidMissionMst{
		{ID: 2000, Name: "Fire Eater", RcID: 1, MapID: 1, TimeLimit: 1800, Unk1: 4, EarnZel: 8000, Karma: 2000,
			Unk3: packets.I32ColonList{1, 5}, Unk2: 1},
	})
	d := newTestDB(t)
	freezeClock(t, testNow)
	id := insertPlayer(t, d, "a", 30)
	exec(t, d, "UPDATE user_info SET zel = 100, karma = 99999990 WHERE id = 'a';")
	run := startTestRun(t, "a")
	noErr(t, StoreBag(ctx, d, run.ID, "a", []BagStack{{1, 20001, 4, 1}, {2, 20000, 0, 0}}))
	exec(t, d, "UPDATE raid_mission_user SET drops = '20000:2,99999:1,20000:200,x';")
	noErr(t, FinishRun(ctx, d, run, KRunWon))
	run.Result = KRunWon

	payout := must[RaidPayout](t)(PayRun(ctx, d, id, run))
	if !payout.FirstClear || !payout.RcUp || payout.RcBefore != 1 {
		t.Fatalf("payout: %+v", payout)
	}
	type row struct {
		present int32
		target  string
		count   int32
		reward  int32
	}
	var got []row
	for _, r := range payout.Rewards {
		got = append(got, row{int32(r.PresentType), r.TargetID, int32(r.TargetCnt), int32(r.RewardType)})
	}
	want := []row{{3, "", 8000, 1}, {11, "", 2000, 1}, {12, "1", 5, 1}, {4, "20001", 4, 2}, {4, "20000", 99, 2}, {4, "20001", 3, 3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rewards:\n%+v\nwant\n%+v", got, want)
	}
	if zel, karma := queryInt(t, d, "SELECT zel FROM user_info WHERE id = 'a';"), queryInt(t, d, "SELECT karma FROM user_info WHERE id = 'a';"); zel != 8100 || karma != 99999999 {
		t.Fatalf("zel %d karma %d", zel, karma)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'a';"); n != 4 {
		t.Fatalf("%d gifts", n)
	}
	if rc := queryInt(t, d, "SELECT rc FROM raid_user WHERE user_id = 'a';"); rc != 2 {
		t.Fatalf("classe %d", rc)
	}
	again := must[RaidPayout](t)(PayRun(ctx, d, id, run))
	if again.FirstClear || again.RcUp {
		t.Fatalf("second payment: %+v", again)
	}
}

func TestSearchRooms(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	insertPlayer(t, d, "a", 30)
	b := insertPlayer(t, d, "b", 30)
	exec(t, d, "INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status, password, quick_matching,"+
		" created_at, updated_at) VALUES ('1', 'a', '2000', 0, 0, '1234', 1, $1, $2);", testNow, testNow)
	exec(t, d, "INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen) VALUES (1, 'a', 0, $1, $2);",
		testNow, testNow)

	search := NewRoomSearch()
	rows := must[[]packets.RaidRoomInfo](t)(SearchRooms(ctx, d, b, search))
	if len(rows) != 1 || rows[0].RoomID != "1" || rows[0].Password != "" || rows[0].PasswordFlg != 1 ||
		rows[0].EnterableFlg != 1 || rows[0].SearchType != 1 {
		t.Fatalf("research: %+v", rows)
	}
	// Auto never takes a password room: the dummy row.
	search.Type = KSearchAuto
	rows = must[[]packets.RaidRoomInfo](t)(SearchRooms(ctx, d, b, search))
	if len(rows) != 1 || rows[0].RoomID != "0" || rows[0].MissionStartFlg != 0 || rows[0].WorldID != "1" {
		t.Fatalf("auto: %+v", rows)
	}
	// Friends: b is a's friend.
	exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, created_at) VALUES ('b', 'a', 1, 0);")
	search.Type = KSearchFriends
	rows = must[[]packets.RaidRoomInfo](t)(SearchRooms(ctx, d, b, search))
	if len(rows) != 1 || rows[0].FriendUserID != "a" || rows[0].FriendUserName != "name-a" || rows[0].SearchType != 2 {
		t.Fatalf("friends: %+v", rows)
	}
	// The blacklist hides the room in both directions.
	exec(t, d, "INSERT INTO raid_blacklist(user_id, target_user_id, created_at) VALUES ('a', 'b', 0);")
	search.Type = KSearchFilter
	if rows := must[[]packets.RaidRoomInfo](t)(SearchRooms(ctx, d, b, search)); len(rows) != 0 {
		t.Fatalf("blacklist: %+v", rows)
	}
	search.Type = 9
	if rows := must[[]packets.RaidRoomInfo](t)(SearchRooms(ctx, d, b, search)); rows == nil || len(rows) != 0 {
		t.Fatal("unknown type")
	}
}

func TestPartsAndSkills(t *testing.T) {
	c := testCache(t)
	parts := DecodeParts("9001:10:5:1,bad,9002:7:7:,9003::3:0,,9004:1:1:1:9")
	want := []BossPart{{9001, true, 10, 5}, {9003, false, 0, 3}, {9004, true, 1, 1}}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("DecodeParts: %+v", parts)
	}
	if s := EncodeParts(want); s != "9001:10:5:1,9003:0:3:0,9004:1:1:1" {
		t.Fatalf("EncodeParts: %s", s)
	}
	if p := InitialBossParts(10, 9); len(p) != 2 || p[0].MaxHp != 280000 || p[1].MaxHp != 93333 {
		t.Fatalf("InitialBossParts: %+v", p)
	}
	setCacheField(t, c, "skillMst", []packets.SkillMst{{ID: 1, Permanent: "0"}, {ID: 2, Permanent: "1"}, {ID: 1, Permanent: "1"}})
	rows := BattleSkillRows([]packets.MonsterMst{{MonsterSkillID: "1:1@2@1@3x"}, {MonsterSkillID: "abc@4"}})
	if rows == nil || len(*rows) != 1 || (*rows)[0].ID != 1 {
		t.Fatalf("BattleSkillRows: %+v", rows)
	}
	if BattleSkillRows(nil) != nil {
		t.Fatal("no skill")
	}
}

// TestSeedRaidDecks checks that quest squads (type 1) are copied into raid squads (type 3),
// only once (taken from the test of the provisional port of internal/gme/boot).
func TestSeedRaidDecks(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "u1", 10)
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ('u1', 99, 1, 0, 1, 1);")
	for i := 0; i < 2; i++ {
		noErr(t, SeedRaidDecks(ctx, d, "u1"))
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_decks WHERE user_id = 'u1' AND deck_type = 3;"); n != 2 {
		t.Fatalf("raid squads: %d", n)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_decks WHERE user_id = 'u1' AND deck_type = 3"+
		" AND user_unit_id = 99 AND member_type = 1 AND disp_order = 1;"); n != 1 {
		t.Fatalf("copied member: %d", n)
	}
}
