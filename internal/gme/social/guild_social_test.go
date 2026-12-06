package social

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/db"
)

func TestCleanGuildText(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		want  string
	}{
		{"  a b  ", 10, "a b"}, {"\t\r\n", 10, ""}, {" x\ny ", 10, "x\ny"}, {"\va\v", 10, "\va\v"},
		{"aé", 2, "a"}, {"aé", 3, "aé"}, {"abc", 3, "abc"}, {"abcd", 3, "abc"}, {"日本", 4, "日"}, {"日本", 2, ""},
	} {
		if got := CleanGuildText(c.in, c.limit); got != c.want {
			t.Errorf("CleanGuildText(%q, %d) = %q, expected %q", c.in, c.limit, got, c.want)
		}
	}
	for in, want := range map[int32]int32{0: 1, -5: 1, 1: 1, 999: 999, 1000: 1} {
		if got := CleanGuildArtID(in); got != want {
			t.Errorf("CleanGuildArtID(%d) = %d", in, got)
		}
	}
	g := GuildRow{OwnerUserID: "O"}
	for _, c := range []struct {
		id     string
		stored int32
		want   int32
	}{{"O", 4, 1}, {"X", 1, 4}, {"X", 2, 2}, {"X", 3, 3}, {"X", 4, 4}, {"X", 0, 4}, {"X", 9, 4}} {
		if got := ShownRank(g, c.id, c.stored); got != c.want {
			t.Errorf("ShownRank(%s, %d) = %d", c.id, c.stored, got)
		}
	}
}

// newGuild is a guild written by hand, with its members (the first one owns it).
func newGuild(t *testing.T, d db.Database, name string, exp, prestige int32, members ...string) int32 {
	t.Helper()
	id := exec(t, d, "INSERT INTO user_guilds (owner_user_id, name, description, guild_art_id, experience, prestige_point, created_day)"+
		" VALUES ($1, $2, '', 1, $3, $4, '2026-01-01') RETURNING guild_id;", members[0], name, exp, prestige).At(0).Int32("guild_id")
	for i, m := range members {
		rank := int32(4)
		if i == 0 {
			rank = 1
		}
		addMember(t, d, id, m, "2026-01-01", rank)
	}
	return id
}

func TestSearchGuilds(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	insertUser(t, d, "SV", "GSV", 1)
	own := newGuild(t, d, "Alpha Team", 0, 0, "SV")
	busy := newGuild(t, d, "beta_100%", 0, 0, "B1", "B2", "B3")
	full := newGuild(t, d, "Gamma", 0, 0, "F0", "F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9")
	quiet := newGuild(t, d, "delta 2", 0, 0, "D1")

	ids := func(text string) []int32 {
		t.Helper()
		rows, err := SearchGuilds(ctx, d, "SV", text)
		if err != nil {
			t.Fatal(err)
		}
		var out []int32
		for _, r := range rows {
			out = append(out, r.GuildID)
		}
		return out
	}
	// Recommended: with room, without one's own, the most populated first.
	if got := ids("  "); !slices.Equal(got, []int32{busy, quiet}) {
		t.Errorf("recommended = %v", got)
	}
	// Case-insensitive names; % and _ are plain characters; a full guild is found.
	if got := ids(" BETA "); !slices.Equal(got, []int32{busy}) {
		t.Errorf("BETA = %v", got)
	}
	if got := ids("%"); !slices.Equal(got, []int32{busy}) {
		t.Errorf("%% = %v", got)
	}
	if got := ids("gamma"); !slices.Equal(got, []int32{full}) {
		t.Errorf("gamma = %v", got)
	}
	// Digits: the id first, then the names containing them; one's own guild is excluded only
	// from the recommended ones.
	if got := ids("2"); !slices.Equal(got, []int32{busy, quiet}) {
		t.Errorf("2 = %v (id 2 then \"delta 2\")", got)
	}
	if got := ids(fmt.Sprint(own)); !slices.Equal(got, []int32{own, busy}) {
		t.Errorf("own guild by id, then \"beta_100%%\" = %v", got)
	}
	if got := ids("1234567890"); len(got) != 0 {
		t.Errorf("ten digits: not an id = %v", got)
	}
	// Cut to 48 bytes: longer than a guild name.
	if got := ids(strings.Repeat("a", 60)); len(got) != 0 {
		t.Errorf("long = %v", got)
	}
}

