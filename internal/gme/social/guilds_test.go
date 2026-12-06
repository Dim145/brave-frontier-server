package social

import (
	"slices"
	"strings"
	"testing"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// addMember writes a user_guild_members row by hand.
func addMember(t *testing.T, d db.Database, guildID int32, memberID, day string, rank int32) {
	t.Helper()
	exec(t, d, "INSERT INTO user_guild_members (guild_id, member_id, joined_day, member_type) VALUES ($1, $2, $3, $4);",
		guildID, memberID, day, rank)
}

// mustGuild returns the guild of an id, which must exist.
func mustGuild(t *testing.T, d db.Database, guildID int32) GuildRow {
	t.Helper()
	g, ok, err := LoadGuildByID(ctx, d, guildID)
	if err != nil || !ok {
		t.Fatalf("guild %d: %v, %v", guildID, ok, err)
	}
	return g
}

// rankOf returns the stored member_type, -1 without a row.
func rankOf(t *testing.T, d db.Database, guildID int32, memberID string) int32 {
	t.Helper()
	r := exec(t, d, "SELECT member_type FROM user_guild_members WHERE guild_id = $1 AND member_id = $2;", guildID, memberID)
	if r.Empty() {
		return -1
	}
	return r.At(0).Int32("member_type")
}

func TestGuildLevels(t *testing.T) {
	useCache(t, nil)
	logs := captureLogs(t)
	if GuildLevelFor(100000) != 1 || GuildMaxMembers(1) != 10 || GuildMaxMembers(3) != 10 {
		t.Error("without GuildInfoMst: level 1, 10 members")
	}
	if !slices.Contains(logs.Messages(), "Guilds: GuildInfoMst is empty; every guild reads as level 1") {
		t.Errorf("log = %q", logs.Messages())
	}

	useOracle(t)
	mst := theCache().GuildInfoMst()
	top := int32(0)
	for _, row := range mst {
		top = max(top, int32(row.Level))
	}
	for _, c := range []struct{ exp, level int32 }{{0, 1}, {4131, 1}, {4132, 2}, {4166, 2}, {4167, 3}, {1 << 30, top}} {
		if got := GuildLevelFor(c.exp); got != c.level {
			t.Errorf("GuildLevelFor(%d) = %d, expected %d", c.exp, got, c.level)
		}
	}
	if GuildMaxMembers(1) != 10 || GuildMaxMembers(top) != int32(mst[len(mst)-1].MaxMember) || GuildMaxMembers(top+1) != 10 {
		t.Errorf("GuildMaxMembers: %d, %d", GuildMaxMembers(top), GuildMaxMembers(top+1))
	}

	// The block: the experience gained WITHIN level 3 (floor 4167).
	info := GuildInfoBlock(GuildRow{GuildID: 7, Name: "N", Description: "D", GuildArtID: 4, Experience: 4200,
		PrestigePoint: 9, CreatedDay: "2026-11-07", MembersCount: 2}, "Master")
	got := string(packets.Marshal(&info))
	want := `{"sD73jd20":"7","s35idar9":"N","qp37xTDh":"D","dDKCN293":"4","osidufj5":"3","P_RANK":"1","sc83dkh3":"9",` +
		`"SivJ9sL9":"2","aBcniqj8":"Master","Siv49s0l":"4200","39bDai1y":"33","b6D19bg9":0,"o94cnA8P":"2026-11-07"}`
	if got != want {
		t.Errorf("GuildInfo block =\n%s\nexpected\n%s", got, want)
	}
}

func TestGuildRaidRound(t *testing.T) {
	freezeClock(t, 1_800_000_000)
	got := GuildRaidRound()
	want := packets.GuildRaidRoundInfo{SeasonID: 1, RoundID: 1, ServerTime: 1_800_000_000,
		PreparationEndTime: 1_800_000_000 - 4*86400, BattlePreparationEndTime: 1_800_000_000 - 3*86400,
		BattleEndTime: 1_800_000_000 - 2*86400, ConsolidationEndTime: 1_800_000_000 - 86400, CurrentPhase: 4,
		CurrentPhaseEndTime: 1_800_000_000 - 86400}
	if got != want {
		t.Errorf("manche = %+v", got)
	}
}

func TestCreateGuild(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000) // 2027-01-15 08:00 UTC
	a := insertUser(t, d, "GA", "GGA", 20)
	b := insertUser(t, d, "GB", "GGB", 20)
	exec(t, d, "INSERT INTO user_guild_requests (guild_id, user_id, kind, created_at) VALUES (99, 'GA', 1, 1), (98, 'GB', 1, 1);")

	g, ok, err := CreateGuild(ctx, d, a, "Nom", "Desc", 7)
	if err != nil || !ok {
		t.Fatalf("CreateGuild: %v, %v", ok, err)
	}
	want := GuildRow{GuildID: 1, OwnerUserID: "GA", Name: "Nom", Description: "Desc", GuildArtID: 7,
		CreatedDay: "2027-01-15", MembersCount: 1}
	if g != want {
		t.Fatalf("guild = %+v", g)
	}
	m := exec(t, d, "SELECT joined_day, member_type FROM user_guild_members WHERE member_id = 'GA';")
	if m.At(0).String("joined_day") != "2027-01-15" || m.At(0).Int32("member_type") != KGuildRankMaster {
		t.Error("the founder is a member, rank 1")
	}
	if count(t, d, "SELECT COUNT(*) AS n FROM user_guild_requests;") != 1 {
		t.Error("their open requests are withdrawn, not the others'")
	}

	logs := captureLogs(t)
	if _, ok, err = CreateGuild(ctx, d, a, "Two", "", 1); ok || err != nil {
		t.Fatalf("second guild: %v, %v", ok, err)
	}
	if !slices.Contains(logs.Messages(), "Guilds: GA already belongs to a guild; not creating another") {
		t.Errorf("log = %q", logs.Messages())
	}
	if count(t, d, "SELECT COUNT(*) AS n FROM user_guilds;") != 1 {
		t.Error("cancelled")
	}
	if got, ok, _ := LoadGuild(ctx, d, a); !ok || got != g {
		t.Errorf("LoadGuild = %+v", got)
	}
	if _, ok, _ := LoadGuild(ctx, d, b); ok {
		t.Error("B without a guild")
	}
}

