package admincore

// Export of a player in the bf-player/1 format (batch W4, plan § 4.1 and § 4.13): all their
// rows, table by table, with the schema version and the server commit. The values are
// text, as the database returns them (null for NULL); the secrets (password digests,
// session tokens, device keys) are masked. Import (restore) does not exist: it will come
// later, upon decision.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// PlayerExportFormat is the format of player exports.
const PlayerExportFormat = "bf-player/1"

// playerTable is a table that holds rows of a player. Select and Delete take the player's
// id in $1 (fixed strings: the SQL inventory checks them in PostgreSQL too). Empty
// Delete: the rows stay (Kept says why).
type playerTable struct {
	Name   string
	Select string
	Delete string
	Kept   i18n.Msg
}

// playerTables lists a player's tables, user_info first (deleted last).
var playerTables = []playerTable{
	{"user_info", "SELECT * FROM user_info WHERE id = $1;", "DELETE FROM user_info WHERE id = $1;", i18n.Msg{}},
	{"gumi_live_users", "SELECT * FROM gumi_live_users WHERE id = (SELECT gumi_user_id FROM user_info WHERE id = $1);", "",
		tr.N("the device: session closed and row kept (the device makes a new player), or deleted on request")},
	{"player_accounts", "SELECT * FROM player_accounts WHERE user_id = $1;", "DELETE FROM player_accounts WHERE user_id = $1;", i18n.Msg{}},
	{"account_page_tokens", "SELECT * FROM account_page_tokens WHERE user_id = $1;", "DELETE FROM account_page_tokens WHERE user_id = $1;", i18n.Msg{}},
	// The player's game language (multilingual, batch B4, X14).
	{"player_languages", "SELECT * FROM player_languages WHERE user_id = $1;", "DELETE FROM player_languages WHERE user_id = $1;", i18n.Msg{}},
	{"account_transfer_codes", "SELECT * FROM account_transfer_codes WHERE user_id = $1;", "DELETE FROM account_transfer_codes WHERE user_id = $1;", i18n.Msg{}},
	{"account_reset_queue", "SELECT * FROM account_reset_queue WHERE user_id = $1;", "DELETE FROM account_reset_queue WHERE user_id = $1;", i18n.Msg{}},
	{"user_units", "SELECT * FROM user_units WHERE user_id = $1;", "DELETE FROM user_units WHERE user_id = $1;", i18n.Msg{}},
	{"user_unit_dbb", "SELECT * FROM user_unit_dbb WHERE user_id = $1;", "DELETE FROM user_unit_dbb WHERE user_id = $1;", i18n.Msg{}},
	{"user_unit_dictionary", "SELECT * FROM user_unit_dictionary WHERE user_id = $1;", "DELETE FROM user_unit_dictionary WHERE user_id = $1;", i18n.Msg{}},
	{"user_unit_alt_art", "SELECT * FROM user_unit_alt_art WHERE user_id = $1;", "DELETE FROM user_unit_alt_art WHERE user_id = $1;", i18n.Msg{}},
	{"user_unit_pick", "SELECT * FROM user_unit_pick WHERE user_id = $1;", "DELETE FROM user_unit_pick WHERE user_id = $1;", i18n.Msg{}},
	{"user_decks", "SELECT * FROM user_decks WHERE user_id = $1;", "DELETE FROM user_decks WHERE user_id = $1;", i18n.Msg{}},
	{"user_trial_decks", "SELECT * FROM user_trial_decks WHERE user_id = $1;", "DELETE FROM user_trial_decks WHERE user_id = $1;", i18n.Msg{}},
	{"user_campaign_decks", "SELECT * FROM user_campaign_decks WHERE user_id = $1;", "DELETE FROM user_campaign_decks WHERE user_id = $1;", i18n.Msg{}},
	{"user_campaign_deck_pos", "SELECT * FROM user_campaign_deck_pos WHERE user_id = $1;", "DELETE FROM user_campaign_deck_pos WHERE user_id = $1;", i18n.Msg{}},
	{"user_campaign_missions", "SELECT * FROM user_campaign_missions WHERE user_id = $1;", "DELETE FROM user_campaign_missions WHERE user_id = $1;", i18n.Msg{}},
	{"user_campaign_state", "SELECT * FROM user_campaign_state WHERE user_id = $1;", "DELETE FROM user_campaign_state WHERE user_id = $1;", i18n.Msg{}},
	{"user_items", "SELECT * FROM user_items WHERE user_id = $1;", "DELETE FROM user_items WHERE user_id = $1;", i18n.Msg{}},
	{"user_warehouse_rows", "SELECT * FROM user_warehouse_rows WHERE user_id = $1;", "DELETE FROM user_warehouse_rows WHERE user_id = $1;", i18n.Msg{}},
	{"user_equip_items", "SELECT * FROM user_equip_items WHERE user_id = $1;", "DELETE FROM user_equip_items WHERE user_id = $1;", i18n.Msg{}},
	{"user_equip_bonus_items", "SELECT * FROM user_equip_bonus_items WHERE user_id = $1;", "DELETE FROM user_equip_bonus_items WHERE user_id = $1;", i18n.Msg{}},
	{"user_dungeon_keys", "SELECT * FROM user_dungeon_keys WHERE user_id = $1;", "DELETE FROM user_dungeon_keys WHERE user_id = $1;", i18n.Msg{}},
	{"user_brave_medals", "SELECT * FROM user_brave_medals WHERE user_id = $1;", "DELETE FROM user_brave_medals WHERE user_id = $1;", i18n.Msg{}},
	{"user_event_tokens", "SELECT * FROM user_event_tokens WHERE user_id = $1;", "DELETE FROM user_event_tokens WHERE user_id = $1;", i18n.Msg{}},
	{"user_summon_tickets_v2", "SELECT * FROM user_summon_tickets_v2 WHERE user_id = $1;", "DELETE FROM user_summon_tickets_v2 WHERE user_id = $1;", i18n.Msg{}},
	{"user_selector_tickets", "SELECT * FROM user_selector_tickets WHERE user_id = $1;", "DELETE FROM user_selector_tickets WHERE user_id = $1;", i18n.Msg{}},
	{"user_summoner", "SELECT * FROM user_summoner WHERE user_id = $1;", "DELETE FROM user_summoner WHERE user_id = $1;", i18n.Msg{}},
	{"user_summoner_arms", "SELECT * FROM user_summoner_arms WHERE user_id = $1;", "DELETE FROM user_summoner_arms WHERE user_id = $1;", i18n.Msg{}},
	{"user_summoner_arm_levels", "SELECT * FROM user_summoner_arm_levels WHERE user_id = $1;", "DELETE FROM user_summoner_arm_levels WHERE user_id = $1;", i18n.Msg{}},
	{"user_presents", "SELECT * FROM user_presents WHERE user_id = $1;", "DELETE FROM user_presents WHERE user_id = $1;", i18n.Msg{}},
	{"user_arena", "SELECT * FROM user_arena WHERE user_id = $1;", "DELETE FROM user_arena WHERE user_id = $1;", i18n.Msg{}},
	{"user_colosseum", "SELECT * FROM user_colosseum WHERE user_id = $1;", "DELETE FROM user_colosseum WHERE user_id = $1;", i18n.Msg{}},
	{"user_colosseum_class", "SELECT * FROM user_colosseum_class WHERE user_id = $1;", "DELETE FROM user_colosseum_class WHERE user_id = $1;", i18n.Msg{}},
	{"user_colosseum_reward", "SELECT * FROM user_colosseum_reward WHERE user_id = $1;", "DELETE FROM user_colosseum_reward WHERE user_id = $1;", i18n.Msg{}},
	{"user_colosseum_season", "SELECT * FROM user_colosseum_season WHERE user_id = $1;", "DELETE FROM user_colosseum_season WHERE user_id = $1;", i18n.Msg{}},
	{"user_daily_challenges", "SELECT * FROM user_daily_challenges WHERE user_id = $1;", "DELETE FROM user_daily_challenges WHERE user_id = $1;", i18n.Msg{}},
	{"user_daily_spin", "SELECT * FROM user_daily_spin WHERE user_id = $1;", "DELETE FROM user_daily_spin WHERE user_id = $1;", i18n.Msg{}},
	{"user_daily_task_claims", "SELECT * FROM user_daily_task_claims WHERE user_id = $1;", "DELETE FROM user_daily_task_claims WHERE user_id = $1;", i18n.Msg{}},
	{"user_daily_tasks", "SELECT * FROM user_daily_tasks WHERE user_id = $1;", "DELETE FROM user_daily_tasks WHERE user_id = $1;", i18n.Msg{}},
	{"user_entered_features", "SELECT * FROM user_entered_features WHERE user_id = $1;", "DELETE FROM user_entered_features WHERE user_id = $1;", i18n.Msg{}},
	{"user_exchange_purchases", "SELECT * FROM user_exchange_purchases WHERE user_id = $1;", "DELETE FROM user_exchange_purchases WHERE user_id = $1;", i18n.Msg{}},
	{"user_frohun_claims", "SELECT * FROM user_frohun_claims WHERE user_id = $1;", "DELETE FROM user_frohun_claims WHERE user_id = $1;", i18n.Msg{}},
	{"user_frohun_rewards", "SELECT * FROM user_frohun_rewards WHERE user_id = $1;", "DELETE FROM user_frohun_rewards WHERE user_id = $1;", i18n.Msg{}},
	{"user_frohun_scores", "SELECT * FROM user_frohun_scores WHERE user_id = $1;", "DELETE FROM user_frohun_scores WHERE user_id = $1;", i18n.Msg{}},
	{"user_frontier_gate_run", "SELECT * FROM user_frontier_gate_run WHERE user_id = $1;", "DELETE FROM user_frontier_gate_run WHERE user_id = $1;", i18n.Msg{}},
	{"user_frontier_gates", "SELECT * FROM user_frontier_gates WHERE user_id = $1;", "DELETE FROM user_frontier_gates WHERE user_id = $1;", i18n.Msg{}},
	{"user_journal_tasks", "SELECT * FROM user_journal_tasks WHERE user_id = $1;", "DELETE FROM user_journal_tasks WHERE user_id = $1;", i18n.Msg{}},
	{"user_login_campaign", "SELECT * FROM user_login_campaign WHERE user_id = $1;", "DELETE FROM user_login_campaign WHERE user_id = $1;", i18n.Msg{}},
	{"user_mission_continue_receipts", "SELECT * FROM user_mission_continue_receipts WHERE user_id = $1;", "DELETE FROM user_mission_continue_receipts WHERE user_id = $1;", i18n.Msg{}},
	{"user_mission_continues", "SELECT * FROM user_mission_continues WHERE user_id = $1;", "DELETE FROM user_mission_continues WHERE user_id = $1;", i18n.Msg{}},
	{"user_mission_runs", "SELECT * FROM user_mission_runs WHERE user_id = $1;", "DELETE FROM user_mission_runs WHERE user_id = $1;", i18n.Msg{}},
	{"user_mystery_boxes", "SELECT * FROM user_mystery_boxes WHERE user_id = $1;", "DELETE FROM user_mystery_boxes WHERE user_id = $1;", i18n.Msg{}},
	{"user_race_pick", "SELECT * FROM user_race_pick WHERE user_id = $1;", "DELETE FROM user_race_pick WHERE user_id = $1;", i18n.Msg{}},
	{"user_recipe_crafts", "SELECT * FROM user_recipe_crafts WHERE user_id = $1;", "DELETE FROM user_recipe_crafts WHERE user_id = $1;", i18n.Msg{}},
	{"user_scenarios", "SELECT * FROM user_scenarios WHERE user_id = $1;", "DELETE FROM user_scenarios WHERE user_id = $1;", i18n.Msg{}},
	{"user_sounds", "SELECT * FROM user_sounds WHERE user_id = $1;", "DELETE FROM user_sounds WHERE user_id = $1;", i18n.Msg{}},
	{"user_team_archive", "SELECT * FROM user_team_archive WHERE user_id = $1;", "DELETE FROM user_team_archive WHERE user_id = $1;", i18n.Msg{}},
	{"user_town_facilities", "SELECT * FROM user_town_facilities WHERE user_id = $1;", "DELETE FROM user_town_facilities WHERE user_id = $1;", i18n.Msg{}},
	{"user_town_locations", "SELECT * FROM user_town_locations WHERE user_id = $1;", "DELETE FROM user_town_locations WHERE user_id = $1;", i18n.Msg{}},
	{"user_achievement_deliver", "SELECT * FROM user_achievement_deliver WHERE user_id = $1;", "DELETE FROM user_achievement_deliver WHERE user_id = $1;", i18n.Msg{}},
	{"user_achievement_subjects", "SELECT * FROM user_achievement_subjects WHERE user_id = $1;", "DELETE FROM user_achievement_subjects WHERE user_id = $1;", i18n.Msg{}},
	{"user_achievement_trades", "SELECT * FROM user_achievement_trades WHERE user_id = $1;", "DELETE FROM user_achievement_trades WHERE user_id = $1;", i18n.Msg{}},
	{"user_friends", "SELECT * FROM user_friends WHERE user_id = $1 OR friend_id = $1;", "DELETE FROM user_friends WHERE user_id = $1 OR friend_id = $1;", i18n.Msg{}},
	{"user_guild_board", "SELECT * FROM user_guild_board WHERE user_id = $1;", "DELETE FROM user_guild_board WHERE user_id = $1;", i18n.Msg{}},
	{"user_guild_members", "SELECT * FROM user_guild_members WHERE member_id = $1;", "DELETE FROM user_guild_members WHERE member_id = $1;", i18n.Msg{}},
	{"user_guild_requests", "SELECT * FROM user_guild_requests WHERE user_id = $1 OR from_user_id = $1;", "DELETE FROM user_guild_requests WHERE user_id = $1 OR from_user_id = $1;", i18n.Msg{}},
	{"user_relations", "SELECT * FROM user_relations WHERE user_id = $1 OR other_id = $1;", "DELETE FROM user_relations WHERE user_id = $1 OR other_id = $1;", i18n.Msg{}},
	{"user_gifts", "SELECT * FROM user_gifts WHERE user_id = $1 OR from_user_id = $1;", "DELETE FROM user_gifts WHERE user_id = $1 OR from_user_id = $1;", i18n.Msg{}},
	{"user_helper_lends", "SELECT * FROM user_helper_lends WHERE user_id = $1 OR borrower_id = $1;", "DELETE FROM user_helper_lends WHERE user_id = $1 OR borrower_id = $1;", i18n.Msg{}},
	{"raid_user", "SELECT * FROM raid_user WHERE user_id = $1;", "DELETE FROM raid_user WHERE user_id = $1;", i18n.Msg{}},
	{"raid_user_stat", "SELECT * FROM raid_user_stat WHERE user_id = $1;", "DELETE FROM raid_user_stat WHERE user_id = $1;", i18n.Msg{}},
	{"raid_clear", "SELECT * FROM raid_clear WHERE user_id = $1;", "DELETE FROM raid_clear WHERE user_id = $1;", i18n.Msg{}},
	{"raid_equip_items", "SELECT * FROM raid_equip_items WHERE user_id = $1;", "DELETE FROM raid_equip_items WHERE user_id = $1;", i18n.Msg{}},
	{"raid_room_member", "SELECT * FROM raid_room_member WHERE user_id = $1;", "DELETE FROM raid_room_member WHERE user_id = $1;", i18n.Msg{}},
	{"raid_mission_user", "SELECT * FROM raid_mission_user WHERE user_id = $1;", "DELETE FROM raid_mission_user WHERE user_id = $1;", i18n.Msg{}},
	{"raid_mission_party", "SELECT * FROM raid_mission_party WHERE user_id = $1;", "DELETE FROM raid_mission_party WHERE user_id = $1;", i18n.Msg{}},
	{"raid_mission_bag", "SELECT * FROM raid_mission_bag WHERE user_id = $1;", "DELETE FROM raid_mission_bag WHERE user_id = $1;", i18n.Msg{}},
	{"raid_mission_event", "SELECT * FROM raid_mission_event WHERE user_id = $1;", "DELETE FROM raid_mission_event WHERE user_id = $1;", i18n.Msg{}},
	{"raid_chat", "SELECT * FROM raid_chat WHERE user_id = $1;", "DELETE FROM raid_chat WHERE user_id = $1;", i18n.Msg{}},
	{"raid_blacklist", "SELECT * FROM raid_blacklist WHERE user_id = $1 OR target_user_id = $1;", "DELETE FROM raid_blacklist WHERE user_id = $1 OR target_user_id = $1;", i18n.Msg{}},
	{"raid_room", "SELECT * FROM raid_room WHERE master_user_id = $1;", "",
		tr.N("closed rooms they were the master of (history); an open room passes to another member or closes (raid.LeaveRoom)")},
	{"arena_battle", "SELECT * FROM arena_battle WHERE attacker_id = $1 OR defender_id = $1;", "DELETE FROM arena_battle WHERE attacker_id = $1;",
		tr.N("battles where they defended: history of the other players")},
	{"colosseum_battle", "SELECT * FROM colosseum_battle WHERE attacker_id = $1 OR defender_id = $1;", "DELETE FROM colosseum_battle WHERE attacker_id = $1;",
		tr.N("battles where they defended: history of the other players")},
	{"level_race", "SELECT * FROM level_race WHERE user_id = $1;", "", tr.N("place in the race to level 999: the places of the others do not move")},
	{"account_transfers", "SELECT * FROM account_transfers WHERE from_user_id = $1 OR to_user_id = $1;", "", tr.N("transfer traces")},
	{"transfer_device_claims", "SELECT * FROM transfer_device_claims WHERE to_gumi_user_id = (SELECT gumi_user_id FROM user_info WHERE id = $1);", "", tr.N("transfer traces")},
	{"admin_gift_deliveries", "SELECT * FROM admin_gift_deliveries WHERE user_id = $1;", "", tr.N("trace of a gift campaign of the admin")},
	// Shop (batch B1, X15): the per-player limit counters go with the player; their purchases
	// stay, a trace of the sales log (the offer's sales count depends on it).
	{"shop_player_counts", "SELECT * FROM shop_player_counts WHERE user_id = $1;", "DELETE FROM shop_player_counts WHERE user_id = $1;", i18n.Msg{}},
	{"shop_purchases", "SELECT * FROM shop_purchases WHERE user_id = $1;", "", tr.N("trace of the shop purchases")},
	// Push registration (X22): the device's ntfy topic and keys go with the player.
	{"push_endpoints", "SELECT * FROM push_endpoints WHERE user_id = $1;", "DELETE FROM push_endpoints WHERE user_id = $1;", i18n.Msg{}},
	// Transfer attempts of the player's device (rate limiting, kept one day): a personal trace.
	{"account_transfer_attempts", "SELECT * FROM account_transfer_attempts WHERE requester = (SELECT gumi_user_id FROM user_info WHERE id = $1);",
		"DELETE FROM account_transfer_attempts WHERE requester = (SELECT gumi_user_id FROM user_info WHERE id = $1);", i18n.Msg{}},
	// Guilds (finding PUSH-1). The guild is left through the game before the deletion
	// (social.LeaveGuild); the rows of the guild itself are those of the guild they lead.
	{"user_guilds", "SELECT * FROM user_guilds WHERE owner_user_id = $1;", "",
		tr.N("the guild they lead: handed to another member, or disbanded with its last member (as when leaving in the game)")},
	{"guild_research", "SELECT * FROM guild_research WHERE guild_id IN (SELECT guild_id FROM user_guilds WHERE owner_user_id = $1);", "",
		tr.N("data of the guild they lead: stays with the guild, deleted if the deletion disbands it")},
	{"guild_guardians", "SELECT * FROM guild_guardians WHERE guild_id IN (SELECT guild_id FROM user_guilds WHERE owner_user_id = $1);", "",
		tr.N("data of the guild they lead: stays with the guild, deleted if the deletion disbands it")},
	{"guild_member_cp", "SELECT * FROM guild_member_cp WHERE user_id = $1;", "DELETE FROM guild_member_cp WHERE user_id = $1;", i18n.Msg{}},
	{"guild_research_user", "SELECT * FROM guild_research_user WHERE user_id = $1;", "DELETE FROM guild_research_user WHERE user_id = $1;", i18n.Msg{}},
	// Guild raids (X18): the rooms are left first (guildraid.RemovePlayer).
	{"guild_raid_rooms", "SELECT * FROM guild_raid_rooms WHERE master_user_id = $1;", "",
		tr.N("guild raid rooms they lead: handed to the oldest member; an empty room closes, unless battles are recorded in it (the score of the match)")},
	{"guild_raid_room_guardians", "SELECT * FROM guild_raid_room_guardians WHERE room_id IN (SELECT id FROM guild_raid_rooms WHERE master_user_id = $1);", "",
		tr.N("guardians of the guild placed in a room: they stay with the room")},
	{"guild_raid_room_members", "SELECT * FROM guild_raid_room_members WHERE user_id = $1;", "DELETE FROM guild_raid_room_members WHERE user_id = $1;", i18n.Msg{}},
	{"guild_raid_squads", "SELECT * FROM guild_raid_squads WHERE user_id = $1;", "DELETE FROM guild_raid_squads WHERE user_id = $1;", i18n.Msg{}},
	{"guild_raid_unit_hp", "SELECT * FROM guild_raid_unit_hp WHERE user_id = $1;", "DELETE FROM guild_raid_unit_hp WHERE user_id = $1;", i18n.Msg{}},
	{"guild_raid_quest_claims", "SELECT * FROM guild_raid_quest_claims WHERE user_id = $1;", "DELETE FROM guild_raid_quest_claims WHERE user_id = $1;", i18n.Msg{}},
	{"guild_raid_round_rewards", "SELECT * FROM guild_raid_round_rewards WHERE user_id = $1;", "DELETE FROM guild_raid_round_rewards WHERE user_id = $1;", i18n.Msg{}},
	{"guild_raid_battle_log", "SELECT * FROM guild_raid_battle_log WHERE user_id = $1;", "",
		tr.N("battles of the guild raid map: the score of their guild and of the rival guild (no personal data)")},
	// Raid rooms (closed rooms are kept, see raid_room): their missions, bosses and kill
	// counts belong to the room, shared by its members.
	{"raid_room_mission", "SELECT * FROM raid_room_mission WHERE room_id IN (SELECT room_id FROM raid_room WHERE master_user_id = $1);", "",
		tr.N("missions of the raid rooms they were the master of: kept with the room")},
	{"raid_mission_boss", "SELECT * FROM raid_mission_boss WHERE room_mission_id IN (SELECT room_mission_id FROM raid_room_mission" +
		" WHERE room_id IN (SELECT room_id FROM raid_room WHERE master_user_id = $1));", "",
		tr.N("missions of the raid rooms they were the master of: kept with the room")},
	{"raid_mission_kill", "SELECT * FROM raid_mission_kill WHERE room_mission_id IN (SELECT room_mission_id FROM raid_room_mission" +
		" WHERE room_id IN (SELECT room_id FROM raid_room WHERE master_user_id = $1));", "",
		tr.N("missions of the raid rooms they were the master of: kept with the room")},
}

