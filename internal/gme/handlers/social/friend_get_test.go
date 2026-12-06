package social

import (
	"fmt"
	"slices"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// unitOfRarity returns a unit_id of UnitMst of this rarity.
func unitOfRarity(t *testing.T, rarity int32) int32 {
	t.Helper()
	for _, u := range theCache().UnitMst() {
		if int32(u.Rarity) == rarity {
			return int32(u.ID)
		}
	}
	t.Fatalf("no unit of rarity %d", rarity)
	return 0
}

// chainTopping returns an evolution line base that peaks exactly at this rarity.
func chainTopping(t *testing.T, rarity int32) int32 {
	t.Helper()
	for _, u := range theCache().UnitMst() {
		id := int32(u.ID)
		if gme.ChainTopRarity(id) == rarity && gme.ChainFormAtRarity(id, 1) == id {
			return id
		}
	}
	t.Fatalf("no evolution line topping out at %d", rarity)
	return 0
}

func TestBuildHelperLists(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "HA", 20, "1")
	insertPlayer(t, d, "HB", 30, "2") // real friend
	insertPlayer(t, d, "HS", 30, "3") // real friend, other pool
	insertPlayer(t, d, "HC", 25, "4") // real stranger
	exec(t, d, "UPDATE user_info SET sandbox_at = 9 WHERE id = 'HS';")
	exec(t, d, "UPDATE user_info SET friends_seeded = 0 WHERE id = 'HA';")
	exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, favorite, created_at) VALUES"+
		" ('HA', 'HB', 1, 0, 5), ('HB', 'HA', 1, 0, 5), ('HA', 'HS', 1, 1, 6), ('HS', 'HA', 1, 0, 6);")
	// The player's peak: a 7★ unit; an evolution line that peaks at 5★ is stale.
	exec(t, d, "INSERT INTO user_units (user_unit_id, user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def,"+
		" base_rec, element, bb_id, sbb_id) VALUES (500, 'HA', $1, 1, 80, 1, 2, 3, 4, 'fire', '', '');", unitOfRarity(t, 7))
	stale := chainTopping(t, 5)
	exec(t, d, "INSERT INTO user_friends (user_id, friend_id, handle_name, base_unit_id, is_dev, favorite, added_day)"+
		" VALUES ('HA', 'STALE01', 'Stale', $1, 0, 0, '2026-01-01');", stale)
	// Squad 10: a unit of the player in their own choice.
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('HA', 500, 1, 9, 0, 0);")

	resp, err := BuildHelperLists(ctx, d, a.identity())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.FriendPointInfo, gme.FriendPointInfo()) {
		t.Errorf("6e4b7sQt = %+v", resp.FriendPointInfo)
	}
	roster, _ := gme.LoadFriendRoster(ctx, d, a.identity(), false)
	peak, _ := gme.GetPlayerPeak(ctx, d, a.identity())
	if peak.Rarity != 7 || len(roster) != int(gme.KSeedFriendCount)+1 {
		t.Fatalf("peak %+v, list %d", peak, len(roster))
	}

	ri := resp.ReinforceInfo
	// 1. the player's units (993000), without Honor;
	if ri[0].UserID != "MYUNIT500" || ri[0].UserUnitID != 993000 || ri[0].FriendPoint != 0 || ri[0].NormalFriendPoint != 0 || ri[0].FriendType != 0 {
		t.Errorf("card of the player = %+v", ri[0])
	}
	// 2. real friends of the same pool (992000), at a friend's rate;
	if ri[1].UserID != "HB" || ri[1].UserUnitID != 992000 || ri[1].FriendType != 1 || ri[1].FriendPoint != 50 {
		t.Errorf("real friend = %+v", ri[1])
	}
	// 3. non-stale NPC friends (990000 + rank in the choice);
	i := 2
	slot := int32(0)
	for _, mate := range roster {
		unit := gme.FriendUnitFor(mate, peak)
		if mate.FriendID == "STALE01" {
			if gme.ChainTopRarity(mate.BaseUnitID) >= peak.Rarity {
				t.Fatal("the chosen evolution line is not stale")
			}
			continue
		}
		if unit.UnitID == 0 || gme.ChainTopRarity(mate.BaseUnitID) < peak.Rarity {
			continue
		}
		r := ri[i]
		second := int32(0)
		if unit.Rarity >= gme.KSecondSphereRarity {
			second = mate.Sphere2
		}
		if r.UserID != mate.FriendID || r.UserUnitID != packets.I32Str(gme.KFriendUnitIDBase+slot) || r.FriendType != 1 ||
			r.TeamLv != 999 || r.TargetLv != packets.I32Str(unit.Level) || r.LastLoginDate != 1_800_000_000 ||
			r.Element != fmt.Sprint(unit.Element) || r.FriendPoint != 50 || r.NormalFriendPoint != 10 ||
			r.EquipitemID != packets.I32Str(mate.Sphere1) || r.EquipitemId2 != packets.I32Str(second) || r.Priority != 0 {
			t.Errorf("ami PNJ %d = %+v", slot, r)
		}
		i++
		slot++
	}
	// 4. real strangers (992000 + sequence), at the normal rate;
	if ri[i].UserID != "HC" || ri[i].UserUnitID != 992001 || ri[i].FriendType != 0 || ri[i].FriendPoint != 10 {
		t.Errorf("real stranger = %+v", ri[i])
	}
	i++
	// 5. the NPC strangers of the day (991000…), rolled like strangerSuggestions.
	day := gme.GiftToday()
	strangers := gme.StrangerSuggestions(roster, "HA", day, peak)
	if _, met := gme.DevEncounterFor(roster, "HA", day); met {
		i++ // the encounter comes before the strangers
	}
	offered := int32(0)
	for _, who := range strangers {
		unit := gme.FriendUnitFor(who, peak)
		if unit.UnitID == 0 {
			continue
		}
		r := ri[i]
		spheres := gme.RollFriendSpheres(who.FriendID, gme.ChainTopRarity(who.BaseUnitID))
		if r.UserID != who.FriendID || r.UserUnitID != packets.I32Str(gme.KStrangerUnitIDBase+offered) || r.FriendType != 0 ||
			r.FriendPoint != 10 || r.NormalFriendPoint != 10 || r.EquipitemID != packets.I32Str(spheres.First) {
			t.Errorf("unknown NPC %d = %+v", offered, r)
		}
		i++
		offered++
	}
	if i != len(ri) || offered == 0 {
		t.Errorf("%d cards, %d read, %d strangers", len(ri), i, offered)
	}

	// The social list: all NPC friends (stale included), the real friends (other pool
	// included), then the priority 2 row of each unit of the player.
	var social []string
	for _, f := range resp.FriendInfo {
		social = append(social, fmt.Sprintf("%s/%d/%d/%d", f.UserID, f.FriendType, f.Priority, f.Favorite))
	}
	if !slices.Contains(social, "STALE01/1/1/0") || !slices.Contains(social, "HS/1/1/1") || !slices.Contains(social, "HB/1/1/0") ||
		social[len(social)-1] != "MYUNIT500/1/2/0" || len(social) != int(gme.KSeedFriendCount)+1+2+1 {
		t.Errorf("social list = %q", social)
	}
}