func TestGuildRosterOf(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertUser(t, d, "OA", "GOA", 30)
	insertUser(t, d, "OB", "GOB", 40)
	exec(t, d, "UPDATE user_info SET friends_seeded = 0, guild_tokens = 12 WHERE id = 'OA';")
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = 0 WHERE id = 'GOB';")
	g, _, err := CreateGuild(ctx, d, a, "Roster", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	roster, err := gme.LoadFriendRoster(ctx, d, a, false)
	if err != nil || len(roster) != int(gme.KSeedFriendCount) {
		t.Fatalf("seeded NPC list: %d, %v", len(roster), err)
	}
	joined, err := InviteFriends(ctx, d, a, []string{roster[0].FriendID, "INCONNU", roster[1].FriendID})
	if err != nil || joined != 2 {
		t.Fatalf("InviteFriends = %d, %v", joined, err)
	}
	addMember(t, d, g.GuildID, "OB", "2027-01-16", KGuildRankVice)
	// An NPC friend removed since: a named row anyway.
	exec(t, d, "DELETE FROM user_friends WHERE user_id = 'OA' AND friend_id = $1;", roster[1].FriendID)

	members, err := GuildRosterOf(ctx, d, mustGuild(t, d, g.GuildID))
	if err != nil || len(members) != 4 {
		t.Fatalf("members = %d, %v", len(members), err)
	}
	// Order: joined_day, then member_id ("DCF00001" before "OA").
	ids := []string{members[0].UserID, members[1].UserID, members[2].UserID, members[3].UserID}
	wantIDs := []string{"OA", roster[0].FriendID, roster[1].FriendID}
	slices.Sort(wantIDs)
	wantIDs = append(wantIDs, "OB")
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("order = %v, expected %v", ids, wantIDs)
	}
	owner := members[slices.Index(ids, "OA")]
	if owner.MemberType != 1 || owner.HandleName != "name-OA" || owner.TeamLv != 30 || owner.Tokens != 12 ||
		owner.FriendID != "1000OA" || owner.LastOnline != 1000 || owner.UnitID != 10011 || owner.UnitLv != 30 ||
		owner.BaseHp != 11 || owner.BaseHeal != 14 || owner.SkillID != 1011 || owner.SkillLv != 3 ||
		owner.UnitImgType != 1 || owner.ActiveGuildDeck != 1 || owner.GuildID != packets.I32Str(g.GuildID) {
		t.Errorf("owner = %+v", owner)
	}
	if b := members[3]; b.MemberType != 2 || b.LastOnline != 1_800_000_000 || b.TeamLv != 40 {
		t.Errorf("real member without a known login = %+v", b)
	}
	for _, m := range members[:3] {
		if m.UserID == "OA" {
			continue
		}
		if m.UserID == roster[1].FriendID {
			if m.HandleName != m.UserID || m.TeamLv != 999 || m.UnitID != 0 || m.MemberType != 4 {
				t.Errorf("removed NPC = %+v", m)
			}
			continue
		}
		peak, _ := gme.GetPlayerPeak(ctx, d, a)
		unit := gme.FriendUnitFor(roster[0], peak)
		if m.HandleName != roster[0].HandleName || m.TeamLv != 999 || m.FriendID != roster[0].FriendID ||
			m.FriendMessage != "GG WP" || m.UnitID != packets.I32Str(unit.UnitID) || m.UnitLv != packets.I32Str(unit.Level) ||
			m.EquipitemID != packets.I32Str(roster[0].Sphere1) || m.UnitImgType != 1 || m.LastOnline != 1_800_000_000 {
			t.Errorf("NPC = %+v (unit %+v)", m, unit)
		}
		second := int32(0)
		if unit.Rarity >= gme.KSecondSphereRarity {
			second = roster[0].Sphere2
		}
		if m.EquipitemId2 != packets.I32Str(second) {
			t.Errorf("second sphere by rarity (%d): %+v", unit.Rarity, m)
		}
	}

	// GuildRoster: the player's own; empty without a guild.
	if mine, _ := GuildRoster(ctx, d, a); len(mine) != 4 {
		t.Errorf("GuildRoster = %d", len(mine))
	}
	if none, err := GuildRoster(ctx, d, gme.UserIdentity{UserID: "nobody"}); err != nil || none == nil || len(none) != 0 {
		t.Errorf("GuildRoster without a guild = %v, %v", none, err)
	}

	// InvitableFriends: the NPC list minus the members, cards and profiles together.
	resp, err := InvitableFriends(ctx, d, a)
	if err != nil || len(resp.Members) != 3 || len(resp.Friends) != 3 {
		t.Fatalf("invitables = %d/%d, %v", len(resp.Members), len(resp.Friends), err)
	}
	for i, m := range resp.Members {
		f := resp.Friends[i]
		if m.UserID == roster[0].FriendID || m.UserID != f.UserID || m.UserLevel != 999 || m.FriendImageType != 1 ||
			m.LastOnlineTime != 1_800_000_000 || f.UnitImgType != 1 || f.GuildID != 0 || f.WantGift != gme.PadWantGift("") ||
			f.FriendType != 1 || f.Priority != 1 || m.FriendUnitID != f.UnitID {
			t.Errorf("invitable %d = %+v / %+v", i, m, f)
		}
	}
}

