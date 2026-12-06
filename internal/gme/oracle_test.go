package gme

// Comparisons with the oracle: the real database of the C++ server (copied, never written)
// and the responses it logged for the phase 0 account (W6SF7qad), at the same instants.
// Skipped without data/ or upstream/.

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// The deploy/log files and instants (UTC) of the reference responses.
const (
	logMissionEnd  = "http_log_9TvyNR5H_20261105_194933.log" // MissionEnd 19:49:33
	logFriendApply = "http_log_WUNi08YL_20261105_194949.log" // FriendApply 19:49:49
	logHomeInfo    = "http_log_ynB7X5P9_20261105_194951.log" // 19:49:51
)

// The oracle's startup logs for the friend list (Friends.cpp).
func TestOracleFriendArchiveLogs(t *testing.T) {
	useOracle(t)
	want := []string{
		"Friends: 949 evolution-chain bases",
		"Friends: 1005 equippable sphere(s) indexed (25 skipped for having no English name)",
		"Friends: 5 developer identit(ies) loaded",
	}
	if !slices.Equal(friendLogs, want) {
		t.Errorf("logs = %q\nwant = %q", friendLogs, want)
	}
	devs := DevFriends()
	if len(devs) != 5 || devs[1].Name != "Evan" || devs[1].BaseUnitID != 50754 || devs[1].Unit != "Noble Cavalier Krantz" {
		t.Errorf("developers = %+v", devs)
	}
	if DevFriendID(devs[3]) != "DEVDUALDRAGOON" {
		t.Errorf("DevFriendID = %s", DevFriendID(devs[3]))
	}
}

func TestOracleIdentity(t *testing.T) {
	useOracle(t)
	d := oracleDB(t)
	// require_session_token is true (default): without the token, the session is rejected.
	_, err := GetUserIdentity(ctx, d, packets.LoginInfoReq{GumiLiveUserid: phase0.GumiUserID, UserID: phase0.UserID}, false, false)
	var se *SessionError
	if !errors.As(err, &se) || se.What != "Invalid session token" {
		t.Errorf("without a token: %v", err)
	}
	if LoadDayShifts(ctx, d) != nil || DayShift(DayClockGifts) != 0 || DayShift(DayClockDailyTasks) != 0 {
		t.Error("oracle offsets: want 0 everywhere")
	}
}

// fEi17cnx of the 19:49:51 response: getTeamInfo byte for byte.
func TestOracleTeamInfo(t *testing.T) {
	useOracle(t)
	d := oracleDB(t)
	freezeClock(t, oracleLogTime(t, logHomeInfo))
	team, err := GetTeamInfo(ctx, d, phase0)
	if err != nil {
		t.Fatal(err)
	}
	got := "[" + string(packets.Marshal(&team.Data)) + "]"
	if want := oracleBlock(t, logHomeInfo, "fEi17cnx"); got != want {
		t.Errorf("team_info:\n go:  %s\n c++: %s", got, want)
	}
}

// IKqx1Cn9 of MissionEnd: getLoginInfo, scenario markers removed.
func TestOracleLoginInfo(t *testing.T) {
	useOracle(t)
	d := oracleDB(t)
	info, err := GetLoginInfo(ctx, d, phase0)
	if err != nil {
		t.Fatal(err)
	}
	OmitClientScenarioMarkers(&info.Data)
	got := "[" + string(packets.Marshal(&info.Data)) + "]"
	if want := oracleBlock(t, logMissionEnd, "IKqx1Cn9"); got != want {
		t.Errorf("login_info:\n go:  %s\n c++: %s", got, want)
	}
}

