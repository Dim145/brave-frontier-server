package gme

import (
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func TestOwnHelperIDs(t *testing.T) {
	if OwnHelperID(42) != "MYUNIT42" || !IsOwnHelperID("MYUNIT1") || IsOwnHelperID("MYUNIT") || IsOwnHelperID("XMYUNIT1") {
		t.Error("OwnHelperID / IsOwnHelperID")
	}
	for _, c := range []struct {
		id string
		v  int64
		ok bool
	}{
		{"MYUNIT42", 42, true},
		{"MYUNIT-5", -5, true}, // from_chars allows the sign
		{"MYUNIT+5", 0, false},
		{"MYUNIT4x", 0, false},
		{"MYUNIT99999999999999999999", 0, false},
		{"NEW00010011", 0, false},
	} {
		v, ok := OwnHelperUnitID(c.id)
		if v != c.v || ok != c.ok {
			t.Errorf("OwnHelperUnitID(%q) = %d, %v", c.id, v, ok)
		}
	}
}

func TestRelationHelpers(t *testing.T) {
	if reqTimeString(utc(2026, 11, 5, 19, 49, 33)) != "2026-11-05 19:49:33" {
		t.Error("reqTimeString is in UTC")
	}
	freezeClock(t, 1000)
	if secondsSinceLogin(0) != 0 || secondsSinceLogin(400) != 600 || secondsSinceLogin(2000) != 0 {
		t.Error("secondsSinceLogin")
	}
	if leadingInt("10011_x") != 10011 || leadingInt("") != 0 || leadingInt("abc") != 0 {
		t.Error("leadingInt")
	}
	if elementID("thunder") != 4 || elementID("?") != 1 {
		t.Error("elementID")
	}
	for i := range 3 {
		if !AllowRate("b", "u", 3, 60) {
			t.Fatalf("call %d rejected", i)
		}
	}
	if AllowRate("b", "u", 3, 60) || !AllowRate("b", "other", 3, 60) {
		t.Error("sliding window")
	}
	freezeClock(t, 1061)
	if !AllowRate("b", "u", 3, 60) {
		t.Error("the window should have slid")
	}
}

func TestFriendRequestsFlow(t *testing.T) {
	useCache(t, nil) // no level table: capacity 9999
	d := newTestDB(t)
	insertUser(t, d, "A", "GA", 1)
	insertUser(t, d, "B", "GB", 1)
	insertUser(t, d, "S", "GS", 1)
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'S';")
	freezeClock(t, 1_800_000_000)

	outcome := func(o ApplyOutcome, err error) ApplyOutcome {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if outcome(SendRequest(ctx, d, "A", "A")) != ApplyOutcomeNotFound ||
		outcome(SendRequest(ctx, d, "A", "nobody")) != ApplyOutcomeNotFound ||
		outcome(SendRequest(ctx, d, "A", "S")) != ApplyOutcomeNotFound {
		t.Error("self, unknown, other pool: NotFound")
	}
	if outcome(SendRequest(ctx, d, "A", "B")) != ApplyOutcomeSent || outcome(SendRequest(ctx, d, "A", "B")) != ApplyOutcomeAlreadyPending {
		t.Error("request sent then pending")
	}
	rel, err := LoadRelations(ctx, d, "B")
	if err != nil || len(rel) != 1 || rel[0] != (Relation{"A", KRelReceived, 0, 1_800_000_000}) {
		t.Errorf("relations of B = %+v, %v", rel, err)
	}
	// Asking back counts as yes.
	if outcome(SendRequest(ctx, d, "B", "A")) != ApplyOutcomeAutoAccepted {
		t.Error("crossed request")
	}
	if n, _ := FriendCount(ctx, d, "A"); n != 1 {
		t.Errorf("FriendCount(A) = %d", n)
	}
	if ok, _ := IsFriend(ctx, d, UserIdentity{UserID: "A"}, "B"); !ok {
		t.Error("IsFriend(A, B)")
	}
	if ok, _ := SetRelationFavorite(ctx, d, "A", "B", true); !ok {
		t.Error("SetRelationFavorite")
	}
	// Refusing never touches a friendship.
	if n, _ := RefuseOrCancel(ctx, d, "A", []string{"B"}); n != 0 {
		t.Error("RefuseOrCancel deleted a friendship")
	}
	if a, _ := AcceptRequest(ctx, d, "A", "B"); a != AgreeOutcomeNoRequest {
		t.Error("AcceptRequest without a request")
	}
	if ok, _ := RemoveRelation(ctx, d, "B", "A"); !ok {
		t.Error("RemoveRelation")
	}
	if n, _ := FriendCount(ctx, d, "A"); n != 0 {
		t.Error("the relation must disappear on both sides")
	}
	// Pending requests expire after 14 days.
	outcome(SendRequest(ctx, d, "A", "B"))
	freezeClock(t, 1_800_000_000+KPendingExpirySec+1)
	if err := ExpireStaleRequests(ctx, d, "B"); err != nil {
		t.Fatal(err)
	}
	if rel, _ := LoadRelations(ctx, d, "A"); len(rel) != 0 {
		t.Errorf("unexpired requests: %+v", rel)
	}
	if cap, _ := FriendCapacity(ctx, d, "A"); cap != 9999 {
		t.Errorf("FriendCapacity without a table = %d", cap)
	}
	if cap, _ := FriendCapacity(ctx, d, "nobody"); cap != 0 {
		t.Error("FriendCapacity of an unknown player")
	}
	if id, ok, _ := UserIDForPublicID(ctx, d, "000"); ok || id != "" {
		t.Error("UserIDForPublicID")
	}
}

func TestPlayerCards(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	insertUser(t, d, "A", "GA", 12)
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = 1000 WHERE id = 'GA';")
	exec(t, d, "UPDATE user_info SET friend_id = '123456789', want_gift = '' WHERE id = 'A';")
	exec(t, d, "INSERT INTO user_units (user_unit_id, user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" element, bb_id, bb_lvl, sbb_id, eqip_item_id, extra_passive_skill_id2) VALUES"+
		" (7, 'A', 10011, 2, 30, 100, 200, 300, 400, 'water', '1011', 5, '', 800011, 1012700),"+
		" (8, 'A', 20011, 1, 60, 1, 1, 1, 1, 'fire', '', 1, '', 0, 0);")
	// Without a squad: the strongest unit.
	card, ok, err := LoadPlayerCard(ctx, d, "A")
	if err != nil || !ok || card.UnitID != 20011 || card.UnitLv != 60 || card.LastLoginAt != 1000 || card.FriendID != "123456789" {
		t.Fatalf("card = %+v, %v", card, err)
	}
	// The leader of the active squad wins.
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('A', 7, 1, 0, 0, 0), ('A', 8, 1, 9, 1, 3);")
	card, _, _ = LoadPlayerCard(ctx, d, "A")
	if card.UnitID != 10011 || card.Element != 2 || card.BbID != 1011 || card.Sphere1 != 800011 || card.ElgifSkillID != 1012700 {
		t.Errorf("leader = %+v", card)
	}
	unit, ok, _ := LoadUnitCard(ctx, d, "A", "8")
	if !ok || unit.UnitID != 20011 {
		t.Errorf("LoadUnitCard = %+v", unit)
	}
	own, err := LoadOwnHelperCards(ctx, d, "A")
	if err != nil || len(own) != 1 || own[0].UserID != "MYUNIT8" || own[0].GuildID != 0 {
		t.Errorf("cards of squad 10 = %+v, %v", own, err)
	}

	freezeClock(t, 1600)
	rel := Relation{"A", KRelSent, 1, utc(2026, 11, 5, 19, 49, 33)}
	fi := FriendInfoFromCard(card, KRelSent, &rel)
	if fi.LastLoginDate != 600 || fi.SkillID != "1011" || fi.ExtraSkillID != "0" || fi.EquipitemId2 != "0" ||
		fi.ReqTime != "2026-11-05 19:49:33" || fi.Favorite != 1 || fi.Priority != 1 || fi.AbilityInfo != "0" || fi.WantGift != "" {
		t.Errorf("FriendInfo = %+v", fi)
	}
	if FriendInfoFromCard(card, KRelFriend, &rel).ReqTime != "" {
		t.Error("req_time only for a request")
	}
	ri := ReinforcementFromCard(card, KRelFriend, 992000)
	if ri.FriendPoint != 50 || ri.NormalFriendPoint != 10 || ri.Element != "2" || ri.UserUnitID != 992000 ||
		ri.FriendID != 123456789 || ri.ExtraPassiveSkillId2 != 1012700 || ri.TargetLv != 30 {
		t.Errorf("ReinforcementInfo = %+v", ri)
	}
	if ReinforcementFromCard(card, 0, 1).FriendPoint != 10 {
		t.Error("an unknown player pays the normal rate")
	}
}

func TestSocialListSentinel(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	id := insertUser(t, d, "A", "GA", 1)
	exec(t, d, "UPDATE user_info SET friends_seeded = 1 WHERE id = 'A';")
	list, err := BuildSocialList(ctx, d, id, nil)
	if err != nil || len(list) != 1 || list[0].UserID != "0" || list[0].Priority != 2 || list[0].FriendType != 0 {
		t.Errorf("sentinel = %+v, %v", list, err)
	}
	reply, err := SocialReply(ctx, d, id, []packets.FriendInfo{{UserID: "X", FriendType: packets.I32Str(KRelSearchRow)}})
	if err != nil || reply[:24] != `{"tojMy68W":[{"h7eY3sAK"` {
		t.Errorf("SocialReply = %s, %v", reply, err)
	}
}

func TestSandbox(t *testing.T) {
	d := newTestDB(t)
	insertUser(t, d, "A", "GA", 1)
	insertUser(t, d, "S", "GS", 1)
	exec(t, d, "UPDATE user_info SET sandbox_at = 5 WHERE id = 'S';")
	for _, c := range []struct {
		id   string
		want bool
	}{{"A", false}, {"S", true}, {"", false}, {"npc", false}} {
		if on, err := Sandbox.IsOn(ctx, d, c.id); err != nil || on != c.want {
			t.Errorf("IsOn(%q) = %v, %v", c.id, on, err)
		}
	}
	if same, _ := Sandbox.SamePool(ctx, d, "A", "npc"); !same {
		t.Error("an NPC counts as normal")
	}
	if Sandbox.PoolSQL("i.id", true) != " AND i.id IN (SELECT id FROM user_info WHERE sandbox_at > 0)" ||
		Sandbox.PoolSQL("x", false) != " AND x NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0)" {
		t.Error("PoolSQL")
	}
	cleared := util.NewSortedSet[int32](1)
	if Sandbox.ForGates(&cleared, false) != &cleared {
		t.Error("ForGates of a normal account")
	}
}

// Intended deviation (E19): two simultaneous FriendAgree one slot below the cap: only one
// goes through. The C++ counted the slots outside a transaction: both friendships were
// created and the "n / cap" cap exceeded.
func TestAcceptRequestCapacityRace(t *testing.T) {
	c := cache.New()
	c.InitializeResp().Progression = []packets.UserLevelMst{{Level: 1, FriendCount: 3, Energy: 10}}
	useCache(t, c)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	insertUser(t, d, "P", "GP", 1)
	insertUser(t, d, "X", "GX", 1)
	insertUser(t, d, "Y", "GY", 1)
	if cap, err := FriendCapacity(ctx, d, "P"); err != nil || cap != 3 {
		t.Fatalf("capacity %d, %v", cap, err)
	}

	for trial := 0; trial < 30; trial++ {
		exec(t, d, "DELETE FROM user_relations;")
		// P: two friends out of three, and the requests of X and of Y.
		exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, favorite, created_at) VALUES"+
			" ('P', 'F1', 1, 0, 0), ('P', 'F2', 1, 0, 0),"+
			" ('P', 'X', 3, 0, 0), ('X', 'P', 2, 0, 0), ('P', 'Y', 3, 0, 0), ('Y', 'P', 2, 0, 0);")
		hold, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		outcomes := make(chan AgreeOutcome, 2)
		for _, other := range []string{"X", "Y"} {
			go func() {
				o, err := AcceptRequest(ctx, d, "P", other)
				if err != nil {
					o = -1
				}
				outcomes <- o
			}()
		}
		time.Sleep(30 * time.Millisecond)
		_ = hold.Rollback()
		a, b := <-outcomes, <-outcomes
		if n, _ := FriendCount(ctx, d, "P"); n != 3 {
			t.Fatalf("test %d: %d friends for a cap of 3 (outcomes %d, %d)", trial, n, a, b)
		}
		if !(a == AgreeOutcomeAccepted && b == AgreeOutcomeSelfFull) && !(a == AgreeOutcomeSelfFull && b == AgreeOutcomeAccepted) {
			t.Fatalf("test %d: outcomes %d and %d", trial, a, b)
		}
	}
}