func TestInviteFriendsCap(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	a := insertUser(t, d, "CA", "GCA", 10)
	exec(t, d, "UPDATE user_info SET friends_seeded = 0 WHERE id = 'CA';")
	logs := captureLogs(t)
	if n, err := InviteFriends(ctx, d, a, []string{"X"}); n != 0 || err != nil {
		t.Fatal("without a guild: nobody")
	}
	g, _, _ := CreateGuild(ctx, d, a, "Full", "", 1)
	for i := range 8 {
		addMember(t, d, g.GuildID, "fake"+string(rune('a'+i)), "2026-01-01", 4)
	}
	roster, _ := gme.LoadFriendRoster(ctx, d, a, false)
	n, err := InviteFriends(ctx, d, a, []string{roster[0].FriendID, roster[1].FriendID, roster[2].FriendID})
	if err != nil || n != 1 {
		t.Fatalf("level 1 cap (10): %d, %v", n, err)
	}
	full := "Guilds: guild 1 is full at 10/10; " + roster[1].FriendID + " not invited"
	if !slices.Contains(logs.Messages(), "Guilds: CA has no guild to invite into") || !slices.Contains(logs.Messages(), full) {
		t.Errorf("log = %q", logs.Messages())
	}
	// Already a member: INSERT OR IGNORE, nothing.
	exec(t, d, "DELETE FROM user_guild_members WHERE member_id = 'fakea';")
	if n, _ = InviteFriends(ctx, d, a, []string{roster[0].FriendID}); n != 0 {
		t.Error("already a member")
	}
}