// GV81ctzR, 9wjrh74P, VSRPkdId, bd5Rj6pN, UT1SVg59, 51yQrDBR, s8TCo2MS of MissionEnd.
func TestOracleMissionEndBlocks(t *testing.T) {
	useOracle(t)
	d := oracleDB(t)
	freezeClock(t, oracleLogTime(t, logMissionEnd))
	useZone(t, time.UTC) // the oracle runs in UTC

	dictionary, err := LoadUnitDictionary(ctx, d, phase0)
	if err != nil {
		t.Fatal(err)
	}
	check := func(key, got string) {
		t.Helper()
		if want := oracleBlock(t, logMissionEnd, key); got != want {
			t.Errorf("%s:\n go:  %s\n c++: %s", key, got, want)
		}
	}
	check("GV81ctzR", marshalSlice(dictionary))

	warehouse, err := LoadWarehouseSnapshot(ctx, d, phase0)
	if err != nil {
		t.Fatal(err)
	}
	check("9wjrh74P", marshalSlice(warehouse.Warehouse))
	check("VSRPkdId", marshalSlice(warehouse.Favorites))
	check("bd5Rj6pN", marshalSlice(warehouse.Dictionary))

	cleared, err := GetClearedMissions(ctx, d, phase0)
	if err != nil {
		t.Fatal(err)
	}
	check("UT1SVg59", marshalSlice(cleared))

	var set util.SortedSet[int32]
	for _, c := range cleared {
		set.Insert(int32(c.MissionID))
	}
	recipes, err := Town.PermittedRecipes(ctx, d, phase0, set)
	if err != nil {
		t.Fatal(err)
	}
	check("51yQrDBR", marshalSlice(recipes))

	var info []packets.UserTownLocationInfo
	var detail []packets.UserTownLocationDetail
	if err := Town.LocationState(ctx, d, phase0, set, &info, &detail); err != nil {
		t.Fatal(err)
	}
	check("s8TCo2MS", marshalSlice(detail))
}