// guildTables lists the tables of a guild's own data, deleted when the deletion of its last
// member disbands it (social.LeaveGuild's dissolve leaves them).
var guildTables = []struct{ Name, Delete string }{
	{"guild_research", "DELETE FROM guild_research WHERE guild_id = $1;"},
	{"guild_guardians", "DELETE FROM guild_guardians WHERE guild_id = $1;"},
	{"guild_member_cp", "DELETE FROM guild_member_cp WHERE guild_id = $1;"},
}

// maskedColumns lists the columns never exported in clear.
var maskedColumns = map[string]bool{"password_hash": true, "code_hash": true, "token_hash": true, "device_key": true,
	"device_hint_key": true, "from_token_hash": true, "claim_vid_hash": true, "vid_hash": true, "password": true,
	"endpoint": true, "auth": true} // push_endpoints: the ntfy topic grants writing to the phone; auth is the message secret

// PlayerExport is a bf-player/1 export.
type PlayerExport struct {
	Format       string                          `json:"format"`
	ExportedAt   string                          `json:"exported_at"`
	ServerCommit string                          `json:"server_commit"`
	Schema       map[string]int64                `json:"schema"`
	Player       map[string]string               `json:"player"`
	Values       string                          `json:"values"`
	Masked       []string                        `json:"masked"`
	Tables       map[string][]map[string]*string `json:"tables"`
}