func TestGuildRequests(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	for _, u := range []string{"RM", "RO", "RA", "RB", "RX"} {
		insertUser(t, d, u, "G"+u, 1)
	}
	g := newGuild(t, d, "Requests", 0, 0, "RM", "RO")
	exec(t, d, "UPDATE user_guild_members SET member_type = 3 WHERE member_id = 'RO';") // an Officer recruits
	other := newGuild(t, d, "Other", 0, 0, "RX")

	apply := func(user string, guild int32, want GuildApplyOutcome) {
		t.Helper()
		if got, err := ApplyToGuild(ctx, d, user, guild); err != nil || got != want {
			t.Fatalf("ApplyToGuild(%s, %d) = %v, %v; expected %v", user, guild, got, err, want)
		}
	}
	apply("RM", g, GuildApplyAlreadyMember)
	apply("RX", g, GuildApplyInAnotherGuild)
	apply("RA", 999, GuildApplyNoSuchGuild)
	apply("RA", g, GuildApplyApplied)
	apply("RA", g, GuildApplyAlreadyApplied)
	apply("RA", other, GuildApplyApplied)
	// Requests older than two weeks are removed before counting.
	exec(t, d, "INSERT INTO user_guild_requests (guild_id, user_id, kind, created_at) VALUES (1000, 'RA', 1, 1);")
	for i := range 8 {
		exec(t, d, "INSERT INTO user_guild_requests (guild_id, user_id, kind, created_at) VALUES ($1, 'RA', 1, 1800000000);", int32(2000+i))
	}
	apply("RA", 999, GuildApplyNoSuchGuild)
	exec(t, d, "INSERT INTO user_guilds (guild_id, owner_user_id, name) VALUES (50, 'nobody', 'Vide');")
	apply("RA", 50, GuildApplyLimited)
	if n := count(t, d, "SELECT COUNT(*) AS n FROM user_guild_requests WHERE created_at = 1;"); n != 1 {
		t.Errorf("the purge only happens after the rejections: %d", n)
	}

	invite := func(from string, guild int32, to string, want GuildInviteOutcome) {
		t.Helper()
		if got, err := InviteToGuild(ctx, d, from, guild, to); err != nil || got != want {
			t.Fatalf("InviteToGuild(%s, %d, %s) = %v, %v; expected %v", from, guild, to, got, err, want)
		}
	}
	invite("RO", g, "", GuildInviteNotFound)
	invite("RO", g, "RO", GuildInviteNotFound)
	invite("RA", g, "RB", GuildInviteNotAllowed) // not a member
	invite("RO", other, "RB", GuildInviteNotAllowed)
	invite("RO", g, "PNJ", GuildInviteNotFound)
	invite("RO", g, "RX", GuildInviteAlreadyInGuild)
	invite("RO", g, "RB", GuildInviteInvited)
	invite("RM", g, "RB", GuildInviteAlreadyInvited)

	pending, _ := PendingApplications(ctx, d, g)
	invites, _ := PendingInvites(ctx, d, "RB")
	by, _ := PendingApplicationsBy(ctx, d, "RA")
	if len(pending) != 1 || pending[0].UserID != "RA" || len(invites) != 1 || invites[0].FromUserID != "RO" ||
		invites[0].Kind != KGuildRequestInvite || len(by) != 10 || by[0].RequestID < by[1].RequestID {
		t.Fatalf("demandes = %+v / %+v / %d", pending, invites, len(by))
	}
	if count(t, d, "SELECT COUNT(*) AS n FROM user_guild_requests WHERE created_at = 1;") != 0 {
		t.Error("purged by PendingApplications")
	}

	resolve := func(actor string, id int32, accept bool, want GuildRequestOutcome) {
		t.Helper()
		if got, err := ResolveGuildRequest(ctx, d, actor, id, accept); err != nil || got != want {
			t.Fatalf("ResolveGuildRequest(%s, %d, %v) = %v, %v; expected %v", actor, id, accept, got, err, want)
		}
	}
	resolve("RA", pending[0].RequestID, true, GuildRequestNotAllowed) // the applicant does not decide
	resolve("RB", invites[0].RequestID, false, GuildRequestDeclined)  // the invitee declines
	resolve("RB", invites[0].RequestID, true, GuildRequestNotFound)
	invite("RO", g, "RB", GuildInviteInvited)
	invites, _ = PendingInvites(ctx, d, "RB")
	resolve("RO", invites[0].RequestID, true, GuildRequestNotAllowed) // the guild does not accept on behalf of the invitee
	resolve("RO", invites[0].RequestID, false, GuildRequestDeclined)  // but can withdraw it
	resolve("RO", pending[0].RequestID, true, GuildRequestJoined)
	if count(t, d, "SELECT COUNT(*) AS n FROM user_guild_requests WHERE user_id = 'RA';") != 0 {
		t.Error("their other requests are withdrawn")
	}
	// Joined elsewhere in the meantime; request too old; guild gone; full.
	invite("RO", g, "RB", GuildInviteInvited)
	invites, _ = PendingInvites(ctx, d, "RB")
	addMember(t, d, other, "RB", "2026-01-02", 4)
	resolve("RB", invites[0].RequestID, true, GuildRequestInAnotherGuild)
	exec(t, d, "DELETE FROM user_guild_members WHERE member_id = 'RB';")
	invite("RO", g, "RB", GuildInviteInvited)
	exec(t, d, "UPDATE user_guild_requests SET created_at = $1 WHERE user_id = 'RB';", int64(1_800_000_000-KGuildRequestExpirySec-1))
	invites, _ = PendingApplicationsBy(ctx, d, "RB")
	if len(invites) != 0 {
		t.Error("too old")
	}
	exec(t, d, "INSERT INTO user_guild_requests (request_id, guild_id, user_id, kind, created_at) VALUES (900, 777, 'RB', 2, 1800000000);")
	resolve("RB", 900, true, GuildRequestNotFound)
	if count(t, d, "SELECT COUNT(*) AS n FROM user_guild_requests WHERE request_id = 900;") != 0 {
		t.Error("request of a vanished guild withdrawn")
	}
	for i := range 7 {
		addMember(t, d, g, fmt.Sprintf("fill%d", i), "2026-01-03", 4)
	}
	invite("RO", g, "RB", GuildInviteGuildFull)
	apply("RB", g, GuildApplyGuildFull)
	if ok, _ := DropOwnRequest(ctx, d, "RB", 900); ok {
		t.Error("nothing to withdraw")
	}
}