// The ENTIRE response of FriendApply (socialReply) at 19:49:49: seeded NPC list, derived
// units (level rolled by seed_seq/mt19937), spheres, want_gift filled in.
func TestOracleSocialReply(t *testing.T) {
	useOracle(t)
	d := oracleDB(t)
	freezeClock(t, oracleLogTime(t, logFriendApply))
	got, err := SocialReply(ctx, d, phase0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := oracleResponse(t, logFriendApply); got != want {
		t.Errorf("socialReply:\n go:  %s\n c++: %s", got, want)
	}
}

// Each NPC list seeded by the oracle (std::hash(userId) -> seed_seq -> mt19937) is the one
// that seedRoster rolls.
func TestOracleSeededRosters(t *testing.T) {
	useOracle(t)
	od := oracleDB(t)
	rows := exec(t, od, "SELECT user_id, friend_id, handle_name, base_unit_id FROM user_friends"+
		" WHERE friend_id LIKE 'DCF%' ORDER BY user_id, friend_id;")
	want := map[string][]string{}
	for _, r := range rows.Rows() {
		want[r.String("user_id")] = append(want[r.String("user_id")],
			r.String("friend_id")+"|"+r.String("handle_name")+"|"+itoa(r.Int32("base_unit_id")))
	}
	if len(want) == 0 {
		t.Skip("no seeded list in the oracle database")
	}

	d := newTestDB(t)
	for userID, rosters := range want {
		if err := seedRoster(ctx, d, UserIdentity{UserID: userID}, 5); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range exec(t, d, "SELECT friend_id, handle_name, base_unit_id FROM user_friends"+
			" WHERE user_id = $1 ORDER BY friend_id;", userID).Rows() {
			got = append(got, r.String("friend_id")+"|"+r.String("handle_name")+"|"+itoa(r.Int32("base_unit_id")))
		}
		if !slices.Equal(got, rosters) {
			t.Errorf("%s:\n go:  %q\n c++: %q", userID, got, rosters)
		}
	}
	t.Logf("%d identical seeded lists", len(want))
}

// Each sphere kit stored by the oracle (seeded and recruited friends) is the one that
// rollFriendSpheres rolls for (friend_id, top of the evolution line).
func TestOracleFriendSpheres(t *testing.T) {
	useOracle(t)
	od := oracleDB(t)
	rows := exec(t, od, "SELECT user_id, friend_id, base_unit_id, sphere_1, sphere_2 FROM user_friends;")
	if rows.Len() == 0 {
		t.Skip("no friend in the oracle database")
	}
	for _, r := range rows.Rows() {
		got := RollFriendSpheres(r.String("friend_id"), ChainTopRarity(r.Int32("base_unit_id")))
		want := FriendSpheres{r.Int32("sphere_1"), r.Int32("sphere_2")}
		if want.First == 0 {
			continue // not rolled yet
		}
		if got != want {
			t.Errorf("%s/%s: %+v, want %+v", r.String("user_id"), r.String("friend_id"), got, want)
		}
	}
	t.Logf("%d kits compared", rows.Len())
}

// Each daily gift of the simulated friend (n9ZMPC0t) is the one that rollGift rolls for
// (catalogue, want_gift, player, day). The gift is created by the first UserInfo, before
// FixGiftInfo saves the wishes: the database now holds "100,200,300" for these players,
// but the pull was made with an empty want_gift.
func TestOracleDailyGifts(t *testing.T) {
	useOracle(t)
	od := oracleDB(t)
	catalogue := theCache().UserInfoResp().Gift
	rows := exec(t, od, "SELECT g.user_id, g.gift_id, g.day, i.want_gift FROM user_gifts g"+
		" JOIN user_info i ON i.id = g.user_id WHERE g.from_user_id = $1 ORDER BY g.id;", KGiftSenderID)
	if rows.Len() == 0 {
		t.Skip("no gift in the oracle database")
	}
	withWishes := 0
	for _, r := range rows.Rows() {
		want := r.Int32("gift_id")
		if got := rollGift(catalogue, r.String("want_gift"), r.String("user_id"), r.String("day")); got == want {
			if r.String("want_gift") != "" {
				withWishes++
			}
			continue
		}
		if got := rollGift(catalogue, "", r.String("user_id"), r.String("day")); got != want {
			t.Errorf("%s on %s: %d, want %d", r.String("user_id"), r.String("day"), got, want)
		}
	}
	t.Logf("%d gifts compared (%d pulled with the current wishes)", rows.Len(), withWishes)
}

// The weight of the wishes, checked by hand: the pull is uniform over the pool where each
// wish appears KWantedGiftWeight times.
func TestRollGiftWeighting(t *testing.T) {
	catalogue := []packets.GiftItemMst{{ID: 100}, {ID: 200}, {ID: 300}, {ID: 400}}
	for _, userID := range []string{"W6SF7qad", "u2", "u3"} {
		for _, day := range []string{"2026-11-05", "2026-11-06"} {
			pool := []int32{100, 200, 200, 200, 200, 300, 400}
			rng := seededEngine(hash32(userID), hash32(day))
			want := pool[pickIndex(rng, len(pool))]
			if got := rollGift(catalogue, "0,200,999", userID, day); got != want {
				t.Errorf("%s/%s: %d, want %d", userID, day, got, want)
			}
		}
	}
	if rollGift(nil, "", "u", "d") != 0 {
		t.Error("empty catalog: 0")
	}
}

// The social list reloaded after recruiting "Set": same player, other functions.
func TestOracleFriendRoster(t *testing.T) {
	useOracle(t)
	od := oracleDB(t)
	roster, err := LoadFriendRoster(ctx, od, phase0, false)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range roster {
		ids = append(ids, r.FriendID)
	}
	if strings.Join(ids, ",") != "DCF00001,DCF00002,DCF00003,DCF00004,DCF00005,NEW00860687" {
		t.Errorf("list = %v", ids)
	}
	ok, err := IsFriend(ctx, od, phase0, "NEW00860687")
	if err != nil || !ok {
		t.Errorf("IsFriend(NEW00860687) = %v, %v", ok, err)
	}
	leader, err := GetHelperLeader(ctx, od, phase0, "DCF00001")
	if err != nil || leader.UnitID != 40584 {
		t.Errorf("GetHelperLeader = %+v, %v (the response at 19:49:49 shows 40584)", leader, err)
	}
}
