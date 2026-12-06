package gme

import (
	"testing"

	"bfserver/internal/util"
)

func TestFriendIDs(t *testing.T) {
	if StrangerFriendID(10011) != "NEW00010011" || StrangerFriendID(87602603) != "NEW87602603" {
		t.Error("StrangerFriendID")
	}
	for id, want := range map[string]int32{"NEW00010011": 10011, "NEW0001001x": 0, "NEW000100111": 0, "DCF00001": 0} {
		if got := strangerChainBase(id); got != want {
			t.Errorf("strangerChainBase(%q) = %d", id, got)
		}
	}
	if DevFriendID(DevFriend{Name: "Dual dragoon-é 42 abcdefghij"}) != "DEVDUALDRAGOON42" {
		t.Errorf("DevFriendID = %s", DevFriendID(DevFriend{Name: "Dual dragoon-é 42 abcdefghij"}))
	}
	if !hasJapanese("ダーイン") || hasJapanese("Dain") || hasJapanese("é") {
		t.Error("hasJapanese")
	}
	if HonorForMission("", true) != 0 || HonorForMission("0", true) != 0 || HonorForMission("X", true) != 50 || HonorForMission("X", false) != 10 {
		t.Error("HonorForMission")
	}
	if p := FriendPointInfo(); len(p) != 1 || p[0].FriendPointNum != "50" || p[0].NormalPointNum != "10" {
		t.Error("FriendPointInfo")
	}
}

func TestFriendChains(t *testing.T) {
	useOracle(t)
	// The five developer evolution lines go up to rarity 8.
	for _, dev := range DevFriends() {
		if top := ChainTopRarity(dev.BaseUnitID); top != 8 {
			t.Errorf("%s (%d): top %d", dev.Name, dev.BaseUnitID, top)
		}
	}
	base := DevFriends()[1].BaseUnitID // Krantz, 50754
	if ChainFormAtRarity(base, 1) != base || ChainTopRarity(-1) != 0 || ChainFormAtRarity(1, 5) != 0 {
		t.Error("ChainFormAtRarity at the bounds")
	}
	unit, _ := archivedUnit(base)
	top := ChainFormAtRarity(base, 99)
	if top != base+int32(8-int32(unit.Rarity)) {
		t.Errorf("form at the top = %d", top)
	}

	// FriendUnitFor: level drawn within ±5 of the player's, bounded by the form.
	peak := PlayerPeak{Rarity: 5, Level: 40}
	u := FriendUnitFor(FriendRow{FriendID: "DCF00001", BaseUnitID: base}, peak)
	rng := seededEngine(hash32("DCF00001"), 40, 5)
	jitter := util.UniformInt(rng, int32(-5), int32(5))
	if u.UnitID != ChainFormAtRarity(base, 5) || u.Level != 40+jitter || u.BbLvl != 10 {
		t.Errorf("FriendUnitFor = %+v (jitter %d)", u, jitter)
	}
	if u := FriendUnitFor(FriendRow{BaseUnitID: -3}, peak); u.UnitID != 0 || u.Level != 1 || u.UnitTypeID != 1 {
		t.Errorf("unknown evolution line = %+v", u)
	}

	// Encounters and strangers are deterministic per (player, day).
	a := StrangerSuggestions(nil, "W6SF7qad", "2026-11-05", PlayerPeak{Rarity: 1, Level: 1})
	b := StrangerSuggestions(nil, "W6SF7qad", "2026-11-05", PlayerPeak{Rarity: 1, Level: 1})
	if len(a) != int(KSuggestionCount) || len(b) != len(a) || a[0] != b[0] {
		t.Errorf("strangers = %d / %d", len(a), len(b))
	}
	if strangerChainBase(a[0].FriendID) != a[0].BaseUnitID {
		t.Error("a stranger's id carries its evolution line")
	}
	// An evolution line already taken is no longer suggested.
	c := StrangerSuggestions([]FriendRow{{BaseUnitID: a[0].BaseUnitID}}, "W6SF7qad", "2026-11-05", PlayerPeak{Rarity: 1, Level: 1})
	for _, row := range c {
		if row.BaseUnitID == a[0].BaseUnitID {
			t.Error("taken evolution line offered again")
		}
	}
	met := 0
	for day := range 400 {
		if dev, ok := DevEncounterFor(nil, "W6SF7qad", DayKey(int64(20000+day))); ok {
			met++
			if dev2, _ := DevEncounterFor(nil, "W6SF7qad", DayKey(int64(20000+day))); dev2 != dev {
				t.Error("encounter not deterministic")
			}
		}
	}
	if met == 0 || met > 30 {
		t.Errorf("%d encounters in 400 days (one day in 45 expected)", met)
	}
}

func TestRecruitFriend(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	exec(t, d, "UPDATE user_info SET friends_seeded = 1 WHERE id = 'U1';")

	evan := DevFriends()[1]
	if ok, err := RecruitFriend(ctx, d, id, DevFriendID(evan)); err != nil || !ok {
		t.Fatalf("recruiting a developer: %v, %v", ok, err)
	}
	if ok, _ := RecruitFriend(ctx, d, id, DevFriendID(evan)); ok {
		t.Error("a second recruitment must write nothing")
	}
	stranger := StrangerFriendID(gChainBases[0])
	if ok, err := RecruitFriend(ctx, d, id, stranger); err != nil || !ok {
		t.Fatalf("recruiting a stranger: %v, %v", ok, err)
	}
	if ok, _ := RecruitFriend(ctx, d, id, StrangerFriendID(gChainBases[0]+0)); ok {
		t.Error("evolution line already taken")
	}
	if ok, _ := RecruitFriend(ctx, d, id, "NEW99999999"); ok {
		t.Error("not the base of an evolution line")
	}
	r := exec(t, d, "SELECT is_dev, sphere_1, sphere_2, handle_name FROM user_friends WHERE friend_id = $1;", DevFriendID(evan)).At(0)
	spheres := RollFriendSpheres(DevFriendID(evan), ChainTopRarity(evan.BaseUnitID))
	if r.Int32("is_dev") != 1 || r.Int32("sphere_1") != spheres.First || r.Int32("sphere_2") != spheres.Second || r.String("handle_name") != "Evan" {
		t.Error("developer's row")
	}
	if ok, _ := RemoveFriend(ctx, d, id, stranger); !ok {
		t.Error("RemoveFriend")
	}
	roster, err := LoadFriendRoster(ctx, d, id, true)
	if err != nil || len(roster) != 1 || roster[0].IsDev != 1 {
		t.Errorf("roster = %+v, %v", roster, err)
	}
	leader, err := GetHelperLeader(ctx, d, id, StrangerFriendID(gChainBases[0]))
	if err != nil || leader.UnitID != ChainFormAtRarity(gChainBases[0], 1) {
		t.Errorf("stranger's leader = %+v, %v", leader, err)
	}
}

func TestRollFriendSpheres(t *testing.T) {
	useOracle(t)
	s := RollFriendSpheres("DCF00001", 8)
	// The oracle's database: DCF00001 always has 819167 / 44705 (seed = the id alone).
	if s != (FriendSpheres{819167, 44705}) {
		t.Errorf("DCF00001 = %+v", s)
	}
	for i := range gSphereIndex {
		if gSphereIndex[i].id == s.First {
			for j := range gSphereIndex {
				if gSphereIndex[j].id == s.Second && gSphereIndex[j].sphereType == gSphereIndex[i].sphereType {
					t.Error("two spheres of the same category")
				}
			}
		}
	}
}
