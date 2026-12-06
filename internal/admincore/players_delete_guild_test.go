package admincore

import (
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/db"
)

// countRows returns the COUNT(*) of the rows of a FROM clause.
func countRows(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	return one(t, d, "SELECT COUNT(*) AS n FROM "+sql, args...).Int64("n")
}

// TestDeletePlayerGuilds (finding PUSH-1): deleting a guild member, a Guild Master with
// members and a sole member leaves coherent guilds and guild raid rooms, and empties the
// other new player tables of the deleted player only.
func TestDeletePlayerGuilds(t *testing.T) {
	s, d := newService(t)
	withTables(t)
	audit.SetClock(s.Now)
	t.Cleanup(func() { audit.SetClock(nil) })
	for _, p := range []struct{ id, gumi string }{{"P4", "GUMI-D4"}, {"P5", "GUMI-E5"}, {"P6", "GUMI-F6"}} {
		exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", p.gumi)
		exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma) VALUES ($1, $2, '', $1, 10, 0, 0, 0);", p.id, p.gumi)
	}
	for _, sql := range []string{
		// Guild 1: P1 master; P2 vice (joined later), P3 member (joined first), a computer-run
		// member. The game hands over to the highest rank first: P2.
		"INSERT INTO user_guilds (guild_id, owner_user_id, name) VALUES (1, 'P1', 'One'), (2, 'P4', 'Two'), (3, 'P6', 'Three');",
		"INSERT INTO user_guild_members (guild_id, member_id, joined_day, member_type) VALUES" +
			" (1, 'P1', '2026-01-01', 1), (1, 'P2', '2026-03-01', 2), (1, 'P3', '2026-02-01', 4), (1, 'NPC-1', '2026-01-05', 4)," +
			" (2, 'P4', '2026-01-01', 1), (2, 'P5', '2026-01-02', 4), (3, 'P6', '2026-01-01', 1);",
		"INSERT INTO user_guild_board (guild_id, user_id, message) VALUES (1, 'P1', 'hello'), (3, 'P6', 'alone');",
		"INSERT INTO user_guild_requests (guild_id, user_id, kind, from_user_id) VALUES (3, 'P2', 1, '');",
		// Guild raid data of the guilds and of their members.
		"INSERT INTO guild_research (guild_id, kind, skill_id, level) VALUES (1, 'a', 1, 2), (2, 'a', 1, 1), (3, 'a', 1, 3);",
		"INSERT INTO guild_guardians (guild_id, guard_group_id) VALUES (1, 7), (3, 7);",
		"INSERT INTO guild_member_cp (guild_id, user_id, cp) VALUES (1, 'P1', 5), (1, 'P2', 6), (2, 'P4', 1), (2, 'P5', 2), (3, 'P6', 9);",
		"INSERT INTO guild_research_user (user_id, kind, zel) VALUES ('P1', 'a', 10), ('P2', 'a', 20), ('P5', 'a', 30);",
		// Rooms: 10 (P1 master, P3 member), 11 (P1 alone, no battle), 12 (P1 alone, a battle
		// recorded), 30 (P6 alone, guild 3).
		"INSERT INTO guild_raid_rooms (id, guild_id, season_id, round_id, match_id, difficulty, master_user_id) VALUES" +
			" (10, 1, 1, 1, 1, 1, 'P1'), (11, 1, 1, 1, 2, 1, 'P1'), (12, 1, 1, 1, 3, 1, 'P1'), (30, 3, 1, 1, 1, 1, 'P6');",
		"INSERT INTO guild_raid_room_members (room_id, user_id, room_rank, joined_at) VALUES" +
			" (10, 'P1', 1, 1), (10, 'P3', 2, 2), (11, 'P1', 1, 1), (12, 'P1', 1, 1), (30, 'P6', 1, 1);",
		"INSERT INTO guild_raid_room_guardians (room_id, guardian_id, guard_type) VALUES (10, 1, 'BOSS'), (11, 1, 'BOSS'), (30, 2, 'BOSS');",
		"INSERT INTO guild_raid_battle_log (room_id, user_id, slot, map_point, bcp) VALUES (12, 'P1', 1, 1, 40);",
		"INSERT INTO guild_raid_squads (user_id, deck_num, user_unit_id) VALUES ('P1', 1, 1), ('P2', 1, 2);",
		"INSERT INTO guild_raid_unit_hp (room_id, user_id, user_unit_id, hp) VALUES (10, 'P1', 1, 5), (10, 'P3', 2, 6);",
		"INSERT INTO guild_raid_quest_claims (season_id, round_id, user_id, quest_id) VALUES (1, 1, 'P1', 1), (1, 1, 'P2', 1);",
		"INSERT INTO guild_raid_round_rewards (season_id, round_id, user_id) VALUES (1, 1, 'P1'), (1, 1, 'P2');",
		"INSERT INTO account_transfer_attempts (requester, kind, ok, at) VALUES ('GUMI-A1', 'check', 0, 1), ('GUMI-B2', 'check', 0, 1);",
	} {
		exec(t, d, sql)
	}
	del := func(id string) {
		t.Helper()
		if _, _, err := s.ExportPlayer(ctx, admin, id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeletePlayer(ctx, admin, id, DeleteOptions{}); err != nil {
			t.Fatalf("delete %s: %v", id, err)
		}
	}
	// guildOK checks a guild: its owner is a member with the master rank, every member is a
	// player, and the member list is want.
	guildOK := func(guild int, owner string, want int64) {
		t.Helper()
		if r := one(t, d, "SELECT owner_user_id FROM user_guilds WHERE guild_id = $1;", guild); r.String("owner_user_id") != owner {
			t.Errorf("guild %d: owner %s, want %s", guild, r.String("owner_user_id"), owner)
		}
		if n := countRows(t, d, "user_guild_members WHERE guild_id = $1 AND member_id = $2 AND member_type = 1;", guild, owner); n != 1 {
			t.Errorf("guild %d: owner %s is not a member with the master rank", guild, owner)
		}
		if n := countRows(t, d, "user_guild_members WHERE guild_id = $1 AND member_type = 1;", guild); n != 1 {
			t.Errorf("guild %d: %d members with the master rank", guild, n)
		}
		if n := countRows(t, d, "user_guild_members WHERE guild_id = $1;", guild); n != want {
			t.Errorf("guild %d: %d members, want %d", guild, n, want)
		}
	}

	// A plain member: the guild keeps its master and loses one member.
	del("P5")
	guildOK(2, "P4", 1)
	if n := countRows(t, d, "guild_member_cp WHERE guild_id = 2;"); n != 1 {
		t.Errorf("guild 2: %d contribution rows, want P4's only", n)
	}
	if n := countRows(t, d, "guild_research WHERE guild_id = 2;"); n != 1 {
		t.Error("guild 2: its research must stay")
	}

	// A Guild Master with members: P2 (vice) takes over, the computer-run member leaves with P1.
	del("P1")
	guildOK(1, "P2", 2)
	if n := countRows(t, d, "user_guild_members WHERE member_id = 'NPC-1';"); n != 0 {
		t.Error("guild 1: the computer-run member must leave with its master")
	}
	if n := countRows(t, d, "guild_research WHERE guild_id = 1;") + countRows(t, d, "guild_guardians WHERE guild_id = 1;"); n != 2 {
		t.Errorf("guild 1: research and guardians must stay with the guild (%d rows)", n)
	}
	// Room 10 passes to P3; room 11 (empty, no battle) closes with its guardian; room 12
	// (empty, a battle recorded) stays with its battle.
	if r := one(t, d, "SELECT master_user_id FROM guild_raid_rooms WHERE id = 10;"); r.String("master_user_id") != "P3" {
		t.Errorf("room 10: master %s, want P3", r.String("master_user_id"))
	}
	if n := countRows(t, d, "guild_raid_room_members WHERE room_id = 10 AND user_id = 'P3' AND room_rank = 1;"); n != 1 {
		t.Error("room 10: P3 is not its master")
	}
	if n := countRows(t, d, "guild_raid_rooms WHERE id = 11;") + countRows(t, d, "guild_raid_room_guardians WHERE room_id = 11;"); n != 0 {
		t.Error("room 11: the empty room must close and free its guardian")
	}
	if n := countRows(t, d, "guild_raid_rooms WHERE id = 12;") + countRows(t, d, "guild_raid_battle_log WHERE room_id = 12;"); n != 2 {
		t.Error("room 12: the room with a score and its battle must stay")
	}
	if n := countRows(t, d, "guild_raid_room_guardians WHERE room_id = 10;"); n != 1 {
		t.Error("room 10: its guardian must stay")
	}
	// The other new tables are emptied for P1, and only for P1.
	for _, table := range []string{"guild_member_cp", "guild_research_user", "guild_raid_room_members", "guild_raid_squads",
		"guild_raid_unit_hp", "guild_raid_quest_claims", "guild_raid_round_rewards"} {
		if n := countRows(t, d, table+" WHERE user_id = 'P1';"); n != 0 {
			t.Errorf("%s: %d row(s) of P1 left", table, n)
		}
	}
	for _, table := range []string{"guild_member_cp", "guild_research_user", "guild_raid_squads", "guild_raid_quest_claims",
		"guild_raid_round_rewards"} {
		if n := countRows(t, d, table+" WHERE user_id = 'P2';"); n != 1 {
			t.Errorf("%s: %d row(s) of P2, want 1", table, n)
		}
	}
	if n := countRows(t, d, "guild_raid_unit_hp WHERE user_id = 'P3';"); n != 1 {
		t.Error("guild_raid_unit_hp: P3's row must stay")
	}
	if n := countRows(t, d, "account_transfer_attempts WHERE requester = 'GUMI-A1';"); n != 0 {
		t.Error("account_transfer_attempts: the attempts of P1's device must go")
	}
	if n := countRows(t, d, "account_transfer_attempts WHERE requester = 'GUMI-B2';"); n != 1 {
		t.Error("account_transfer_attempts: P2's attempt must stay")
	}

	// A sole member: the guild is disbanded with all its own rows; its empty room closes.
	del("P6")
	for _, table := range []string{"user_guilds", "user_guild_members", "user_guild_board", "user_guild_requests",
		"guild_research", "guild_guardians", "guild_member_cp", "guild_raid_rooms"} {
		if n := countRows(t, d, table+" WHERE guild_id = 3;"); n != 0 {
			t.Errorf("disbanded guild 3: %d row(s) left in %s", n, table)
		}
	}
	if n := countRows(t, d, "guild_raid_room_members WHERE room_id = 30;") + countRows(t, d, "guild_raid_room_guardians WHERE room_id = 30;"); n != 0 {
		t.Error("room 30 of the disbanded guild: rows left")
	}
	// No member row anywhere points to a deleted player or a missing guild.
	if n := countRows(t, d, "user_guild_members m WHERE m.member_id IN ('P1', 'P5', 'P6')"+
		" OR NOT EXISTS (SELECT 1 FROM user_guilds g WHERE g.guild_id = m.guild_id);"); n != 0 {
		t.Errorf("%d orphan guild member row(s)", n)
	}
	if n := countRows(t, d, "guild_raid_room_members m WHERE NOT EXISTS (SELECT 1 FROM guild_raid_rooms r WHERE r.id = m.room_id)"+
		" OR m.user_id NOT IN (SELECT id FROM user_info);"); n != 0 {
		t.Errorf("%d orphan guild raid room member row(s)", n)
	}
}