// readPlayer returns all of a player's rows, table by table (empty tables included).
func readPlayer(ctx context.Context, d db.Database, id string) (map[string][]map[string]*string, int, error) {
	out := map[string][]map[string]*string{}
	n := 0
	for _, t := range playerTables {
		rows, err := d.Exec(ctx, t.Select, id)
		if err != nil {
			return nil, 0, err
		}
		list := []map[string]*string{}
		for _, r := range rows.Rows() {
			m := map[string]*string{}
			for c := 0; c < r.Len(); c++ {
				f := r.At(c)
				if f.IsNull() {
					m[f.Name()] = nil
					continue
				}
				v := f.String()
				if maskedColumns[f.Name()] && v != "" {
					v = "***"
				}
				m[f.Name()] = &v
			}
			list = append(list, m)
		}
		out[t.Name] = list
		n += len(list)
	}
	return out, n, nil
}

// exportFileName returns bf-player-<id>-<YYYYMMDD-hhmmss>.json, the id reduced to [A-Za-z0-9_-].
func exportFileName(id string, at time.Time) string {
	var b strings.Builder
	for _, c := range id {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			b.WriteRune(c)
		}
	}
	return "bf-player-" + b.String() + "-" + at.UTC().Format("20060102-150405") + ".json"
}

// ExportPlayer returns a player's bf-player/1 export (indented JSON) and its dated file
// name; players.export. Read in a transaction (with the game's write lock held: a
// consistent snapshot), which also writes the audit row: without it, nothing goes out.
func (s *Service) ExportPlayer(ctx context.Context, actor Actor, id string) (data []byte, filename string, err error) {
	c := &change{actor: actor, action: "players.export", kind: "player", target: id, summary: tr.N("export requested")}
	now := s.now()
	err = s.write(ctx, c, func(tx *db.Tx) error {
		tables, n, err := readPlayer(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(tables["user_info"]) == 0 {
			return ErrNoPlayer
		}
		exp := PlayerExport{Format: PlayerExportFormat, ExportedAt: now.UTC().Format(time.RFC3339),
			ServerCommit: forge.ServerCommit(), Player: map[string]string{"id": id},
			Values: "text, as the database returns it; null for NULL; ***: masked secret", Tables: tables}
		info := tables["user_info"][0]
		for _, k := range []string{"username", "friend_id", "level", "gumi_user_id"} {
			if v := info[k]; v != nil {
				exp.Player[k] = *v
			}
		}
		for k := range maskedColumns {
			exp.Masked = append(exp.Masked, k)
		}
		slices.Sort(exp.Masked)
		if exp.Schema, err = schemaVersion(ctx, tx); err != nil {
			return err
		}
		if data, err = json.MarshalIndent(exp, "", " "); err != nil {
			return err
		}
		filename = exportFileName(id, now)
		c.summary = tr.M("export of %d rows (%d tables, %d bytes)", int64(n), len(tables), len(data))
		c.after = map[string]any{"rows": n, "tables": len(tables), "bytes": len(data), "file": filename}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return data, filename, nil
}

// schemaVersion returns the applied migrations (the oracle's, then the Go extensions).
func schemaVersion(ctx context.Context, d db.Database) (map[string]int64, error) {
	oracle, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM migration_status;")
	if err != nil {
		return nil, err
	}
	ext, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM go_migration_status;")
	if err != nil {
		return nil, err
	}
	return map[string]int64{"migrations": oracle.At(0).Int64("n"), "extensions": ext.At(0).Int64("n")}, nil
}

// ExportFreshness: deleting a player requires an export more recent than this.
const ExportFreshness = time.Hour

// LastExport returns the instant of a player's last successful export (audit log), 0 if none.
func (s *Service) LastExport(ctx context.Context, id string) (int64, error) {
	recs, err := audit.List(ctx, s.db, audit.Filter{Action: "players.export", TargetKind: "player", TargetID: id,
		Result: audit.ResultOK, Limit: 1})
	if err != nil || len(recs) == 0 {
		return 0, err
	}
	return recs[0].CreatedAt, nil
}

// TableCount holds a player's rows in a table, and what happens to them.
type TableCount struct {
	Name  string
	Rows  int
	Kept  i18n.Msg // zero: deleted
	Mixed bool     // partly deleted (battles: those they started)
}

// PlayerRowCounts returns the player's rows, table by table (non-empty only), for the
// deletion page.
func (s *Service) PlayerRowCounts(ctx context.Context, id string) (out []TableCount, err error) {
	defer db.Recover(&err)
	tables, _, err := readPlayer(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	for _, t := range playerTables {
		if n := len(tables[t.Name]); n > 0 {
			out = append(out, TableCount{Name: t.Name, Rows: n, Kept: t.Kept, Mixed: !t.Kept.IsZero() && t.Delete != ""})
		}
	}
	return out, nil
}