func TestBuildHelperListsEncounter(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	day := gme.GiftToday()
	user := ""
	var dev gme.DevFriend
	for n := 0; n < 5000 && user == ""; n++ {
		id := fmt.Sprintf("E%04d", n)
		if met, ok := gme.DevEncounterFor(nil, id, day); ok {
			user, dev = id, met
		}
	}
	if user == "" {
		t.Fatal("no developer encounter in 5000 accounts")
	}
	p := insertPlayer(t, d, user, 10, "77")
	resp, err := BuildHelperLists(ctx, d, p.identity())
	if err != nil {
		t.Fatal(err)
	}
	k := slices.IndexFunc(resp.ReinforceInfo, func(r packets.ReinforcementInfo) bool { return r.UserUnitID == packets.I32Str(gme.KEncounterUnitID) })
	if k < 0 {
		t.Fatalf("no encounter for %s (%s)", user, dev.Name)
	}
	r := resp.ReinforceInfo[k]
	spheres := gme.RollFriendSpheres(gme.DevFriendID(dev), gme.ChainTopRarity(dev.BaseUnitID))
	if r.UserID != gme.DevFriendID(dev) || r.HandleName != dev.Name || r.FriendType != 0 || r.FriendPoint != 10 ||
		r.EquipitemID != packets.I32Str(spheres.First) {
		t.Errorf("encounter = %+v", r)
	}
	// At the head of the NPC strangers.
	if next := resp.ReinforceInfo[k+1]; next.UserUnitID != packets.I32Str(gme.KStrangerUnitIDBase) {
		t.Errorf("after the encounter: %+v", next)
	}
	if slices.ContainsFunc(resp.FriendInfo, func(f packets.FriendInfo) bool { return f.UserID == r.UserID }) {
		t.Error("strangers stay out of the social list")
	}
}

func TestFriendGetDbError(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	a := insertPlayer(t, d, "DA", 10, "88")
	exec(t, d, "UPDATE user_info SET friends_seeded = 0 WHERE id = 'DA';")
	if roster, err := gme.LoadFriendRoster(ctx, d, a.identity(), false); err != nil || len(roster) == 0 {
		t.Fatalf("seeded list: %d, %v", len(roster), err)
	}
	exec(t, d, "DROP TABLE user_relations;")
	// The exception hits expireStaleRequests: the NPC friends already placed go out, the
	// social list does not, the Honor rates always do.
	raw := success(t, FriendGet, a.body(""))
	resp := decode(t, raw)
	if len(list(resp, "xZH6EIQ7")) == 0 || len(list(resp, "tojMy68W")) != 0 || len(list(resp, "6e4b7sQt")) != 1 {
		t.Errorf("partial response = %.300s", raw)
	}
	// gme.BuildHelperLists is indeed the function of this package.
	if _, err := gme.BuildHelperLists(ctx, d, a.identity()); err != nil {
		t.Errorf("gme.BuildHelperLists: %v", err)
	}
}
