package raid

import (
	"strings"
	"testing"

	"bfserver/internal/gme/handlers"
)

func TestPeekRawMember(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"IKqx1Cn9":[{"a":"b"}],"ZX7gzQ6s":[{"h7eY3sAK":"F1","n":12}]}`, `[{"h7eY3sAK":"F1","n":12}]`},
		{`{"ZX7gzQ6s" : [ {"x":"}"} ] , "k":1}`, `[ {"x":"}"} ]`},
		{`{"ZX7gzQ6s":12 ,"k":1}`, `12`},
		{`{"ZX7gzQ6s":-1 ,"k":1}`, `-1 `},
		{`{"ZX7gzQ6s":null}`, `null`},
		{`{"ZX7gzQ6s":nul}`, ``},
		{`{"ZX7gzQ6s":[1],"ZX7gzQ6s":[2]}`, `[2]`},
		{`{"ZX7gzQ6s":[1] "k":2}`, `[1]`},
		{`{"k":[1,"ZX7gzQ6s"],"ZX7gzQ6s":"v"}`, `"v"`},
		{`{"k" 1,"ZX7gzQ6s":[1]}`, ``},
		{`[{"ZX7gzQ6s":[1]}]`, ``},
		{`{"ZX7gzQ6s":[1`, ``},
	}
	for _, c := range cases {
		if got := peekRawMember(c.body, "ZX7gzQ6s"); got != c.want {
			t.Errorf("peekRawMember(%s) = %q, want %q", c.body, got, c.want)
		}
	}
}

func TestSanitizeComment(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"  <b>Hi</b>\n ", "bHi/b"},
		{"Ça va ? ", "Ça va ?"},
		{"ok\xc0\xbcrest", "ok"},
		{strings.Repeat("é", 45), strings.Repeat("é", 40)},
	}
	for _, c := range cases {
		if got := sanitizeComment(c.raw); got != c.want {
			t.Errorf("sanitizeComment(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
	if !isPassword("") || !isPassword("0123") || isPassword("123") || isPassword("12a4") {
		t.Fatal("isPassword")
	}
}

func TestSoloRaid(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	a, unit := insertPlayer(t, d, "a", 30)
	unitID := itoa(unit)
	prevRoll := HarvestRoll
	HarvestRoll = func() int32 { return 0 }
	t.Cleanup(func() { HarvestRoll = prevRoll })

	_, out := success(t, RaidUserInfo, a.body(""))
	if path(t, out, "1ry6BKoe.7x3pPB2C") != "1" || path(t, out, "1ry6BKoe.dziN1Ha9") != "0" ||
		len(path(t, out, "2WqoMm4d").([]any)) != 1 || out["Qazc0Qv8"] != nil || out["Fihk73ZR"] != nil {
		t.Fatalf("RaidUserInfo: %v", out)
	}
	_, out = success(t, RaidAgreement, a.body(""))
	if path(t, out, "1ry6BKoe.dziN1Ha9") != "1" {
		t.Fatalf("RaidAgreement: %v", out)
	}
	raw, _ := success(t, RaidWorloInfo, a.body(""))
	if !strings.HasPrefix(raw, `{"taWh0Pr7":[{"43hMuY2I":"1","SyL0XFc6":"0","iFA0fd6Y":"1"}]`) {
		t.Fatalf("RaidWorloInfo: %s", raw)
	}

	res, err := call(t, RaidQuickStart, a.body(`"8iBuZa3n":[{"j28VNcUW":"4242"}]`))
	if err != nil || res.ErrorMsg != "That raid quest does not exist." || !res.ReturnHome {
		t.Fatalf("unknown mission: %+v %v", res, err)
	}
	helper := `[{"h7eY3sAK":"F1","B5JQyV8j":"Friend","2Fh3J7ng":"55"}]`
	raw, out = success(t, RaidQuickStart, a.body(`"8iBuZa3n":[{"j28VNcUW":"2000"}],"ZX7gzQ6s":`+helper))
	if !strings.HasSuffix(raw, `,"ZX7gzQ6s":`+helper+"}") || path(t, out, "8iBuZa3n.0.8VYd6xSX") != "1" ||
		path(t, out, "8iBuZa3n.0.gkYiqB40") != "F1" || path(t, out, "1ry6BKoe.8VYd6xSX") != "1" {
		t.Fatalf("RaidQuickStart: %s", raw)
	}
	raw, _ = success(t, RaidRoomInfo, a.body(""))
	if !strings.Contains(raw, `"9PS8BLiC":[{"h7eY3sAK":"a","edy7fq3L":"`+unitID+`","pn16CNah":"10011","2pAyFjmZ":"0"`) {
		t.Fatalf("RaidRoomInfo: %s", raw)
	}

	party := `"wc2DiMY1":[{"edy7fq3L":"` + unitID + `","pn16CNah":"10011","e7DK0FQT":"1500","gr48vsdJ":"0","XuJL4pc5":"0"}]`
	raw, out = success(t, RaidMissionStart, a.body(party))
	if path(t, out, "g97TWISb.3tWuc7de") != "1" || path(t, out, "81B4TvEK.0.pjX27bKB") != "1" ||
		path(t, out, "wc2DiMY1.0.3WMz78t6") != "1500" || out["CEVQ4p7A"] == nil || path(t, out, "ZX7gzQ6s.0.h7eY3sAK") != "F1" ||
		path(t, out, "uwH62EZy.0.FV6MU5nQ") != "1" {
		t.Fatalf("RaidMissionStart: %s", raw)
	}
	if aube := queryInt(t, d, "SELECT aube FROM raid_user WHERE user_id = 'a';"); aube != 2 {
		t.Fatalf("orbs %d", aube)
	}
	success(t, RaidMissionStart, a.body(party)) // resume: nothing paid
	if aube := queryInt(t, d, "SELECT aube FROM raid_user WHERE user_id = 'a';"); aube != 2 {
		t.Fatalf("paid continue: %d", aube)
	}

	_, out = success(t, RaidMissionInfo, a.body(`"81B4TvEK":[{"pjX27bKB":"2"}]`))
	if path(t, out, "81B4TvEK.0.pjX27bKB") != "2" {
		t.Fatalf("walk: %v", out)
	}
	_, out = success(t, RaidMissionHarvest, a.body(`"81B4TvEK":[{"zHs17TE2":"2:1"}]`))
	if path(t, out, "UsDq1E6o.0.kixHbe54") != "20000" || path(t, out, "UsDq1E6o.0.wgV86x1q") != "2" ||
		path(t, out, "81B4TvEK.0.zHs17TE2") != "2:1" {
		t.Fatalf("cueillette: %v", out)
	}
	success(t, RaidMissionHarvest, a.body(`"81B4TvEK":[{"zHs17TE2":"2"}]`))
	retry(t, RaidMissionHarvest, a.body(`"81B4TvEK":[{"zHs17TE2":"2"}]`), "There is nothing more to find here.")

	_, out = success(t, RaidMissionUseItem, a.body(`"igAhC0R5":[{"kixHbe54":"20000","Y5k8LJs9":"1"}],`+party))
	if path(t, out, "UsDq1E6o.0.wgV86x1q") != "3" || out["Fihk73ZR"] != nil {
		t.Fatalf("item of the bag: %v", out)
	}
	retry(t, RaidMissionUseItem, a.body(`"igAhC0R5":[{"kixHbe54":"70200","Y5k8LJs9":"1"}]`), "You have none of that item left.")
	success(t, RaidLimitedUseItem, a.body(`"igAhC0R5":[{"kixHbe54":"70200","Y5k8LJs9":"0"}]`))
	if warp := queryInt(t, d, "SELECT warp_pending FROM raid_mission_user;"); warp != 1 {
		t.Fatal("teleport not armed")
	}

	// The mission archive is empty: the road battle cannot be prepared.
	retry(t, RaidMissionBattleStart, a.body(`"2cBk5WH8":[{"qbJcuC60":"2","SP29fLtH":""}]`), "This battle could not be prepared.")
	retry(t, RaidMissionBattleStart, a.body(`"2cBk5WH8":[{"qbJcuC60":"1"}]`), "That battle is no longer available.")
	retry(t, RaidMissionBattleRestart, a.body(`"yL3Yrf1M":[{"1kisc6IF":"5"}]`), "That battle has already ended.")
	retry(t, RaidMissionEnd, a.body(""), "This raid is still under way.")

	// The battle rejected at point 1 still caught up the move (2 → 3 → 1): the player is at
	// camp 1 and can rest there.
	_, out = success(t, RaidCampRestStart, a.body(""))
	if path(t, out, "81B4TvEK.0.pjX27bKB") != "1" || path(t, out, "81B4TvEK.0.MFz8YRS6") != "1" {
		t.Fatalf("rest at camp: %v", out)
	}

	_, out = success(t, RaidMissionExit, a.body(""))
	if path(t, out, "1ry6BKoe.8VYd6xSX") != "" {
		t.Fatalf("abandon: %v", out)
	}
	if status := queryInt(t, d, "SELECT status FROM raid_room WHERE room_id = 1;"); status != 3 {
		t.Fatal("quick room not closed")
	}
	retry(t, RaidMissionEnd, a.body(`"g97TWISb":[{"ja39HMLq":"1"}]`), "This raid has already ended.")
}

func TestCampAndShop(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	a, unit := insertPlayer(t, d, "a", 30)
	success(t, RaidQuickStart, a.body(`"8iBuZa3n":[{"j28VNcUW":"2000"}]`))
	party := `"wc2DiMY1":[{"edy7fq3L":"` + itoa(unit) + `","pn16CNah":"10011","e7DK0FQT":"1000"}]`
	success(t, RaidMissionStart, a.body(party))

	exec(t, d, "UPDATE raid_mission_party SET now_hp = 100;")
	_, out := success(t, RaidCampRestStart, a.body(""))
	if path(t, out, "81B4TvEK.0.MFz8YRS6") != "1" {
		t.Fatalf("rest: %v", out)
	}
	freezeClock(t, testNow+8)
	_, out = success(t, RaidCampRestGet, a.body(""))
	if path(t, out, "wc2DiMY1.0.e7DK0FQT") != "300" {
		t.Fatalf("heal: %v", out)
	}
	_, out = success(t, RaidCampRestEnd, a.body(""))
	if path(t, out, "81B4TvEK.0.MFz8YRS6") != "0" {
		t.Fatalf("camp exit: %v", out)
	}
	if n := queryInt(t, d, "SELECT value FROM raid_user_stat WHERE stat = 'b28wpmvq';"); n != 1 {
		t.Fatal("CampRecover")
	}

	exec(t, d, "UPDATE raid_mission_user SET player_rest = 1;")
	_, out = success(t, RaidShopUse, a.body(`"32ibWjFG":[{"60IsqxDt":"101","03UGMHxF":"9"}]`))
	if path(t, out, "81B4TvEK.0.fP1r39bd") != "2" || queryInt(t, d, "SELECT gems FROM user_info;") != 4 {
		t.Fatalf("heart bought: %v", out)
	}
	_, out = success(t, RaidShopUse, a.body(`"32ibWjFG":[{"60IsqxDt":"100"}]`))
	if path(t, out, "1ry6BKoe.0.C45mRxnZ") != "3" || queryInt(t, d, "SELECT gems FROM user_info;") != 3 {
		t.Fatalf("orbs bought: %v", out)
	}
	success(t, RaidShopUse, a.body(`"32ibWjFG":[{"60IsqxDt":"100"}]`))
	if queryInt(t, d, "SELECT gems FROM user_info;") != 3 {
		t.Fatal("full orbs charged")
	}
	exec(t, d, "UPDATE user_info SET gems = 0;")
	exec(t, d, "UPDATE raid_user SET aube = 0, aube_ts = $1;", testNow)
	retry(t, RaidShopUse, a.body(`"32ibWjFG":[{"60IsqxDt":"100"}]`), "You do not have enough Gems.")

	// Queued items: the set only swaps with the bag.
	exec(t, d, "INSERT INTO raid_mission_bag(room_mission_id, user_id, frame_id, item_id, num) VALUES (1, 'a', 1, '20000', 4);")
	_, out = success(t, RaidItemEdit, a.body(`"71U5wzhI":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"3"}]`))
	if path(t, out, "Fihk73ZR.0.wgV86x1q") != "3" || path(t, out, "UsDq1E6o.0.wgV86x1q") != "1" {
		t.Fatalf("RaidItemEdit: %v", out)
	}
	_, out = success(t, RaidItemEdit, a.body(`"71U5wzhI":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"9"}]`))
	if path(t, out, "Fihk73ZR.0.wgV86x1q") != "3" {
		t.Fatalf("RaidItemEdit rejected: %v", out)
	}
	_, out = success(t, RaidItemDelete, a.body(`"qa3iN58C":[{"n6E8iMf3":"1","wgV86x1q":"1"}]`))
	if path(t, out, "UsDq1E6o.0.wgV86x1q") != "0" || out["Fihk73ZR"] != nil {
		t.Fatalf("RaidItemDelete: %v", out)
	}
	_, out = success(t, RaidItemMix, a.body(`"JTf2jY5o":[{"4HqhTf3a":"bad"}]`))
	if out["UsDq1E6o"] == nil {
		t.Fatalf("RaidItemMix: %v", out)
	}
}

func TestMissionEndWin(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	a, unit := insertPlayer(t, d, "a", 30)
	success(t, RaidQuickStart, a.body(`"8iBuZa3n":[{"j28VNcUW":"2000"}]`))
	success(t, RaidMissionStart, a.body(`"wc2DiMY1":[{"edy7fq3L":"`+itoa(unit)+`","e7DK0FQT":"1000"}]`))
	// The boss falls through a type 1 event during an open boss battle.
	exec(t, d, "UPDATE raid_mission_user SET battle_serial = 1000000001, battle_boss = 1, battle_boss_id = '1';")
	freezeClock(t, testNow+600)
	_, out := success(t, RaidUpdateProgress, a.body(`"yL3Yrf1M":[{"1kisc6IF":"1000000001"}],"QP4cwt7n":[{"o96QPNZn":"1","NH65Wj0f":"1","xIB0C8PN":"1:9001:40000"}]`))
	if path(t, out, "QP4cwt7n.0.o96QPNZn") != "1" || path(t, out, "g97TWISb.3tWuc7de") != "2" {
		t.Fatalf("RaidUpdateProgress: %v", out)
	}
	_, out = success(t, RaidMissionBattleEnd, a.body(`"yL3Yrf1M":[{"1kisc6IF":"1000000001"}],"zS9s5bEI":[{"4T0Q2Bh5":"20000:2,x:1","hoG2ieT5":"7"}],"wc2DiMY1":[{"edy7fq3L":"`+itoa(unit)+`","e7DK0FQT":"0"}]`))
	if path(t, out, "81B4TvEK.0.fP1r39bd") != "2" || path(t, out, "81B4TvEK.0.4rcdJRS6") != "1" {
		t.Fatalf("RaidMissionBattleEnd: %v", out)
	}
	raw, out := success(t, RaidMissionEnd, a.body(`"g97TWISb":[{"ja39HMLq":"1"}]`))
	if path(t, out, "UC8S1AiX.3fHunNe4") != "1" || path(t, out, "UC8S1AiX.6dkEYp04") != "Edelma" ||
		len(path(t, out, "4sbU8kdW").([]any)) != 4 || path(t, out, "4sbU8kdW.3.wJsB35iH") != "2" ||
		path(t, out, "8LF2ohCY.0.j28VNcUW") != "2000" {
		t.Fatalf("RaidMissionEnd: %s", raw)
	}
	if status := queryInt(t, d, "SELECT status FROM raid_room WHERE room_id = 1;"); status != 3 {
		t.Fatal("quick room not removed")
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'a';"); n != 2 {
		t.Fatalf("%d gifts", n)
	}
	// Resend: the stored response, nothing paid twice.
	again, _ := success(t, RaidMissionEnd, a.body(`"g97TWISb":[{"ja39HMLq":"1"}]`))
	stored := queryInt(t, d, "SELECT LENGTH(result_json) FROM raid_mission_user;")
	if !strings.HasPrefix(again, raw[:int(stored)-1]) {
		t.Fatalf("resend:\n%s\n%s", again, raw)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'a';"); n != 2 {
		t.Fatal("paid twice")
	}
	for stat, want := range map[string]int64{"8CEu9Kcm": 1, "D8EZfi4p": 1, "58rGsYvL": 1, "nbu1dyP5": 600, "54imIPa2": 600, "hoG2ieT5": 7, "T7BvL1kh": 1} {
		if got := queryInt(t, d, "SELECT value FROM raid_user_stat WHERE stat = $1;", stat); got != want {
			t.Errorf("stat %s = %d, want %d", stat, got, want)
		}
	}
}

func TestSharedRoom(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	a, _ := insertPlayer(t, d, "a", 30)
	b, _ := insertPlayer(t, d, "b", 30)

	form := `"8iBuZa3n":[{"mnZ5K4Ii":"1","43hMuY2I":"1","NQR1Vd3t":"9","WDUyI85C":" <b>Hi</b>\n","4WSu1irc":"","wYmg52xp":"1","0TfXnP3m":"1","j28VNcUW":"2000","j3sGA1zt":"1","1Txpza2u":"0","KQA1oWj7":"1"}]`
	_, out := success(t, RaidUpDataRoomInfo, a.body(form))
	if path(t, out, "8iBuZa3n.0.WDUyI85C") != "bHi/b" || path(t, out, "8iBuZa3n.0.NQR1Vd3t") != "1" ||
		path(t, out, "1ry6BKoe.0.8VYd6xSX") != "1" || out["9PS8BLiC"] == nil {
		t.Fatalf("creation: %v", out)
	}
	retry(t, RaidUpDataRoomInfo, a.body(`"8iBuZa3n":[{"mnZ5K4Ii":"1","43hMuY2I":"1","wYmg52xp":"2"}]`),
		"You can't select a class higher than yours.")

	_, out = success(t, RaidRoomList, b.body(`"8iBuZa3n":[{"ouU5H7qm":"3","j28VNcUW":"2000"}]`))
	if path(t, out, "8iBuZa3n.0.8VYd6xSX") != "1" || path(t, out, "8iBuZa3n.0.ouU5H7qm") != "3" {
		t.Fatalf("auto: %v", out)
	}
	_, out = success(t, RaidEnter, b.body(`"8iBuZa3n":[{"8VYd6xSX":"1","43hMuY2I":"1"}]`))
	if len(path(t, out, "uwH62EZy").([]any)) != 2 || path(t, out, "uwH62EZy.0.h7eY3sAK") != "a" {
		t.Fatalf("RaidEnter: %v", out)
	}
	_, out = success(t, RaidUpDataUserReady, b.body(`"uwH62EZy":[{"h7eY3sAK":"b","uX87tAZB":"1"}]`))
	if path(t, out, "uwH62EZy.1.uX87tAZB") != "1" {
		t.Fatalf("ready: %v", out)
	}
	retry(t, RaidRoomKick, b.body(`"uwH62EZy":[{"h7eY3sAK":"a"}]`), "Changes can only be made by the Room Master.")
	success(t, RaidRoomKick, a.body(`"uwH62EZy":[{"h7eY3sAK":"b"}]`))
	_, out = success(t, RaidRoomInfo, b.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}]`))
	if path(t, out, "uwH62EZy.1.D2ZKtGR9") != "1" {
		t.Fatalf("kicked: %v", out)
	}
	retry(t, RaidEnter, b.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}]`), "You cannot rejoin this Room.")

	_, out = success(t, RaidSendChat, a.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}],"JQ6hW0Ma":[{"8Fj06n3K":"2","3kQUaGx0":"7"}],"pw38qdui":[{"NLKce95n":"0"}]`))
	if path(t, out, "WCA9VhL3.0.3kQUaGx0") != "7" || path(t, out, "WCA9VhL3.0.NLKce95n") != "1" {
		t.Fatalf("lobby: %v", out)
	}
	raw, _ := success(t, RaidGetChatLog, a.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}],"pw38qdui":[{"NLKce95n":"1"}]`))
	if raw != "{}" {
		t.Fatalf("log: %s", raw)
	}
	raw, _ = success(t, RaidGetChatLog, b.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}]`))
	if raw != "{}" {
		t.Fatalf("log of a kicked player: %s", raw)
	}

	_, out = success(t, RaidUpdateBlackList, a.body(`"kKpAdqAu":[{"KpTZlmkh":"b","mnZ5K4Ii":"1"}]`))
	if path(t, out, "Qazc0Qv8.0.h7eY3sAK") != "b" {
		t.Fatalf("blacklist: %v", out)
	}
	retry(t, RaidUpdateBlackList, a.body(`"kKpAdqAu":[{"KpTZlmkh":"a","mnZ5K4Ii":"1"}]`), "That player could not be found.")
	_, out = success(t, RaidWorloInfo, a.body(""))
	if out["Qazc0Qv8"] == nil {
		t.Fatalf("blacklist in RaidWorloInfo: %v", out)
	}
	_, out = success(t, RaidGetPlayerInfo, a.body(""))
	if path(t, out, "6nqGvdY1.h7eY3sAK") != "a" || path(t, out, "6nqGvdY1.T7BvL1kh") != "0" {
		t.Fatalf("archives: %v", out)
	}

	retry(t, RaidMissionSelect, b.body(`"8iBuZa3n":[{"8VYd6xSX":"1","j28VNcUW":"2000"}]`), "Only the room master can choose the quest.")
	retry(t, RaidMissionSelect, a.body(`"8iBuZa3n":[{"8VYd6xSX":"1","j28VNcUW":"2001"}]`), "A member's Raid Class is too low for that quest.")
	retry(t, RaidFrlendSelect, a.body(`"ZX7gzQ6s":[{"h7eY3sAK":"nobody"}]`), "That helper is not available.")
	raw, _ = success(t, RaidFriendRemove, b.body(""))
	if raw != "{}" {
		t.Fatalf("FriendRemove outside room: %s", raw)
	}

	_, out = success(t, RaidRoomDissolve, a.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}]`))
	if path(t, out, "1ry6BKoe.8VYd6xSX") != "" {
		t.Fatalf("dissolution: %v", out)
	}
	retry(t, RaidRoomInfo, a.body(`"8iBuZa3n":[{"8VYd6xSX":"1"}]`), "This Room is no longer available.")
	raw, _ = success(t, RaidUpDateCash, a.body(""))
	if raw != "{}" {
		t.Fatal("RaidUpDateCash")
	}
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('a', 20000, 1);")
	raw, _ = success(t, RaidRoonItemEdit, a.body(`"Fihk73ZR":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"}]`))
	if raw != "{}" {
		t.Fatalf("RoonItemEdit rejected: %s", raw)
	}
	raw, _ = success(t, RaidRoonItemEdit, a.body(`"Fihk73ZR":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]`))
	if raw != "{}" || queryInt(t, d, "SELECT item_num FROM user_items WHERE item_id = 20000;") != 0 {
		t.Fatalf("RoonItemEdit: %s", raw)
	}
	_ = handlers.Success
}