func TestUpdateGuildMember(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	ids := map[string]gme.UserIdentity{}
	for _, u := range []string{"MA", "MB", "MC", "MD", "ME"} {
		ids[u] = insertUser(t, d, u, "G"+u, 10)
	}
	g, _, _ := CreateGuild(ctx, d, ids["MA"], "Ranks", "", 1)
	addMember(t, d, g.GuildID, "MB", "2027-01-15", 4)
	addMember(t, d, g.GuildID, "MC", "2027-01-15", 4)
	addMember(t, d, g.GuildID, "MD", "2027-01-16", 4)
	addMember(t, d, g.GuildID, "NPC1", "2027-01-15", 4)

	step := func(who, member string, rank int32, want GuildMemberChange) {
		t.Helper()
		got, err := UpdateGuildMember(ctx, d, ids[who], member, rank)
		if err != nil || got != want {
			t.Fatalf("%s -> %s rank %d: %v, %v (expected %v)", who, member, rank, got, err, want)
		}
	}
	step("ME", "MB", 2, GuildMemberChangeRefused) // without a guild
	step("MA", "MA", 2, GuildMemberChangeRefused) // own rank
	step("MA", "ZZ", 2, GuildMemberChangeRefused) // not a member
	step("MA", "MB", 2, GuildMemberChangeRankSet)
	step("MA", "MC", 2, GuildMemberChangeRefused) // a single Vice
	step("MA", "MC", 5, GuildMemberChangeRefused) // outside the ranks
	step("MB", "MC", 3, GuildMemberChangeRankSet) // the Vice appoints an Officer
	step("MB", "MC", 2, GuildMemberChangeRefused) // a Vice gives only 3 and 4
	step("MB", "MA", 4, GuildMemberChangeRefused) // a Vice does not manage the Guild Master
	step("MC", "MD", 0, GuildMemberChangeRefused) // an Officer manages nobody
	step("MB", "MD", 0, GuildMemberChangeDismissed)
	if rankOf(t, d, g.GuildID, "MD") != -1 {
		t.Fatal("MD expelled")
	}
	step("MB", "MC", 1, GuildMemberChangeRefused)   // only the Guild Master hands over
	step("MA", "NPC1", 1, GuildMemberChangeRefused) // not to an NPC
	// Handing over: MC becomes Guild Master; a Vice exists (MB): MA becomes Officer; the
	// NPCs leave with the former master.
	step("MA", "MC", 1, GuildMemberChangeHandedOver)
	if mustGuild(t, d, g.GuildID).OwnerUserID != "MC" || rankOf(t, d, g.GuildID, "MC") != 1 ||
		rankOf(t, d, g.GuildID, "MA") != 3 || rankOf(t, d, g.GuildID, "NPC1") != -1 {
		t.Fatalf("handover: ranks MC %d, MA %d", rankOf(t, d, g.GuildID, "MC"), rankOf(t, d, g.GuildID, "MA"))
	}
	// With no other Vice, the former master becomes Vice.
	step("MC", "MB", 4, GuildMemberChangeRankSet)
	step("MC", "MA", 1, GuildMemberChangeHandedOver)
	if rankOf(t, d, g.GuildID, "MC") != 2 {
		t.Errorf("former master without another Vice: rank %d", rankOf(t, d, g.GuildID, "MC"))
	}

	// Leaving: a member leaves; the Guild Master leaves and hands over to the highest rank,
	// then to the longest-standing; the last real member dissolves the guild.
	step("MB", "MB", 0, GuildMemberChangeLeft)
	addMember(t, d, g.GuildID, "MD", "2027-01-10", 4) // longer-standing, but rank 4
	addMember(t, d, g.GuildID, "NPC2", "2027-01-01", 2)
	exec(t, d, "INSERT INTO user_guild_board (guild_id, user_id, message, created_at) VALUES ($1, 'MA', 'x', 1);", g.GuildID)
	step("MA", "MA", 0, GuildMemberChangeLeft) // goes to MC (Vice) before MD
	if gg := mustGuild(t, d, g.GuildID); gg.OwnerUserID != "MC" || rankOf(t, d, g.GuildID, "MC") != 1 ||
		rankOf(t, d, g.GuildID, "NPC2") != -1 || gg.MembersCount != 2 {
		t.Fatalf("successor: %+v", gg)
	}
	step("MD", "MD", 0, GuildMemberChangeLeft)
	exec(t, d, "INSERT INTO user_guild_requests (guild_id, user_id, kind, created_at) VALUES ($1, 'ME', 1, 1);", g.GuildID)
	step("MC", "MC", 0, GuildMemberChangeDissolved)
	if count(t, d, "SELECT COUNT(*) AS n FROM user_guilds;")+count(t, d, "SELECT COUNT(*) AS n FROM user_guild_members;")+
		count(t, d, "SELECT COUNT(*) AS n FROM user_guild_requests;")+count(t, d, "SELECT COUNT(*) AS n FROM user_guild_board;") != 0 {
		t.Error("guild dissolved: everything is removed")
	}
	step("MC", "MC", 0, GuildMemberChangeRefused)
	if GuildMemberChangeHandedOver.String() != "HandedOver" || !strings.HasPrefix(GuildMemberChange(9).String(), "GuildMemberChange(") {
		t.Error("String")
	}
}