func TestGuildBoardAndLeaderboard(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	insertUser(t, d, "BA", "GBA", 1)
	insertUser(t, d, "BB", "GBB", 1)
	g := newGuild(t, d, "Board", 10, 0, "BA", "BB")

	post := func(user, text string) bool {
		t.Helper()
		ok, err := PostToGuildBoard(ctx, d, user, text)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if post("BA", " \t ") || post("ZZ", "x") {
		t.Fatal("empty or without a guild: rejected")
	}
	long := strings.Repeat("é", 300) // 600 bytes: cut to 400
	if !post("BA", "  "+long) {
		t.Fatal("message")
	}
	board, _ := GuildBoard(ctx, d, g)
	if len(board) != 1 || board[0].Message != strings.Repeat("é", 200) || board[0].HandleName != "name-BA" || board[0].CreatedAt != 1_800_000_000 {
		t.Fatalf("board = %+v", board)
	}
	unread := func(user string) bool {
		t.Helper()
		u, err := GuildBoardUnread(ctx, d, g, user)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	if unread("BA") || !unread("BB") {
		t.Error("unread: only the others' messages")
	}
	if err := MarkGuildBoardSeen(ctx, d, g, "BB"); err != nil || unread("BB") {
		t.Error("marked read")
	}
	exec(t, d, "DELETE FROM user_info WHERE id = 'BB';")
	for i := range 105 {
		exec(t, d, "INSERT INTO user_guild_board (guild_id, user_id, message, created_at) VALUES ($1, 'BB', $2, 1);", g, fmt.Sprint(i))
	}
	post("BA", "last")
	board, _ = GuildBoard(ctx, d, g)
	if len(board) != 100 || board[99].Message != "last" || board[0].Message != "6" || board[0].HandleName != "BB" ||
		count(t, d, "SELECT COUNT(*) AS n FROM user_guild_board;") != 100 {
		t.Errorf("capped at 100: %d, %q … %q", len(board), board[0].Message, board[len(board)-1].Message)
	}

	// Ranking: prestige, experience, members, then the oldest.
	g2 := newGuild(t, d, "Rich", 10, 5, "C1")
	g3 := newGuild(t, d, "Crowded", 10, 0, "N1", "N2", "N3")
	g4 := newGuild(t, d, "Equal", 10, 0, "E1", "E2")
	board2, _ := GuildLeaderboard(ctx, d)
	var order []int32
	for _, r := range board2 {
		order = append(order, r.GuildID)
	}
	if !slices.Equal(order, []int32{g2, g3, g, g4}) {
		t.Errorf("ranking = %v", order)
	}
	if place, _ := GuildLeaderboardPlace(ctx, d, g4); place != 4 {
		t.Errorf("place = %d", place)
	}
	if place, _ := GuildLeaderboardPlace(ctx, d, 999); place != 0 {
		t.Errorf("missing = %d", place)
	}
	info, err := GuildInfoFor(ctx, d, mustGuild(t, d, g), "BA", true)
	// BA has not seen BB's posts: badge lit.
	if err != nil || info.Rank != 3 || info.MaxMembers == nil || *info.MaxMembers != 10 || info.MasterName != "name-BA" || !info.BoardFlag {
		t.Errorf("GuildInfoFor = %+v, %v", info, err)
	}
	list, err := GuildInfoList(ctx, d, []GuildRow{mustGuild(t, d, g4), mustGuild(t, d, g2)})
	if err != nil || len(list) != 2 || list[0].Rank != 4 || list[1].Rank != 1 || list[1].MasterName != "" || list[0].MaxMembers != nil {
		t.Errorf("GuildInfoList = %+v, %v", list, err)
	}
	if empty, _ := GuildInfoList(ctx, d, nil); empty != nil {
		t.Error("empty list")
	}

	// Settings and dissolution: Guild Master only; a given name renames.
	desc, art, name := " New ", int32(0), "  "
	if ok, _ := UpdateGuildSettings(ctx, d, "BA", &name, &desc, &art); !ok {
		t.Fatal("settings")
	}
	row := mustGuild(t, d, g)
	if row.Name != "Board" || row.Description != "New" || row.GuildArtID != 1 {
		t.Errorf("settings = %+v", row)
	}
	name, art = "Renamed", 1500
	UpdateGuildSettings(ctx, d, "BA", &name, nil, &art)
	if row = mustGuild(t, d, g); row.Name != "Renamed" || row.Description != "New" || row.GuildArtID != 1 {
		t.Errorf("renamed = %+v", row)
	}
	if ok, _ := UpdateGuildSettings(ctx, d, "N2", nil, &desc, nil); ok {
		t.Error("not Guild Master")
	}
	if ok, _ := DisbandGuild(ctx, d, "N2"); ok {
		t.Error("dissolution rejected")
	}
	if ok, _ := DisbandGuild(ctx, d, "BA"); !ok || count(t, d, "SELECT COUNT(*) AS n FROM user_guild_board;") != 0 {
		t.Error("disbanded")
	}
}
